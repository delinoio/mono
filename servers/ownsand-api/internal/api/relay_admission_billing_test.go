// SPDX-License-Identifier: FSL-1.1-ALv2

package api_test

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"connectrpc.com/connect"

	accountsv1 "github.com/delinoio/mono/protos/delino/accounts/v1"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/servers/ownsand-api/internal/billing"
	"github.com/delinoio/mono/servers/ownsand-api/internal/testenv"
)

// TestRelayOpenRechecksBillingAtAdmission suspends the organization after the
// first billing check of a relay call and before the stream admission. The
// stream must be rejected with resource_exhausted and BILLING_REASON_SUSPENDED
// and the agent must see no stream open frame for it, while a stream that is
// already open keeps running through the suspension.
func TestRelayOpenRechecksBillingAtAdmission(t *testing.T) {
	t.Parallel()
	env, fake := billingEnv(t)
	ctx := context.Background()
	org := linkedOrg(t, env, fake, "alice", billingAccountA)
	_, agent := setupAgent(t, env, org, nil)
	c := org.OwnerClient
	created, err := c.Sandbox.CreateSandbox(ctx, connect.NewRequest(createReq(org.ID)))
	if err != nil {
		t.Fatal(err)
	}
	sandboxID := created.Msg.GetSandbox().GetSandboxId()
	waitState(t, c, org.ID, sandboxID, ownsandv1.SandboxState_SANDBOX_STATE_RUNNING)

	// The first exec stays open: the agent accepts it and then waits.
	finishFirst := make(chan struct{})
	releaseFirst := sync.OnceFunc(func() { close(finishFirst) })
	firstReturned := make(chan struct{})
	var firstID atomic.Uint64
	relay := agent.ConnectRelay(func(s *testenv.RelayStream, f *ownsandv1.DataFrame) {
		if f.GetExecRequest() == nil {
			return
		}
		firstID.CompareAndSwap(0, s.ID)
		if s.ID == firstID.Load() {
			defer close(firstReturned)
			s.Send(&ownsandv1.RequestAccepted{})
			execID := f.GetExecRequest().GetExecId()
			s.Send(&ownsandv1.ExecEvent{Event: &ownsandv1.ExecEvent_Started{Started: &ownsandv1.ExecStarted{ExecId: execID}}})
			<-finishFirst
			s.Send(&ownsandv1.ExecEvent{Event: &ownsandv1.ExecEvent_Exited{Exited: &ownsandv1.ExecExited{Status: &ownsandv1.ExecExited_ExitCode{ExitCode: 0}}}})
		}
	})
	// The blocked callback does not watch the relay connection, so every exit
	// of the test releases it here. Cleanups run last in, first out: this one
	// runs before the relay closes.
	t.Cleanup(func() {
		releaseFirst()
		if firstID.Load() == 0 {
			return // no exec request reached the agent
		}
		select {
		case <-firstReturned:
		case <-time.After(10 * time.Second):
			t.Error("the first exec callback did not return")
		}
	})
	relay.WaitFrame("supported frame kinds", func(f *ownsandv1.DataFrame) bool { return f.GetSupportedFrameKinds() != nil })
	key := env.Clients(org.APIKey)
	firstReq, secondReq := newExec(org.ID, sandboxID), newExec(org.ID, sandboxID)
	firstGrant, err := authorizeExec(t, key, firstReq)
	if err != nil {
		t.Fatal(err)
	}
	secondGrant, err := authorizeExec(t, key, secondReq)
	if err != nil {
		t.Fatal(err)
	}

	first, err := env.ClientsWith(org.APIKey, grantHeader(firstGrant.GetGrantId())).Relay.Exec(ctx, connect.NewRequest(firstReq))
	if err != nil {
		t.Fatal(err)
	}
	started := false
	for !started && first.Receive() {
		started = first.Msg().GetEvent().GetStarted() != nil
	}
	if !started {
		t.Fatalf("first exec did not start: %v", first.Err())
	}

	// The hook runs inside the admission check of the second stream, after
	// that call's first billing check passed: it suspends the organization.
	// The hook runs on the request goroutine of the server, so it hands the
	// poll result to the test goroutine instead of failing there. A failed
	// poll leaves the organization allowed and the agent never answers the
	// second stream, so the hook also cancels that call.
	secondCtx, cancelSecond := context.WithCancel(ctx)
	defer cancelSecond()
	pollResult := make(chan error, 1)
	var once sync.Once
	env.App.Plane.SetBeforeRelayAdmission(func(context.Context) {
		once.Do(func() {
			fake.SetAccountStatus(billingAccountA, accountsv1.BillingStatus_BILLING_STATUS_SUSPENDED, env.Clock.Now().Add(-72*time.Hour))
			pollErr := env.App.Billing.Poll(context.Background())
			pollResult <- pollErr
			if pollErr != nil {
				cancelSecond()
			}
		})
	})
	t.Cleanup(func() { env.App.Plane.SetBeforeRelayAdmission(nil) })
	err = drainStream(env.ClientsWith(org.APIKey, grantHeader(secondGrant.GetGrantId())).Relay.Exec(secondCtx, connect.NewRequest(secondReq)))
	select {
	case pollErr := <-pollResult:
		if pollErr != nil {
			t.Fatalf("poll billing statuses: %v", pollErr)
		}
	default:
		t.Fatalf("the admission hook did not run; Exec at admission = %v", err)
	}
	if got := billingReasonOf(t, "Exec at admission", err); got != ownsandv1.BillingReason_BILLING_REASON_SUSPENDED {
		t.Fatalf("Exec at admission = %v, want a SUSPENDED billing error", err)
	}
	if b := billingStatus(t, key, org.ID); b.GetPhase() != billing.PhaseSuspended {
		t.Fatalf("status after the poll = %v, want SUSPENDED", b)
	}

	// The agent saw one stream open frame (the first stream) and none for
	// the rejected stream, and no close frame for a stream it never saw.
	opens, closes := 0, 0
	for _, f := range relay.Frames() {
		if f.GetRelayStreamOpen() != nil {
			opens++
			if f.GetRelayStreamOpen().GetGrantId() != firstGrant.GetGrantId() {
				t.Fatalf("stream open for grant %q, want only the first grant", f.GetRelayStreamOpen().GetGrantId())
			}
		}
		if f.GetRelayStreamClose() != nil {
			closes++
		}
	}
	if opens != 1 || closes != 0 {
		t.Fatalf("agent saw %d stream open and %d stream close frames, want 1 and 0", opens, closes)
	}

	// The open stream is not affected by the suspension.
	releaseFirst()
	var exited *ownsandv1.ExecExited
	for first.Receive() {
		if e := first.Msg().GetEvent().GetExited(); e != nil {
			exited = e
		}
	}
	if err := first.Err(); err != nil {
		t.Fatalf("the open exec ended with an error after the suspension: %v", err)
	}
	if code, ok := exited.GetStatus().(*ownsandv1.ExecExited_ExitCode); !ok || code.ExitCode != 0 {
		t.Fatalf("the open exec delivered exit %v after the suspension, want exit code 0", exited)
	}
}
