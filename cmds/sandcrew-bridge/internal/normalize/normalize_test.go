// SPDX-License-Identifier: Apache-2.0

package normalize

import (
	"encoding/json"
	"testing"
	"unicode/utf8"

	sandcrewv1 "github.com/delinoio/mono/protos/delino/sandcrew/v1"
)

func TestCompactReplacesInvalidUTF8(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		raw  string
		want string
	}{
		{"valid and spaced", "{ \"a\": 1 }", "{\"a\":1}"},
		{"invalid byte in a string", "{\"a\": \"x\xffy\"}", "{\"a\":\"x�y\"}"},
		{"two adjacent invalid bytes", "{\"a\": \"x\xff\xfey\"}", "{\"a\":\"x�y\"}"},
		{"two invalid runs", "{\"a\": \"x\xffy\xfez\"}", "{\"a\":\"x�y�z\"}"},
		{"valid multibyte text", "{\"a\": \"héllo 世界 😀\"}", "{\"a\":\"héllo 世界 😀\"}"},
		{"unparsable input", "{\"a\": \xff", "{\"a\": �"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got := compact(json.RawMessage(tt.raw))
			if got != tt.want || !utf8.ValidString(got) {
				t.Fatalf("compact(%q) = %q, want %q", tt.raw, got, tt.want)
			}
		})
	}
}

func TestSessionUpdatePreservesUnknownVariants(t *testing.T) {
	t.Parallel()
	const unknownBlock = `{"type":"x","size":{}}`
	const unknownContent = `{"type":"y","path":[]}`

	t.Run("unknown message block", func(t *testing.T) {
		t.Parallel()
		update, err := SessionUpdate(json.RawMessage(`{"sessionUpdate":"agent_message_chunk","content":` + unknownBlock + `}`))
		if err != nil {
			t.Fatalf("SessionUpdate: %v", err)
		}
		got := update.Event.GetAgentMessageChunk().GetContent().GetUnsupported()
		if got != unknownBlock {
			t.Fatalf("unsupported = %q, want %q", got, unknownBlock)
		}
	})

	t.Run("unknown tool content keeps siblings", func(t *testing.T) {
		t.Parallel()
		raw := `{"sessionUpdate":"tool_call","toolCallId":"t1","title":"t","content":[` + unknownContent +
			`,{"type":"diff","path":"a.go","oldText":"o","newText":"n"},{"type":"terminal","terminalId":"term"}]}`
		update, err := SessionUpdate(json.RawMessage(raw))
		if err != nil {
			t.Fatalf("SessionUpdate: %v", err)
		}
		items := update.Event.GetToolCall().GetContent()
		if len(items) != 3 {
			t.Fatalf("content items = %d, want 3", len(items))
		}
		if got := items[0].GetBlock().GetUnsupported(); got != unknownContent {
			t.Fatalf("unsupported = %q, want %q", got, unknownContent)
		}
		diff := items[1].GetDiff()
		if diff.GetPath() != "a.go" || diff.GetOldText() != "o" || diff.GetNewText() != "n" {
			t.Fatalf("diff = %v", diff)
		}
		if items[2].GetTerminal().GetTerminalId() != "term" {
			t.Fatalf("terminal = %v", items[2])
		}
	})

	t.Run("malformed known text still errors", func(t *testing.T) {
		t.Parallel()
		for _, raw := range []string{
			`{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":5}}`,
			`{"sessionUpdate":"agent_message_chunk","content":{"type":"text"}}`,
		} {
			if _, err := SessionUpdate(json.RawMessage(raw)); err == nil {
				t.Fatalf("SessionUpdate(%s) succeeded, want error", raw)
			}
		}
	})
}

func TestContentBlockRequiresType(t *testing.T) {
	t.Parallel()
	for _, block := range []string{`{"text":"hi"}`, `{"type":null,"text":"hi"}`, `{"type":"","text":"hi"}`, `{}`} {
		for _, update := range []string{
			`{"sessionUpdate":"agent_message_chunk","content":` + block + `}`,
			`{"sessionUpdate":"agent_thought_chunk","content":` + block + `}`,
			`{"sessionUpdate":"user_message_chunk","content":` + block + `}`,
			`{"sessionUpdate":"tool_call","toolCallId":"t1","title":"t","content":[{"type":"content","content":` + block + `}]}`,
		} {
			if got, err := SessionUpdate(json.RawMessage(update)); err == nil {
				t.Fatalf("SessionUpdate(%s) = %v, want error", update, got)
			}
		}
	}

	const image = `{"type":"image","data":"AA==","mimeType":"image/png"}`
	update, err := SessionUpdate(json.RawMessage(`{"sessionUpdate":"agent_message_chunk","content":` + image + `}`))
	if err != nil {
		t.Fatalf("SessionUpdate(image): %v", err)
	}
	if got := update.Event.GetAgentMessageChunk().GetContent().GetUnsupported(); got != image {
		t.Fatalf("unsupported = %q, want %q", got, image)
	}
}

