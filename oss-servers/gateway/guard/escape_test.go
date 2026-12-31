// SPDX-License-Identifier: Apache-2.0

package guard

import (
	"bytes"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
)

// frames builds an SSE stream that carries each fragment in one event.
func frames(t *testing.T, shape func(string) any, fragments ...string) []byte {
	t.Helper()
	var out strings.Builder
	for _, fragment := range fragments {
		b, err := json.Marshal(shape(fragment))
		if err != nil {
			t.Fatal(err)
		}
		out.WriteString("data: " + string(b) + "\n\n")
	}
	return []byte(out.String())
}

func TestEscapedToolArguments(t *testing.T) {
	t.Parallel()
	name := Policy{Rules: []Rule{{ID: "name", Pattern: "홍길동", Action: Block}}}
	link := Policy{Rules: []Rule{{ID: "link", Pattern: "https://internal", Action: Block}}}
	payloads := func(arguments string) [][]byte {
		quoted, err := json.Marshal(arguments)
		if err != nil {
			t.Fatal(err)
		}
		a := string(quoted)
		half := len(arguments) / 2
		return [][]byte{
			[]byte(`{"choices":[{"message":{"tool_calls":[{"function":{"name":"send","arguments":` + a + `}}]}}]}`),
			[]byte(`{"output":[{"type":"function_call","name":"send","arguments":` + a + `}]}`),
			[]byte(`{"messages":[{"role":"assistant","tool_calls":[{"id":"c","type":"function","function":{"name":"send","arguments":` + a + `}}]}]}`),
			[]byte(`{"input":[{"type":"function_call","name":"send","arguments":` + a + `}]}`),
			frames(t, func(s string) any {
				return map[string]any{"type": "content_block_delta", "index": 1, "delta": map[string]any{"type": "input_json_delta", "partial_json": s}}
			}, arguments[:half], arguments[half:]),
			frames(t, func(s string) any {
				return map[string]any{"type": "response.function_call_arguments.delta", "output_index": 0, "delta": s}
			}, arguments[:half], arguments[half:]),
			frames(t, func(s string) any {
				return map[string]any{"choices": []any{map[string]any{"delta": map[string]any{"tool_calls": []any{map[string]any{"index": 0, "function": map[string]any{"arguments": s}}}}}}}
			}, arguments[:half], arguments[half:]),
		}
	}
	for _, arguments := range []string{
		`{"to":"x\u0040example.com"}`,
		`{"to":"\u0078\u0040\u0065xample.com"}`,
		`{"x\u0040example.com":1}`,
	} {
		for _, raw := range payloads(arguments) {
			out, events, err := Response(raw, email)
			if err != nil || !slices.Equal(events, []Event{{Rule: "email", Outcome: "masked"}}) {
				t.Fatalf("%s => %s %v %v", raw, out, events, err)
			}
			if bytes.Contains(out, []byte("example.com")) || !bytes.Contains(out, []byte("[REDACTED]")) {
				t.Fatalf("%s => %s", raw, out)
			}
		}
	}
	for _, tc := range []struct {
		policy    Policy
		arguments string
	}{
		{name, `{"to":"\ud64d\uae38\ub3d9"}`},
		{name, `{"to":"\uD64D\uAE38\uB3D9"}`},
		{link, `{"url":"https:\/\/internal"}`},
		// The mask leaves duplicate keys, which the decoder refuses.
		{email, `{"a":1,"a":"x\u0040example.com"}`},
	} {
		for _, raw := range payloads(tc.arguments) {
			out, events, err := Response(raw, tc.policy)
			if !errors.Is(err, ErrBlocked) || out != nil || len(events) != 1 || events[0] != (Event{Rule: tc.policy.Rules[0].ID, Outcome: "blocked"}) {
				t.Fatalf("%s => %s %v %v", raw, out, events, err)
			}
		}
	}
	// Unmatched arguments keep their original spelling.
	for _, arguments := range []string{
		`{"to":"\uc548\ub155","q":"\" \\u0040 \u0022 \u005c \n \u000a \ud800","url":"https:\/\/public"}`,
		`x\u0040example.com is not a JSON document`,
	} {
		for _, raw := range payloads(arguments) {
			out, events, err := Response(raw, email, name, link)
			if err != nil || len(events) != 0 || !bytes.Equal(out, raw) {
				t.Fatalf("%s => %s %v %v", raw, out, events, err)
			}
		}
	}
}

// Masking rewrites the document in one spelling, which must still decode to the
// same values outside the masked text.
func TestMaskedToolArgumentsKeepOtherValues(t *testing.T) {
	t.Parallel()
	arguments := `{"to":"x\u0040example.com","q":"\" \\u0040 \u0022 \u005c \u000a \u001b \ud83d\ude00"}`
	quoted, err := json.Marshal(arguments)
	if err != nil {
		t.Fatal(err)
	}
	out, _, err := Response([]byte(`{"output":[{"type":"function_call","name":"send","arguments":`+string(quoted)+`}]}`), email)
	if err != nil {
		t.Fatal(err)
	}
	var response struct{ Output []struct{ Arguments string } }
	if err := json.Unmarshal(out, &response); err != nil {
		t.Fatal(err)
	}
	var got map[string]string
	if err := json.Unmarshal([]byte(response.Output[0].Arguments), &got); err != nil {
		t.Fatal(err)
	}
	if got["to"] != "[REDACTED]" || got["q"] != "\" \\u0040 \" \\ \n \x1b 😀" {
		t.Fatalf("%q", got)
	}
}
