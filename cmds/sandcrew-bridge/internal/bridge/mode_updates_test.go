// SPDX-License-Identifier: Apache-2.0

package bridge

import (
	"slices"
	"strings"
	"testing"

	sandcrewv1 "github.com/delinoio/mono/protos/delino/sandcrew/v1"
)

func TestModeAndConfigOptionChanges(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.agent.incompleteReplyMode = "acceptEdits"
	h.agent.modes = append(h.agent.modes, "acceptEdits")
	h.run()
	idle := h.waitIdle()
	setMode := func(modeID string) string {
		return h.write(&sandcrewv1.BridgeInput{Input: &sandcrewv1.BridgeInput_SetMode{SetMode: &sandcrewv1.SetModeInput{
			Target: &sandcrewv1.SetModeInput_ModeId{ModeId: modeID},
		}}})
	}
	setOption := func(configID, valueID string) string {
		return h.write(&sandcrewv1.BridgeInput{Input: &sandcrewv1.BridgeInput_SetConfigOption{SetConfigOption: &sandcrewv1.SetConfigOptionInput{
			ConfigOptionId: configID, ValueId: valueID,
		}}})
	}

	accepted := h.waitAccepted(idle, setMode("acceptEdits"))
	protocolError := h.waitFor(accepted, "ACP_PROTOCOL_ERROR", func(e *sandcrewv1.BridgeEvent) bool {
		return e.GetBridgeError().GetKind() == sandcrewv1.BridgeErrorKind_BRIDGE_ERROR_KIND_ACP_PROTOCOL_ERROR
	})

	nextAccepted := h.waitAccepted(protocolError, setMode("plan"))
	for _, e := range h.events()[accepted:nextAccepted] {
		if e.GetModeChanged() != nil {
			t.Fatalf("mode_changed after an incomplete response: %v", e)
		}
	}
	accepted = nextAccepted
	changed := h.waitKind(accepted, "mode_changed")
	if mode := h.events()[changed].GetModeChanged(); mode.GetCurrentModeId() != "plan" || mode.GetPermissionMode() != sandcrewv1.PermissionMode_PERMISSION_MODE_AUTO_APPROVE {
		t.Fatalf("mode_changed %v", mode)
	}

	accepted = h.waitAccepted(changed, setMode("nope"))
	rejected := h.waitKind(accepted, "bridge_error")
	if e := h.events()[rejected].GetBridgeError(); e.GetKind() != sandcrewv1.BridgeErrorKind_BRIDGE_ERROR_KIND_OPTION_REJECTED || !strings.Contains(e.GetMessage(), `"nope"`) {
		t.Fatalf("bridge_error %v", e)
	}

	accepted = h.waitAccepted(rejected, h.write(&sandcrewv1.BridgeInput{Input: &sandcrewv1.BridgeInput_SetMode{SetMode: &sandcrewv1.SetModeInput{
		Target: &sandcrewv1.SetModeInput_PermissionMode{PermissionMode: sandcrewv1.PermissionMode_PERMISSION_MODE_ASK},
	}}}))
	changed = h.waitKind(accepted, "mode_changed")
	if mode := h.events()[changed].GetModeChanged(); mode.GetCurrentModeId() != "default" || mode.GetPermissionMode() != sandcrewv1.PermissionMode_PERMISSION_MODE_ASK {
		t.Fatalf("mode_changed after ASK %v", mode)
	}

	accepted = h.waitAccepted(changed, setOption("model", "opus"))
	options := h.waitKind(accepted, "config_options")
	if got := h.events()[options].GetConfigOptions().GetOptions()[0].GetCurrentValueId(); got != "opus" {
		t.Fatalf("model after set %q", got)
	}
	accepted = h.waitAccepted(options, setOption("model", "gpt"))
	rejected = h.waitKind(accepted, "bridge_error")
	if kind := h.events()[rejected].GetBridgeError().GetKind(); kind != sandcrewv1.BridgeErrorKind_BRIDGE_ERROR_KIND_OPTION_REJECTED {
		t.Fatalf("bridge_error %s", kind)
	}
	accepted = h.waitAccepted(rejected, setOption("fast", "true"))
	options = h.waitKind(accepted, "config_options")
	if got := h.events()[options].GetConfigOptions().GetOptions()[1].GetCurrentValueId(); got != "true" {
		t.Fatalf("fast after set %q", got)
	}
	_, _, setModes, setOptions, _ := h.agent.snapshot()
	if !slices.Equal(setModes, []string{"bypassPermissions", "acceptEdits", "plan", "nope", "default"}) {
		t.Fatalf("set_mode calls %v", setModes)
	}
	if last := setOptions[len(setOptions)-1]; last["type"] != "boolean" || last["value"] != true {
		t.Fatalf("boolean set_config_option %v", last)
	}
	h.checkLog()
}

