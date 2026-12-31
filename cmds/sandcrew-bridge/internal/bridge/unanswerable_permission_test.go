// SPDX-License-Identifier: Apache-2.0

package bridge

import (
	"encoding/json"
	"testing"
	"time"

	acp "github.com/delinoio/mono/go/byoa/acp/wire"
	sandcrewv1 "github.com/delinoio/mono/protos/delino/sandcrew/v1"
)

// A permission request that would wait for an answer but whose options all
// have an empty optionId cannot be answered, because the inbox rejects an empty
// option ID. It gets the JSON-RPC error invalid params and one
// ACP_PROTOCOL_ERROR, and leaves no pending request or waiting state.
func TestPermissionRequestWithoutAnswerableOptionIsRejected(t *testing.T) {
	t.Parallel()
	// The AUTO_APPROVE case offers no allow option, so it falls back to
	// waiting as in ASK.
	for name, ask := range map[string]bool{"ask": true, "auto-approve without an allow option": false} {
		t.Run(name, func(t *testing.T) {
			var options []harnessOption
			if ask {
				options = append(options, askMode)
			}
			h := newHarness(t, options...)
			h.run()
			idle := h.waitIdle()
			// The "wait" prompt keeps the turn of the requests active.
			h.write(prompt("wait"))
			working := h.waitState(idle, sandcrewv1.AgentActivity_AGENT_ACTIVITY_WORKING)

			request := func(id, permissionOptions string) <-chan json.RawMessage {
				answer := make(chan json.RawMessage, 1)
				h.agent.mu.Lock()
				h.agent.responses[id] = answer
				h.agent.mu.Unlock()
				h.agent.sendRaw(`{"jsonrpc":"2.0","id":"` + id + `","method":"session/request_permission","params":{"sessionId":"fake-session",` +
					`"toolCall":{"toolCallId":"call-` + id + `","title":"Run ls","kind":"execute"},"options":` + permissionOptions + `}}`)
				return answer
			}
			receive := func(answer <-chan json.RawMessage) string {
				select {
				case result := <-answer:
					return string(result)
				case <-time.After(5 * time.Second):
					t.Fatal("the agent received no reply to the permission request")
					return ""
				}
			}

			for id, permissionOptions := range map[string]string{
				"empty":     `[{"optionId":"","name":"Reject","kind":"reject_once"}]`,
				"all empty": `[{"optionId":"","name":"Reject","kind":"reject_once"},{"optionId":"","name":"Never","kind":"reject_always"}]`,
			} {
				if result := receive(request(id, permissionOptions)); result != "" {
					t.Fatalf("%s: result %s, want an error response", id, result)
				}
			}
			if codes := h.agent.requestErrors(); len(codes) != 2 || codes[0] != acp.CodeInvalidParams || codes[1] != acp.CodeInvalidParams {
				t.Fatalf("error codes %v, want two times %d", codes, acp.CodeInvalidParams)
			}

			// One option with an ID is enough to answer the request.
			result := request("mixed", `[{"optionId":"","name":"Unusable","kind":"reject_always"},{"optionId":"reject","name":"Reject","kind":"reject_once"}]`)
			published := h.waitKind(working, "permission_request")
			if got := h.events()[published].GetPermissionRequest().GetToolCallId(); got != "call-mixed" {
				t.Fatalf("permission_request for tool call %q, want call-mixed", got)
			}
			protocolErrors := 0
			for _, event := range h.events()[working:published] {
				if event.GetBridgeError().GetKind() == sandcrewv1.BridgeErrorKind_BRIDGE_ERROR_KIND_ACP_PROTOCOL_ERROR {
					protocolErrors++
				}
				if event.GetPermissionResponse() != nil ||
					event.GetSessionState().GetState() == sandcrewv1.AgentActivity_AGENT_ACTIVITY_WAITING_FOR_PERMISSION {
					t.Fatalf("a rejected request published %v", event)
				}
			}
			if protocolErrors != 2 {
				t.Fatalf("%d protocol errors, want 2: %v", protocolErrors, kinds(h.events()[working:published]))
			}
			waiting := h.waitState(published, sandcrewv1.AgentActivity_AGENT_ACTIVITY_WAITING_FOR_PERMISSION)
			h.write(&sandcrewv1.BridgeInput{Input: &sandcrewv1.BridgeInput_PermissionAnswer{PermissionAnswer: &sandcrewv1.PermissionAnswerInput{
				PermissionRequestId: h.events()[published].GetPermissionRequest().GetPermissionRequestId(), OptionId: "reject",
			}}})
			response := h.waitKind(waiting, "permission_response")
			if got, want := receive(result), `{"outcome":{"outcome":"selected","optionId":"reject"}}`; got != want {
				t.Fatalf("result %s, want %s", got, want)
			}

			// A valid pending request still settles on cancellation.
			result = request("cancel", `[{"optionId":"reject","name":"Reject","kind":"reject_once"}]`)
			published = h.waitKind(response, "permission_request")
			h.write(&sandcrewv1.BridgeInput{Input: &sandcrewv1.BridgeInput_CancelTurn{CancelTurn: &sandcrewv1.CancelTurnInput{}}})
			response = h.waitKind(published, "permission_response")
			if got := h.events()[response].GetPermissionResponse().GetOutcome(); got != sandcrewv1.PermissionOutcome_PERMISSION_OUTCOME_CANCELLED {
				t.Fatalf("permission_response outcome %s, want cancelled", got)
			}
			if got, want := receive(result), `{"outcome":{"outcome":"cancelled"}}`; got != want {
				t.Fatalf("result %s, want %s", got, want)
			}
			close(h.agent.release)
			h.waitKind(response, "turn_ended")
			h.checkLog()
		})
	}
}
