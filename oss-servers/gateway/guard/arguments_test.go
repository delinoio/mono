// SPDX-License-Identifier: Apache-2.0

package guard

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"
)

// argumentForms returns payloads that carry the same tool call arguments in the
// encodings that the gateway accepts.
func argumentForms(t *testing.T, arguments string) map[string]string {
	t.Helper()
	quoted, err := json.Marshal(arguments)
	if err != nil {
		t.Fatal(err)
	}
	q, a := string(quoted), arguments
	half := len(arguments) / 2
	stream := func(shape func(string) any) string {
		return string(frames(t, shape, arguments[:half], arguments[half:]))
	}
	return map[string]string{
		"chat":              `{"choices":[{"message":{"tool_calls":[{"function":{"name":"send","arguments":` + q + `}}]}}]}`,
		"chat history":      `{"messages":[{"role":"assistant","tool_calls":[{"id":"c","type":"function","function":{"name":"send","arguments":` + q + `}}]}]}`,
		"chat object":       `{"choices":[{"message":{"tool_calls":[{"function":{"name":"send","arguments":` + a + `}}]}}]}`,
		"responses":         `{"output":[{"type":"function_call","name":"send","arguments":` + q + `}]}`,
		"responses action":  `{"output":[{"type":"computer_call","action":` + a + `}]}`,
		"anthropic":         `{"content":[{"type":"tool_use","id":"t","name":"send","input":` + a + `}]}`,
		"anthropic history": `{"messages":[{"role":"assistant","content":[{"type":"tool_use","id":"t","name":"send","input":` + a + `}]}]}`,
		"anthropic server":  `{"content":[{"type":"server_tool_use","id":"t","name":"send","input":` + a + `}]}`,
		"anthropic mcp":     `{"content":[{"type":"mcp_tool_use","id":"t","name":"send","input":` + a + `}]}`,
		"gemini":            `{"candidates":[{"content":{"parts":[{"functionCall":{"name":"send","args":` + a + `}}]}}]}`,
		"gemini snake case": `{"contents":[{"role":"model","parts":[{"function_call":{"name":"send","args":` + a + `}}]}]}`,
		"gemini stream":     `data: {"candidates":[{"content":{"parts":[{"functionCall":{"name":"send","args":` + a + `}}]}}]}` + "\n\n",
		"gemini tool call":  `{"candidates":[{"content":{"parts":[{"toolCall":{"toolType":"URL_CONTEXT","args":` + a + `}}]}}]}`,
		"chat stream": stream(func(s string) any {
			return map[string]any{"choices": []any{map[string]any{"delta": map[string]any{"tool_calls": []any{map[string]any{"index": 0, "function": map[string]any{"arguments": s}}}}}}}
		}),
		"responses stream": stream(func(s string) any {
			return map[string]any{"type": "response.function_call_arguments.delta", "output_index": 0, "delta": s}
		}),
		"anthropic stream": `data: {"type":"content_block_start","index":1,"content_block":{"type":"tool_use","id":"t","name":"send","input":{}}}` + "\n\n" + stream(func(s string) any {
			return map[string]any{"type": "content_block_delta", "index": 1, "delta": map[string]any{"type": "input_json_delta", "partial_json": s}}
		}),
	}
}

func TestRequestContextPreservesNestedToolArgumentViews(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	large := strings.Repeat("a", jsonReadSize+5)
	arguments := ` { "long" : "` + large + `\u000anested-secret", "id" : 123456 } `
	rules := Policy{Rules: []Rule{{ID: "secret", Pattern: `nested-secret`, Action: Mask}}}
	for form, payload := range argumentForms(t, arguments) {
		if form != "chat history" && form != "anthropic history" && form != "gemini snake case" {
			continue
		}
		want, events, err := Request([]byte(payload), rules)
		if err != nil || !slices.Equal(events, []Event{{Rule: "secret", Outcome: "masked"}}) {
			t.Fatalf("%s: standard inspection events %v, error %v", form, events, err)
		}
		got, gotEvents, err := RequestContext(ctx, []byte(payload), rules)
		if err != nil || !slices.Equal(gotEvents, events) || !slices.Equal(got, want) {
			t.Errorf("%s: cancellable inspection returned %d bytes, want %d, events %v, error %v", form, len(got), len(want), gotEvents, err)
		}
	}
	quoted, err := json.Marshal(arguments)
	if err != nil {
		t.Fatal(err)
	}
	compact := Policy{Rules: []Rule{{ID: "compact", Pattern: `"id":123456`, Action: Block}}}
	if out, events, err := RequestContext(ctx, []byte(`{"arguments":`+string(quoted)+`}`), compact); !errors.Is(err, ErrBlocked) || out != nil || len(events) != 1 {
		t.Errorf("compact view returned %d bytes, events %v, error %v", len(out), events, err)
	}
}

