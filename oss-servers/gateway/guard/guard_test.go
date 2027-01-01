// SPDX-License-Identifier: Apache-2.0

package guard

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
)

var email = Policy{Rules: []Rule{{ID: "email", Pattern: `[\w.]+@[\w.]+\.[a-z]+`, Action: Mask}}}
var block = Policy{Rules: []Rule{{ID: "secret", Pattern: "restricted", Action: Block}}}
var denied = Policy{DenyNames: []string{"erase"}}

func TestRequestInspectionCancellation(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	g, err := compile([]Policy{block})
	if err != nil {
		t.Fatal(err)
	}
	g.ctx = ctx
	views := func(yield func(view) bool) {
		if yield(view{text: "hello"}) {
			cancel()
			yield(view{text: "restricted"})
		}
	}
	if _, _, err := g.redact("hello", false, views); !errors.Is(err, context.Canceled) || len(g.events) != 0 {
		t.Fatalf("inspection after cancellation returned %v with events %v", err, g.events)
	}
	if body, events, err := RequestContext(ctx, []byte(`{"input":"hello"}`), block); body != nil || len(events) != 0 || !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled request returned %q, %v, %v", body, events, err)
	}
}

func TestValidation(t *testing.T) {
	t.Parallel()
	for _, p := range []Policy{
		{Rules: []Rule{{"id", "(", Mask}}},
		{Rules: []Rule{{"id", "", Block}}},
		{Rules: []Rule{{"id", "word", "log"}}},
		{Rules: []Rule{{"id", "word", Mask}, {"id", "id", Block}}},
		{DenyNames: []string{"not an identifier"}},
	} {
		if !errors.Is(p.Validate(), ErrInvalid) {
			t.Fatal("accepted invalid policy")
		}
		got, _, err := Request([]byte("{}"), p)
		if !errors.Is(err, ErrInvalid) || got != nil {
			t.Fatal("failed open")
		}
	}
}

func TestPrivacy(t *testing.T) {
	t.Parallel()
	b := []byte(`{"messages":[{"content":[{"text":"mail x@example.com"}]}],"input":["x@example.com"],"seed":9007199254740993,"tools":[]}`)
	output, events, err := Request(b, email)
	if err != nil || bytes.Count(output, []byte("[REDACTED]")) != 2 || !bytes.Contains(output, []byte("9007199254740993")) || !bytes.Contains(output, []byte(`"tools":[]`)) {
		t.Fatalf("masking %s %v", output, err)
	}
	if len(events) != 1 || events[0] != (Event{Rule: "email", Outcome: "masked"}) {
		t.Fatal(events)
	}
	got, events, err := Request([]byte(`{"prompt":"restricted@example.com"}`), email, block)
	if got != nil || err != ErrBlocked || len(events) != 1 || events[0] != (Event{Rule: "secret", Outcome: "blocked"}) {
		t.Fatal(events, err)
	}
	got, events, err = Response([]byte(`{"output":[{"type":"function_call","name":"restricted","arguments":"sensitive"}]}`), Policy{AllowNames: []string{}}, block)
	if got != nil || err != ErrBlocked || len(events) != 1 || events[0].Tool != "" {
		t.Fatal(events, err)
	}
}

