// SPDX-License-Identifier: Apache-2.0

package bridge

import (
	"encoding/json"
	"testing"
	"time"

	sandcrewv1 "github.com/delinoio/mono/protos/delino/sandcrew/v1"
)

// A permission request with an explicit null request ID is a request, not a
// notification: it is surfaced and answered like one with a string ID.
func TestPermissionRequestWithNullIDIsAnswered(t *testing.T) {
	t.Parallel()
	for _, mode := range []string{"auto-approve", "ask"} {
		t.Run(mode, func(t *testing.T) {
			var options []harnessOption
			wantOption := "once"
			if mode == "ask" {
				options = append(options, askMode)
				wantOption = "reject"
			}
			h := newHarness(t, options...)
			h.run()
			idle := h.waitIdle()
			// The "wait" prompt keeps the turn of the request active.
			h.write(prompt("wait"))
			working := h.waitState(idle, sandcrewv1.AgentActivity_AGENT_ACTIVITY_WORKING)

			// The fake agent files a response with a null ID under "".
			answer := make(chan json.RawMessage, 1)
			h.agent.mu.Lock()
			h.agent.responses[""] = answer
			h.agent.mu.Unlock()
			h.agent.sendRaw(`{"jsonrpc":"2.0","id":null,"method":"session/request_permission","params":{"sessionId":"fake-session",` +
				`"toolCall":{"toolCallId":"call-null","title":"Run ls","kind":"execute"},` +
				`"options":[{"optionId":"reject","name":"Reject","kind":"reject_once"},{"optionId":"once","name":"Once","kind":"allow_once"}]}}`)

			request := h.waitKind(working, "permission_request")
			if mode == "ask" {
				h.waitState(request, sandcrewv1.AgentActivity_AGENT_ACTIVITY_WAITING_FOR_PERMISSION)
				h.write(&sandcrewv1.BridgeInput{Input: &sandcrewv1.BridgeInput_PermissionAnswer{PermissionAnswer: &sandcrewv1.PermissionAnswerInput{
					PermissionRequestId: h.events()[request].GetPermissionRequest().GetPermissionRequestId(), OptionId: wantOption,
				}}})
			}
			response := h.waitKind(request, "permission_response")
			if got := h.events()[response].GetPermissionResponse(); got.GetOptionId() != wantOption || got.GetAutoApproved() != (mode == "auto-approve") {
				t.Fatalf("permission_response %v", got)
			}
			select {
			case result := <-answer:
				if want := `{"outcome":{"outcome":"selected","optionId":"` + wantOption + `"}}`; string(result) != want {
					t.Fatalf("result %s, want %s", result, want)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("the agent received no reply to the null ID request")
			}
			close(h.agent.release)
			h.waitKind(response, "turn_ended")
			h.checkLog()
		})
	}
}
