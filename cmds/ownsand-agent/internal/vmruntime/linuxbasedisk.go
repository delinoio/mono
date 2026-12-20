// SPDX-License-Identifier: FSL-1.1-ALv2

package vmruntime

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
)

// CheckLinuxBaseDiskSize checks a raw Linux base disk's logical size, including
// sparse regions, against the requested capacity.
//
// An absent path reports ErrUnsupported (the host has no base image). Any other
// lookup failure (permissions, a symlink loop, an I/O error) does not wrap
// ErrUnsupported, because the image may exist: the error keeps the underlying
// cause for errors.Is and for the agent log, and the sandbox manager reports
// it to the client as the generic internal failure without the host path.
func CheckLinuxBaseDiskSize(path string, requestedGiB int64) error {
	info, err := os.Stat(path)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("%w: the Linux base image is missing", ErrUnsupported)
		}
		return fmt.Errorf("the Linux base image lookup failed: %w", err)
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