func TestNativeToolChecks(t *testing.T) {
	t.Parallel()
	for _, payload := range []string{
		`{"tools":[{"type":"function","function":{"name":"erase"}}]}`,
		`{"functions":[{"name":"erase"}]}`,
		`{"tool_choice":{"type":"tool","name":"erase"}}`,
		`{"tools":[{"functionDeclarations":[{"name":"erase"}]}]}`,
		`{"generateContentRequest":{"model":"models/code","tools":[{"functionDeclarations":[{"name":"erase"}]}]}}`,
		`{"generateContentRequest":{"contents":[{"parts":[{"functionCall":{"name":"erase","args":{}}}]}]}}`,
		`{"choices":[{"message":{"tool_calls":[{"function":{"name":"erase","arguments":"hidden"}}]}}]}`,
		`{"output":[{"type":"function_call","name":"erase","arguments":"hidden"}]}`,
		`{"content":[{"type":"tool_use","name":"erase","input":{"password":"hidden"}}]}`,
		`{"choices":[{"message":{"function_call":{"name":"erase"}}}]}`,
		`{"candidates":[{"content":{"parts":[{"functionCall":{"name":"erase","args":{}}}]}}]}`,
		`{"item":{"type":"custom_tool_call","name":"erase"}}`,
		`{"item":{"type":"mcp_call","name":"erase"}}`,
	} {
		out, events, err := Response([]byte(payload), Policy{AllowNames: []string{"erase"}}, denied)
		if err != ErrBlocked || out != nil || len(events) != 1 || events[0] != (Event{Rule: "tool.deny_name", Tool: "erase", Outcome: "blocked"}) {
			t.Fatalf("%s => %v %v", payload, events, err)
		}
	}
	for _, payload := range []string{`{"tools":[{"googleSearch":{}}]}`, `{"tools":[{"type":"web_search"}]}`, `{"item":{"type":"web_search_call"}}`} {
		out, events, err := Response([]byte(payload), Policy{AllowTypes: []string{"function"}})
		if err != ErrBlocked || out != nil || len(events) != 1 || events[0].Rule != "tool.allow_type" {
			t.Fatal(payload, events, err)
		}
	}
	good := []byte(`{"tools":[{"type":"function","function":{"name":"read"}}]}`)
	if out, _, err := Request(good, denied, Policy{AllowNames: []string{"read"}}); err != nil || !bytes.Equal(out, good) {
		t.Fatal(err)
	}
	if out, _, err := Request(good, Policy{AllowNames: []string{}}); err != ErrBlocked || out != nil {
		t.Fatal(err)
	}
}

func TestChatWebSearchOption(t *testing.T) {
	t.Parallel()
	for _, value := range []string{`{}`, `{"search_context_size":"low"}`} {
		body := []byte(`{"messages":[{"role":"user","content":"hello"}],"web_search_options":` + value + `}`)
		for rule, policy := range map[string]Policy{
			"tool.deny_name":  {DenyNames: []string{"web_search"}},
			"tool.deny_type":  {DenyTypes: []string{"web_search"}},
			"tool.allow_name": {AllowNames: []string{}},
			"tool.allow_type": {AllowTypes: []string{"function"}},
		} {
			out, events, err := Request(body, policy)
			if err != ErrBlocked || out != nil || len(events) != 1 || events[0] != (Event{Rule: rule, Tool: "web_search", Outcome: "blocked"}) {
				t.Fatalf("%s %s => %v %v", rule, value, events, err)
			}
		}
		allowed := Policy{AllowNames: []string{"web_search"}, AllowTypes: []string{"web_search"}}
		if out, events, err := Request(body, allowed); err != nil || len(events) != 0 || !bytes.Equal(out, body) {
			t.Fatal(value, events, err)
		}
	}
	// A request that does not enable web search stays unaffected.
	for _, payload := range []string{
		`{"messages":[{"role":"user","content":"web_search_options"}],"temperature":0}`,
		`{"messages":[{"role":"user","content":"hello"}],"web_search_options":null}`,
	} {
		if out, events, err := Request([]byte(payload), Policy{AllowNames: []string{}}); err != nil || len(events) != 0 || string(out) != payload {
			t.Fatal(payload, events, err)
		}
	}
}

func TestMalformedProtectedPayload(t *testing.T) {
	t.Parallel()
	for _, raw := range []string{
		`{"tools":[{"name":"erase","name":"ok"}]}`,
		`{"tools":[{"name":"erase"}],"\u0074ools":[]}`,
		`{"tools":[{"type":"function"}]}`,
		`{"tools":1}`,
		`{}{}`,
		`{"name":"no}`,
		strings.Repeat("[", 150) + strings.Repeat("]", 150),
		"data: not-json\n\n",
	} {
		got, _, err := Response([]byte(raw), denied)
		if err != ErrPayload || got != nil {
			t.Fatal(raw, err)
		}
	}
}

