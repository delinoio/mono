// SPDX-License-Identifier: Apache-2.0

package native

import (
	"errors"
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
