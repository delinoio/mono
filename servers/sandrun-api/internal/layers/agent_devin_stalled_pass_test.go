// SPDX-License-Identifier: FSL-1.1-ALv2

package layers_test

import (
	"context"
	"testing"
	"time"

	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/servers/sandrun-api/internal/agent"
	"github.com/delinoio/mono/servers/sandrun-api/internal/agent/devin/devinfake"
	"github.com/delinoio/mono/servers/sandrun-api/internal/api"
	"github.com/delinoio/mono/servers/sandrun-api/internal/ownsandclient/ownsandfake"
	"github.com/delinoio/mono/servers/sandrun-api/internal/testenv"
)

// newStalledPassWorld has an organization with a queued Devin request before
// its queue deadline whose claim check is held at a gate, and a second, healthy
// organization. Unlike newStalledExpiryWorld, the first organization's link
// stays valid, so its dispatcher pass is the work that waits for the check.
func newStalledPassWorld(t *testing.T) *stalledExpiryWorld {
	t.Helper()
	w := newDevinWorld(t, sandrunv1.GuestOs_GUEST_OS_LINUX)
	// The request stays queued, so every pass checks its claim.
	w.full()
	const sid = "ses-stalled-pass"
	w.devin.AddSession(sid, true)
	id := w.requestBySource(t, sid).GetRequestId()
	w.assertClaim(t, id, agent.ClaimHeld)

	other := &workWorld{world: &world{env: w.env, fake: w.fake, l: w.l, org: w.env.NewOrg("bob")}, osOrg: api.NewID()}
	w.fake.AddOrg(other.osOrg, ownsandKey('b'))
	if _, err := other.setLink(other.org.Admin, other.osOrg, ownsandKey('b')); err != nil {
		t.Fatal(err)
	}

	gate := w.devin.GateLookups(sid)
	select {
	case <-gate.Entered():
	case <-time.After(10 * time.Second):
		t.Fatal("the claim check of the queued request did not reach the gate")
	}
	// The watcher can reach the gate first and hold the claim's lock, so give
	// the dispatcher a few intervals to start a pass that waits on it.
	time.Sleep(3 * testenv.FastWorkTiming().PassInterval)
	return &stalledExpiryWorld{devinWorld: w, other: other, sid: sid, id: id, gate: gate}
}

// assertStillStalled fails when the held claim check already ended, so what the
// test observed before this call happened while the check was pending.
func assertStillStalled(t *testing.T, gate *devinfake.LookupGate) {
	t.Helper()
	select {
	case <-gate.Canceled():
		t.Fatal("the stalled check was canceled before the test released it")
	default:
	}
}

// TestDevinStalledClaimCheckDoesNotDelayOtherOrganizations holds the Devin
// claim check of a dispatcher pass before the queue deadline. A second
// organization still gets its passes while the check is pending, and the first
// organization's request then follows the usual rules: it dispatches with a
// confirmed claim, it ends as canceled by the source when the claim is gone,
// and it expires when its deadline ended meanwhile.
func TestDevinStalledClaimCheckDoesNotDelayOtherOrganizations(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name       string
		sourceLost bool
		overdue    bool
		state      sandrunv1.RequestState
		reason     sandrunv1.RequestEndReason
	}{
		{name: "held claim", state: sandrunv1.RequestState_REQUEST_STATE_STARTING},
		{name: "source loss", sourceLost: true, state: sandrunv1.RequestState_REQUEST_STATE_CANCELED,
			reason: sandrunv1.RequestEndReason_REQUEST_END_REASON_CANCELED_BY_SOURCE},
		{name: "deadline", overdue: true, state: sandrunv1.RequestState_REQUEST_STATE_EXPIRED,
			reason: sandrunv1.RequestEndReason_REQUEST_END_REASON_MAX_QUEUE_WAIT},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			w := newStalledPassWorld(t)

			// Each new warm profile needs a pass of the second organization.
			start := time.Now()
			for _, name := range []string{"healthy-first", "healthy-second"} {
				profileID := w.other.createProfile(t, devProfileProto(name, 1, 0))
				eventually(t, "the dispatch pass of the second organization", func() bool {
					var n int
					err := w.env.DB.Pool.QueryRow(t.Context(), "SELECT count(*) FROM runners WHERE runner_profile_id = $1", profileID).Scan(&n)
					return err == nil && n == 1
				})
			}
			t.Logf("the second organization dispatched twice %s after its first profile", time.Since(start))
			assertStillStalled(t, w.gate)
			if got := w.request(t, w.id); got.GetState() != sandrunv1.RequestState_REQUEST_STATE_QUEUED || got.GetRunnerId() != "" {
				t.Fatalf("request while its claim check is stalled = %s with runner %q, want QUEUED without one", got.GetState(), got.GetRunnerId())
			}

			switch {
			case tc.sourceLost:
				w.devin.Forget(w.sid)
			case tc.overdue:
				w.env.Clock.Advance(2 * time.Hour)
			default:
				// Capacity is free again, so only the claim check holds the
				// request back.
				w.fake.Update(w.osOrg, func(o *ownsandfake.Org) { o.CreateError = nil })
				time.Sleep(3 * testenv.FastWorkTiming().PassInterval)
				if got := w.request(t, w.id); got.GetState() != sandrunv1.RequestState_REQUEST_STATE_QUEUED {
					t.Fatalf("request state before the claim check ended = %s, want QUEUED", got.GetState())
				}
				assertStillStalled(t, w.gate)
			}
			w.gate.Release()
			eventually(t, "the first organization's request reaches "+tc.state.String(), func() bool {
				got := w.request(t, w.id)
				if tc.state == sandrunv1.RequestState_REQUEST_STATE_STARTING {
					// Its runner can already run the session.
					return got.GetRunnerId() != "" && got.GetState() != sandrunv1.RequestState_REQUEST_STATE_QUEUED
				}
				return got.GetState() == tc.state && got.GetEndReason() == tc.reason
			})
			if tc.sourceLost {
				w.assertNoRelease(t, w.sid)
			}
		})
	}
}

// TestDevinDispatcherCancellationEndsPendingClaimCheck stops the dispatcher
// lease while the claim check of a pass is pending. The stop cancels the check
// and waits for the pass, and the request stays queued with its claim for the
// next lease holder.
func TestDevinDispatcherCancellationEndsPendingClaimCheck(t *testing.T) {
	t.Parallel()
	w := newStalledPassWorld(t)

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		w.env.StopBackground()
	}()
	select {
	case <-stopped:
	case <-ctx.Done():
		t.Fatal("the lease components did not stop while a claim check was pending")
	}
	select {
	case <-w.gate.Canceled():
	case <-ctx.Done():
		t.Fatal("the pending check was not canceled")
	}
	var state int16
	if err := w.env.DB.Pool.QueryRow(t.Context(), "SELECT state FROM requests WHERE request_id = $1", w.id).Scan(&state); err != nil {
		t.Fatal(err)
	}
	if got := sandrunv1.RequestState(state); got != sandrunv1.RequestState_REQUEST_STATE_QUEUED {
		t.Fatalf("request state after the stop = %s, want QUEUED", got)
	}
	w.assertClaim(t, w.id, agent.ClaimHeld)
}
