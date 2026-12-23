// SPDX-License-Identifier: Apache-2.0

package bridge

import (
	"slices"
	"testing"

	sandcrewv1 "github.com/delinoio/mono/protos/delino/sandcrew/v1"
)

// A present mode state of session/new must carry both required fields. A
// partial one is reported and then treated as an omitted one, so it feeds
// neither the initial mode_changed nor the permission mode switch.
func TestSessionModeStateRequiredFields(t *testing.T) {
	t.Parallel()

	available := []map[string]any{
		{"id": "default", "name": "Default"},
		{"id": "bypassPermissions", "name": "Bypass"},
	}
	for name, test := range map[string]struct {
		modes     map[string]any
		malformed bool
		// modeOption is the current value of a MODE configuration option.
		modeOption string
		// current and offered are the mode of the last mode_changed before IDLE.
		current string
		offered int
		setMode []string
	}{
		"missing currentModeId": {modes: map[string]any{"availableModes": available}, malformed: true},
		"null currentModeId":    {modes: map[string]any{"currentModeId": nil, "availableModes": available}, malformed: true},
		"missing availableModes": {
			modes: map[string]any{"currentModeId": "default"}, malformed: true,
		},
		"null availableModes": {
			modes: map[string]any{"currentModeId": "default", "availableModes": nil}, malformed: true,
		},
		"empty object": {modes: map[string]any{}, malformed: true},
		"malformed state with a MODE option": {
			modes: map[string]any{"currentModeId": "default"}, malformed: true,
			modeOption: "quiet", current: "quiet",
		},
		"explicit empty values": {
			modes: map[string]any{"currentModeId": "", "availableModes": []any{}},
		},
		"valid state": {
			modes:   map[string]any{"currentModeId": "default", "availableModes": available},
			current: "bypassPermissions", offered: 2, setMode: []string{"bypassPermissions"},
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			h := newHarness(t)
			h.agent.sessionModes = test.modes
			h.agent.modeOption = test.modeOption
			h.run()
			idle := h.waitIdle()

			protocolErrors := 0
			var modeEvents []*sandcrewv1.ModeChanged
			for _, event := range h.events()[:idle] {
				if event.GetBridgeError().GetKind() == sandcrewv1.BridgeErrorKind_BRIDGE_ERROR_KIND_ACP_PROTOCOL_ERROR {
					protocolErrors++
				}
				if mode := event.GetModeChanged(); mode != nil {
					modeEvents = append(modeEvents, mode)
				}
			}
			wantErrors := 0
			if test.malformed {
				wantErrors = 1
			}
			if protocolErrors != wantErrors {
				t.Fatalf("%d protocol errors, want %d; events %v", protocolErrors, wantErrors, kinds(h.events()))
			}
			if len(modeEvents) == 0 {
				t.Fatalf("no mode_changed before IDLE; events %v", kinds(h.events()))
			}
			last := modeEvents[len(modeEvents)-1]
			if last.GetCurrentModeId() != test.current || len(last.GetAvailableModes()) != test.offered {
				t.Fatalf("mode_changed = %v, want mode %q and %d modes", last, test.current, test.offered)
			}
			if test.malformed {
				for _, mode := range modeEvents {
					if mode.GetCurrentModeId() != test.current || len(mode.GetAvailableModes()) != 0 {
						t.Fatalf("mode_changed uses the malformed state: %v", mode)
					}
				}
			}
			_, _, setModes, _, _ := h.agent.snapshot()
			if !slices.Equal(setModes, test.setMode) {
				t.Fatalf("session/set_mode calls %v, want %v", setModes, test.setMode)
			}
		})
	}
}