func TestInitialToolCallRequiresTitleString(t *testing.T) {
	t.Parallel()

	for _, raw := range []string{
		`{"sessionUpdate":"tool_call","toolCallId":"t1"}`,
		`{"sessionUpdate":"tool_call","toolCallId":"t1","title":null}`,
		`{"sessionUpdate":"tool_call","toolCallId":"t1","title":5}`,
		`{"sessionUpdate":"tool_call","toolCallId":"t1","title":{"text":"x"}}`,
	} {
		if got, err := SessionUpdate(json.RawMessage(raw)); err == nil {
			t.Fatalf("SessionUpdate(%s) = %v, want error", raw, got)
		}
		if got, err := ToolCall(json.RawMessage(raw)); err == nil {
			t.Fatalf("ToolCall(%s) = %v, want error", raw, got)
		}
	}

	// An empty title is still a string.
	update, err := SessionUpdate(json.RawMessage(`{"sessionUpdate":"tool_call","toolCallId":"t1","title":""}`))
	if err != nil {
		t.Fatalf("SessionUpdate(empty title): %v", err)
	}
	if call := update.Event.GetToolCall(); call.GetToolCallId() != "t1" || call.GetTitle() != "" {
		t.Fatalf("tool call = %v", call)
	}

	// Updates and permission-request tool calls keep the title optional.
	for _, raw := range []string{
		`{"sessionUpdate":"tool_call_update","toolCallId":"t1"}`,
		`{"sessionUpdate":"tool_call_update","toolCallId":"t1","title":null}`,
	} {
		if _, err := SessionUpdate(json.RawMessage(raw)); err != nil {
			t.Fatalf("SessionUpdate(%s): %v", raw, err)
		}
	}
	if got, err := ToolCallUpdate(json.RawMessage(`{"toolCallId":"t1"}`)); err != nil || got.Title != nil {
		t.Fatalf("ToolCallUpdate without title = %v, %v", got, err)
	}
	if _, err := ToolCallUpdate(json.RawMessage(`{"toolCallId":"t1","title":5}`)); err == nil {
		t.Fatal("ToolCallUpdate with a non-string title succeeded, want error")
	}
}

func TestResourceLinkRequiresURIAndName(t *testing.T) {
	t.Parallel()
	for _, link := range []string{
		`{"type":"resource_link","name":"a.go"}`,
		`{"type":"resource_link","uri":null,"name":"a.go"}`,
		`{"type":"resource_link","uri":"file:///w/a.go"}`,
		`{"type":"resource_link","uri":"file:///w/a.go","name":null}`,
		`{"type":"resource_link","uri":5,"name":"a.go"}`,
		`{"type":"resource_link","uri":"file:///w/a.go","name":5}`,
		`{"type":"resource_link"}`,
	} {
		for _, update := range []string{
			`{"sessionUpdate":"agent_message_chunk","content":` + link + `}`,
			`{"sessionUpdate":"agent_thought_chunk","content":` + link + `}`,
			`{"sessionUpdate":"user_message_chunk","content":` + link + `}`,
			`{"sessionUpdate":"tool_call","toolCallId":"t1","title":"T","content":[{"type":"content","content":` + link + `}]}`,
			`{"sessionUpdate":"tool_call_update","toolCallId":"t1","content":[{"type":"content","content":` + link + `}]}`,
		} {
			if got, err := SessionUpdate(json.RawMessage(update)); err == nil {
				t.Fatalf("SessionUpdate(%s) = %v, want error", update, got)
			}
		}
	}

	// Explicit empty strings are present, and the optional fields stay optional.
	for link, want := range map[string]struct{ uri, name string }{
		`{"type":"resource_link","uri":"","name":""}`:                                                                                  {"", ""},
		`{"type":"resource_link","uri":"file:///w/a.go","name":"a.go"}`:                                                                {"file:///w/a.go", "a.go"},
		`{"type":"resource_link","uri":"file:///w/a.go","name":"a.go","title":"A","description":"d","mimeType":"text/x-go","size":12}`: {"file:///w/a.go", "a.go"},
	} {
		update, err := SessionUpdate(json.RawMessage(`{"sessionUpdate":"agent_message_chunk","content":` + link + `}`))
		if err != nil {
			t.Fatalf("SessionUpdate(%s): %v", link, err)
		}
		got := update.Event.GetAgentMessageChunk().GetContent().GetResourceLink()
		if got == nil || got.GetUri() != want.uri || got.GetName() != want.name {
			t.Fatalf("SessionUpdate(%s) link = %v, want uri %q name %q", link, got, want.uri, want.name)
		}
	}
}

