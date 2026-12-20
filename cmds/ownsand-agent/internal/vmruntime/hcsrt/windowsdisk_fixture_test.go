// SPDX-License-Identifier: FSL-1.1-ALv2

package hcsrt_test

import "fmt"

// Disk sizing of the Windows lifecycle fixture (TestHyperVWindowsIntegration).
//
// The positive creates (the base-image create and the create from its
// snapshot) request the rounded virtual size of the configured image plus
// windowsFixtureHeadroomGiB, so the runtime always grows the disk and the
// test sees C: grow, whatever size the image was built with. Both sandboxes
// stay live until teardown, so together they must fit the device disk budget
// of the fixture.
const (
	// windowsFixtureHeadroomGiB is the growth that every positive request
	// adds to the rounded image size.
	windowsFixtureHeadroomGiB = 8
	// windowsFixturePartitionAllowanceGiB is the space of the grown disk
	// that the C: partition may leave outside itself (recovery and EFI
	// partitions).
	windowsFixturePartitionAllowanceGiB = 2
	// windowsFixtureDeviceDiskGiB is the disk budget that the fixture's
	// device limits grant.
	windowsFixtureDeviceDiskGiB = 200
	// windowsFixtureLiveSandboxes is the number of positive sandboxes that
	// are live at the same time.
	windowsFixtureLiveSandboxes = 2
	// windowsFixtureMaxRequestGiB is the largest request that fits the
	// device budget for every live sandbox.
	windowsFixtureMaxRequestGiB = windowsFixtureDeviceDiskGiB / windowsFixtureLiveSandboxes
	// windowsFixtureMaxImageGiB is the largest rounded image size whose
	// request still fits windowsFixtureMaxRequestGiB.
	windowsFixtureMaxImageGiB = windowsFixtureMaxRequestGiB - windowsFixtureHeadroomGiB
	// windowsFixtureMinImageBytes is the image size at or below which the
	// metadata cannot describe a bootable Windows disk; the fixture also
	// uses it as the size of its undersized negative request.
	windowsFixtureMinImageBytes = int64(1) << 30
)

// windowsFixtureDisk is the disk sizing that the fixture derives from the
// image metadata, in whole GiB.
type windowsFixtureDisk struct {
	// RequestGiB is the disk size of both positive creates, and the exact
	// size that the guest reports for its disk.
	RequestGiB int64
	// PartitionThresholdGiB is the size that C: must reach after the growth.
	// It exceeds the virtual size of the original image and keeps the
	// windowsFixturePartitionAllowanceGiB allowance below RequestGiB.
	PartitionThresholdGiB int64
}

// windowsFixtureDiskFor derives the fixture's disk sizing from the virtual
// size of the configured image (images.Metadata.DiskBytes). It rejects a size
// at or below 1 GiB and one whose rounded size is above
// windowsFixtureMaxImageGiB, before any conversion back to bytes.
func windowsFixtureDiskFor(diskBytes int64) (windowsFixtureDisk, error) {
	if diskBytes <= windowsFixtureMinImageBytes {
		return windowsFixtureDisk{}, fmt.Errorf("the image metadata reports a %d-byte disk, which is not above 1 GiB; rebuild the image", diskBytes)
	}
	// Round up with quotient and remainder, so a size near the maximum
	// signed 64-bit value cannot overflow.
	const gib = int64(1) << 30
	imageGiB := diskBytes / gib
	if diskBytes%gib != 0 {
		imageGiB++
	}
	if imageGiB > windowsFixtureMaxImageGiB {
		return windowsFixtureDisk{}, fmt.Errorf(
			"the image disk is %d bytes (%d GiB rounded up), above the fixture limit of %d GiB: two live sandboxes of the image size plus %d GiB must fit the %d GiB device disk budget",
			diskBytes, imageGiB, windowsFixtureMaxImageGiB, windowsFixtureHeadroomGiB, windowsFixtureDeviceDiskGiB)
	}
	request := imageGiB + windowsFixtureHeadroomGiB
	return windowsFixtureDisk{RequestGiB: request, PartitionThresholdGiB: request - windowsFixturePartitionAllowanceGiB}, nil
}
