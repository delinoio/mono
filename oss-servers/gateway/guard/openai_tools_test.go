// SPDX-License-Identifier: Apache-2.0

package guard

import (
	"bytes"
	"testing"
)

func TestOpenAIBuiltinToolPolicy(t *testing.T) {
	t.Parallel()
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
					testCase{"allowed choice/" + spelling, `{"tool_choice":{"type":"allowed_tools","mode":"auto","tools":[` + tool + `]}}`, Request},
				)
			}
			policySpellings := family.spellings
			if family.identity == "web_search" {
				cases = append(cases, testCase{"chat option", `{"web_search_options":{}}`, Request})
			}
			if family.identity == "computer" {
				policySpellings = append(policySpellings, "computer_use")
				cases = append(cases, testCase{"choice/computer_use", `{"tool_choice":{"type":"computer_use"}}`, Request})
			}
			for _, tc := range cases {
				t.Run(tc.name, func(t *testing.T) {
					body := []byte(tc.payload)
					for _, spelling := range policySpellings {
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
	t.Parallel()
	for _, tc := range []struct {
		payload, name, kind string
		filter              func([]byte, ...Policy) ([]byte, []Event, error)
	}{
		{`{"tools":[{"type":"function","name":"web_search_preview"}]}`, "web_search_preview", "function", Request},
		{`{"tools":[{"type":"function","name":"computer_use"}]}`, "computer_use", "function", Request},
		{`{"tool_choice":{"type":"custom","name":"web_search_preview"}}`, "web_search_preview", "custom", Request},
		{`{"tool_choice":{"type":"allowed_tools","mode":"required","tools":[{"type":"function","name":"web_search_preview"}]}}`, "web_search_preview", "function", Request},
		{`{"tool_choice":{"type":"allowed_tools","allowed_tools":{"mode":"required","tools":[{"type":"function","function":{"name":"web_search_preview"}}]}}}`, "web_search_preview", "function", Request},
		{`{"output":[{"type":"function_call","name":"web_search_preview"}]}`, "web_search_preview", "function", Response},
		{`{"output":[{"type":"mcp_call","name":"web_search_preview"}]}`, "web_search_preview", "mcp", Response},
		{`{"tools":[{"type":"web_search_preview_2025_03_11_extra"}]}`, "web_search_preview_2025_03_11_extra", "web_search_preview_2025_03_11_extra", Request},
	} {
		body := []byte(tc.payload)
		policy := Policy{
			AllowNames: []string{tc.name}, AllowTypes: []string{tc.kind},
			DenyNames: []string{"web_search", "computer"}, DenyTypes: []string{"web_search", "computer"},
		}
		if out, events, err := tc.filter(body, policy); err != nil || len(events) != 0 || !bytes.Equal(out, body) {
			t.Errorf("%s: got %s, %v, %v", body, out, events, err)
		}
	}
}

func TestOpenAIAllowedToolChoiceChecksEveryEntry(t *testing.T) {
	t.Parallel()
	body := []byte(`{"tool_choice":{"type":"allowed_tools","mode":"auto","tools":[{"type":"function","name":"web_search_preview"},{"type":"web_search_preview"},{"type":"computer_use"}]}}`)
	policy := Policy{
		AllowNames: []string{"web_search", "web_search_preview", "computer"},
		AllowTypes: []string{"web_search", "function", "computer"},
	}
	out, events, err := Request(body, policy)
	if err != nil || len(events) != 0 || !bytes.Equal(out, body) {
		t.Fatalf("allowed tools: got %s, %v, %v", out, events, err)
	}

	out, events, err = Request(body, policy, Policy{DenyNames: []string{"computer"}})
	want := Event{Rule: "tool.deny_name", Tool: "computer", Outcome: "blocked"}
	if err != ErrBlocked || out != nil || len(events) != 1 || events[0] != want {
		t.Errorf("denied tool after allowed tools: got %s, %v, %v, want %v", out, events, err, want)
	}
}

func TestOpenAIChatAllowedToolChoiceChecksExactFunctionName(t *testing.T) {
	t.Parallel()
	body := []byte(`{"tool_choice":{"type":"allowed_tools","allowed_tools":{"mode":"auto","tools":[{"type":"function","function":{"name":"web_search_preview"}}]}}}`)
	out, events, err := Request(body, Policy{DenyNames: []string{"web_search_preview"}})
	want := Event{Rule: "tool.deny_name", Tool: "web_search_preview", Outcome: "blocked"}
	if err != ErrBlocked || out != nil || len(events) != 1 || events[0] != want {
		t.Errorf("denied function: got %s, %v, %v, want %v", out, events, err, want)
	}
}

func TestOpenAIAllowedToolChoiceRequiresToolsArray(t *testing.T) {
	t.Parallel()
	policy := Policy{AllowTypes: []string{"allowed_tools"}}
	for _, body := range []string{
		`{"tool_choice":{"type":"allowed_tools","mode":"auto"}}`,
		`{"tool_choice":{"type":"allowed_tools","mode":"auto","tools":null}}`,
		`{"tool_choice":{"type":"allowed_tools","mode":"auto","tools":{}}}`,
		`{"tool_choice":{"type":"allowed_tools","mode":"auto","tools":["web_search"]}}`,
		`{"tool_choice":{"type":"allowed_tools","allowed_tools":{"mode":"auto","tools":null}}}`,
	} {
		out, events, err := Request([]byte(body), policy)
		if err != ErrPayload || out != nil || len(events) != 0 {
			t.Errorf("%s: got %s, %v, %v, want ErrPayload", body, out, events, err)
		}
	}
}