func TestToolCallTerminalRequiresTerminalID(t *testing.T) {
	t.Parallel()
	for _, terminal := range []string{
		`{"type":"terminal"}`,
		`{"type":"terminal","terminalId":null}`,
		`{"type":"terminal","terminalId":42}`,
		`{"type":"terminal","terminalId":{}}`,
	} {
		for _, variant := range []string{"tool_call", "tool_call_update"} {
			for name, content := range map[string]string{
				"alone":  `[` + terminal + `]`,
				"after":  `[{"type":"terminal","terminalId":"term-1"},` + terminal + `]`,
				"before": `[` + terminal + `,{"type":"terminal","terminalId":"term-1"}]`,
			} {
				update := `{"sessionUpdate":"` + variant + `","toolCallId":"t1","title":"T","content":` + content + `}`
				if got, err := SessionUpdate(json.RawMessage(update)); err == nil {
					t.Fatalf("SessionUpdate(%s) %s = %v, want error", update, name, got)
				}
			}
		}
	}

	// An empty terminalId string is well-formed, and an unknown content type
	// that carries a null terminalId keeps its JSON.
	update, err := SessionUpdate(json.RawMessage(`{"sessionUpdate":"tool_call","toolCallId":"t1","title":"T","content":[{"type":"terminal","terminalId":""},{"type":"terminal","terminalId":"term-2"},{"type":"future","terminalId":null}]}`))
	if err != nil {
		t.Fatalf("SessionUpdate(valid terminals): %v", err)
	}
	content := update.Event.GetToolCall().GetContent()
	if len(content) != 3 || content[0].GetTerminal() == nil || content[0].GetTerminal().GetTerminalId() != "" ||
		content[1].GetTerminal().GetTerminalId() != "term-2" || content[2].GetBlock().GetUnsupported() != `{"type":"future","terminalId":null}` {
		t.Fatalf("content = %v, want empty and term-2 terminals and one unsupported block", content)
	}
}

func TestPlanRequiresEveryEntryField(t *testing.T) {
	t.Parallel()
	const complete = `{"content":"Step","priority":"high","status":"pending"}`
	for _, entry := range []string{
		`{"priority":"high","status":"pending"}`,
		`{"content":null,"priority":"high","status":"pending"}`,
		`{"content":"Step","status":"pending"}`,
		`{"content":"Step","priority":null,"status":"pending"}`,
		`{"content":"Step","priority":"high"}`,
		`{"content":"Step","priority":"high","status":null}`,
		`{}`,
	} {
		for name, entries := range map[string]string{
			"alone":    `[` + entry + `]`,
			"after":    `[` + complete + `,` + entry + `]`,
			"before":   `[` + entry + `,` + complete + `]`,
			"in a mix": `[` + complete + `,` + entry + `,` + complete + `]`,
		} {
			raw := json.RawMessage(`{"entries":` + entries + `}`)
			if got, err := Plan(raw); err == nil {
				t.Fatalf("Plan(%s) %s = %v, want error", raw, name, got)
			}
		}
	}

	// An empty array, an empty content string and unknown enum values are
	// well-formed and keep their previous behavior.
	plan, err := Plan(json.RawMessage(`{"entries":[]}`))
	if err != nil || len(plan.GetEntries()) != 0 {
		t.Fatalf("Plan(empty) = %v, %v, want no entries and no error", plan, err)
	}
	plan, err = Plan(json.RawMessage(`{"entries":[{"content":"","priority":"urgent","status":"later"}]}`))
	if err != nil || len(plan.GetEntries()) != 1 {
		t.Fatalf("Plan(unknown enums) = %v, %v, want one entry and no error", plan, err)
	}
	entry := plan.GetEntries()[0]
	if entry.GetContent() != "" || entry.GetPriority() != sandcrewv1.PlanEntryPriority_PLAN_ENTRY_PRIORITY_UNSPECIFIED || entry.GetStatus() != sandcrewv1.PlanEntryStatus_PLAN_ENTRY_STATUS_UNSPECIFIED {
		t.Fatalf("Plan(unknown enums) entry = %v, want empty content and unspecified enums", entry)
	}
}