// releasedArguments joins the arguments of every form that payload carries.
func releasedArguments(t *testing.T, payload []byte) any {
	t.Helper()
	var documents []any
	var encoded strings.Builder
	var visit func(string, any)
	visit = func(key string, v any) {
		switch value := v.(type) {
		case map[string]any:
			if key == "input" && len(value) == 0 {
				return // The empty input of an Anthropic block start.
			}
			if key == "input" || key == "args" || key == "action" || key == "arguments" {
				documents = append(documents, value)
				return
			}
			for k, child := range value {
				visit(k, child)
			}
		case []any:
			for _, child := range value {
				visit(key, child)
			}
		case string:
			if key == "arguments" || key == "partial_json" || key == "delta" {
				encoded.WriteString(value)
			}
		}
	}
	for line := range strings.SplitSeq(string(payload), "\n") {
		if line = strings.TrimPrefix(line, "data: "); line != "" {
			v, err := decode([]byte(line))
			if err != nil {
				t.Fatal(line, err)
			}
			visit("", v)
		}
	}
	if encoded.Len() > 0 {
		v, err := decode([]byte(encoded.String()))
		if err != nil {
			t.Fatal(encoded.String(), err)
		}
		documents = append(documents, v)
	}
	if len(documents) != 1 {
		t.Fatalf("%s carries %d arguments", payload, len(documents))
	}
	return documents[0]
}

func TestToolArgumentFormsGetEqualDecisions(t *testing.T) {
	mask := func(pattern string) Policy {
		return Policy{Rules: []Rule{{ID: "rule", Pattern: pattern, Action: Mask}}}
	}
	deny := func(pattern string) Policy {
		return Policy{Rules: []Rule{{ID: "rule", Pattern: pattern, Action: Block}}}
	}
	markers := Policy{Rules: []Rule{email.Rules[0], {ID: "marker", Pattern: "REDACTED", Action: Mask}}}
	for _, test := range []struct {
		name      string
		policy    Policy
		arguments string
		outcome   string // Empty when no rule matches.
		released  string // The released arguments when they are masked.
	}{
		{"blocked key", deny("^account$"), `{"account":"x"}`, "blocked", ""},
		{"blocked number", deny("^123456$"), `{"account":123456}`, "blocked", ""},
		{"blocked literal", deny("^true$"), `{"force":true}`, "blocked", ""},
		{"blocked value", deny("^restricted$"), `{"q":["restricted"]}`, "blocked", ""},
		{"blocked unescaped value", deny("say \"hi\"\n"), `{"q":"say \"hi\"\n"}`, "blocked", ""},
		{"blocked pair", deny(`"account":123456`), `{"account":123456}`, "blocked", ""},
		{"masked number", mask("123456"), `{"account":123456}`, "blocked", ""},
		{"masked number part", mask("345"), `{"account":123456}`, "blocked", ""},
		{"masked literal", mask("^null$"), `{"account":null}`, "blocked", ""},
		{"masked pair", mask(`account":`), `{"account":"x","b":"y"}`, "blocked", ""},
		{"masked value", mask("^secret$"), `{"q":"secret","n":9007199254740993}`, "masked", `{"q":"[REDACTED]","n":9007199254740993}`},
		{"masked key", email, `{"x@example.com":1.50}`, "masked", `{"[REDACTED]":1.50}`},
		{"colliding keys", email, `{"x@example.com":1,"y@example.com":2}`, "blocked", ""},
		{"masked identifier", email, `{"id":"x@example.com","user_id":"y@example.com"}`, "masked", `{"id":"[REDACTED]","user_id":"[REDACTED]"}`},
		{"escaped value", mask("b\nc"), `{"q":"a\"b\ncd\\e"}`, "masked", `{"q":"a\"[REDACTED]d\\e"}`},
		{"inserted markers", markers, `{"to":"x@example.com"}`, "masked", `{"to":"[REDACTED]"}`},
		{"no match", deny("^123$"), `{"account":123456,"a":{"b":[false]}}`, "", ""},
	} {
		for form, payload := range argumentForms(t, test.arguments) {
			t.Run(test.name+"/"+form, func(t *testing.T) {
				out, events, err := Response([]byte(payload), test.policy)
				switch test.outcome {
				case "blocked":
					if !errors.Is(err, ErrBlocked) || out != nil || !slices.Equal(events, []Event{{Rule: test.policy.Rules[0].ID, Outcome: "blocked"}}) {
						t.Fatalf("%s => %s %v %v", payload, out, events, err)
					}
				case "masked":
					want, decodeErr := decode([]byte(test.released))
					if err != nil || decodeErr != nil || len(events) != 1 || events[0].Outcome != "masked" {
						t.Fatalf("%s => %s %v %v", payload, out, events, err)
					}
					if got := releasedArguments(t, out); !reflect.DeepEqual(got, want) {
						t.Fatalf("%s => %s", payload, out)
					}
				default:
					if err != nil || len(events) != 0 || string(out) != payload {
						t.Fatalf("%s => %s %v %v", payload, out, events, err)
					}
				}
			})
		}
	}
}

