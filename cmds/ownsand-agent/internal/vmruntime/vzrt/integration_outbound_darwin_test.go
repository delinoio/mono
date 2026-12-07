// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build darwin && cgo

package vzrt_test

import (
	"os"
	"testing"
)

// TestOutboundEnabled checks that only the exact value 1 of the outbound
// opt-in variable enables the OUTBOUND network policy checks. The Linux guest
// and the macOS guest fixtures share the predicate.
func TestOutboundEnabled(t *testing.T) {
	cases := []struct {
		name  string
		set   bool
		value string
		want  bool
	}{
		{name: "unset"},
		{name: "empty", set: true},
		{name: "zero", set: true, value: "0"},
		{name: "true word", set: true, value: "true"},
		{name: "padded one", set: true, value: " 1"},
		{name: "one", set: true, value: "1", want: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			// t.Setenv registers the restore of the previous value and
			// forbids t.Parallel, so the subtests run one at a time.
			t.Setenv(envOutbound, tc.value)
			if !tc.set {
				if err := os.Unsetenv(envOutbound); err != nil {
					t.Fatalf("unset %s: %v", envOutbound, err)
				}
			}
			if got := outboundEnabled(); got != tc.want {
				t.Fatalf("outboundEnabled() with %s=%q (set=%v) = %v, want %v", envOutbound, tc.value, tc.set, got, tc.want)
			}
		})
	}
}