func TestConfigOptionUpdatesPreserveOptionsWhenMalformed(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	h.run()
	last := h.waitIdle()
	// Each update is invalid in one way: an option carries a valid id and
	// name, and a select option a valid currentValue and options array unless
	// that field is under test. wantErr is the diagnostic of the branch that
	// rejects it.
	optionUpdate := func(options ...any) map[string]any {
		return map[string]any{"sessionUpdate": "config_option_update", "configOptions": options}
	}
	for _, tc := range []struct {
		update  map[string]any
		wantErr string
	}{
		{map[string]any{"sessionUpdate": "config_option_update"}, "config_option_update requires a configOptions array"},
		{map[string]any{"sessionUpdate": "config_option_update", "configOptions": nil}, "config_option_update requires a configOptions array"},
		{map[string]any{"sessionUpdate": "config_option_update", "configOptions": map[string]any{}}, "config_option_update: json: cannot unmarshal object"},
		{optionUpdate(map[string]any{"id": "fast", "name": "Fast", "type": "boolean"}), "boolean config option fast without currentValue"},
		{optionUpdate(map[string]any{"id": "fast", "name": "Fast", "type": "boolean", "currentValue": nil}), "boolean config option fast without currentValue"},
		{optionUpdate(map[string]any{"id": "fast", "name": "Fast", "type": "boolean", "currentValue": "true"}), "config option fast value: json: cannot unmarshal string"},
		{optionUpdate(map[string]any{"id": "model", "name": "Model", "type": "select", "options": []any{}}), "select config option model without currentValue"},
		{optionUpdate(map[string]any{"id": "model", "name": "Model", "type": "select", "currentValue": nil, "options": []any{}}), "select config option model without currentValue"},
		{optionUpdate(map[string]any{"id": "model", "name": "Model", "type": "select", "currentValue": true, "options": []any{}}), "config option model value: json: cannot unmarshal bool"},
		// A missing name is a separate failure from the typed values.
		{optionUpdate(map[string]any{"id": "fast", "type": "boolean", "currentValue": true}), "config option fast without name"},
	} {
		update := tc.update
		h.agent.update(update)
		failed := h.waitKind(last+1, "bridge_error")
		events := h.events()
		if got := kinds(events[last+1 : failed+1]); !slices.Equal(got, []string{"bridge_error"}) {
			t.Fatalf("events after %v: %v", update, got)
		}
		if got := events[failed].GetBridgeError().GetKind(); got != sandcrewv1.BridgeErrorKind_BRIDGE_ERROR_KIND_ACP_PROTOCOL_ERROR {
			t.Fatalf("error kind after %v: %s", update, got)
		}
		if got := events[failed].GetBridgeError().GetMessage(); !strings.Contains(got, tc.wantErr) {
			t.Fatalf("error message after %v = %q, want it to contain %q", update, got, tc.wantErr)
		}

		input := h.write(&sandcrewv1.BridgeInput{Input: &sandcrewv1.BridgeInput_SetConfigOption{SetConfigOption: &sandcrewv1.SetConfigOptionInput{
			ConfigOptionId: "fast", ValueId: "true",
		}}})
		accepted := h.waitAccepted(failed+1, input)
		last = h.waitKind(accepted+1, "config_options")
		_, _, _, setOptions, _ := h.agent.snapshot()
		if request := setOptions[len(setOptions)-1]; request["type"] != "boolean" || request["value"] != true {
			t.Fatalf("set_config_option after %v: %v", update, request)
		}
	}

	h.agent.update(map[string]any{"sessionUpdate": "config_option_update", "configOptions": []any{}})
	cleared := h.waitKind(last+1, "config_options")
	if got := h.events()[cleared].GetConfigOptions().GetOptions(); len(got) != 0 {
		t.Fatalf("options after empty update: %v", got)
	}

	h.agent.update(map[string]any{"sessionUpdate": "config_option_update", "configOptions": h.agent.configOptions()})
	restored := h.waitKind(cleared+1, "config_options")
	options := h.events()[restored].GetConfigOptions().GetOptions()
	if len(options) != 2 || options[1].GetConfigOptionId() != "fast" || options[1].GetCurrentValueId() != "true" {
		t.Fatalf("options after valid update: %v", options)
	}
	h.checkLog()
}

