// SPDX-License-Identifier: FSL-1.1-ALv2

package layers_test

import (
	"testing"
	"time"

	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/servers/sandrun-api/internal/agent"
	"github.com/delinoio/mono/servers/sandrun-api/internal/work"
)

// TestDevinOpenClaimAfterBackwardsClockStep checks that watched handling acts
// on the claim of the open request when a backwards clock step places it
// behind the claim of an ended request by creation time: a pending entry
// renews that claim, and a confirmed loss settles its request.
func TestDevinOpenClaimAfterBackwardsClockStep(t *testing.T) {
	t.Parallel()
	w := newDevinWorld(t, sandrunv1.GuestOs_GUEST_OS_LINUX)
	// Keep the requests queued.
	w.full()
	const sid = "ses-clock-follow-up"
	w.devin.AddSession(sid, true)
	first := w.requestBySource(t, sid).GetRequestId()

	// The claim of the follow-up sorts behind the claim of the first request.
	// The release returns the session to the queue, which admits the follow-up.
	w.env.Clock.Rewind(time.Hour)
	if _, err := w.l.Engine.EndAgentRequestForClaimPoller(t.Context(), w.org.ID, first, work.RequestEnd{
		State:  sandrunv1.RequestState_REQUEST_STATE_CANCELED,
		Reason: sandrunv1.RequestEndReason_REQUEST_END_REASON_CANCELED_BY_SOURCE,
	}); err != nil {
		t.Fatal(err)
	}
	w.l.Agents.Poll(t.Context())
	second := w.requestBySource(t, sid+"#2").GetRequestId()
	acceptor := "sandrun-" + second
	eventually(t, "the follow-up claim", func() bool {
		phase, holder := w.devin.State(sid)
		return phase == "claimed" && holder == acceptor
	})
	w.assertClaim(t, first, agent.ClaimReleased)

	claims := w.devin.Claims(sid)
	w.devin.ExpireClaim(sid)
	eventually(t, "the claim after the lapse", func() bool { return w.devin.Claims(sid) > claims })
	if phase, holder := w.devin.State(sid); phase != "claimed" || holder != acceptor {
		t.Fatalf("queue entry after the lapse %s %s, want claimed %s", phase, holder, acceptor)
	}
	if got, all := w.openRequestCount(t), len(w.requests(t)); got != 1 || all != 2 {
		t.Fatalf("%d open of %d requests after the lapse, want 1 of 2", got, all)
	}

	w.devin.ClaimElsewhere(sid)
	lost := w.waitRequest(t, second, sandrunv1.RequestState_REQUEST_STATE_CANCELED)
	if got := lost.GetEndReason(); got != sandrunv1.RequestEndReason_REQUEST_END_REASON_CANCELED_BY_SOURCE {
		t.Fatalf("end reason after the lost claim %v, want CANCELED_BY_SOURCE", got)
	}
	w.assertClaim(t, second, agent.ClaimReleased)
}
