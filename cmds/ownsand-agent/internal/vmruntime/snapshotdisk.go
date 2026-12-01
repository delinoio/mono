// SPDX-License-Identifier: FSL-1.1-ALv2

package vmruntime

import (
	"fmt"
	"os"
)

// CheckRawSnapshotDiskSize checks the logical length of the prepared disk,
// including sparse regions, before the runtime attaches it.
func CheckRawSnapshotDiskSize(path string, requestedBytes int64) error {
	info, err := os.Stat(path)
	if err != nil {
		return fmt.Errorf("stat copied snapshot disk: %w", err)
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("copied snapshot disk is not a regular file")
	}
	return CheckSnapshotDiskCapacity(info.Size(), requestedBytes)
}

// CheckSnapshotDiskCapacity compares the guest-visible size of a prepared
// snapshot disk with the requested allocation.
func CheckSnapshotDiskCapacity(requiredBytes, requestedBytes int64) error {
	if requiredBytes > requestedBytes {
		return fmt.Errorf("%w: the snapshot disk requires %d bytes, but the request allocates %d bytes",
			ErrUnsupported, requiredBytes, requestedBytes)
	}
	return nil
}
