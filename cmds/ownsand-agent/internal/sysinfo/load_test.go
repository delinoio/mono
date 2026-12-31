// SPDX-License-Identifier: FSL-1.1-ALv2

package sysinfo

import "testing"

func TestLoadSampler(t *testing.T) {
	t.Parallel()
	var s LoadSampler
	for i, c := range []struct {
		idle, total uint64
		want        int
	}{
		{10, 100, -1}, {14, 120, 800}, {24, 130, 0}, {24, 150, 1000},
		{24, 150, -1}, {1, 8, -1}, {100, 9, -1}, {0, 0, -1}, {1, 10, -1},
		{1, ^uint64(0), 1000},
	} {
		got := s.busy(cpuTimes{c.idle, c.total})
		if c.want < 0 && got != nil || c.want >= 0 && (got == nil || int(*got) != c.want) {
			t.Errorf("sample %d: got %v, want %d", i, got, c.want)
		}
	}
}

func TestFirstHostSample(t *testing.T) {
	t.Parallel()
	var s LoadSampler
	if got := s.Sample(); got.CpuBusyPerMille != nil || got.GetAvailableMemoryMib() < 0 {
		t.Fatalf("invalid first sample: %v", got)
	}
}
