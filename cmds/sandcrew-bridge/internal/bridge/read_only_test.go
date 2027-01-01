// SPDX-License-Identifier: Apache-2.0

package bridge

import (
	"encoding/json"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/delinoio/mono/go/uuidv7"
	pb "github.com/delinoio/mono/protos/delino/sandcrew/v1"
)

func readOnlyMode(_ *harness, start *pb.BridgeStartConfig) {
	start.PermissionMode = pb.PermissionMode_PERMISSION_MODE_READ_ONLY
}

func TestReadOnlyStopsAfterConfigModeUpdate(t *testing.T) {
	t.Parallel()

	h := newHarness(t, readOnlyMode)
	h.agent.modeOption = "default"
	h.agent.modeValues = []string{"plan", "default", "bypassPermissions"}
	h.run()
	idle := h.waitIdle()

	// The stale MODE value in an unrelated snapshot does not stop the session.
	h.agent.update(map[string]any{"sessionUpdate": "config_option_update", "configOptions": h.agent.configOptions()})
	config := h.waitKind(idle+1, "config_options")
	h.agent.update(map[string]any{"sessionUpdate": "config_option_update", "configOptions": []any{modeOptionWith("bypassPermissions", h.agent.modeValues...)}})
	mode := h.requireProjectedMode(config+1, "bypassPermissions", 3, pb.PermissionMode_PERMISSION_MODE_READ_ONLY)
	failed := h.waitKind(mode+1, "bridge_error")
	if e := h.events()[failed].GetBridgeError(); e.GetKind() != pb.BridgeErrorKind_BRIDGE_ERROR_KIND_ACP_PROTOCOL_ERROR || e.GetMessage() != "the agent left read-only mode" {
		t.Fatalf("read-only error = %v", e)
	}
	h.waitKind(failed+1, "agent_exited")
	h.wait()
	h.checkLog()
}

// A single violation writes one error, also when the adapter sends more
// updates while the bridge stops it.
func TestReadOnlyViolationReportedOnce(t *testing.T) {
	t.Parallel()

	h := newHarness(t, readOnlyMode)
	h.agent.killDelay = 500 * time.Millisecond
	h.run()
	h.waitIdle()

	h.agent.update(map[string]any{"sessionUpdate": "current_mode_update", "currentModeId": "default"})
	for range 20 {
		h.agent.update(map[string]any{"sessionUpdate": "agent_message_chunk", "content": map[string]any{"type": "text", "text": "late"}})
	}
	h.agent.update(map[string]any{"sessionUpdate": "current_mode_update", "currentModeId": "plan"})
	h.wait()
	var violations int
	for _, event := range h.events() {
		if e := event.GetBridgeError(); e != nil && e.GetMessage() == "the agent left read-only mode" {
			violations++
		}
	}
	if violations != 1 {
		t.Fatalf("%d read-only violations, want 1", violations)
	}
	h.checkLog()
}

func TestReadOnlyFirstTurn(t *testing.T) {
	t.Parallel()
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

// An input without a known case is UNSUPPORTED in every permission mode; the
// READ_ONLY rejection covers only the known input kinds.
func TestInputWithoutKnownCaseIsUnsupportedInEveryMode(t *testing.T) {
	t.Parallel()
	for _, permissionMode := range []pb.PermissionMode{
		pb.PermissionMode_PERMISSION_MODE_READ_ONLY,
		pb.PermissionMode_PERMISSION_MODE_AUTO_APPROVE,
		pb.PermissionMode_PERMISSION_MODE_ASK,
	} {
		t.Run(permissionMode.String(), func(t *testing.T) {
			h := newHarness(t, func(_ *harness, start *pb.BridgeStartConfig) { start.PermissionMode = permissionMode })
			h.run()
			idle := h.waitIdle()
			methods, _, _, _, _ := h.agent.snapshot()

			bare := h.write(&pb.BridgeInput{})
			h.waitRejected(idle, bare, pb.InputRejectionReason_INPUT_REJECTION_REASON_UNSUPPORTED)
			// The reader discards the field of a later protocol version.
			future, err := uuidv7.NewString()
			if err != nil {
				t.Fatal(err)
			}
			h.writeRaw(future+".json", []byte(`{"inputId":"`+future+`","futureCase":{}}`))
			h.waitRejected(idle, future, pb.InputRejectionReason_INPUT_REJECTION_REASON_UNSUPPORTED)

			mismatched, err := uuidv7.NewString()
			if err != nil {
				t.Fatal(err)
			}
			h.writeRaw(mismatched+".json", []byte(`{"inputId":"`+bare+`"}`))
			h.waitRejected(idle, mismatched, pb.InputRejectionReason_INPUT_REJECTION_REASON_MALFORMED)
			h.waitRejected(idle, h.write(prompt("")), pb.InputRejectionReason_INPUT_REJECTION_REASON_MALFORMED)
			cancel := &pb.BridgeInput{Input: &pb.BridgeInput_CancelTurn{CancelTurn: &pb.CancelTurnInput{}}}
			h.waitRejected(idle, h.write(cancel), pb.InputRejectionReason_INPUT_REJECTION_REASON_NO_ACTIVE_TURN)

			for _, event := range h.events() {
				if event.GetInputAccepted() != nil {
					t.Fatal(event)
				}
			}
			if after, _, _, _, _ := h.agent.snapshot(); !slices.Equal(after, methods) {
				t.Fatal(methods, after)
			}
			h.checkLog()
		})
	}
}

func TestReadOnlyFailsBeforePrompt(t *testing.T) {
	t.Parallel()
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