func TestFragmentedCall(t *testing.T) {
	t.Parallel()
	frames := []string{
		": keepalive\r\n\r\n",
		`data: {"choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"type":"function","function":{"name":"er","arguments":"{"}},{"index":1,"function":{"name":"read"}}]}}]}` + "\r\n\r\n",
		`data: {"choices":[{"index":1,"delta":{"tool_calls":[{"index":0,"function":{"name":"other"}}]}}]}` + "\r\n\r\n",
		`data: {"choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"function":{"name":"ase"}}]}}]}` + "\r\n\r\n",
		`data: {"choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"function":{"arguments":"}"}}]}}]}` + "\r\n\r\n",
		"data: [DONE]\r\n\r\n",
	}
	s := NewStream(denied)
	for _, frame := range frames {
		out, _, err := s.Push([]byte(frame))
		if out != nil || err != nil {
			t.Fatal("premature release", err)
		}
	}
	out, events, err := s.Finish()
	if out != nil || err != ErrBlocked || len(events) != 1 || events[0].Tool != "erase" {
		t.Fatal(events, err)
	}
	if out, _, err = s.Finish(); err == nil || out != nil {
		t.Fatal("stream reused")
	}
	raw := []byte(strings.Join(frames, ""))
	out, _, err = Response(raw, Policy{AllowNames: []string{"read", "erase", "other"}})
	if err != nil || !bytes.Equal(raw, out) {
		t.Fatal("allowed stream changed", err)
	}
}

func TestGuardedEventStreamFraming(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name   string
		frames []string
		err    error
	}{
		{"single-line JSON", []string{"{\"candidates\":[]}\n\n"}, ErrPayload},
		{"multi-line JSON", []string{"{\n", "  \"candidates\": []\n", "}\n\n"}, ErrPayload},
		{"unknown field without data", []string{": keepalive\n\n", "extension: value\n\n"}, ErrPayload},
		{"metadata only", []string{"\uFEFF: keepalive\r\n\r\n", "event: update\r\nid: 1\r\nretry: 1000\r\n\r\n"}, nil},
		{"data and metadata", []string{": keepalive\n\n", "event: update\ndata: {}\n\n", "data: [DONE]\n\n"}, nil},
		{"terminal data and unknown fields", []string{"extension: first\n\n", "data: [DONE]\n\n", "extension: last\n\n"}, nil},
		{"empty data and unknown field", []string{"extension: value\n\ndata\n\n"}, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			stream := NewStream(denied)
			for _, frame := range tc.frames {
				if out, _, err := stream.Push([]byte(frame)); out != nil || err != nil {
					t.Fatalf("Push released %q with error %v", out, err)
				}
			}
			out, _, err := stream.Finish()
			if tc.err != nil {
				if out != nil || err != tc.err {
					t.Fatalf("Finish returned %q with error %v, want nil and %v", out, err, tc.err)
				}
				return
			}
			if want := strings.Join(tc.frames, ""); err != nil || string(out) != want {
				t.Fatalf("Finish returned %q with error %v, want %q", out, err, want)
			}
		})
	}
}

func TestStreamingContent(t *testing.T) {
	t.Parallel()
	for _, fragments := range [][2]string{
		{`{"choices":[{"delta":{"content":"restric"}}]}`, `{"choices":[{"delta":{"content":"ted"}}]}`},
		{`{"type":"content_block_delta","delta":{"text":"restric"}}`, `{"type":"content_block_delta","delta":{"text":"ted"}}`},
		{`{"type":"response.output_text.delta","delta":"restric"}`, `{"type":"response.output_text.delta","delta":"ted"}`},
		{`{"candidates":[{"content":{"parts":[{"text":"restric"}]}}]}`, `{"candidates":[{"content":{"parts":[{"text":"ted"}]}}]}`},
	} {
		raw := "data: " + fragments[0] + "\n\ndata: " + fragments[1] + "\n\n"
		got, events, err := Response([]byte(raw), block)
		if err != ErrBlocked || got != nil || len(events) != 1 || events[0].Rule != "secret" {
			t.Fatal(events, err)
		}
	}
	raw := `event: response.output_text.delta
data: {"delta":"x@",
data: "type":"response.output_text.delta"}

event: response.output_text.delta
data: {"type":"response.output_text.delta","delta":"example.com"}

data: [DONE]

`
	out, events, err := Response([]byte(raw), email)
	if err != nil || len(events) != 1 || bytes.Contains(out, []byte("example.com")) || !bytes.Contains(out, []byte("[REDACTED]")) || !bytes.HasSuffix(out, []byte("data: [DONE]\n\n")) {
		t.Fatalf("%s %v %v", out, events, err)
	}
	for _, line := range strings.Split(string(out), "\n") {
		if strings.HasPrefix(line, "data: {") && !json.Valid([]byte(line[6:])) {
			t.Fatal(line)
		}
	}
}

