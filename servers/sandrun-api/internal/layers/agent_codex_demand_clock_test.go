// SPDX-License-Identifier: FSL-1.1-ALv2

package layers_test

import (
	"net/http"
	"testing"
	"time"

	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/servers/sandrun-api/internal/agent/codex/codexfake"
	"github.com/delinoio/mono/servers/sandrun-api/internal/webhook"
)

// openRequestCount counts the requests of the organization that have not ended.
func (w *agentWorld) openRequestCount(t *testing.T) int {
	t.Helper()
	open := 0
	for _, r := range w.requests(t) {
		switch r.GetState() {
		case sandrunv1.RequestState_REQUEST_STATE_QUEUED, sandrunv1.RequestState_REQUEST_STATE_STARTING, sandrunv1.RequestState_REQUEST_STATE_RUNNING:
			open++
		}
	}
	return open
}

// TestCodexDemandAfterBackwardsClockStep checks that a connection request
// finds the open request of its session even when the open request's claim
// is older by creation time than the claim of an ended request, which a
// backwards clock step produces.
func TestCodexDemandAfterBackwardsClockStep(t *testing.T) {
	t.Parallel()
	w := newCodexWebhookWorld(t)
	// Keep the requests queued: only the webhook admits and the API cancels.
	w.env.StopBackground()
	const sessionID, environmentID = "sess_clock", "ccarenv_clock"
	w.openai.AddSession(sessionID, environmentID)
	body := codexfake.ActionRequired(sessionID)

	w.expectDelivery(t, "wh_clock_1", body, http.StatusOK, webhook.ResultProcessed)
	first := w.requestBySource(t, sessionID+":"+environmentID)
	w.cancel(t, first.GetRequestId())
	w.waitRequest(t, first.GetRequestId(), sandrunv1.RequestState_REQUEST_STATE_CANCELED)

	// The second request's claim sorts behind the first request's claim.
	w.env.Clock.Rewind(time.Hour)
	w.expectDelivery(t, "wh_clock_2", body, http.StatusOK, webhook.ResultProcessed)
	second := w.requestBySource(t, sessionID+":"+environmentID+"#2")
	if got := w.request(t, second.GetRequestId()).GetState(); got != sandrunv1.RequestState_REQUEST_STATE_QUEUED {
		t.Fatalf("second request state %v, want QUEUED", got)
	}

	// A distinct delivery while the second request is open creates nothing.
	w.expectDelivery(t, "wh_clock_3", body, http.StatusOK, webhook.ResultIgnored)
	// The same delivery stays a duplicate.
	w.expectDelivery(t, "wh_clock_3", body, http.StatusOK, webhook.ResultDuplicate)
	if got, all := w.openRequestCount(t), len(w.requests(t)); got != 1 || all != 2 {
		t.Fatalf("%d open of %d requests after a distinct delivery, want 1 of 2", got, all)
	}

	// After every request of the session ended, a distinct delivery enqueues again.
	w.cancel(t, second.GetRequestId())
	w.waitRequest(t, second.GetRequestId(), sandrunv1.RequestState_REQUEST_STATE_CANCELED)
	w.expectDelivery(t, "wh_clock_4", body, http.StatusOK, webhook.ResultProcessed)
	third := w.requestBySource(t, sessionID+":"+environmentID+"#3")
	if got := w.request(t, third.GetRequestId()).GetState(); got != sandrunv1.RequestState_REQUEST_STATE_QUEUED {
		t.Fatalf("third request state %v, want QUEUED", got)
	}
	if got := w.openRequestCount(t); got != 1 {
		t.Fatalf("%d open requests after the later delivery, want 1", got)
	}
}
