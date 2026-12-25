// SPDX-License-Identifier: FSL-1.1-ALv2

package layers_test

import (
	"testing"
	"time"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/servers/sandrun-api/internal/api"
	"github.com/delinoio/mono/servers/sandrun-api/internal/devsession"
	"github.com/delinoio/mono/servers/sandrun-api/internal/ownsandclient/ownsandfake"
)

// TestWarmFillIgnoresOverdueRequestWithPendingSourceCheck holds the source
// check of an overdue Devin request, so the request stays QUEUED while the
// expiry loop waits for the vendor. The request is not demand: the dispatcher
// pass skips it, and the warm reservation must skip it too. A warm profile of
// the same organization with a warm deficit therefore gets its runner while
// the check is pending, and the request then ends under the usual expiry rule.
func TestWarmFillIgnoresOverdueRequestWithPendingSourceCheck(t *testing.T) {
	t.Parallel()
	w := newStalledExpiryWorld(t)
	ctx := t.Context()

	// The helper invalidates the link so that no pass touches the request
	// before its check is held. Restore the link and the capacity for the
	// warm fill.
	if _, err := w.env.DB.Pool.Exec(ctx, "UPDATE ownsand_links SET state = $2 WHERE organization_id = $1",
		w.org.ID, int16(sandrunv1.OwnSandLinkState_OWN_SAND_LINK_STATE_ACTIVE)); err != nil {
		t.Fatal(err)
	}
	w.fake.Update(w.osOrg, func(o *ownsandfake.Org) { o.CreateError = nil })

	warmID := w.createProfile(t, devProfileProto("warm", 1, 0))
	eventually(t, "a warm runner while the source check of the overdue request is pending", func() bool {
		var n int
		err := w.env.DB.Pool.QueryRow(ctx, "SELECT count(*) FROM runners WHERE runner_profile_id = $1", warmID).Scan(&n)
		return err == nil && n == 1
	})
	select {
	case <-w.gate.Canceled():
		t.Fatal("the held source check was canceled before the test released it")
	default:
	}
	if got := w.request(t, w.id).GetState(); got != sandrunv1.RequestState_REQUEST_STATE_QUEUED {
		t.Fatalf("request state while its source check is held = %s, want QUEUED", got)
	}

	// Releasing the check leaves the existing expiry outcome: SandRun still
	// holds the claim, so the request expires at its deadline.
	w.gate.Release()
	got := w.waitRequest(t, w.id, sandrunv1.RequestState_REQUEST_STATE_EXPIRED)
	if got.GetEndReason() != sandrunv1.RequestEndReason_REQUEST_END_REASON_MAX_QUEUE_WAIT {
		t.Fatalf("request ended with %s, want MAX_QUEUE_WAIT", got.GetEndReason())
	}
}

// TestWarmCreateRecheckCountsOnlyRequestsBeforeTheirDeadline queues a request
// after the pass read its queue, as the template lookup hook does. A request
// before its queue deadline defers the warm reservation. A request that is
// also past its deadline at the reservation does not: the expiry loop owns it.
func TestWarmCreateRecheckCountsOnlyRequestsBeforeTheirDeadline(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name     string
		overdue  bool
		wantWarm int
	}{
		{name: "live request defers the warm create", overdue: false, wantWarm: 0},
		{name: "overdue request leaves the warm create", overdue: true, wantWarm: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			provider := &templateHookProvider{Fake: ownsandfake.New()}
			w := newWorkWorldWithProvider(t, devsession.Timing{}, provider.Fake, provider)
			w.env.StopBackground()
			ctx := t.Context()

			template := api.NewID()
			w.fake.SetTemplate(w.osOrg, template, ownsandv1.GuestOs_GUEST_OS_LINUX)
			warm := devProfileProto("warm", 1, 0)
			warm.Source = &sandrunv1.RunnerProfile_OwnsandTemplateId{OwnsandTemplateId: template}
			warmID := w.createProfile(t, warm)
			coldID := w.createProfile(t, devProfileProto("cold", 0, 0))

			var sessionID string
			provider.onTemplate = func() {
				sessionID = w.createSession(t, w.env.User(w.org.Member), coldID).GetDevSessionId()
				if tc.overdue {
					// The profile's maximum queue wait is one hour.
					w.env.Clock.Advance(2 * time.Hour)
				}
			}
			provider.armed.Store(true)
			w.l.Engine.Pass(ctx, w.org.ID)
			if sessionID == "" {
				t.Fatal("the template lookup hook did not run")
			}
			reserved := profileRunnerCount(t, w, warmID, sandrunv1.RunnerState_RUNNER_STATE_CREATING) +
				profileRunnerCount(t, w, warmID, sandrunv1.RunnerState_RUNNER_STATE_WARM)
			if reserved != tc.wantWarm {
				t.Fatalf("warm runners after the pass = %d, want %d", reserved, tc.wantWarm)
			}
			if got := w.session(t, sessionID).GetState(); got != sandrunv1.RequestState_REQUEST_STATE_QUEUED {
				t.Fatalf("request state after the pass = %s, want QUEUED", got)
			}
		})
	}
}
