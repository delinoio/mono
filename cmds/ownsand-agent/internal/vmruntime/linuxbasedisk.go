// SPDX-License-Identifier: FSL-1.1-ALv2

package vmruntime

import (
	"fmt"
	"io/fs"
	"os"
)

// CheckLinuxBaseDiskSize checks a raw Linux base disk's logical size, including
// sparse regions, against the requested capacity.
func CheckLinuxBaseDiskSize(path string, requestedGiB int64) error {
	info, err := os.Stat(path)
	if err != nil {
		return fmt.Errorf("%w: the Linux base image is missing", ErrUnsupported)
	}
	return checkLinuxBaseDiskInfo(info, requestedGiB)
}

// checkLinuxBaseDiskInfo applies the size check to already-stat'ed file
// information so tests can cover multi-GiB logical sizes without creating
// files that could allocate disk space.
func checkLinuxBaseDiskInfo(info fs.FileInfo, requestedGiB int64) error {
	if !info.Mode().IsRegular() {
		return fmt.Errorf("%w: the Linux base image is missing", ErrUnsupported)
	}
	const gib = 1 << 30
	size := info.Size()
	requiredGiB := size / gib
	if size%gib != 0 {
		requiredGiB++
	}
	if requestedGiB >= requiredGiB {
		return nil
	}
	return &DiskSizeError{Kind: DiskSizeLinuxBase, RequestedGiB: requestedGiB, RequiredGiB: requiredGiB}
}
