// SPDX-License-Identifier: FSL-1.1-ALv2

package vmruntime

import (
	"fmt"
	"os"
)

// CheckSnapshotDiskBytes checks the actual virtual capacity of a snapshot
// disk against the requested disk size. The recorded disk size of an old
// snapshot can be smaller than its image: older agents created a sandbox from
// a base disk that was larger than the request and saved the request as the
// snapshot's disk size. A restore cannot shrink the image, so a request below
// the actual capacity must fail before the runtime registers a VM, attaches a
// disk or restores a memory state. A request that covers the capacity keeps
// the restore rules of MemoryRestoreEligible and the grow-only disk
// preparation. The error is a *DiskSizeError, which wraps ErrUnsupported.
//
// capacityBytes is the capacity of the disk that the runtime attaches: the
// logical length of a raw disk, the data size of a fixed VHD without its
// footer, or the size of a macOS guest disk image.
func CheckSnapshotDiskBytes(capacityBytes, requestedGiB int64) error {
	const gib = 1 << 30
	requiredGiB := capacityBytes / gib
	if capacityBytes%gib != 0 {
		requiredGiB++
	}
	if requestedGiB >= requiredGiB {
		return nil
	}
	return &DiskSizeError{Kind: DiskSizeSnapshot, RequestedGiB: requestedGiB, RequiredGiB: requiredGiB}
}

// CheckSnapshotRawDiskSize checks the logical size (sparse regions included)
// of the raw snapshot disk at path against the requested disk size. A missing
// or irregular disk is a damaged snapshot, not an unsupported host, so the
// error does not wrap ErrUnsupported.
func CheckSnapshotRawDiskSize(path string, requestedGiB int64) error {
	info, err := os.Stat(path)
	if err != nil {
		return fmt.Errorf("check the snapshot disk: %w", err)
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("check the snapshot disk: %s is not a regular file", info.Name())
	}
	return CheckSnapshotDiskBytes(info.Size(), requestedGiB)
}