func TestPassThroughAndBound(t *testing.T) {
	t.Parallel()
	raw := []byte("data: test\n\n")
	s := NewStream(Policy{})
	if out, _, err := s.Push(raw); err != nil || !bytes.Equal(out, raw) {
		t.Fatal(err)
	}
	if out, _, err := s.Finish(); out != nil || err != nil {
		t.Fatal(err)
	}
	s = NewStream(denied)
	if out, _, err := s.Push(make([]byte, MaxStreamBytes+1)); out != nil || err != ErrPayload {
		t.Fatal(err)
	}
	if out, _, err := s.Finish(); out != nil || err != ErrPayload {
		t.Fatal(err)
	}
}

func TestPolicyIntersectionAndUTF8(t *testing.T) {
	t.Parallel()
	name := Policy{Rules: []Rule{{"user", "alex", Mask}}}
	body := []byte(`"안녕하세요 alex@example.com"`)
	want := `"안녕하세요 [REDACTED]"`
	for _, policies := range [][]Policy{{name, email}, {email, name}} {
		out, events, err := Request(body, policies...)
		if err != nil || len(events) != 2 || string(out) != want {
			t.Fatalf("incorrect redaction %s %v %v", out, events, err)
		}
	}
}

func TestNativeStreamDenials(t *testing.T) {
	t.Parallel()
	for _, payload := range []string{
		`{"type":"content_block_start","content_block":{"type":"tool_use","name":"erase","input":{}}}`,
		`{"type":"response.output_item.added","item":{"type":"function_call","name":"erase"}}`,
		`{"candidates":[{"content":{"parts":[{"functionCall":{"name":"erase"}}]}}]}`,
	} {
		stream := "\uFEFFdata: " + payload + "\r\r"
		out, events, err := Response([]byte(stream), denied)
		if err != ErrBlocked || out != nil || len(events) != 1 || events[0].Tool != "erase" {
			t.Fatal(events, err)
		}
	}
}

func TestPreserveNameDeltasOnArgumentRedaction(t *testing.T) {
	t.Parallel()
	raw := `data: {"choices":[{"delta":{"tool_calls":[{"index":0,"function":{"name":"re","arguments":"{\"email\":\"x@"}}]}}]}

data: {"choices":[{"delta":{"tool_calls":[{"index":0,"function":{"name":"ad","arguments":"example.com\"}"}}]}}]}

data: [DONE]

`
	out, events, err := Response([]byte(raw), email, Policy{AllowNames: []string{"read"}})
	if err != nil || len(events) != 1 || bytes.Contains(out, []byte("example.com")) || !bytes.Contains(out, []byte("[REDACTED]")) || !bytes.Contains(out, []byte(`"name":"re"`)) || !bytes.Contains(out, []byte(`"name":"ad"`)) {
		t.Fatalf("%s %v %v", out, events, err)
	}
}

func TestToolPolicyIgnoresInertData(t *testing.T) {
	t.Parallel()
	for _, body := range []string{
		`{"tools":[{"type":"function","function":{"name":"lookup","parameters":{"properties":{"tools":{"type":"string"}}}}}]}`,
		`{"metadata":{"function_call":{"name":"erase"}},"response_format":{"json_schema":{"schema":{"properties":{"tools":{}}}}}}`,
		`{"content":[{"type":"tool_use","name":"lookup","input":{"tools":"inert"}}]}`,
		`{"candidates":[{"content":{"parts":[{"functionCall":{"name":"lookup","args":{"tools":"inert"}}}]}}]}`,
	} {
		if out, _, err := Request([]byte(body), denied); err != nil || string(out) != body {
			t.Fatal(body, err)
		}
	}
	if _, _, err := Request([]byte(`{"metadata":{"tools":"restricted"}}`), denied, block); err != ErrBlocked {
		t.Fatal(err)
	}
	if _, _, err := Request([]byte(`{"input":[{"type":"function_call","name":"erase"}]}`), denied); err != ErrBlocked {
		t.Fatal(err)
	}
}

