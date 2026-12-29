// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build windows

package images

import "os"

// openLockFile opens or creates the lock file. Windows file access does not
// depend on POSIX mode bits or the process umask, so no repair is needed.
func openLockFile(path string) (*os.File, error) {
	return os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0o600)
}
