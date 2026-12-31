// SPDX-License-Identifier: FSL-1.1-ALv2

package vzrt_test

import (
	"fmt"
	"math"
	"strings"
	"testing"
)

const (
	macOSFixtureGiB            = int64(1 << 30)
	macOSFixtureGuests         = int64(2)
	macOSFixtureVCPULimit      = int32(16)
	macOSFixtureMemoryMiBLimit = int64(32768)
	macOSFixtureDiskGiBLimit   = int64(512)
	macOSFixtureDiskGrowthGiB  = int64(8)
)

type macOSFixtureSizing struct {
	vcpus             int32
	memoryMiB         int64
	diskGiB           int64
	originalDiskBytes int64
}

func sizeMacOSFixture(diskBytes int64, minimumVCPUs int32, minimumMemoryMiB int64) (macOSFixtureSizing, error) {
	if diskBytes <= 0 {
		return macOSFixtureSizing{}, fmt.Errorf("macOS lifecycle fixture source disk size must be positive, got %d bytes", diskBytes)
	}
	baseDiskGiB := (diskBytes-1)/macOSFixtureGiB + 1
	if baseDiskGiB > math.MaxInt64-macOSFixtureDiskGrowthGiB {
		return macOSFixtureSizing{}, fmt.Errorf("macOS lifecycle fixture disk request overflows for source disk size %d bytes", diskBytes)
	}
	sizing := macOSFixtureSizing{
		vcpus:             max(int32(2), minimumVCPUs),
		memoryMiB:         max(int64(4096), minimumMemoryMiB),
		diskGiB:           baseDiskGiB + macOSFixtureDiskGrowthGiB,
		originalDiskBytes: diskBytes,
	}
	perGuestVCPULimit := macOSFixtureVCPULimit / int32(macOSFixtureGuests)
	perGuestMemoryLimit := macOSFixtureMemoryMiBLimit / macOSFixtureGuests
	perGuestDiskLimit := macOSFixtureDiskGiBLimit / macOSFixtureGuests
	if sizing.vcpus > perGuestVCPULimit {
		return macOSFixtureSizing{}, fmt.Errorf("macOS lifecycle fixture requests %d vCPUs per guest, exceeding the two-guest fixture budget of %d vCPUs per guest (%d total)", sizing.vcpus, perGuestVCPULimit, macOSFixtureVCPULimit)
	}
	if sizing.memoryMiB > perGuestMemoryLimit {
		return macOSFixtureSizing{}, fmt.Errorf("macOS lifecycle fixture requests %d MiB per guest, exceeding the two-guest fixture budget of %d MiB per guest (%d total)", sizing.memoryMiB, perGuestMemoryLimit, macOSFixtureMemoryMiBLimit)
	}
	if sizing.diskGiB > perGuestDiskLimit {
		return macOSFixtureSizing{}, fmt.Errorf("macOS lifecycle fixture requests %d GiB per guest, exceeding the two-guest fixture budget of %d GiB per guest (%d total)", sizing.diskGiB, perGuestDiskLimit, macOSFixtureDiskGiBLimit)
	}
	return sizing, nil
}

func TestSizeMacOSFixture(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name             string
		diskGiB          int64
		diskRemainder    int64
		minimumVCPUs     int32
		minimumMemoryMiB int64
		wantVCPUs        int32
		wantMemoryMiB    int64
		wantDiskGiB      int64
		wantError        string
	}{
		{name: "80 GiB image", diskGiB: 80, minimumVCPUs: 2, minimumMemoryMiB: 4096, wantVCPUs: 2, wantMemoryMiB: 4096, wantDiskGiB: 88},
		{name: "64 GiB image", diskGiB: 64, minimumVCPUs: 2, minimumMemoryMiB: 4096, wantVCPUs: 2, wantMemoryMiB: 4096, wantDiskGiB: 72},
		{name: "image minimums", diskGiB: 72, minimumVCPUs: 4, minimumMemoryMiB: 6144, wantVCPUs: 4, wantMemoryMiB: 6144, wantDiskGiB: 80},
		{name: "over two guest CPU budget", diskGiB: 72, minimumVCPUs: 9, minimumMemoryMiB: 4096, wantError: "two-guest fixture budget of 8 vCPUs"},
		{name: "over two guest memory budget", diskGiB: 72, minimumVCPUs: 2, minimumMemoryMiB: 16385, wantError: "two-guest fixture budget of 16384 MiB"},
		{name: "over two guest disk budget", diskGiB: 249, minimumVCPUs: 2, minimumMemoryMiB: 4096, wantError: "two-guest fixture budget"},
		{name: "non whole GiB disk", diskGiB: 72, diskRemainder: -1, minimumVCPUs: 2, minimumMemoryMiB: 4096, wantVCPUs: 2, wantMemoryMiB: 4096, wantDiskGiB: 80},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			diskBytes := tt.diskGiB*macOSFixtureGiB + tt.diskRemainder
			got, err := sizeMacOSFixture(diskBytes, tt.minimumVCPUs, tt.minimumMemoryMiB)
			if tt.wantError != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantError) {
					t.Fatalf("sizeMacOSFixture error = %v, want it to contain %q", err, tt.wantError)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if got.vcpus != tt.wantVCPUs || got.memoryMiB != tt.wantMemoryMiB || got.diskGiB != tt.wantDiskGiB || got.originalDiskBytes != diskBytes {
				t.Fatalf("sizeMacOSFixture = %+v, want vcpus=%d memory=%d disk=%d original=%d", got, tt.wantVCPUs, tt.wantMemoryMiB, tt.wantDiskGiB, diskBytes)
			}
		})
	}

	if _, err := sizeMacOSFixture(0, 2, 4096); err == nil || !strings.Contains(err.Error(), "source disk size must be positive") {
		t.Fatalf("empty disk sizing error = %v, want positive source-size diagnostic", err)
	}
}