func TestApplicationJSONKeysAndLiterals(t *testing.T) {
	t.Parallel()
	regions := []struct {
		name, body string
	}{
		{"metadata", `{"metadata":%s}`},
		{"parameters", `{"tools":[{"type":"function","function":{"name":"lookup","parameters":%s}}]}`},
		{"input_schema", `{"tools":[{"name":"lookup","input_schema":%s}]}`},
		{"inputSchema", `{"tools":[{"name":"lookup","inputSchema":%s}]}`},
		{"parametersJsonSchema", `{"tools":[{"functionDeclarations":[{"name":"lookup","parametersJsonSchema":%s}]}]}`},
		{"parameters_json_schema", `{"tools":[{"function_declarations":[{"name":"lookup","parameters_json_schema":%s}]}]}`},
		{"responseSchema", `{"generationConfig":{"responseSchema":%s}}`},
		{"response_schema", `{"generation_config":{"response_schema":%s}}`},
		{"responseJsonSchema", `{"generationConfig":{"responseJsonSchema":%s}}`},
		{"response_json_schema", `{"generation_config":{"response_json_schema":%s}}`},
		{"response_format.json_schema.schema", `{"response_format":{"type":"json_schema","json_schema":{"schema":%s}}}`},
		{"responseFormat.jsonSchema.schema", `{"responseFormat":{"type":"json_schema","jsonSchema":{"schema":%s}}}`},
		{"text.format.schema", `{"text":{"format":{"type":"json_schema","schema":%s}}}`},
		{"output_config.format.schema", `{"output_config":{"format":{"type":"json_schema","schema":%s}}}`},
		{"outputConfig.format.schema", `{"outputConfig":{"format":{"type":"json_schema","schema":%s}}}`},
		{"functionResponse.response", `{"contents":[{"parts":[{"functionResponse":{"name":"lookup","response":%s}}]}]}`},
		{"function_response.response", `{"contents":[{"parts":[{"function_response":{"name":"lookup","response":%s}}]}]}`},
	}
	cases := []struct {
		name, value, pattern string
	}{
		{"decoded key", `{"properties":[{"\u0074ag":"safe"}]}`, `^tag$`},
		{"number spelling", `{"properties":[-12.50E+03]}`, `^-12\.50E\+03$`},
		{"true literal", `{"default":true}`, `^true$`},
		{"false literal", `{"examples":[false]}`, `^false$`},
		{"null literal", `{"default":null}`, `^null$`},
	}
	for _, region := range regions {
		t.Run(region.name, func(t *testing.T) {
			for _, tc := range cases {
				t.Run(tc.name, func(t *testing.T) {
					p := Policy{Rules: []Rule{{ID: "sample", Pattern: tc.pattern, Action: Mask}}}
					out, events, err := Request([]byte(fmt.Sprintf(region.body, tc.value)), p)
					if err != ErrBlocked || out != nil || !slices.Equal(events, []Event{{Rule: "sample", Outcome: "blocked"}}) {
						t.Fatalf("%s %v %v", out, events, err)
					}
				})
			}
		})
	}
}

func TestApplicationJSONDoesNotMatchEnvelope(t *testing.T) {
	t.Parallel()
	p := Policy{Rules: []Rule{{ID: "protocol", Pattern: `^(messages|metadata|response_format|json_schema|schema|format|text|output_config|functionResponse|response|tag|451)$`, Action: Block}}}
	body := `{"messages":[{"role":"user","content":"ping"}],"metadata":{"safe":"ping"},"response_format":{"json_schema":{"schema":{}}},"text":{"format":{"schema":{}}},"output_config":{"format":{"schema":{}}},"contents":[{"parts":[{"functionResponse":{"response":{}}}]}],"other":{"format":{"schema":{"tag":451}},"json_schema":{"schema":{"tag":451}},"schema":{"tag":451},"response":{"tag":451}},"seed":451}`
	out, events, err := Request([]byte(body), p)
	if err != nil || string(out) != body || len(events) != 0 {
		t.Fatalf("%s %v %v", out, events, err)
	}
}

func TestApplicationJSONStringMasking(t *testing.T) {
	t.Parallel()
	out, events, err := Request([]byte(`{"metadata":{"note":"mail x@example.com","labels":["y@example.com"]}}`), email)
	if err != nil || string(out) != `{"metadata":{"labels":["[REDACTED]"],"note":"mail [REDACTED]"}}` || !slices.Equal(events, []Event{{Rule: "email", Outcome: "masked"}}) {
		t.Fatalf("%s %v %v", out, events, err)
	}
}

