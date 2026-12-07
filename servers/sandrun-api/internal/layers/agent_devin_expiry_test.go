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
	"github.com/delinoio/mono/servers/sandrun-api/internal/testenv"
)

// stalledExpiryWorld has an organization with a queued Devin request whose
// queue deadline ended and whose source check is held at a gate, and a second,
// healthy organization.
type stalledExpiryWorld struct {
	*devinWorld
	other *workWorld
	sid   string
	id    string
	gate  *devinfake.LookupGate
}

func newStalledExpiryWorld(t *testing.T) *stalledExpiryWorld {
	t.Helper()
	w := newDevinWorld(t, sandrunv1.GuestOs_GUEST_OS_LINUX)
	// The request stays queued, so the expiry loop is the only way it ends.
	w.full()
	const sid = "ses-stalled-expiry"
	w.devin.AddSession(sid, true)
	id := w.requestBySource(t, sid).GetRequestId()
	w.assertClaim(t, id, agent.ClaimHeld)

	other := &workWorld{world: &world{env: w.env, fake: w.fake, l: w.l, org: w.env.NewOrg("bob")}, osOrg: api.NewID()}
	w.fake.AddOrg(other.osOrg, ownsandKey('b'))
	if _, err := other.setLink(other.org.Admin, other.osOrg, ownsandKey('b')); err != nil {
		t.Fatal(err)
	}

	// An invalid link ends the dispatcher passes of the first organization at
	// the link check, so only the expiry loop reaches its source check. A pass
	// that already runs finishes within a few pass intervals.
	ctx := t.Context()
	if _, err := w.env.DB.Pool.Exec(ctx, "UPDATE ownsand_links SET state = $2 WHERE organization_id = $1",
		w.org.ID, int16(sandrunv1.OwnSandLinkState_OWN_SAND_LINK_STATE_INVALID)); err != nil {
		t.Fatal(err)
	}
	time.Sleep(3 * testenv.FastWorkTiming().PassInterval)

	// Arm the gate, then move the test clock past the profile's one-hour
	// maximum queue wait, so the next expiry round checks the request.
	gate := w.devin.GateLookups(sid)
	w.env.Clock.Advance(2 * time.Hour)
	select {
	case <-gate.Entered():
	case <-time.After(10 * time.Second):
		t.Fatal("the expiry check of the overdue request did not reach the gate")
	}
	return &stalledExpiryWorld{devinWorld: w, other: other, sid: sid, id: id, gate: gate}
}

// TestDevinStalledExpiryCheckDoesNotDelayOtherOrganizations holds the Devin
// status check that precedes the queue expiry of one organization and then
// asks the dispatcher to work for a second organization. The second
// organization still gets its dispatch pass (a warm runner), and the first
// organization's request settles under the usual rules once the check ends:
// it expires at its deadline when SandRun still holds the claim, and it ends as
// canceled by the source when the check confirms that the session is gone.
func TestDevinStalledExpiryCheckDoesNotDelayOtherOrganizations(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name       string
		sourceLost bool
		state      sandrunv1.RequestState
		reason     sandrunv1.RequestEndReason
	}{
		{"deadline", false, sandrunv1.RequestState_REQUEST_STATE_EXPIRED, sandrunv1.RequestEndReason_REQUEST_END_REASON_MAX_QUEUE_WAIT},
		{"source loss", true, sandrunv1.RequestState_REQUEST_STATE_CANCELED, sandrunv1.RequestEndReason_REQUEST_END_REASON_CANCELED_BY_SOURCE},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			w := newStalledExpiryWorld(t)
			ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
			defer cancel()

			// A warm profile of the second organization asks the dispatcher
			// for a pass of that organization.
			start := time.Now()
			profileID := w.other.createProfile(t, devProfileProto("healthy", 1, 0))
			eventually(t, "the dispatch pass of the second organization", func() bool {
				var n int
				err := w.env.DB.Pool.QueryRow(ctx, "SELECT count(*) FROM runners WHERE runner_profile_id = $1", profileID).Scan(&n)
				return err == nil && n == 1
			})
			t.Logf("the second organization dispatched %s after the stalled check began", time.Since(start))
			select {
			case <-w.gate.Canceled():
				t.Fatal("the stalled check was canceled before the test released it")
			default:
			}
			if got := w.request(t, w.id).GetState(); got != sandrunv1.RequestState_REQUEST_STATE_QUEUED {
				t.Fatalf("request state while its expiry check is stalled = %s, want QUEUED", got)
			}

			if tc.sourceLost {
				w.devin.Forget(w.sid)
			}
			w.gate.Release()
			got := w.waitRequest(t, w.id, tc.state)
			if got.GetEndReason() != tc.reason {
				t.Fatalf("request ended with %s, want %s", got.GetEndReason(), tc.reason)
			}
		})
	}
}

// TestDevinDispatcherCancellationEndsPendingExpiryCheck stops the dispatcher
// lease while the source check of an expiring request is pending. The stop
// cancels the check and waits for it, so no expiry work outlives the
// dispatcher, and the request stays queued for the next lease holder.
func TestDevinDispatcherCancellationEndsPendingExpiryCheck(t *testing.T) {
	t.Parallel()
	w := newStalledExpiryWorld(t)

	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		w.env.StopBackground()
	}()
	select {
	case <-stopped:
	case <-time.After(15 * time.Second):
		t.Fatal("the lease components did not stop while an expiry check was pending")
	}
	select {
	case <-w.gate.Canceled():
	default:
		t.Fatal("the pending check was not canceled")
	}
	var state int16
	if err := w.env.DB.Pool.QueryRow(t.Context(), "SELECT state FROM requests WHERE request_id = $1", w.id).Scan(&state); err != nil {
		t.Fatal(err)
	}
	if got := sandrunv1.RequestState(state); got != sandrunv1.RequestState_REQUEST_STATE_QUEUED {
		t.Fatalf("request state after the stop = %s, want QUEUED", got)
	}
}
