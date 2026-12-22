// SPDX-License-Identifier: FSL-1.1-ALv2

package guest

import (
	"os"

	"golang.org/x/sys/unix"
)

// syncFileSystemOf flushes the whole file system that holds the directory path,
// which includes the entries of directories that the helper may not open.
// Kernels before Linux 5.8 do not report writeback errors from syncfs.
func syncFileSystemOf(path string) error {
	d, err := os.Open(path)
	if err != nil {
		return err
	}
	serr := unix.Syncfs(int(d.Fd()))
	cerr := d.Close()
	if serr != nil {
		return serr
	}
	return cerr
}
