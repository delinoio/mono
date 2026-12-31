// SPDX-License-Identifier: Apache-2.0

package guard

import (
	"bytes"
	"testing"
)

func TestAnthropicBuiltinToolPolicy(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		identity, version string
		otherSpelling     string
		calls             []string
	}{
		{"web_search", "web_search_20250305", "web_search_20260209", []string{"web_search"}},
		{"web_fetch", "web_fetch_20250910", "web_fetch_20260209", []string{"web_fetch"}},
		{"code_execution", "code_execution_20250825", "code_execution_20260120", []string{"code_execution", "bash_code_execution", "text_editor_code_execution"}},
		{"tool_search_tool_regex", "tool_search_tool_regex_20251119", "tool_search_tool_regex_20251119", []string{"tool_search_tool_regex"}},
		{"tool_search_tool_bm25", "tool_search_tool_bm25_20251119", "tool_search_tool_bm25_20251119", []string{"tool_search_tool_bm25"}},
	} {
		t.Run(tc.identity, func(t *testing.T) {
			check := func(filter func([]byte, ...Policy) ([]byte, []Event, error), payload string, spellings ...string) {
				t.Helper()
				body := []byte(payload)
				for _, spelling := range spellings {
					for _, deny := range []struct {
						policy Policy
						rule   string
					}{
						{Policy{DenyNames: []string{spelling}}, "tool.deny_name"},
						{Policy{DenyTypes: []string{spelling}}, "tool.deny_type"},
						{Policy{AllowTypes: []string{"function"}}, "tool.allow_type"},
					} {
						out, events, err := filter(body, deny.policy)
						want := Event{Rule: deny.rule, Tool: tc.identity, Outcome: "blocked"}
						if err != ErrBlocked || out != nil || len(events) != 1 || events[0] != want {
							t.Errorf("%s with %+v = %s, %v, %v; want %v", body, deny.policy, out, events, err, want)
						}
					}
					out, events, err := filter(body, Policy{AllowNames: []string{spelling}, AllowTypes: []string{spelling}})
					if err != nil || len(events) != 0 || !bytes.Equal(out, body) {
						t.Errorf("%s allowed as %q = %s, %v, %v", body, spelling, out, events, err)
					}
				}
			}

			check(Request, `{"tools": [{"type":"`+tc.version+`","name":"`+tc.identity+`"}]}`, tc.identity, tc.otherSpelling)
			if tc.otherSpelling == tc.version {
				check(Request, `{"tools":[{"type":"`+tc.identity+`","name":"`+tc.identity+`"}]}`, tc.version)
			}
			for _, name := range tc.calls {
				block := `{"type":"server_tool_use","id":"srvtoolu_1","name":"` + name + `","input":{}}`
				check(Request, `{"messages":[{"role":"assistant","content":[`+block+`]}]}`, tc.identity, tc.otherSpelling, name)
				check(Response, `{"type":"message","content":[`+block+`]}`, tc.identity, tc.otherSpelling, name)
				check(Response, `data: {"type":"content_block_start","index":0,"content_block":`+block+"}\n\n", tc.otherSpelling)
			}
		})
	}
}

func TestAnthropicBuiltinAliasesPreserveOtherToolIdentities(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		payload, name, kind, otherName, otherKind string
	}{
		{`{"tools":[{"name":"web_search_20250305","input_schema":{}}]}`, "web_search_20250305", "function", "web_search", "web_search"},
		{`{"tools":[{"type":"custom","name":"code_execution_20250825","input_schema":{}}]}`, "code_execution_20250825", "custom", "code_execution", "code_execution"},
		{`{"content":[{"type":"tool_use","name":"bash_code_execution","input":{}}]}`, "bash_code_execution", "function", "code_execution", "code_execution"},
		{`{"content":[{"type":"mcp_tool_use","name":"web_fetch_20250910","input":{}}]}`, "web_fetch_20250910", "mcp", "web_fetch", "web_fetch"},
		{`{"tools":[{"type":"web_search"}]}`, "web_search", "web_search", "web_search_20260209", "web_search_20260209"},
		{`{"tools":[{"type":"web_search_preview_2025_03_11"}]}`, "web_search", "web_search", "web_search_20260209", "web_search_20260209"},
		{`{"tools":[{"type":"computer_20250124","name":"computer"}]}`, "computer", "computer_20250124", "computer_20250124", "computer"},
	} {
		body := []byte(tc.payload)
		policy := Policy{
			AllowNames: []string{tc.name}, AllowTypes: []string{tc.kind},
			DenyNames: []string{tc.otherName}, DenyTypes: []string{tc.otherKind},
		}
		out, events, err := Request(body, policy)
		if err != nil || len(events) != 0 || !bytes.Equal(out, body) {
			t.Errorf("%s with %+v = %s, %v, %v", body, policy, out, events, err)
		}
	}
}

func TestAnthropicBuiltinContentRulesReadReceivedFields(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		label, payload string
		identity, raw  string
		filter         func([]byte, ...Policy) ([]byte, []Event, error)
	}{
		{"unnamed definition", `{"tools": [{"type":"web_fetch_20250910"}]}`, "web_fetch", "web_fetch_20250910", Request},
		{"server call", `{"content": [{"type":"server_tool_use","name":"bash_code_execution","input":{}}]}`, "code_execution", "bash_code_execution", Response},
	} {
		t.Run(tc.label, func(t *testing.T) {
			body := []byte(tc.payload)
			policy := Policy{
				AllowNames: []string{tc.identity}, AllowTypes: []string{tc.identity},
				Rules: []Rule{{ID: "content.identifier", Pattern: "^" + tc.identity + "$", Action: Block}},
			}
			out, events, err := tc.filter(body, policy)
			if err != nil || len(events) != 0 || !bytes.Equal(out, body) {
				t.Errorf("canonical spelling absent from payload = %s, %v, %v", out, events, err)
			}

			out, events, err = tc.filter(body, policy, Policy{DenyTypes: []string{tc.identity}})
			want := Event{Rule: "tool.deny_type", Tool: tc.identity, Outcome: "blocked"}
			if err != ErrBlocked || out != nil || len(events) != 1 || events[0] != want {
				t.Errorf("canonical tool type denied = %s, %v, %v; want %v", out, events, err, want)
			}

			policy.Rules[0].Pattern = "^" + tc.raw + "$"
			policy.Rules[0].Action = Mask
			out, events, err = tc.filter(body, policy)
			want = Event{Rule: "content.identifier", Outcome: "blocked"}
			if err != ErrBlocked || out != nil || len(events) != 1 || events[0] != want {
				t.Errorf("received identifier protected from masking = %s, %v, %v; want %v", out, events, err, want)
			}
		})
	}
}
