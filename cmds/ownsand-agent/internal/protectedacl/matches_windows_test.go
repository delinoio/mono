// SPDX-License-Identifier: FSL-1.1-ALv2

package protectedacl

import (
	"testing"

	"golang.org/x/sys/windows"
)

func TestMatches(t *testing.T) {
	t.Parallel()
	const expected = "O:BAD:P(A;OICI;FA;;;SY)(A;OICI;FA;;;BA)"
	descriptor := func(sddl string) *windows.SECURITY_DESCRIPTOR {
		t.Helper()
		d, err := windows.SecurityDescriptorFromString(sddl)
		if err != nil {
			t.Fatal(sddl, err)
		}
		return d
	}
	for name, test := range map[string]struct {
		actual string
		want   bool
	}{
		"same":            {expected, true},
		"other owner":     {"O:SYD:P(A;OICI;FA;;;SY)(A;OICI;FA;;;BA)", false},
		"no owner":        {"D:P(A;OICI;FA;;;SY)(A;OICI;FA;;;BA)", false},
		"not protected":   {"O:BAD:(A;OICI;FA;;;SY)(A;OICI;FA;;;BA)", false},
		"missing entry":   {"O:BAD:P(A;OICI;FA;;;SY)", false},
		"extra entry":     {expected + "(A;OICI;FA;;;WD)", false},
		"other account":   {"O:BAD:P(A;OICI;FA;;;SY)(A;OICI;FA;;;BU)", false},
		"other rights":    {"O:BAD:P(A;OICI;FA;;;SY)(A;OICI;FR;;;BA)", false},
		"other flags":     {"O:BAD:P(A;OICI;FA;;;SY)(A;;FA;;;BA)", false},
		"other ace type":  {"O:BAD:P(A;OICI;FA;;;SY)(D;OICI;FA;;;BA)", false},
		"other ace order": {"O:BAD:P(A;OICI;FA;;;BA)(A;OICI;FA;;;SY)", false},
	} {
		if got := Matches(descriptor(test.actual), descriptor(expected)); got != test.want {
			t.Errorf("%s: Matches(%q) = %v, want %v", name, test.actual, got, test.want)
		}
	}
}
