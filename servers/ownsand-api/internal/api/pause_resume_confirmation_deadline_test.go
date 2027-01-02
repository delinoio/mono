// SPDX-License-Identifier: FSL-1.1-ALv2

package api_test

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"connectrpc.com/connect"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/servers/ownsand-api/internal/testenv"
)

// confirmationDelivery selects the side of the confirmation deadline on which
// the agent result is delivered.
type confirmationDelivery int

const (
	deliveredBeforeDeadline confirmationDelivery = iota
	deliveredAfterDeadline
)

// checkConfirmationDeadline runs one pause or resume call with a controlled
// clock. The call does not look at its result and its timer until the result
// was delivered and the timer fired, so both are ready when it does.
func checkConfirmationDeadline(t *testing.T, env *testenv.Env, sandboxID string, delivery confirmationDelivery, call func(context.Context) error) {
	t.Helper()
	var expired atomic.Bool
	timer := make(chan time.Time, 1)
	observing := make(chan struct{})
	release := make(chan struct{})
	releaseWaiter := sync.OnceFunc(func() { close(release) })
	t.Cleanup(releaseWaiter)
	deliveries := make(chan func() bool, 1)
	env.App.Service.SetSandboxConfirmationDeliveryGateForTest(sandboxID, func(deliver func() bool) { deliveries <- deliver })
	env.App.Service.SetNextConfirmationWaitForTest(expired.Load, timer, func() {
		close(observing)
		<-release
	})

	ctx, cancel := context.WithTimeout(context.Background(), rpcTimeout)
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- call(ctx) }()

	select {
	case <-observing:
	case err := <-done:
		t.Fatalf("the call returned before its confirmation wait: %v", err)
	case <-ctx.Done():
		t.Fatal("the call never started its confirmation wait")
	}
	var deliver func() bool
	select {
	case deliver = <-deliveries:
	case <-ctx.Done():
		t.Fatal("the agent result never reached its delivery")
	}
	if delivery == deliveredAfterDeadline {
		expired.Store(true)
	}
	accepted := deliver()
	expired.Store(true)
	timer <- time.Now()
	releaseWaiter()

	var err error
	select {
	case err = <-done:
	case <-ctx.Done():
		t.Fatal("the call did not return")
	}
	if want := delivery == deliveredBeforeDeadline; accepted != want {
		t.Errorf("delivery accepted = %t, want %t", accepted, want)
	}
	if delivery == deliveredAfterDeadline {
		if got := testenv.Code(err); got != connect.CodeUnavailable {
			t.Fatalf("code = %v (%v), want unavailable", got, err)
		}
	} else if err != nil {
		t.Fatalf("a confirmation delivered in time failed: %v", err)
	}
}

// TestPauseSandboxConfirmationDeadline covers a pause confirmation delivered on
// either side of the deadline and observed only after it. A late confirmation
// still settles the pause.
func TestPauseSandboxConfirmationDeadline(t *testing.T) {
	t.Parallel()
	for name, delivery := range map[string]confirmationDelivery{"delivered in time": deliveredBeforeDeadline, "delivered late": deliveredAfterDeadline} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			env := testenv.New(t)
			org, sandboxID, _ := runningSandboxOnAgent(t, env)
			c := org.OwnerClient
			checkConfirmationDeadline(t, env, sandboxID, delivery, func(ctx context.Context) error {
				_, err := c.Sandbox.PauseSandbox(ctx, connect.NewRequest(&ownsandv1.PauseSandboxRequest{OrganizationId: org.ID, SandboxId: sandboxID}))
				return err
			})
			waitState(t, c, org.ID, sandboxID, ownsandv1.SandboxState_SANDBOX_STATE_PAUSED)
			if id := pendingCallerPause(t, env, sandboxID); id != "" {
				t.Fatalf("caller pause attempt %q was not settled", id)
			}
		})
	}
}

// TestResumeSandboxConfirmationDeadline is the resume counterpart of the pause
// test.
func TestResumeSandboxConfirmationDeadline(t *testing.T) {
	t.Parallel()
	for name, delivery := range map[string]confirmationDelivery{"delivered in time": deliveredBeforeDeadline, "delivered late": deliveredAfterDeadline} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			env := testenv.New(t)
			org, sandboxID, _ := runningSandboxOnAgent(t, env)
			c := org.OwnerClient
			if _, err := c.Sandbox.PauseSandbox(context.Background(), connect.NewRequest(&ownsandv1.PauseSandboxRequest{OrganizationId: org.ID, SandboxId: sandboxID})); err != nil {
				t.Fatal(err)
			}
			checkConfirmationDeadline(t, env, sandboxID, delivery, func(ctx context.Context) error {
				_, err := c.Sandbox.ResumeSandbox(ctx, connect.NewRequest(&ownsandv1.ResumeSandboxRequest{OrganizationId: org.ID, SandboxId: sandboxID}))
				return err
			})
			waitState(t, c, org.ID, sandboxID, ownsandv1.SandboxState_SANDBOX_STATE_RUNNING)
		})
	}
}
