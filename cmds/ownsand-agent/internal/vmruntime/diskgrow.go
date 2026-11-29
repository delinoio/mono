// SPDX-License-Identifier: FSL-1.1-ALv2

package vmruntime

import "os"

// GrowDiskImage extends a disk image with a sparse truncate. It leaves an
// image that is already at least size bytes unchanged. It never parses the
// image or runs a file system tool.
func GrowDiskImage(path string, size int64) error {
	st, err := os.Stat(path)
	if err != nil {
		return err
	}
	if size <= st.Size() {
		return nil
	}
	return os.Truncate(path, size)
}
