// SPDX-License-Identifier: FSL-1.1-ALv2

package hcsrt_test

import "testing"

// outboundEnabled reports whether the OWNSAND_HV_TEST_OUTBOUND value opts the
// Hyper-V integration test into the OUTBOUND network policy checks. Only the
// exact value "1" enables them, as the test header documents and as the other
// Hyper-V integration opt-ins do, so "0", "false" and whitespace skip them.
func outboundEnabled(value string) bool {
	return value == "1"
}

func TestOutboundGateRequiresExactOptIn(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name  string
		value string
		want  bool
	}{
		{name: "one enables", value: "1", want: true},
		{name: "unset or empty skips", value: "", want: false},
		{name: "zero skips", value: "0", want: false},
		{name: "false skips", value: "false", want: false},
		{name: "true skips", value: "true", want: false},
		{name: "space skips", value: " ", want: false},
		{name: "padded one skips", value: " 1 ", want: false},
		{name: "newline skips", value: "\n", want: false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			if got := outboundEnabled(tc.value); got != tc.want {
				t.Fatalf("outboundEnabled(%q) = %t, want %t", tc.value, got, tc.want)
			}
		})
	}
}
