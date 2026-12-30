// SPDX-License-Identifier: Apache-2.0

package bridge

import (
	"slices"
	"strings"
	"testing"

	acp "github.com/delinoio/mono/go/byoa/acp/wire"
	sandcrewv1 "github.com/delinoio/mono/protos/delino/sandcrew/v1"
)

// TestAdapterEndsDuringStartOptionChange ends the adapter process while it
// holds a start configuration call. The adapter did not reject the change, and
// no session can follow: the bridge writes AGENT_START_FAILED, exits with the
// start failure code and writes neither OPTION_REJECTED nor IDLE.
func TestAdapterEndsDuringStartOptionChange(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		method string
		setup  func(h *harness, start *sandcrewv1.BridgeStartConfig)
	}{
		{
			name:   "vendor mode of the permission mode",
			method: acp.MethodSessionSetMode,
			setup:  func(*harness, *sandcrewv1.BridgeStartConfig) {},
		},
		{
			name:   "requested mode",
			method: acp.MethodSessionSetMode,
			setup: func(_ *harness, start *sandcrewv1.BridgeStartConfig) {
				start.PermissionMode = sandcrewv1.PermissionMode_PERMISSION_MODE_ASK
				start.ModeId = "plan"
			},
		},
		{
			name:   "requested mode through the mode option",
			method: acp.MethodSessionSetConfig,
			setup: func(h *harness, start *sandcrewv1.BridgeStartConfig) {
				h.agent.withoutModes = true
				h.agent.modeOption = "default"
				h.agent.modeValues = []string{"default", "plan"}
				start.PermissionMode = sandcrewv1.PermissionMode_PERMISSION_MODE_ASK
				start.ModeId = "plan"
			},
		},
		{
			name:   "configuration option",
			method: acp.MethodSessionSetConfig,
			setup: func(_ *harness, start *sandcrewv1.BridgeStartConfig) {
				start.PermissionMode = sandcrewv1.PermissionMode_PERMISSION_MODE_ASK
				start.ConfigOptions = []*sandcrewv1.ConfigOptionSelection{{ConfigOptionId: "model", ValueId: "opus"}}
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			h := newHarness(t, func(h *harness, start *sandcrewv1.BridgeStartConfig) { tt.setup(h, start) })
			h.agent.exitOnMethod = tt.method
			h.run()
			if code := h.wait(); code != ExitStartFailed {
				t.Fatalf("exit code %d, want %d", code, ExitStartFailed)
			}
			select {
			case <-h.agent.exited:
			default:
				t.Fatal("Run returned before the agent process ended")
			}
			events := h.events()
			want := []string{"hello", "session_state", "agent_ready", "config_options", "mode_changed", "bridge_error"}
			if got := kinds(events); !slices.Equal(got, want) {
				t.Fatalf("events %v, want %v", got, want)
			}
			failure := events[len(events)-1].GetBridgeError()
			if failure.GetKind() != sandcrewv1.BridgeErrorKind_BRIDGE_ERROR_KIND_AGENT_START_FAILED || !strings.Contains(failure.GetMessage(), "start configuration") {
				t.Fatalf("bridge_error %v", failure)
			}
			h.checkLog()
		})
	}
}

// TestLiveAdapterRejectsStartOptionChange checks that an adapter that stays
// alive and rejects a start configuration call keeps the ordinary behavior:
// OPTION_REJECTED, then the start goes on to IDLE.
func TestLiveAdapterRejectsStartOptionChange(t *testing.T) {
	t.Parallel()

	h := newHarness(t, func(h *harness, start *sandcrewv1.BridgeStartConfig) {
		start.PermissionMode = sandcrewv1.PermissionMode_PERMISSION_MODE_ASK
		start.ModeId = "plan"
		h.agent.rejectModes = []string{"plan"}
	})
	h.run()
	rejected := h.waitKind(0, "bridge_error")
	if e := h.events()[rejected].GetBridgeError(); e.GetKind() != sandcrewv1.BridgeErrorKind_BRIDGE_ERROR_KIND_OPTION_REJECTED || !strings.Contains(e.GetMessage(), `"plan"`) {
		t.Fatalf("bridge_error %v", e)
	}
	h.waitIdle()
	if code := h.stop(); code != ExitAgentExited {
		t.Fatalf("exit code %d, want %d", code, ExitAgentExited)
	}
	for _, e := range h.events() {
		if e.GetBridgeError().GetKind() == sandcrewv1.BridgeErrorKind_BRIDGE_ERROR_KIND_AGENT_START_FAILED {
			t.Fatalf("unexpected AGENT_START_FAILED: %v", e)
		}
	}
}