func TestApplicationJSONOnResponse(t *testing.T) {
	t.Parallel()
	p := Policy{Rules: []Rule{{ID: "sample", Pattern: `^tag$`, Action: Block}}}
	body := `{"type":"response.completed","response":{"metadata":{"tag":"safe"}}}`
	for _, response := range []string{body, "data: " + body + "\n\n"} {
		out, events, err := Response([]byte(response), p)
		if err != ErrBlocked || out != nil || !slices.Equal(events, []Event{{Rule: "sample", Outcome: "blocked"}}) {
			t.Fatalf("%s %v %v", out, events, err)
		}
	}
}

func TestApplicationJSONInsideToolArguments(t *testing.T) {
	t.Parallel()
	p := Policy{Rules: []Rule{{ID: "sample", Pattern: `^tag$`, Action: Mask}}}
	body := `{"contents":[{"parts":[{"functionCall":{"args":{"metadata":{"tag":"safe"}}}}]}]}`
	out, events, err := Request([]byte(body), p)
	if err != nil || string(out) != strings.Replace(body, `"tag"`, `"[REDACTED]"`, 1) || !slices.Equal(events, []Event{{Rule: "sample", Outcome: "masked"}}) {
		t.Fatalf("%s %v %v", out, events, err)
	}
}

func TestMaskPreservesToolArgumentJSON(t *testing.T) {
	t.Parallel()
	account := Policy{Rules: []Rule{{ID: "account", Pattern: "123456", Action: Mask}}}
	blocked := []Event{{Rule: "account", Outcome: "blocked"}}
	for _, raw := range []string{
		// Chat Completions fragments.
		`data: {"choices":[{"delta":{"tool_calls":[{"index":0,"function":{"name":"read","arguments":"{\"account\":123"}}]}}]}

data: {"choices":[{"delta":{"tool_calls":[{"index":0,"function":{"arguments":"456}"}}]}}]}

data: [DONE]

`,
		// Anthropic input_json_delta fragments.
		`data: {"type":"content_block_delta","index":1,"delta":{"type":"input_json_delta","partial_json":"{\"account\":"}}

data: {"type":"content_block_delta","index":1,"delta":{"type":"input_json_delta","partial_json":"123456}"}}

`,
		// Responses function call argument fragments.
		`data: {"type":"response.function_call_arguments.delta","output_index":0,"delta":"{\"account\":12"}

data: {"type":"response.function_call_arguments.delta","output_index":0,"delta":"3456}"}

`,
		// Complete payloads share the object walker with stream done events.
		`{"choices":[{"message":{"tool_calls":[{"function":{"name":"read","arguments":"{\"account\":123456}"}}]}}]}`,
		`{"output":[{"type":"function_call","name":"read","arguments":"{\"account\":123456}"}]}`,
		`data: {"type":"response.function_call_arguments.done","output_index":0,"arguments":"{\"account\":123456}"}

`,
	} {
		out, events, err := Response([]byte(raw), account)
		if err != ErrBlocked || out != nil || !slices.Equal(events, blocked) {
			t.Fatalf("%s => %s %v %v", raw, out, events, err)
		}
	}
	req := `{"messages":[{"role":"assistant","tool_calls":[{"id":"c","type":"function","function":{"name":"read","arguments":"{\"account\":123456}"}}]}]}`
	if out, events, err := Request([]byte(req), account); err != ErrBlocked || out != nil || !slices.Equal(events, blocked) {
		t.Fatal(out, events, err)
	}

	// String values inside arguments are still masked, and the result decodes.
	raw := `data: {"choices":[{"delta":{"tool_calls":[{"index":0,"function":{"name":"read","arguments":"{\"note\":\"id 123"}}]}}]}

data: {"choices":[{"delta":{"tool_calls":[{"index":0,"function":{"arguments":"456\"}"}}]}}]}

`
	out, events, err := Response([]byte(raw), account)
	if err != nil || !slices.Equal(events, []Event{{Rule: "account", Outcome: "masked"}}) {
		t.Fatal(events, err)
	}
	var args strings.Builder
	for _, line := range strings.Split(string(out), "\n") {
		var frame struct {
			Choices []struct {
				Delta struct {
					ToolCalls []struct {
						Function struct{ Arguments string }
					} `json:"tool_calls"`
				}
			}
		}
		if data, ok := strings.CutPrefix(line, "data: "); ok {
			if err := json.Unmarshal([]byte(data), &frame); err != nil {
				t.Fatal(err)
			}
			args.WriteString(frame.Choices[0].Delta.ToolCalls[0].Function.Arguments)
		}
	}
	if args.String() != `{"note":"id [REDACTED]"}` {
		t.Fatal(args.String())
	}

	// Arguments that are not JSON documents keep plain text masking.
	body := `{"output":[{"type":"function_call","name":"read","arguments":"account 123456"}]}`
	if out, _, err := Response([]byte(body), account); err != nil || !bytes.Contains(out, []byte(`"account [REDACTED]"`)) {
		t.Fatalf("%s %v", out, err)
	}
}

