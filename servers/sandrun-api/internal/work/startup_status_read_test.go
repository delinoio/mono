// SPDX-License-Identifier: FSL-1.1-ALv2

package work

import (
	"bytes"
	"context"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
)

// TestStartupSandboxStatusReadBounds checks the deadline of one status read
// of a startup step. A CREATING runner bounds the read by the smaller of the
// per-call limit and the remaining startup time. A read that reaches only its
// per-call limit leaves startup eligible for a retry before the overall
// deadline; only the overall deadline fails the runner.
func TestStartupSandboxStatusReadBounds(t *testing.T) { //nolint:paralleltest // Not parallel: newClosedPool sets process environment variables with t.Setenv.
	const (
		perCall = 7 * time.Second
		poll    = 10 * time.Second
		startTO = 30 * time.Minute
	)
	stalled := func(ctx context.Context) (*ownsandv1.Sandbox, error) {
		<-ctx.Done()
		return nil, ctx.Err()
	}
	for _, tc := range []struct {
		name  string
		state sandrunv1.RunnerState
		// elapsed is the age of the runner when the step starts.
		elapsed time.Duration
		// wantRead is how long the stalled status read lasts.
		wantRead time.Duration
		// wantTimeout reports a recorded start timeout (a rejected write here).
		wantTimeout bool
		wantNext    time.Duration
	}{
		{name: "fresh runner", state: runCreating, wantRead: perCall, wantNext: poll},
		{name: "near startup expiry", state: runCreating, elapsed: startTO - 3*time.Second, wantRead: 3 * time.Second, wantTimeout: true, wantNext: poll},
		{name: "one call limit before expiry", state: runCreating, elapsed: startTO - perCall, wantRead: perCall, wantTimeout: true, wantNext: poll},
		{name: "past the per-call limit but not the deadline", state: runCreating, elapsed: startTO - perCall - time.Second, wantRead: perCall, wantNext: time.Second},
		{name: "preparing runner", state: runPrep, wantRead: perCall, wantNext: poll},
	} {
		t.Run(tc.name, func(t *testing.T) { //nolint:paralleltest // Not parallel: the parent test sets process environment variables.
			var logs bytes.Buffer
			e := newPacingEngine(t, Timing{CreateTimeout: perCall, SandboxPoll: poll, StartTimeout: startTO}, &logs)
			synctest.Test(t, func(t *testing.T) {
				now := time.Now()
				r := &Runner{ID: "runner", SandboxID: "sandbox", State: tc.state, CreateTime: now.Add(-tc.elapsed), UpdateTime: now}
				var deadline time.Duration
				client := getSandboxClient{get: func(ctx context.Context) (*ownsandv1.Sandbox, error) {
					at, ok := ctx.Deadline()
					if !ok {
						t.Error("status read has no deadline")
					}
					deadline = time.Until(at)
					return stalled(ctx)
				}}
				sb, next := e.startupSandbox(t.Context(), client, r)
				if sb != nil {
					t.Fatalf("sandbox = %v, want none", sb)
				}
				if deadline != tc.wantRead || time.Since(now) != tc.wantRead {
					t.Fatalf("status read deadline = %v, lasted %v, want %v", deadline, time.Since(now), tc.wantRead)
				}
				if got := strings.Contains(logs.String(), "runner_start_failure_update_failed"); got != tc.wantTimeout {
					t.Fatalf("start timeout recorded = %t, want %t\n%s", got, tc.wantTimeout, logs.String())
				}
				if next != tc.wantNext {
					t.Fatalf("next wait = %v, want %v", next, tc.wantNext)
				}
			})
		})
	}
}

// TestStartupSandboxRetriesAfterPerCallTimeout checks that a status read that
// stalls for its per-call limit does not fail startup, and that the next read
// of the same runner succeeds before the overall startup deadline.
func TestStartupSandboxRetriesAfterPerCallTimeout(t *testing.T) { //nolint:paralleltest // Not parallel: newClosedPool sets process environment variables with t.Setenv.
	const (
		perCall = 7 * time.Second
		poll    = 10 * time.Second
	)
	var logs bytes.Buffer
	e := newPacingEngine(t, Timing{CreateTimeout: perCall, SandboxPoll: poll, StartTimeout: 30 * time.Minute}, &logs)
	synctest.Test(t, func(t *testing.T) {
		now := time.Now()
		r := &Runner{ID: "runner", SandboxID: "sandbox", State: runCreating, CreateTime: now, UpdateTime: now}
		calls := 0
		client := getSandboxClient{get: func(ctx context.Context) (*ownsandv1.Sandbox, error) {
			calls++
			if calls == 1 {
				<-ctx.Done()
				return nil, ctx.Err()
			}
			return &ownsandv1.Sandbox{SandboxId: "sandbox", State: ownsandv1.SandboxState_SANDBOX_STATE_RUNNING}, nil
		}}
		sb, next := e.startupSandbox(t.Context(), client, r)
		if sb != nil || next != poll {
			t.Fatalf("after a stalled read: sandbox = %v, wait = %v, want none and %v", sb, next, poll)
		}
		time.Sleep(next)
		sb, next = e.startupSandbox(t.Context(), client, r)
		if sb == nil || next != 0 {
			t.Fatalf("after the retry: sandbox = %v, wait = %v, want the running sandbox and no wait", sb, next)
		}
		if strings.Contains(logs.String(), "runner_start_failure_update_failed") {
			t.Fatalf("the runner failed its start before the overall deadline\n%s", logs.String())
		}
	})
}
