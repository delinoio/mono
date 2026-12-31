// SPDX-License-Identifier: Apache-2.0

package redaction

import "testing"

func TestScrubSecret(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name   string
		text   string
		secret string
		want   string
	}{
		{name: "empty secret", text: "token: [REDACTED]", secret: "", want: "token: [REDACTED]"},
		{name: "raw match", text: "rejected secret-value", secret: "secret-value", want: "rejected [REDACTED]"},
		{name: "trimmed match", text: "rejected secret-value", secret: " secret-value ", want: "rejected [REDACTED]"},
		{name: "trimmed equals secret", text: "rejected secret-value", secret: "secret-value", want: "rejected [REDACTED]"},
		{name: "non-matching text", text: "rejected other-value", secret: "secret-value", want: "rejected other-value"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := ScrubSecret(tc.text, tc.secret); got != tc.want {
				t.Fatalf("ScrubSecret(%q, %q) = %q, want %q", tc.text, tc.secret, got, tc.want)
			}
		})
	}
}