func TestMaskChecksStreamedToolArgumentsAssembled(t *testing.T) {
	t.Parallel()
	// The pattern matches single fragments but not the assembled arguments.
	whole := Policy{Rules: []Rule{{ID: "whole", Pattern: "^123$", Action: Mask}}}
	for _, raw := range []string{
		`data: {"choices":[{"delta":{"tool_calls":[{"index":0,"function":{"name":"read","arguments":"{\"note\":\""}}]}}]}

data: {"choices":[{"delta":{"tool_calls":[{"index":0,"function":{"arguments":"123"}}]}}]}

data: {"choices":[{"delta":{"tool_calls":[{"index":0,"function":{"arguments":"456"}}]}}]}

data: {"choices":[{"delta":{"tool_calls":[{"index":0,"function":{"arguments":"\"}"}}]}}]}

`,
		`data: {"type":"content_block_delta","index":1,"delta":{"type":"input_json_delta","partial_json":"{\"account\":"}}

data: {"type":"content_block_delta","index":1,"delta":{"type":"input_json_delta","partial_json":"123"}}

data: {"type":"content_block_delta","index":1,"delta":{"type":"input_json_delta","partial_json":"456"}}

data: {"type":"content_block_delta","index":1,"delta":{"type":"input_json_delta","partial_json":"}"}}

`,
		`data: {"type":"response.function_call_arguments.delta","output_index":0,"delta":"{\"account\":"}

data: {"type":"response.function_call_arguments.delta","output_index":0,"delta":"123"}

data: {"type":"response.function_call_arguments.delta","output_index":0,"delta":"456"}

data: {"type":"response.function_call_arguments.delta","output_index":0,"delta":"}"}

`,
	} {
		out, events, err := Response([]byte(raw), whole)
		if err != nil || len(events) != 0 || string(out) != raw {
			t.Fatalf("%s => %s %v %v", raw, out, events, err)
		}
	}
}

// SDKs group fragments by the numeric value of an index, so every spelling of
// one value must join the same group.
func TestStreamIndexForms(t *testing.T) {
	t.Parallel()
	for _, form := range []string{"1", "1.0", "1e0", "10e-1", "0.0010E+3", "100000000000000000000e-20"} {
		for name, raw := range map[string]string{
			"tool call": `data: {"choices":[{"delta":{"tool_calls":[{"index":1,"function":{"name":"read","arguments":"{\"q\":\"restr"}}]}}]}` + "\n\n" + `data: {"choices":[{"delta":{"tool_calls":[{"index":` + form + `,"function":{"arguments":"icted\"}"}}]}}]}` + "\n\n",
			"choice":    `data: {"choices":[{"index":1,"delta":{"content":"restr"}}]}` + "\n\n" + `data: {"choices":[{"index":` + form + `,"delta":{"content":"icted"}}]}` + "\n\n",
			"output":    `data: {"type":"response.output_text.delta","output_index":1,"delta":"restr"}` + "\n\n" + `data: {"type":"response.output_text.delta","output_index":` + form + `,"delta":"icted"}` + "\n\n",
			"content":   `data: {"type":"response.output_text.delta","content_index":1,"delta":"restr"}` + "\n\n" + `data: {"type":"response.output_text.delta","content_index":` + form + `,"delta":"icted"}` + "\n\n",
			"message":   `data: {"index":1,"delta":{"text":"restr"}}` + "\n\n" + `data: {"index":` + form + `,"delta":{"text":"icted"}}` + "\n\n",
			"candidate": `data: {"candidates":[{"index":1,"content":{"parts":[{"text":"restr"}]}}]}` + "\n\n" + `data: {"candidates":[{"index":` + form + `,"content":{"parts":[{"text":"icted"}]}}]}` + "\n\n",
		} {
			out, _, err := Response([]byte(raw), block)
			if out != nil || !errors.Is(err, ErrBlocked) {
				t.Errorf("%s %s: %s %v", name, form, out, err)
			}
			out, _, err = Response([]byte(raw), Policy{Rules: []Rule{{ID: "none", Pattern: "absent", Action: Block}}})
			if err != nil || string(out) != raw {
				t.Errorf("%s %s changed the stream: %s %v", name, form, out, err)
			}
		}
	}
}

