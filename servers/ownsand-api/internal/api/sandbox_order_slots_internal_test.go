// SPDX-License-Identifier: FSL-1.1-ALv2

package api

import "testing"

func TestSandboxOrderSlotLimit(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name       string
		sessionMax int32
		separate   bool
		want       int
	}{
		{name: "shared pool uses half", sessionMax: 10, want: 5},
		{name: "shared single connection", sessionMax: 1, want: 1},
		{name: "separate session pool uses all", sessionMax: 3, separate: true, want: 3},
	} {
		if got := sandboxOrderSlotLimit(tc.sessionMax, tc.separate); got != tc.want {
			t.Errorf("%s: sandboxOrderSlotLimit(%d, %t) = %d, want %d", tc.name, tc.sessionMax, tc.separate, got, tc.want)
		}
	}
}
