// SPDX-License-Identifier: FSL-1.1-ALv2

package vzrt_test

import (
	"fmt"
	"math"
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
