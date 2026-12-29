// SPDX-License-Identifier: Apache-2.0

package guard

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"testing"
)

func TestGuardJSONOutputMatchesStandardEncoder(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	long := strings.Repeat("a", jsonReadSize-1)
	value := map[string]any{
		"last":     []any{[]any{}, map[string]any{}, nil, false, true, json.Number("1.50e+100000")},
		"html":     long + "🌱\u2028\u2029\n\t\"\\/<> &",
		long + "z": map[string]any{"b": long, "a": long + "🌱"},
		long + "b": json.Number(strings.Repeat("9", jsonReadSize+1)),
		long + "a": "",
		long:       "prefix",
	}
	for _, escapeHTML := range []bool{false, true} {
		var expected bytes.Buffer
		encoder := json.NewEncoder(&expected)
		encoder.SetEscapeHTML(escapeHTML)
		if err := encoder.Encode(value); err != nil {
			t.Fatal(err)
		}
		want := bytes.TrimSuffix(expected.Bytes(), []byte("\n"))
		output, err := encodeJSONContext(ctx, value, escapeHTML)
		if err != nil {
			t.Fatal(err)
		}
		if got, err := output.text(); err != nil || got != string(want) {
			t.Errorf("escape HTML %t: string length %d, want %d, error %v", escapeHTML, len(got), len(want), err)
		}
		if got, err := output.bytes(); err != nil || !bytes.Equal(got, want) {
			t.Errorf("escape HTML %t: byte length %d, want %d, error %v", escapeHTML, len(got), len(want), err)
		}
	}
}
