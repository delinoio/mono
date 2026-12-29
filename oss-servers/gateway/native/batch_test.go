// SPDX-License-Identifier: Apache-2.0

package native

import (
	"errors"
	"fmt"
	"reflect"
	"testing"

	"github.com/delinoio/mono/oss-servers/gateway/metering"
)

// batchLine is one input line whose body names the model and has fields.
func batchLine(fields string) string {
	return `{"url":"/v1/chat/completions","body":{"model":"m",` + fields + `}}`
}

// A provider can read a field name without regard to case, but the estimate
// reads the exact name only, so another spelling must not be reserved as absent.
func TestBatchInputFieldSpelling(t *testing.T) {
	t.Parallel()
	valid := batchLine(`"messages":[{"role":"user","content":"abcdefgh"}],"max_tokens":100`)
	for _, fields := range []string{
		`"Messages":[{"role":"user","content":"abcdefgh"}],"max_tokens":100`,
		`"messages":[],"Messages":[{"role":"user","content":"abcdefgh"}]`,
		`"messages":[],"MAX_TOKENS":100000`,
		`"Max_Completion_Tokens":100000`,
		`"max_output_Tokens":100000`,
		// Unicode case folding matches the long s to s.
		`"meſſages":[{"content":"abcdefgh"}]`,
		`"Input":"abcdefgh"`,
		`"PROMPT":"abcdefgh"`,
		`"Content":{"parts":[{"text":"abcdefgh"}]}`,
		`"Tools":[{"name":"f"}]`,
		`"Images":["a"]`,
		`"Previous_Response_Id":"r"`,
		`"TEXT":"abcdefgh"`,
		`"GenerateContentRequest":{"contents":[]}`,
		`"generateContentRequest":{"Contents":[{"parts":[{"text":"abcdefgh"}]}]}`,
		`"Requests":[{"content":{"parts":[{"text":"abcdefgh"}]}}]`,
		`"requests":[{"content":{}},{"Content":{"parts":[{"text":"abcdefgh"}]}}]`,
		`"requests":[{"Title":"abcdefgh"}]`,
	} {
		_, err := readBatchInput([]byte(valid + "\n" + batchLine(fields) + "\n"))
		var refused BatchInputError
		if !errors.As(err, &refused) || refused != (BatchInputError{2, BatchInputLine}) {
			t.Errorf("%s: %v", fields, err)
		}
	}
}

func TestBatchInputReferences(t *testing.T) {
	t.Parallel()
	valid := batchLine(`"input":"hello"`)
	for _, test := range []struct{ name, fields string }{
		{"previous response", `"previous_response_id":"sample"`},
		{"nested file", `"input":[{"content":[{"type":"input_file","file_id":"sample"}]}]`},
		{"file list", `"tools":[{"type":"code_interpreter","container":{"type":"auto","file_ids":["sample"]}}]`},
		{"malformed reference", `"file_ids":false`},
		{"item reference", `"input":[{"type":"item_reference","id":"sample"}]`},
		{"item reference without type", `"input":[{"id":"sample"}]`},
		{"item reference with null type", `"input":[{"type":null,"id":"sample"}]`},
		{"vector store", `"tools":[{"type":"file_search","vector_store_ids":["sample"]}]`},
		{"stored prompt", `"prompt":{"id":"sample"}`},
		{"conversation string", `"conversation":"sample"`},
		{"conversation object", `"conversation":{"id":"sample"}`},
		{"named container", `"tools":[{"type":"code_interpreter","container":"sample"}]`},
		{"input item tool", `"input":[{"type":"additional_tools","tools":[{"type":"code_interpreter","container":"sample"}]}]`},
	} {
		t.Run(test.name, func(t *testing.T) {
			for _, endpoint := range []string{"/v1/responses", "/v1/chat/completions"} {
				line := fmt.Sprintf(`{"url":%q,"body":{"model":"m",%s}}`, endpoint, test.fields)
				_, err := readBatchInput([]byte(valid + "\n\n" + line + "\n"))
				var refused BatchInputError
				if !errors.As(err, &refused) || refused.Line != 3 {
					t.Errorf("%s: expected a refusal on line 3, got %v", endpoint, err)
				}
			}
		})
	}
}

func TestBatchInputExactFields(t *testing.T) {
	t.Parallel()
	for _, test := range []struct {
		fields string
		limit  int64
	}{
		{`"messages":[{"role":"user","content":"abcdefgh"}],"max_tokens":100`, 100},
		// The estimate reads both spellings of this field.
		{`"text":"abcdefgh","Text":"abcd"`, 256},
		// The gateway reads none of these names, in any case.
		{`"Temperature":1,"Stream":true,"User":"u"`, 256},
		// Data that the client defines keeps its own names.
		{`"messages":[{"content":[{"type":"tool_use","input":{"Messages":1,"Title":"t"}}]}],"tools":[{"Input":{}}]`, 256},
		// The estimate does not read names in wrappers of another type.
		{`"generateContentRequest":"x","requests":["x"]`, 256},
		{`"input":[{"role":"user","content":[{"type":"input_text","text":"hello"}]}]`, 256},
		{`"prompt":"hello"`, 256},
		{`"prompt":["hello","world"]`, 256},
		{`"tools":[{"type":"code_interpreter","container":{"type":"auto","file_ids":[]}}]`, 256},
		{`"metadata":{"conversation":{"id":"sample"},"prompt":{"id":"sample"},"file_ids":["sample"]},"tools":[{"type":"function","name":"lookup","parameters":{"type":"object","properties":{"file_id":{"type":"string"},"conversation_id":{"type":"string"}}}}]`, 256},
	} {
		batch, err := readBatchInput([]byte(batchLine(test.fields)))
		if err != nil {
			t.Errorf("%s: %v", test.fields, err)
			continue
		}
		// The reservation counts the body as the client wrote it.
		want := &metering.Batch{Model: "m"}
		if err := want.Add([]byte(`{"model":"m",`+test.fields+`}`), test.limit); err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(batch, want) {
			t.Errorf("%s: %+v, want %+v", test.fields, batch, want)
		}
	}
}
