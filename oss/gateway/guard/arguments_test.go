// SPDX-License-Identifier: Apache-2.0

package guard

import (
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
)

// argumentPayloads returns one argument document in every accepted encoding.
func argumentPayloads(document string) []string {
	quoted, _ := json.Marshal(document)
	return []string{
		`{"content":[{"type":"tool_use","name":"run","input":` + document + `}]}`,
		`{"content":[{"type":"server_tool_use","name":"run","input":` + document + `}]}`,
		`{"content":[{"type":"mcp_tool_use","name":"run","input":` + document + `}]}`,
		`{"candidates":[{"content":{"parts":[{"functionCall":{"name":"run","args":` + document + `}}]}}]}`,
		`{"contents":[{"parts":[{"function_call":{"name":"run","args":` + document + `}}]}]}`,
		`{"choices":[{"message":{"tool_calls":[{"function":{"name":"run","arguments":` + document + `}}]}}]}`,
		`{"choices":[{"message":{"tool_calls":[{"function":{"name":"run","arguments":` + string(quoted) + `}}]}}]}`,
		`{"output":[{"type":"function_call","name":"run","arguments":` + string(quoted) + `}]}`,
		`data: {"choices":[{"delta":{"tool_calls":[{"index":0,"function":{"name":"run","arguments":` + string(quoted) + `}}]}}]}` + "\n\n",
		`data: {"type":"content_block_delta","index":1,"delta":{"type":"input_json_delta","partial_json":` + string(quoted) + `}}` + "\n\n",
	}
}

// decodedArguments finds the argument document of a filtered payload.
func decodedArguments(t *testing.T, payload []byte) string {
	t.Helper()
	text := strings.TrimSpace(strings.TrimPrefix(string(payload), "data: "))
	var find func(any) (any, bool)
	find = func(v any) (any, bool) {
		switch x := v.(type) {
		case map[string]any:
			for _, key := range []string{"input", "args", "arguments", "partial_json"} {
				if value, ok := x[key]; ok {
					if s, ok := value.(string); ok {
						var decoded any
						if err := json.Unmarshal([]byte(s), &decoded); err != nil {
							t.Fatal(s, err)
						}
						return decoded, true
					}
					return value, true
				}
			}
			for _, child := range x {
				if value, ok := find(child); ok {
					return value, true
				}
			}
		case []any:
			for _, child := range x {
				if value, ok := find(child); ok {
					return value, true
				}
			}
		}
		return nil, false
	}
	var v any
	if err := json.Unmarshal([]byte(text), &v); err != nil {
		t.Fatal(text, err)
	}
	value, ok := find(v)
	if !ok {
		t.Fatal("no arguments", text)
	}
	out, _ := json.Marshal(value)
	return string(out)
}

func TestArgumentEncodingsGetOneDecision(t *testing.T) {
	mask := func(pattern string) Policy {
		return Policy{Rules: []Rule{{ID: "rule", Pattern: pattern, Action: Mask}}}
	}
	deny := func(pattern string) Policy {
		return Policy{Rules: []Rule{{ID: "rule", Pattern: pattern, Action: Block}}}
	}
	for _, tc := range []struct {
		document string
		policy   Policy
		want     string // Empty means that the call is blocked.
	}{
		{`{"restricted":1}`, deny("restricted"), ""},
		{`{"a":[{"restricted":"x"}]}`, deny("^restricted$"), ""},
		{`{"a":123456}`, deny("^123456$"), ""},
		{`{"a":123456}`, mask("123456"), ""},
		{`{"a":[1,123456]}`, mask("^123456$"), ""},
		{`{"a":true}`, mask("^true$"), ""},
		{`{"secret":"x"}`, mask("secret"), ""},
		{`{"user_id":"abc123"}`, mask("abc123"), ""},
		{`{"a":{"name":"abc123"}}`, mask("abc123"), ""},
		{`{"a":"restric\u0074ed"}`, deny("restricted"), ""},
		{`{"a":"restric\u0074ed"}`, mask("restricted"), `{"a":"[REDACTED]"}`},
		{`{"a":"123456"}`, mask("^123456$"), `{"a":"[REDACTED]"}`},
		{`{"a":"line\nbob@example.com <b>","n":9007199254740993}`, mask(`[\w.]+@[\w.]+\.[a-z]+`), `{"a":"line\n[REDACTED] \u003cb\u003e","n":9007199254740992}`},
	} {
		for _, payload := range argumentPayloads(tc.document) {
			out, events, err := Response([]byte(payload), tc.policy)
			if tc.want == "" {
				if !errors.Is(err, ErrBlocked) || out != nil || !slices.Equal(events, []Event{{Rule: "rule", Outcome: "blocked"}}) {
					t.Fatalf("%s => %s %v %v", payload, out, events, err)
				}
				continue
			}
			if err != nil || !slices.Equal(events, []Event{{Rule: "rule", Outcome: "masked"}}) {
				t.Fatalf("%s => %v %v", payload, events, err)
			}
			if got := decodedArguments(t, out); got != tc.want {
				t.Fatalf("%s => %s", payload, got)
			}
			if strings.Contains(tc.document, "9007199254740993") && !strings.Contains(string(out), "9007199254740993") {
				t.Fatalf("number changed: %s", out)
			}
		}
	}
}

func TestUnmatchedArgumentsStayUnchanged(t *testing.T) {
	for _, payload := range argumentPayloads(`{"b":1,"a":"ok","c":[null,false,1.50]}`) {
		out, events, err := Response([]byte(payload), block, email)
		if err != nil || len(events) != 0 || string(out) != payload {
			t.Fatalf("%s => %s %v %v", payload, out, events, err)
		}
	}
	// Encoded arguments cannot hide a repeated key from the rules.
	body := `{"output":[{"type":"function_call","name":"run","arguments":"{\"a\":\"restric\\u0074ed\",\"a\":1}"}]}`
	if out, _, err := Response([]byte(body), block); !errors.Is(err, ErrPayload) || out != nil {
		t.Fatal(out, err)
	}
	// Data that only looks like arguments keeps the field rules.
	body = `{"input":[{"type":"message","content":"restricted"}]}`
	if _, _, err := Request([]byte(body), block); !errors.Is(err, ErrBlocked) {
		t.Fatal(err)
	}
}
