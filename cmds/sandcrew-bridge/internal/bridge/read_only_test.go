// SPDX-License-Identifier: Apache-2.0

package bridge

import (
	"encoding/json"
	"reflect"
	"slices"
	"testing"

	pb "github.com/delinoio/mono/protos/delino/sandcrew/v1"
)

func readOnlyMode(_ *harness, start *pb.BridgeStartConfig) {
	start.PermissionMode = pb.PermissionMode_PERMISSION_MODE_READ_ONLY
}

func TestReadOnlyFirstTurn(t *testing.T) {
	for _, target := range []string{"plan", "read-only"} {
		t.Run(target, func(t *testing.T) {
			h := newHarness(t, readOnlyMode, func(h *harness, start *pb.BridgeStartConfig) {
				if target == "read-only" {
					start.Vendor = pb.AgentVendor_AGENT_VENDOR_OPENAI_CODEX
					start.CredentialKind = pb.VendorCredentialKind_VENDOR_CREDENTIAL_KIND_API_KEY
					h.agent.modes = []string{"agent", "read-only", "agent-full-access"}
					h.agent.currentMode = "agent"
				}
			})
			// The initial input may arrive before the adapter is ready.
			h.write(prompt("permission"))
			h.run()
			idle := h.waitIdle()
			mode := h.requireProjectedMode(0, target, 3, pb.PermissionMode_PERMISSION_MODE_READ_ONLY)
			response := h.waitKind(idle, "permission_response")
			ended := h.waitKind(response, "turn_ended")
			answer := h.events()[response].GetPermissionResponse()
			if mode >= idle || answer.GetAutoApproved() || answer.GetOutcome() != pb.PermissionOutcome_PERMISSION_OUTCOME_CANCELLED {
				t.Fatal(h.events())
			}
			for _, input := range []*pb.BridgeInput{
				modeInput("bypassPermissions"),
				configInput("mode", "bypassPermissions"),
				{Input: &pb.BridgeInput_SetMode{SetMode: &pb.SetModeInput{Target: &pb.SetModeInput_PermissionMode{PermissionMode: pb.PermissionMode_PERMISSION_MODE_AUTO_APPROVE}}}},
				{Input: &pb.BridgeInput_PermissionAnswer{PermissionAnswer: &pb.PermissionAnswerInput{PermissionRequestId: answer.PermissionRequestId, OptionId: "once"}}},
			} {
				h.waitRejected(ended, h.write(input), pb.InputRejectionReason_INPUT_REJECTION_REASON_MALFORMED)
			}
			_, _, modes, options, permissions := h.agent.snapshot()
			if !slices.Equal(modes, []string{target}) || len(options) != 0 || len(permissions) != 1 {
				t.Fatal(modes, options, permissions)
			}
			h.agent.update(map[string]any{"sessionUpdate": "current_mode_update", "currentModeId": "default"})
			h.waitKind(ended, "bridge_error")
			h.wait()
			h.agent.mu.Lock()
			params := h.agent.sessionNewParams
			h.agent.mu.Unlock()
			var session map[string]any
			if err := json.Unmarshal(params, &session); err != nil {
				t.Fatal(err)
			}
			var want any
			if target == "plan" {
				want = map[string]any{"claudeCode": map[string]any{"options": map[string]any{
					"tools":                           []any{"Read", "WebSearch"},
					"allowDangerouslySkipPermissions": false,
					"settingSources":                  []any{},
					"strictMcpConfig":                 true,
				}}}
			}
			if !reflect.DeepEqual(session["_meta"], want) {
				t.Fatal(session)
			}
			h.checkLog()
		})
	}
}

func TestReadOnlyFailsBeforePrompt(t *testing.T) {
	for name, change := range map[string]harnessOption{
		"not offered": func(h *harness, _ *pb.BridgeStartConfig) { h.agent.withoutModes = true },
		"rejected":    func(h *harness, _ *pb.BridgeStartConfig) { h.agent.rejectModes = []string{"plan"} },
		"fallback": func(h *harness, _ *pb.BridgeStartConfig) {
			h.agent.fallbackModes = map[string]string{"plan": "default"}
		},
		"override": func(_ *harness, s *pb.BridgeStartConfig) { s.ModeId = "bypassPermissions" },
	} {
		t.Run(name, func(t *testing.T) {
			h := newHarness(t, readOnlyMode, change)
			h.write(prompt("permission"))
			h.run()
			if result := h.wait(); result != ExitStartFailed {
				t.Fatal(result)
			}
			for _, event := range h.events() {
				if event.GetInputAccepted() != nil || event.GetSessionState().GetState() == pb.AgentActivity_AGENT_ACTIVITY_IDLE {
					t.Fatal(event)
				}
			}
			if prompts := h.agent.promptOrderSnapshot(); len(prompts) != 0 {
				t.Fatal(prompts)
			}
		})
	}
}
