// SPDX-License-Identifier: Apache-2.0

package bridge

import (
	"context"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/delinoio/mono/cmds/sandcrew-bridge/internal/acp"
	"github.com/delinoio/mono/cmds/sandcrew-bridge/internal/agent"
	sandcrewv1 "github.com/delinoio/mono/protos/delino/sandcrew/v1"
)

// heldFirstPermission holds the handler of the first permission request until
// gate closes, after the bridge admitted the request on the reader goroutine.
// Later requests run at once. entered is closed when the first handler starts,
// which happens after admission.
type heldFirstPermission struct {
	agent.Handler
	once    sync.Once
	entered chan struct{}
	gate    <-chan struct{}
	done    chan<- acp.PermissionOutcome
}

func (h *heldFirstPermission) RequestPermission(ctx context.Context, request acp.RequestPermissionRequest) (acp.PermissionOutcome, error) {
	held := false
	h.once.Do(func() {
		held = true
		close(h.entered)
	})
	if held {
		<-h.gate
	}
	outcome, err := h.Handler.RequestPermission(ctx, request)
	if held {
		h.done <- outcome
	}
	return outcome, err
}

// TestCancelTurnSettlesPermissionRequestAdmittedBeforeTheCancel covers a
// permission request that the bridge admitted in the active turn and whose
// handler runs after cancel_turn. The turn stays active until the agent answers
// session/prompt, so the request must settle as cancelled without a
// permission_request, a permission_response or a waiting state. The next turn
// asks and answers as usual.
func TestCancelTurnSettlesPermissionRequestAdmittedBeforeTheCancel(t *testing.T) {
	t.Parallel()

	h := newHarness(t, askMode)
	gate := make(chan struct{})
	release := sync.OnceFunc(func() { close(gate) })
	defer release()
	entered := make(chan struct{})
	done := make(chan acp.PermissionOutcome, 1)
	startAgent := h.cfg.StartAgent
	h.cfg.StartAgent = func(ctx context.Context, launch Launch) (agent.Agent, error) {
		launch.Handler = &heldFirstPermission{Handler: launch.Handler, entered: entered, gate: gate, done: done}
		return startAgent(ctx, launch)
	}
	h.run()
	idle := h.waitIdle()

	h.write(prompt("permission"))
	working := h.waitState(idle, sandcrewv1.AgentActivity_AGENT_ACTIVITY_WORKING)
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("the agent did not send the permission request")
	}
	accepted := h.waitAccepted(working, h.write(&sandcrewv1.BridgeInput{Input: &sandcrewv1.BridgeInput_CancelTurn{CancelTurn: &sandcrewv1.CancelTurnInput{}}}))
	release()
	select {
	case outcome := <-done:
		if want := (acp.PermissionOutcome{Outcome: acp.OutcomeCancelled}); outcome != want {
			t.Fatalf("permission callback outcome = %+v, want %+v", outcome, want)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the held permission callback did not settle")
	}
	end := h.waitKind(accepted, "turn_ended")
	if reason := h.events()[end].GetTurnEnded().GetStopReason(); reason != sandcrewv1.StopReason_STOP_REASON_CANCELLED {
		t.Fatalf("stop reason %s", reason)
	}
	idle = h.waitState(end, sandcrewv1.AgentActivity_AGENT_ACTIVITY_IDLE)
	for i, event := range h.events()[working:] {
		if event.GetPermissionRequest() != nil || event.GetPermissionResponse() != nil ||
			event.GetSessionState().GetState() == sandcrewv1.AgentActivity_AGENT_ACTIVITY_WAITING_FOR_PERMISSION {
			t.Fatalf("permission activity at %d in the canceled turn: %v", working+i, kinds(h.events()))
		}
	}
	if _, _, _, _, permissions := h.agent.snapshot(); fmt.Sprint(permissions) != "[map[outcome:map[outcome:cancelled]]]" {
		t.Fatalf("agent received %v", permissions)
	}

	// The next turn is not affected by the earlier cancel.
	h.write(prompt("permission"))
	request := h.waitKind(idle, "permission_request")
	waiting := h.waitState(request, sandcrewv1.AgentActivity_AGENT_ACTIVITY_WAITING_FOR_PERMISSION)
	requestID := h.events()[request].GetPermissionRequest().GetPermissionRequestId()
	accepted = h.waitAccepted(waiting, h.write(&sandcrewv1.BridgeInput{Input: &sandcrewv1.BridgeInput_PermissionAnswer{PermissionAnswer: &sandcrewv1.PermissionAnswerInput{
		PermissionRequestId: requestID, OptionId: "once",
	}}}))
	response := h.waitKind(accepted, "permission_response")
	if resp := h.events()[response].GetPermissionResponse(); resp.GetOptionId() != "once" || resp.GetPermissionRequestId() != requestID {
		t.Fatalf("permission_response %v", resp)
	}
	end = h.waitKind(response, "turn_ended")
	if reason := h.events()[end].GetTurnEnded().GetStopReason(); reason != sandcrewv1.StopReason_STOP_REASON_END_TURN {
		t.Fatalf("stop reason %s", reason)
	}
	if _, _, _, _, permissions := h.agent.snapshot(); fmt.Sprint(permissions) != "[map[outcome:map[outcome:cancelled]] map[outcome:map[optionId:once outcome:selected]]]" {
		t.Fatalf("agent received %v", permissions)
	}
	h.checkLog()
}