func TestRejectedPermissionModeSwitchKeepsTheMode(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.agent.rejectModes = []string{"default"}
	h.run()
	idle := h.waitIdle()
	id := h.write(&sandcrewv1.BridgeInput{Input: &sandcrewv1.BridgeInput_SetMode{SetMode: &sandcrewv1.SetModeInput{
		Target: &sandcrewv1.SetModeInput_PermissionMode{PermissionMode: sandcrewv1.PermissionMode_PERMISSION_MODE_ASK},
	}}})
	accepted := h.waitAccepted(idle, id)
	rejected := h.waitKind(accepted, "bridge_error")
	if kind := h.events()[rejected].GetBridgeError().GetKind(); kind != sandcrewv1.BridgeErrorKind_BRIDGE_ERROR_KIND_OPTION_REJECTED {
		t.Fatalf("bridge_error %s", kind)
	}
	// The agent stays in bypassPermissions, so the session stays in
	// AUTO_APPROVE: a permission request is answered by the bridge.
	h.write(prompt("permission"))
	h.waitKind(rejected, "permission_response")
	for _, e := range h.events()[accepted:] {
		if e.GetModeChanged() != nil {
			t.Fatalf("mode_changed after a rejected switch: %v", e)
		}
	}
	if got := h.events()[h.waitKind(rejected, "permission_response")].GetPermissionResponse(); !got.GetAutoApproved() {
		t.Fatalf("permission_response %v", got)
	}
	h.waitState(h.waitKind(rejected, "turn_ended"), sandcrewv1.AgentActivity_AGENT_ACTIVITY_IDLE)
	h.checkLog()
}

// When the advertised mode already is the vendor mode of the start permission
// mode, the bridge switches nothing and publishes that mode once.
func TestStartPublishesMatchingAdvertisedModeOnce(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name       string
		permission sandcrewv1.PermissionMode
		advertised string
	}{
		{"auto approve", sandcrewv1.PermissionMode_PERMISSION_MODE_AUTO_APPROVE, "bypassPermissions"},
		{"ask", sandcrewv1.PermissionMode_PERMISSION_MODE_ASK, "default"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			h := newHarness(t, func(_ *harness, start *sandcrewv1.BridgeStartConfig) { start.PermissionMode = tt.permission })
			h.agent.currentMode = tt.advertised
			h.run()
			idle := h.waitIdle()
			events := h.events()
			want := []string{"hello", "session_state", "agent_ready", "config_options", "mode_changed", "session_state"}
			if got := kinds(events[:idle+1]); !slices.Equal(got, want) {
				t.Fatalf("start events %v, want %v", got, want)
			}
			mode := events[4].GetModeChanged()
			if mode.GetCurrentModeId() != tt.advertised || mode.GetPermissionMode() != tt.permission || len(mode.GetAvailableModes()) != 3 {
				t.Fatalf("mode_changed = %v", mode)
			}
			if _, _, setModes, _, _ := h.agent.snapshot(); len(setModes) != 0 {
				t.Fatalf("set_mode calls %v, want none", setModes)
			}
			h.checkLog()
		})
	}
}

func TestStartConfigModeAndOptions(t *testing.T) {
	t.Parallel()
	h := newHarness(t, func(_ *harness, start *sandcrewv1.BridgeStartConfig) {
		start.ModeId = "plan"
		start.ConfigOptions = []*sandcrewv1.ConfigOptionSelection{
			{ConfigOptionId: "model", ValueId: "opus"},
			{ConfigOptionId: "model", ValueId: "unknown-model"},
		}
	})
	h.run()
	idle := h.waitIdle()
	got := kinds(h.events()[:idle+1])
	want := []string{"hello", "session_state", "agent_ready", "config_options", "mode_changed", "mode_changed", "mode_changed", "config_options", "bridge_error", "session_state"}
	if !slices.Equal(got, want) {
		t.Fatalf("start events %v, want %v", got, want)
	}
	events := h.events()
	if events[4].GetModeChanged().GetCurrentModeId() != "default" || events[5].GetModeChanged().GetCurrentModeId() != "bypassPermissions" ||
		events[6].GetModeChanged().GetCurrentModeId() != "plan" || events[7].GetConfigOptions().GetOptions()[0].GetCurrentValueId() != "opus" ||
		events[8].GetBridgeError().GetKind() != sandcrewv1.BridgeErrorKind_BRIDGE_ERROR_KIND_OPTION_REJECTED {
		t.Fatalf("start configuration events %v", events[4:9])
	}
}
