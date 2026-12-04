// SPDX-License-Identifier: FSL-1.1-ALv2

package sysinfo

import (
	"math"
	"testing"
)

func TestClampCPUCount(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name     string
		count    uint32
		fallback int
		want     int32
	}{
		{"single group", 8, 4, 8},
		{"multi group", 192, 64, 192},
		{"zero uses fallback", 0, 12, 12},
		{"zero and bad fallback is one", 0, 0, 1},
		{"saturates", math.MaxUint32, 1, math.MaxInt32},
	}
	for _, tt := range tests {
		if got := clampCPUCount(tt.count, tt.fallback); got != tt.want {
			t.Errorf("%s: clampCPUCount(%d, %d) = %d, want %d", tt.name, tt.count, tt.fallback, got, tt.want)
		}
	}
}