func TestToolCallLocationsRequireObjectWithPath(t *testing.T) {
	t.Parallel()
	const complete = `{"path":"/w/a.go","line":3}`
	for _, location := range []string{
		`null`,
		`{}`,
		`{"line":3}`,
		`{"path":null,"line":3}`,
		`{"path":7}`,
	} {
		for name, locations := range map[string]string{
			"alone":  `[` + location + `]`,
			"after":  `[` + complete + `,` + location + `]`,
			"before": `[` + location + `,` + complete + `]`,
		} {
			call := json.RawMessage(`{"toolCallId":"c1","title":"T","locations":` + locations + `}`)
			if got, err := ToolCall(call); err == nil {
				t.Fatalf("ToolCall(%s) %s = %v, want error", call, name, got)
			}
			if got, err := ToolCallUpdate(call); err == nil {
				t.Fatalf("ToolCallUpdate(%s) %s = %v, want error", call, name, got)
			}
		}
	}

	// A missing, null or empty collection, an omitted or null line and an
	// empty path string are well-formed and keep their previous behavior.
	for _, locations := range []string{``, `,"locations":null`, `,"locations":[]`} {
		call, err := ToolCall(json.RawMessage(`{"toolCallId":"c1","title":"T"` + locations + `}`))
		if err != nil || len(call.GetLocations()) != 0 {
			t.Fatalf("ToolCall(locations%q) = %v, %v, want no locations and no error", locations, call, err)
		}
	}
	update, err := ToolCallUpdate(json.RawMessage(`{"toolCallId":"c1","locations":[]}`))
	if err != nil || update.GetLocations() == nil || len(update.GetLocations().GetItems()) != 0 {
		t.Fatalf("ToolCallUpdate(empty locations) = %v, %v, want an empty list that replaces the previous one", update, err)
	}
	call, err := ToolCall(json.RawMessage(`{"toolCallId":"c1","title":"T","locations":[{"path":"/w/a.go"},{"path":"","line":null},{"path":"/w/b.go","line":9}]}`))
	if err != nil || len(call.GetLocations()) != 3 {
		t.Fatalf("ToolCall(locations) = %v, %v, want three locations", call, err)
	}
	if got := call.GetLocations(); got[0].GetPath() != "/w/a.go" || got[0].Line != nil || got[1].GetPath() != "" || got[1].Line != nil || got[2].GetPath() != "/w/b.go" || got[2].GetLine() != 9 {
		t.Fatalf("ToolCall(locations) = %v, want paths with optional lines kept", got)
	}
}