// A pattern over compact JSON must not depend on the spacing of a document.
func TestSpacedToolArgumentsMatchLikeValues(t *testing.T) {
	arguments := "{ \"account\" : 123456 ,\n \"to\" : \"x@example.com\" }"
	quoted, _ := json.Marshal(arguments)
	payload := []byte(`{"output":[{"type":"function_call","name":"send","arguments":` + string(quoted) + `}]}`)
	pair := Policy{Rules: []Rule{{ID: "rule", Pattern: `"account":123456`, Action: Block}}}
	if out, _, err := Response(payload, pair); !errors.Is(err, ErrBlocked) || out != nil {
		t.Fatal(out, err)
	}
	// A mask over the compact form hides the same text of the document.
	across := Policy{Rules: []Rule{{ID: "rule", Pattern: `example\.com"}`, Action: Mask}}}
	if out, _, err := Response(payload, across); !errors.Is(err, ErrBlocked) || out != nil {
		t.Fatal(out, err)
	}
	out, _, err := Response(payload, email)
	want, _ := json.Marshal(strings.Replace(arguments, "x@example.com", "[REDACTED]", 1))
	if err != nil || !strings.Contains(string(out), string(want)) {
		t.Fatalf("%s %v", out, err)
	}
}

func TestAnthropicEmptyToolInput(t *testing.T) {
	empty := Policy{Rules: []Rule{{ID: "rule", Pattern: `^\{\}$`, Action: Block}}}
	start := `data: {"type":"content_block_start","index":0,"content_block":{"type":"tool_use","id":"t","name":"send","input":{}}}` + "\n\n"
	delta := `data: {"type":"content_block_delta","index":0,"delta":{"type":"input_json_delta","partial_json":"{\"a\":1}"}}` + "\n\n"
	if out, events, err := Response([]byte(start+delta), empty); err != nil || len(events) != 0 || string(out) != start+delta {
		t.Fatalf("%s %v %v", out, events, err)
	}
	// Without fragments the empty input is the arguments of the call.
	for _, payload := range []string{start, `{"content":[{"type":"tool_use","id":"t","name":"send","input":{}}]}`} {
		if out, _, err := Response([]byte(payload), empty); !errors.Is(err, ErrBlocked) || out != nil {
			t.Fatal(payload, out, err)
		}
	}
}

// Schemas and other application data are not arguments, so their identifiers
// stay protected.
func TestOnlyToolArgumentsAreDocuments(t *testing.T) {
	out, events, err := Request([]byte(`{"tools":[{"name":"send","input_schema":{"type":"object","properties":{"args":{"type":"string"}}}}]}`), Policy{Rules: []Rule{{ID: "rule", Pattern: "string", Action: Mask}}})
	if !errors.Is(err, ErrBlocked) || out != nil || !slices.Equal(events, []Event{{Rule: "rule", Outcome: "blocked"}}) {
		t.Fatal(out, events, err)
	}
	// A tool policy without content rules leaves arguments unread.
	payload := `{"content":[{"type":"tool_use","id":"t","name":"send","input":{"tools":[{"name":"erase"}]}}]}`
	if out, _, err := Response([]byte(payload), denied); err != nil || string(out) != payload {
		t.Fatal(out, err)
	}
}
