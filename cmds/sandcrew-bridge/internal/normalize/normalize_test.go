// SPDX-License-Identifier: Apache-2.0

package normalize

import (
	"encoding/json"
	"testing"
	"unicode/utf8"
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
