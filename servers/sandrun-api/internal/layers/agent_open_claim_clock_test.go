// SPDX-License-Identifier: FSL-1.1-ALv2

package layers_test

import (
	"context"
	"errors"
	"net/http"
	"testing"
	"time"

	"connectrpc.com/connect"

	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/servers/sandrun-api/internal/agent"
	"github.com/delinoio/mono/servers/sandrun-api/internal/agent/codex/codexfake"
	"github.com/delinoio/mono/servers/sandrun-api/internal/ownsandclient/ownsandfake"
	"github.com/delinoio/mono/servers/sandrun-api/internal/webhook"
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

// TestDevinDeclinedEntryAfterBackwardsClockStep checks that an entry stays
// declined after a user canceled its follow-up request, when a backwards
// clock step places the claim of that follow-up behind the claim of the
// earlier ended request by creation time, and that a new demand marker is
// still admitted.
func TestDevinDeclinedEntryAfterBackwardsClockStep(t *testing.T) {
	t.Parallel()
	w := newDevinWorld(t, sandrunv1.GuestOs_GUEST_OS_LINUX)
	// Keep the requests queued.
	w.full()
	const sid = "ses-clock-declined"
	w.devin.AddSession(sid, true)
	first := w.requestBySource(t, sid).GetRequestId()

	w.env.Clock.Rewind(time.Hour)
	if _, err := w.l.Engine.EndAgentRequestForClaimPoller(t.Context(), w.org.ID, first, work.RequestEnd{
		State:  sandrunv1.RequestState_REQUEST_STATE_CANCELED,
		Reason: sandrunv1.RequestEndReason_REQUEST_END_REASON_CANCELED_BY_SOURCE,
	}); err != nil {
		t.Fatal(err)
	}
	w.l.Agents.Poll(t.Context())
	second := w.requestBySource(t, sid+"#2").GetRequestId()
	eventually(t, "the follow-up claim", func() bool {
		phase, holder := w.devin.State(sid)
		return phase == "claimed" && holder == "sandrun-"+second
	})
	w.assertClaim(t, first, agent.ClaimReleased)

	claims := w.devin.Claims(sid)
	w.cancel(t, second)
	eventually(t, "the release of the canceled follow-up", func() bool {
		phase, holder := w.devin.State(sid)
		return phase == "pending" && holder == ""
	})
	w.assertClaim(t, second, agent.ClaimReleased)

	// SandRun handles the announcements of one watch in order, so the barrier
	// request shows that it handled the repeated announcement.
	w.devin.Announce(sid)
	const barrier = sid + "-barrier"
	w.devin.AddSession(barrier, true)
	w.requestBySource(t, barrier)
	if got := w.devin.Claims(sid); got != claims {
		t.Fatalf("claims of the declined entry = %d, want the %d from before the cancellation", got, claims)
	}
	if got := len(w.requests(t)); got != 3 {
		t.Fatalf("%d requests, want the two of the session and the barrier", got)
	}

	// A new demand marker is a new demand.
	w.devin.SetCreatedAt(sid, time.Now().Add(time.Hour).Unix())
	w.devin.Announce(sid)
	third := w.requestBySource(t, sid+"#3").GetRequestId()
	eventually(t, "the claim of the new demand", func() bool {
		phase, holder := w.devin.State(sid)
		return phase == "claimed" && holder == "sandrun-"+third
	})
}

// TestCodexFailureAfterBackwardsClockStep checks that a session failure ends
// the open request and retires its runner when a backwards clock step places
// its claim behind the claim of an ended request by creation time.
func TestCodexFailureAfterBackwardsClockStep(t *testing.T) {
	t.Parallel()
	w := newCodexWebhookWorld(t)
	const sessionID, environmentID = "sess_clock_failed", "ccarenv_clock_failed"
	w.openai.AddSession(sessionID, environmentID)
	body := codexfake.ActionRequired(sessionID)

	// Keep the first request queued until the test cancels it: the API only
	// cancels a QUEUED request, and the background workers could otherwise
	// start its runner before the cancel call. Allow sandbox creation again
	// before the second request, which must start a runner.
	w.fake.Update(w.osOrg, func(o *ownsandfake.Org) {
		o.CreateError = connect.NewWireError(connect.CodeUnavailable, errors.New("full"))
	})
	w.expectDelivery(t, "wh_clock_failed_1", body, http.StatusOK, webhook.ResultProcessed)
	first := w.requestBySource(t, sessionID+":"+environmentID).GetRequestId()
	w.cancel(t, first)
	w.waitRequest(t, first, sandrunv1.RequestState_REQUEST_STATE_CANCELED)
	w.fake.Update(w.osOrg, func(o *ownsandfake.Org) { o.CreateError = nil })

	w.env.Clock.Rewind(time.Hour)
	w.expectDelivery(t, "wh_clock_failed_2", body, http.StatusOK, webhook.ResultProcessed)
	second := w.requestBySource(t, sessionID+":"+environmentID+"#2").GetRequestId()
	var runnerID string
	eventuallyCtx(t, "a bound runner with a sandbox", func(ctx context.Context) (bool, error) {
		request, err := w.requestCtx(ctx, second)
		if err != nil {
			return false, err
		}
		runnerID = request.GetRunnerId()
		if request.GetState() != sandrunv1.RequestState_REQUEST_STATE_STARTING || runnerID == "" {
			return false, nil
		}
		runner, err := w.runnerCtx(ctx, runnerID)
		return err == nil && runner.GetOwnsandSandboxId() != "", err
	})

	w.openai.Update(sessionID, func(s *codexfake.Session) {
		s.Status, s.NeedsConnection = "failed", false
	})
	failed := codexfake.Event("agent.session.failed", sessionID)
	w.expectDelivery(t, "wh_clock_failed_3", failed, http.StatusOK, webhook.ResultProcessed)
	ended := w.waitRequest(t, second, sandrunv1.RequestState_REQUEST_STATE_FAILED)
	if got := ended.GetEndReason(); got != sandrunv1.RequestEndReason_REQUEST_END_REASON_CANCELED_BY_SOURCE {
		t.Fatalf("end reason %v, want CANCELED_BY_SOURCE", got)
	}
	w.waitRunner(t, runnerID, sandrunv1.RunnerState_RUNNER_STATE_DELETED)
	w.expectDelivery(t, "wh_clock_failed_3", failed, http.StatusOK, webhook.ResultDuplicate)
	if got, all := w.openRequestCount(t), len(w.requests(t)); got != 0 || all != 2 {
		t.Fatalf("%d open of %d requests after the failure, want 0 of 2", got, all)
	}
}
