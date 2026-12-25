// SPDX-License-Identifier: Apache-2.0

package bridge

import (
	"slices"
	"testing"

	sandcrewv1 "github.com/delinoio/mono/protos/delino/sandcrew/v1"
)

// Each advertised mode of session/new must carry an id and a name. A mode
// without one is dropped and reported once per advertisement; the valid modes
// stay usable, and an explicit empty string is a value, not an omission.
func TestAdvertisedModeRequiredFields(t *testing.T) {
	t.Parallel()

	valid := map[string]any{"id": "default", "name": "Default"}
	bypass := map[string]any{"id": "bypassPermissions", "name": "Bypass"}
	for name, test := range map[string]struct {
		available []any
		wantIDs   []string
		wantNames []string
		errors    int
	}{
		"missing id":   {available: []any{valid, map[string]any{"name": "No id"}, bypass}, wantIDs: []string{"default", "bypassPermissions"}, wantNames: []string{"Default", "Bypass"}, errors: 1},
		"null id":      {available: []any{valid, map[string]any{"id": nil, "name": "No id"}, bypass}, wantIDs: []string{"default", "bypassPermissions"}, wantNames: []string{"Default", "Bypass"}, errors: 1},
		"missing name": {available: []any{valid, map[string]any{"id": "plan"}, bypass}, wantIDs: []string{"default", "bypassPermissions"}, wantNames: []string{"Default", "Bypass"}, errors: 1},
		"null name":    {available: []any{valid, map[string]any{"id": "plan", "name": nil}, bypass}, wantIDs: []string{"default", "bypassPermissions"}, wantNames: []string{"Default", "Bypass"}, errors: 1},
		"null entry":   {available: []any{valid, nil, bypass}, wantIDs: []string{"default", "bypassPermissions"}, wantNames: []string{"Default", "Bypass"}, errors: 1},
		"several malformed": {
			available: []any{map[string]any{}, valid, map[string]any{"id": "x"}, bypass},
			wantIDs:   []string{"default", "bypassPermissions"}, wantNames: []string{"Default", "Bypass"}, errors: 1,
		},
		"only malformed": {available: []any{map[string]any{"name": "No id"}}, errors: 1},
		"explicit empty strings": {
			available: []any{map[string]any{"id": "", "name": ""}, valid},
			wantIDs:   []string{"", "default"}, wantNames: []string{"", "Default"},
		},
		"valid list": {available: []any{valid, bypass}, wantIDs: []string{"default", "bypassPermissions"}, wantNames: []string{"Default", "Bypass"}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			h := newHarness(t)
			h.agent.sessionModes = map[string]any{"currentModeId": "default", "availableModes": test.available}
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
			if protocolErrors != test.errors {
				t.Fatalf("%d protocol errors, want %d; events %v", protocolErrors, test.errors, kinds(h.events()))
			}
			if len(modeEvents) == 0 {
				t.Fatalf("no mode_changed before IDLE; events %v", kinds(h.events()))
			}
			for _, mode := range modeEvents {
				var ids, names []string
				for _, offered := range mode.GetAvailableModes() {
					ids = append(ids, offered.GetModeId())
					names = append(names, offered.GetName())
				}
				if !slices.Equal(ids, test.wantIDs) || !slices.Equal(names, test.wantNames) {
					t.Fatalf("mode_changed offers ids %q names %q, want %q and %q", ids, names, test.wantIDs, test.wantNames)
				}
			}
		})
	}
}
