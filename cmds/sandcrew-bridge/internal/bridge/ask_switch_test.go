// SPDX-License-Identifier: Apache-2.0

package bridge

import (
	"encoding/json"
	"testing"
	"time"

	sandcrewv1 "github.com/delinoio/mono/protos/delino/sandcrew/v1"
)

// heldModeSwitch is a mode call that the fake agent has not answered yet.
type heldModeSwitch struct {
	accept, reject func()
}

// holdAskSwitch makes the fake agent hold the call that switches to its asking
// mode "default", through session/set_mode or, with configOnly, through its
// MODE option.
func holdAskSwitch(h *harness, configOnly bool) <-chan heldModeSwitch {
	held := make(chan heldModeSwitch, 1)
	reject := func(id json.RawMessage) func() {
		return func() { h.agent.replyError(id, -32602, "rejected") }
	}
	if !configOnly {
		h.agent.setModeReply = func(id json.RawMessage, modeID string) bool {
			if modeID != "default" {
				return false
			}
			held <- heldModeSwitch{accept: func() { h.agent.reply(id, map[string]any{}) }, reject: reject(id)}
			return true
		}
		return held
	}
	h.agent.withoutModes = true
	h.agent.modeOption = "quiet"
	h.agent.modeValues = []string{"quiet", "default", "bypassPermissions"}
	h.agent.configReply = func(id json.RawMessage, params map[string]any) {
		value, _ := params["value"].(string)
		accept := func() { h.agent.reply(id, configSnapshot(modeOptionWith(value, h.agent.modeValues...))) }
		if value != "default" {
			accept()
			return
		}
		held <- heldModeSwitch{accept: accept, reject: reject(id)}
	}
	return held
}

// TestPermissionRequestsAskWhileTheSwitchToAskIsPending covers requests that
// arrive while the agent has not answered the switch to ASK. They wait for the
// user, whatever the agent answers: a rejection restores AUTO_APPROVE for the
// later requests only.
func TestPermissionRequestsAskWhileTheSwitchToAskIsPending(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name                 string
		configOnly, rejected bool
	}{
		{name: "dedicated mode accepted"},
		{name: "dedicated mode rejected", rejected: true},
		{name: "mode option accepted", configOnly: true},
		{name: "mode option rejected", configOnly: true, rejected: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			var held <-chan heldModeSwitch
			h := newHarness(t, func(h *harness, _ *sandcrewv1.BridgeStartConfig) { held = holdAskSwitch(h, tt.configOnly) })
			h.run()
			idle := h.waitIdle()
			h.write(prompt("wait"))
			working := h.waitState(idle+1, sandcrewv1.AgentActivity_AGENT_ACTIVITY_WORKING)
			switched := h.waitAccepted(working, h.write(permissionInput(sandcrewv1.PermissionMode_PERMISSION_MODE_ASK)))
			var call heldModeSwitch
			select {
			case call = <-held:
			case <-time.After(5 * time.Second):
				t.Fatal("the agent did not receive the mode switch")
			}

			ask := func() <-chan string {
				answered := make(chan string, 1)
				go func() {
					result := h.agent.request("session/request_permission", map[string]any{
						"sessionId": "fake-session",
						"toolCall":  map[string]any{"toolCallId": "call-ask", "title": "Run ls", "kind": "execute"},
						"options":   []map[string]any{{"optionId": "once", "name": "Once", "kind": "allow_once"}},
					})
					answered <- string(result)
				}()
				return answered
			}
			answered := ask()
			request := h.waitKind(switched, "permission_request")
			h.waitState(request, sandcrewv1.AgentActivity_AGENT_ACTIVITY_WAITING_FOR_PERMISSION)
			select {
			case result := <-answered:
				t.Fatalf("the request was answered during the switch: %s", result)
			default:
			}

			last := len(h.events())
			if tt.rejected {
				call.reject()
				failed := h.waitKind(last, "bridge_error")
				if e := h.events()[failed].GetBridgeError(); e.GetKind() != sandcrewv1.BridgeErrorKind_BRIDGE_ERROR_KIND_OPTION_REJECTED {
					t.Fatalf("bridge_error %v", e)
				}
			} else {
				call.accept()
				h.waitFor(last, "ASK mode_changed", func(e *sandcrewv1.BridgeEvent) bool {
					return e.GetModeChanged().GetPermissionMode() == sandcrewv1.PermissionMode_PERMISSION_MODE_ASK
				})
			}

			// The request of the pending switch still waits for the user.
			requestID := h.events()[request].GetPermissionRequest().GetPermissionRequestId()
			accepted := h.waitAccepted(last, h.write(&sandcrewv1.BridgeInput{Input: &sandcrewv1.BridgeInput_PermissionAnswer{PermissionAnswer: &sandcrewv1.PermissionAnswerInput{
				PermissionRequestId: requestID, OptionId: "once",
			}}}))
			response := h.waitKind(accepted, "permission_response")
			if resp := h.events()[response].GetPermissionResponse(); resp.GetAutoApproved() || resp.GetPermissionRequestId() != requestID {
				t.Fatalf("permission_response %v", resp)
			}
			<-answered

			// A later request follows the effective permission mode.
			ask()
			next := h.waitKind(response+1, "permission_request")
			if tt.rejected {
				auto := h.waitKind(next, "permission_response")
				if !h.events()[auto].GetPermissionResponse().GetAutoApproved() {
					t.Fatalf("permission_response %v, want auto approval after the rejection", h.events()[auto])
				}
				for _, e := range h.events()[switched:] {
					if e.GetModeChanged().GetPermissionMode() == sandcrewv1.PermissionMode_PERMISSION_MODE_ASK {
						t.Fatalf("mode_changed %v after a rejected switch", e)
					}
				}
			} else {
				h.waitState(next, sandcrewv1.AgentActivity_AGENT_ACTIVITY_WAITING_FOR_PERMISSION)
			}
			h.checkLog()
		})
	}
}
