// SPDX-License-Identifier: FSL-1.1-ALv2

package vmruntime

import "os"

// GrowDiskImage extends a disk image to size bytes with a sparse truncate.
// An image of that size or larger keeps its size. This only changes the file
// length, so the host never parses the image or runs a file system tool on it.
func GrowDiskImage(path string, size int64) error {
	info, err := os.Stat(path)
	if err != nil {
		return err
	}
	if size <= info.Size() {
		return nil
	}
	return os.Truncate(path, size)
}
