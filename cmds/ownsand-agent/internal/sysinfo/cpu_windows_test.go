// SPDX-License-Identifier: FSL-1.1-ALv2

package sysinfo

import (
	"runtime"
	"testing"
)

func TestHostLogicalCPUsWindowsGroups(t *testing.T) { //nolint:paralleltest // Not parallel: see below.
	// Not parallel: the test replaces the package-level activeProcessorCount seam.
	orig := activeProcessorCount
	t.Cleanup(func() { activeProcessorCount = orig })

	tests := []struct {
		name   string
		active uint32
		want   int32
	}{
		{"single group", 16, 16},
		{"two full groups", 128, 128},
		{"three uneven groups", 64 + 64 + 36, 164},
		{"probe failure falls back to runtime", 0, int32(runtime.NumCPU())},
	}
	for _, tt := range tests {
		activeProcessorCount = func() uint32 { return tt.active }
		if got := LogicalCPUs(); got != tt.want {
			t.Errorf("%s: LogicalCPUs() = %d, want %d", tt.name, got, tt.want)
		}
	}
}

func TestHostLogicalCPUsWindowsRealCall(t *testing.T) {
	t.Parallel()
	if got := activeProcessorCount(); got == 0 || int64(got) < int64(runtime.NumCPU()) {
		t.Fatalf("GetActiveProcessorCount = %d, want at least runtime.NumCPU() = %d", got, runtime.NumCPU())
	}
}
