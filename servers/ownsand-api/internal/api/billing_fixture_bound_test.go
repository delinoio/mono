// SPDX-License-Identifier: FSL-1.1-ALv2

package api_test

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"

	accountsv1 "github.com/delinoio/mono/protos/delino/accounts/v1"
	"github.com/delinoio/mono/protos/delino/ownsand/v1/ownsandv1connect"
	"github.com/delinoio/mono/servers/ownsand-api/internal/billing"
	"github.com/delinoio/mono/servers/ownsand-api/internal/testenv"
)

const (
	// billingFixtureTimeout bounds each database operation and RPC of the
	// shared billing fixtures. The Env clients have no HTTP timeout, so
	// without the bound a stalled control plane or a held row lock blocks the
	// test until the package test deadline and skips its cleanup.
	billingFixtureTimeout = testenv.FixtureRPCTimeout
	// billingTestTimeout bounds the direct database and RPC calls of one
	// billing test, which share one context.
	billingTestTimeout = 2 * time.Minute
)

// billingContext returns the context of the direct calls of one billing test.
func billingContext(t testing.TB) context.Context {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), billingTestTimeout)
	t.Cleanup(cancel)
	return ctx
}

// billingStage runs one billing fixture operation within timeout and the
// deadline of parent. A missed deadline is reported with the stage name; other
// errors are returned unchanged, and the wrapped error keeps its Connect code.
func billingStage(parent context.Context, timeout time.Duration, stage string, op func(context.Context) error) error {
	ctx, cancel := context.WithTimeout(parent, timeout)
	defer cancel()
	err := op(ctx)
	// A server can report the propagated deadline before the client context
	// expires.
	if err != nil && (errors.Is(ctx.Err(), context.DeadlineExceeded) || connect.CodeOf(err) == connect.CodeDeadlineExceeded) {
		return fmt.Errorf("billing fixture stage %q missed its deadline (limit %v): %w", stage, timeout, errors.Join(context.DeadlineExceeded, err))
	}
	return err
}

// runGatedCall runs one gated call within timeout and returns its error. A
// stalled call stops the test: billingReasonOf would otherwise read the
// deadline error as "no billing error" and pass.
func runGatedCall(t testing.TB, c gatedCall, timeout time.Duration) error {
	t.Helper()
	err := billingStage(t.Context(), timeout, c.name, c.call)
	if errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("gated call: %v", err)
	}
	return err
}

// billingFailure runs a billing helper that must fail on a stalled operation
// and returns its failure message.
func billingFailure(t *testing.T, run func(testing.TB)) string {
	t.Helper()
	rec := &fatalRecorder{TB: t, message: make(chan string, 1)}
	finished := make(chan struct{})
	go func() {
		defer close(finished)
		run(rec)
	}()
	select {
	case <-finished:
	case <-time.After(fixtureLockTimeout):
		t.Fatal("the stalled billing helper did not return")
	}
	select {
	case msg := <-rec.message:
		return msg
	default:
		t.Fatal("the billing helper returned without reporting a failure")
		return ""
	}
}

func wantStageDeadline(t *testing.T, msg, stage string) {
	t.Helper()
	for _, fragment := range []string{fmt.Sprintf("stage %q missed its deadline", stage), context.DeadlineExceeded.Error()} {
		if !strings.Contains(msg, fragment) {
			t.Fatalf("failure message = %q, want it to contain %q", msg, fragment)
		}
	}
}

// TestBillingFixturePollStallsOnHeldRowLock holds the billing row that the
// poll updates: the poll fails on its deadline, and after the release the
// fixture works again.
func TestBillingFixturePollStallsOnHeldRowLock(t *testing.T) {
	t.Parallel()
	env, fake := billingEnv(t)
	org := linkedOrg(t, env, fake, "alice", billingAccountA)
	fake.SetAccountStatus(billingAccountA, accountsv1.BillingStatus_BILLING_STATUS_BLOCKED, env.Clock.Now())
	holder := holdFixtureLock(t, env.DB.Pool, "SELECT 1 FROM organization_billing WHERE organization_id = $1 FOR UPDATE", org.ID)

	msg := billingFailure(t, func(tb testing.TB) { pollBillingWithin(tb, env, time.Second) })
	wantStageDeadline(t, msg, "poll billing statuses")

	finishFixtureLock(t, "roll back", holder.Rollback)
	pollBilling(t, env)
	if b := billingStatus(t, org.OwnerClient, org.ID); b.GetPhase() != billing.PhaseBlocked {
		t.Fatalf("status after the released poll = %v, want blocked", b)
	}
}

// TestBillingFixtureStatusStallsOnDelayedResponse delays an RPC response
// beyond the helper bound.
func TestBillingFixtureStatusStallsOnDelayedResponse(t *testing.T) {
	t.Parallel()
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		select {
		case <-release:
		case <-r.Context().Done():
		}
	}))
	t.Cleanup(srv.Close)
	t.Cleanup(func() { close(release) })
	clients := &testenv.Clients{Billing: ownsandv1connect.NewBillingServiceClient(srv.Client(), srv.URL)}

	msg := billingFailure(t, func(tb testing.TB) { billingStatusWithin(tb, clients, "org", time.Second) })
	wantStageDeadline(t, msg, "GetBillingStatus")
}

// TestBillingFixtureGatedCallStallStopsTest checks that a gated call that
// misses its deadline fails the test instead of counting as "no billing
// error".
func TestBillingFixtureGatedCallStallStopsTest(t *testing.T) {
	t.Parallel()
	stalled := gatedCall{name: "CreateSandbox", call: func(ctx context.Context) error {
		<-ctx.Done()
		return ctx.Err()
	}}
	msg := billingFailure(t, func(tb testing.TB) { _ = runGatedCall(tb, stalled, 100*time.Millisecond) })
	wantStageDeadline(t, msg, "CreateSandbox")
}