func TestStreamInvalidIndex(t *testing.T) {
	t.Parallel()
	for _, form := range []string{`"1"`, "-1", "1.5", "true", "null", "{}", "1e400", "2147483648", "2147483647.00000001", "1e-99999"} {
		for name, raw := range map[string]string{
			"tool call": `{"choices":[{"delta":{"tool_calls":[{"index":` + form + `,"function":{"arguments":"{}"}}]}}]}`,
			"choice":    `{"choices":[{"index":` + form + `,"delta":{"content":"a"}}]}`,
			"output":    `{"type":"response.output_text.delta","output_index":` + form + `,"delta":"a"}`,
			"content":   `{"type":"response.output_text.delta","content_index":` + form + `,"delta":"a"}`,
			"message":   `{"index":` + form + `,"delta":{"text":"a"}}`,
			"candidate": `{"candidates":[{"index":` + form + `,"content":{"parts":[{"text":"a"}]}}]}`,
		} {
			out, _, err := Response([]byte("data: "+raw+"\n\n"), block)
			if out != nil || !errors.Is(err, ErrPayload) {
				t.Errorf("%s %s: %s %v", name, form, out, err)
			}
		}
	}
}

// The decoder refuses duplicate keys and deep nesting, but such arguments are
// still JSON documents, so a mask must not release them.
func TestMaskBlocksRefusedToolArgumentDocuments(t *testing.T) {
	t.Parallel()
	acct := Policy{Rules: []Rule{{ID: "acct", Pattern: `a":"`, Action: Mask}}}
	blocked := []Event{{Rule: "acct", Outcome: "blocked"}}
	body := func(arguments string) []byte {
		quoted, err := json.Marshal(arguments)
		if err != nil {
			t.Fatal(err)
		}
		return []byte(`{"messages":[{"role":"assistant","tool_calls":[{"id":"c1","type":"function","function":{"name":"run","arguments":` + string(quoted) + `}}]}]}`)
	}
	for _, arguments := range []string{
		`{"a":"x","b":"y","a":"z"}`,
		`{"a":"x","b":"y","c":"z"}`,
		strings.Repeat("[", 200) + `{"a":"x"}` + strings.Repeat("]", 200),
	} {
		out, events, err := Request(body(arguments), acct)
		if !errors.Is(err, ErrBlocked) || out != nil || !slices.Equal(events, blocked) {
			t.Fatalf("%s => %s %v %v", arguments, out, events, err)
		}
	}
	raw := frames(t, func(s string) any {
		return map[string]any{"choices": []any{map[string]any{"delta": map[string]any{"tool_calls": []any{map[string]any{"index": 0, "function": map[string]any{"arguments": s}}}}}}}
	}, `{"a":"x","b":"y",`, `"a":"z"}`)
	if out, events, err := Response(raw, acct); !errors.Is(err, ErrBlocked) || out != nil || !slices.Equal(events, blocked) {
		t.Fatalf("%s %v %v", out, events, err)
	}

	number := Policy{Rules: []Rule{{ID: "number", Pattern: "123", Action: Mask}}}
	for arguments, masked := range map[string]string{
		`{"note":"id 123"}`: `{"note":"id [REDACTED]"}`,
		`id 123`:            `id [REDACTED]`,
	} {
		out, events, err := Request(body(arguments), number)
		quoted, _ := json.Marshal(masked)
		if err != nil || !slices.Equal(events, []Event{{Rule: "number", Outcome: "masked"}}) || !bytes.Contains(out, quoted) {
			t.Fatalf("%s => %s %v %v", arguments, out, events, err)
		}
	}
	// A duplicate key outside arguments still fails the request.
	if out, _, err := Request([]byte(`{"model":"m","model":"n"}`), acct); !errors.Is(err, ErrPayload) || out != nil {
		t.Fatal(out, err)
	}
}
