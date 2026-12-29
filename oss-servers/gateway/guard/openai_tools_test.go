// SPDX-License-Identifier: Apache-2.0

package guard

import (
	"bytes"
	"testing"
)

func TestOpenAIBuiltinToolPolicy(t *testing.T) {
	for _, family := range []struct {
		identity  string
		spellings []string
	}{
		{"web_search", []string{"web_search", "web_search_preview", "web_search_preview_2025_03_11", "web_search_2025_08_26"}},
		{"computer", []string{"computer", "computer_use_preview"}},
	} {
		t.Run(family.identity, func(t *testing.T) {
			call := `{"type":"` + family.identity + `_call"}`
			type testCase struct {
				name, payload string
				filter        func([]byte, ...Policy) ([]byte, []Event, error)
			}
			cases := []testCase{
				{"input item", `{"input":[` + call + `]}`, Request},
				{"output item", `{"output":[` + call + `]}`, Response},
				{"stream item", `data: {"type":"response.output_item.added","item":` + call + "}\n\n", Response},
			}
			for _, spelling := range family.spellings {
				tool := `{"type":"` + spelling + `"}`
				cases = append(cases,
					testCase{"definition/" + spelling, `{"tools": [` + tool + `]}`, Request},
					testCase{"choice/" + spelling, `{"tool_choice": ` + tool + `}`, Request},
				)
			}
			if family.identity == "web_search" {
				cases = append(cases, testCase{"chat option", `{"web_search_options":{}}`, Request})
			}
			for _, tc := range cases {
				t.Run(tc.name, func(t *testing.T) {
					body := []byte(tc.payload)
					for _, spelling := range family.spellings {
						allow := Policy{AllowNames: []string{spelling}, AllowTypes: []string{spelling}}
						out, events, err := tc.filter(body, allow)
						if err != nil || len(events) != 0 || !bytes.Equal(out, body) {
							t.Errorf("allow %q: got %s, %v, %v", spelling, out, events, err)
						}
						for rule, deny := range map[string]Policy{
							"tool.deny_name": {DenyNames: []string{spelling}},
							"tool.deny_type": {DenyTypes: []string{spelling}},
						} {
							out, events, err := tc.filter(body, allow, deny)
							want := Event{Rule: rule, Tool: family.identity, Outcome: "blocked"}
							if err != ErrBlocked || out != nil || len(events) != 1 || events[0] != want {
								t.Errorf("deny %q: got %s, %v, %v, want %v", spelling, out, events, err, want)
							}
						}
					}
				})
			}
		})
	}
}

func TestOpenAIBuiltinAliasesPreserveOtherToolIdentities(t *testing.T) {
	for _, tc := range []struct {
		payload, name, kind string
		filter              func([]byte, ...Policy) ([]byte, []Event, error)
	}{
		{`{"tools":[{"type":"function","name":"web_search_preview"}]}`, "web_search_preview", "function", Request},
		{`{"tool_choice":{"type":"custom","name":"web_search_preview"}}`, "web_search_preview", "custom", Request},
		{`{"output":[{"type":"function_call","name":"web_search_preview"}]}`, "web_search_preview", "function", Response},
		{`{"output":[{"type":"mcp_call","name":"web_search_preview"}]}`, "web_search_preview", "mcp", Response},
		{`{"tools":[{"type":"web_search_preview_2025_03_11_extra"}]}`, "web_search_preview_2025_03_11_extra", "web_search_preview_2025_03_11_extra", Request},
	} {
		body := []byte(tc.payload)
		policy := Policy{
			AllowNames: []string{tc.name}, AllowTypes: []string{tc.kind},
			DenyNames: []string{"web_search"}, DenyTypes: []string{"web_search"},
		}
		if out, events, err := tc.filter(body, policy); err != nil || len(events) != 0 || !bytes.Equal(out, body) {
			t.Errorf("%s: got %s, %v, %v", body, out, events, err)
		}
	}
}
