// SPDX-License-Identifier: Apache-2.0

package normalize

import (
	"encoding/json"
	"testing"

	sandcrewv1 "github.com/delinoio/mono/protos/delino/sandcrew/v1"
)

func TestToolCallKindDefault(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		kind string // The `kind` member of the update, or empty to omit it.
		want sandcrewv1.ToolKind
	}{
		{"omitted", ``, sandcrewv1.ToolKind_TOOL_KIND_OTHER},
		{"null", `,"kind":null`, sandcrewv1.ToolKind_TOOL_KIND_OTHER},
		{"read", `,"kind":"read"`, sandcrewv1.ToolKind_TOOL_KIND_READ},
		{"edit", `,"kind":"edit"`, sandcrewv1.ToolKind_TOOL_KIND_EDIT},
		{"delete", `,"kind":"delete"`, sandcrewv1.ToolKind_TOOL_KIND_DELETE},
		{"move", `,"kind":"move"`, sandcrewv1.ToolKind_TOOL_KIND_MOVE},
		{"search", `,"kind":"search"`, sandcrewv1.ToolKind_TOOL_KIND_SEARCH},
		{"execute", `,"kind":"execute"`, sandcrewv1.ToolKind_TOOL_KIND_EXECUTE},
		{"think", `,"kind":"think"`, sandcrewv1.ToolKind_TOOL_KIND_THINK},
		{"fetch", `,"kind":"fetch"`, sandcrewv1.ToolKind_TOOL_KIND_FETCH},
		{"switch_mode", `,"kind":"switch_mode"`, sandcrewv1.ToolKind_TOOL_KIND_SWITCH_MODE},
		{"other", `,"kind":"other"`, sandcrewv1.ToolKind_TOOL_KIND_OTHER},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			raw := `{"sessionUpdate":"tool_call","toolCallId":"t1","title":"x"` + tt.kind + `}`
			update, err := SessionUpdate(json.RawMessage(raw))
			if err != nil {
				t.Fatalf("SessionUpdate: %v", err)
			}
			call := update.Event.GetToolCall()
			if got := call.GetKind(); got != tt.want {
				t.Fatalf("kind = %v, want %v", got, tt.want)
			}
			if got := call.GetStatus(); got != sandcrewv1.ToolCallStatus_TOOL_CALL_STATUS_PENDING {
				t.Fatalf("status = %v, want pending", got)
			}
		})
	}
}

func TestToolCallUpdateLeavesMissingKindUnset(t *testing.T) {
	t.Parallel()
	for name, kind := range map[string]string{"omitted": ``, "null": `,"kind":null`} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			raw := `{"sessionUpdate":"tool_call_update","toolCallId":"t1"` + kind + `}`
			update, err := SessionUpdate(json.RawMessage(raw))
			if err != nil {
				t.Fatalf("SessionUpdate: %v", err)
			}
			got := update.Event.GetToolCallUpdate()
			if got == nil || got.Kind != nil {
				t.Fatalf("tool call update = %v, want a tool call update with no kind", got)
			}
		})
	}
}
