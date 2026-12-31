// SPDX-License-Identifier: Apache-2.0

package guard

import (
	"bytes"
	"testing"
)

func TestMCPToolUsePolicy(t *testing.T) {
	t.Parallel()
	block := `{"type":"mcp_tool_use","id":"mcptoolu_1","name":"erase","server_name":"docs","input":{}}`
	payloads := []string{
		`{"type":"message","role":"assistant","content":[` + block + `]}`,
		`{"messages":[{"role":"assistant","content":[` + block + `]}]}`,
		"data: " + `{"type":"content_block_start","index":0,"content_block":` + block + `}` + "\n\n",
	}
	for _, tc := range []struct {
		policy Policy
		rule   string
	}{
		{Policy{DenyNames: []string{"erase"}}, "tool.deny_name"},
		{Policy{AllowNames: []string{"read"}}, "tool.allow_name"},
		{Policy{DenyTypes: []string{"mcp"}}, "tool.deny_type"},
		{Policy{AllowTypes: []string{"function"}}, "tool.allow_type"},
	} {
		for _, payload := range payloads {
			out, events, err := Response([]byte(payload), tc.policy)
			if err != ErrBlocked || out != nil || len(events) != 1 || events[0] != (Event{Rule: tc.rule, Tool: "erase", Outcome: "blocked"}) {
				t.Fatalf("%s => %s %v %v", payload, out, events, err)
			}
		}
	}
	// The input of a permitted call is application data, not a tool declaration.
	for _, payload := range []string{
		`{"content":[{"type":"mcp_tool_use","name":"read","server_name":"docs","input":{"tools":"inert","type":"erase_call"}}]}`,
		"data: " + `{"type":"content_block_start","content_block":{"type":"mcp_tool_use","name":"read","server_name":"docs","input":{}}}` + "\n\n",
	} {
		out, events, err := Response([]byte(payload), Policy{AllowNames: []string{"read"}, AllowTypes: []string{"mcp"}})
		if err != nil || len(events) != 0 || !bytes.Equal(out, []byte(payload)) {
			t.Fatalf("%s => %s %v %v", payload, out, events, err)
		}
	}
}