func TestConfigOptionsRequireTypedCurrentValue(t *testing.T) {
	t.Parallel()

	for name, raw := range map[string]string{
		"boolean missing": `{"id":"fast","type":"boolean"}`,
		"boolean null":    `{"id":"fast","type":"boolean","currentValue":null}`,
		"boolean string":  `{"id":"fast","type":"boolean","currentValue":"true"}`,
		"select missing":  `{"id":"model","type":"select","options":[]}`,
		"select null":     `{"id":"model","type":"select","currentValue":null}`,
		"select boolean":  `{"id":"model","type":"select","currentValue":false}`,

		"select without options":       `{"id":"model","type":"select","currentValue":"opus"}`,
		"select null options":          `{"id":"model","type":"select","currentValue":"opus","options":null}`,
		"select options not an array":  `{"id":"model","type":"select","currentValue":"opus","options":{}}`,
		"typeless without options":     `{"id":"legacy","currentValue":"opus"}`,
		"typeless null options":        `{"id":"legacy","options":null}`,
		"null choice":                  `{"id":"model","type":"select","currentValue":"opus","options":[{"value":"opus","name":"Opus"},null]}`,
		"only null choice":             `{"id":"model","type":"select","currentValue":"opus","options":[null]}`,
		"typeless null choice":         `{"id":"legacy","options":[null]}`,
		"null choice in group":         `{"id":"model","type":"select","currentValue":"opus","options":[{"group":"g","name":"G","options":[{"value":"opus","name":"Opus"},null]}]}`,
		"null choice in unnamed group": `{"id":"model","type":"select","currentValue":"opus","options":[{"options":[null]}]}`,
		"group without options":        `{"id":"model","type":"select","currentValue":"opus","options":[{"group":"g","name":"G"}]}`,
		"group with null options":      `{"id":"model","type":"select","currentValue":"opus","options":[{"group":"g","name":"G","options":null}]}`,
		"null choice in nested group":  `{"id":"model","type":"select","currentValue":"opus","options":[{"group":"a","options":[{"group":"b","options":[null]}]}]}`,
		"choice that is not an object": `{"id":"model","type":"select","currentValue":"opus","options":["opus"]}`,

		"option without name":              `{"id":"model","type":"select","currentValue":"opus","options":[]}`,
		"option with null name":            `{"id":"model","name":null,"type":"select","currentValue":"opus","options":[]}`,
		"option with non-string name":      `{"id":"model","name":3,"type":"select","currentValue":"opus","options":[]}`,
		"boolean option without name":      `{"id":"fast","type":"boolean","currentValue":true}`,
		"boolean option with null name":    `{"id":"fast","name":null,"type":"boolean","currentValue":true}`,
		"typeless option without name":     `{"id":"legacy","options":[]}`,
		"choice without name":              `{"id":"model","name":"Model","type":"select","currentValue":"opus","options":[{"value":"opus"}]}`,
		"choice with null name":            `{"id":"model","name":"Model","type":"select","currentValue":"opus","options":[{"value":"opus","name":null}]}`,
		"choice with non-string name":      `{"id":"model","name":"Model","type":"select","currentValue":"opus","options":[{"value":"opus","name":1}]}`,
		"choice without value":             `{"id":"model","name":"Model","type":"select","currentValue":"opus","options":[{"name":"Opus"}]}`,
		"choice with null value":           `{"id":"model","name":"Model","type":"select","currentValue":"opus","options":[{"value":null,"name":"Opus"}]}`,
		"choice with non-string value":     `{"id":"model","name":"Model","type":"select","currentValue":"opus","options":[{"value":true,"name":"Opus"}]}`,
		"choice without both":              `{"id":"model","name":"Model","type":"select","currentValue":"opus","options":[{}]}`,
		"later choice without name":        `{"id":"model","name":"Model","type":"select","currentValue":"opus","options":[{"value":"opus","name":"Opus"},{"value":"b"}]}`,
		"grouped choice without name":      `{"id":"model","name":"Model","type":"select","currentValue":"opus","options":[{"group":"g","name":"G","options":[{"value":"opus"}]}]}`,
		"grouped choice without value":     `{"id":"model","name":"Model","type":"select","currentValue":"opus","options":[{"group":"g","name":"G","options":[{"name":"Opus"}]}]}`,
		"nested grouped choice null value": `{"id":"model","name":"Model","type":"select","currentValue":"opus","options":[{"group":"a","options":[{"group":"b","options":[{"value":null,"name":"Opus"}]}]}]}`,
	} {
		if _, err := ConfigOptions([]json.RawMessage{json.RawMessage(raw)}); err == nil {
			t.Errorf("%s: ConfigOptions accepted %s", name, raw)
		}
	}

	options, err := ConfigOptions([]json.RawMessage{
		json.RawMessage(`{"id":"fast","name":"Fast","type":"boolean","currentValue":false}`),
		json.RawMessage(`{"id":"model","name":"Model","type":"select","currentValue":"opus","options":[{"value":"opus","name":"Opus"}]}`),
		json.RawMessage(`{"id":"legacy","name":"Legacy","options":[]}`),
		json.RawMessage(`{"id":"grouped","name":"Grouped","type":"select","currentValue":"b","options":[{"group":"g","name":"G","options":[{"value":"a","name":"A"},{"value":"b","name":"B"}]},{"value":"c","name":"C"}]}`),
		json.RawMessage(`{"id":"empty","name":"Empty","type":"select","currentValue":"","options":[]}`),
		// An explicit empty string is a valid label and value.
		json.RawMessage(`{"id":"blank","name":"","type":"select","currentValue":"","options":[{"value":"","name":""},{"group":"g","options":[{"value":"x","name":""}]}]}`),
	})
	if err != nil || len(options) != 6 {
		t.Fatalf("valid options = %v, %v", options, err)
	}
	if got := len(options[3].Option.GetValues()); got != 3 {
		t.Fatalf("grouped values = %d, want 3", got)
	}
	if got := len(options[4].Option.GetValues()); got != 0 {
		t.Fatalf("empty options values = %d, want 0", got)
	}
	if got := options[0].Option.GetCurrentValueId(); got != BooleanFalse {
		t.Fatalf("explicit false = %q", got)
	}
	if got := options[1].Option.GetCurrentValueId(); got != "opus" {
		t.Fatalf("select value = %q", got)
	}
	if empty, err := ConfigOptions(nil); err != nil || len(empty) != 0 {
		t.Fatalf("empty list = %v, %v", empty, err)
	}
}
