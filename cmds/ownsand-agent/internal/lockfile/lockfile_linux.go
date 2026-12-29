// SPDX-License-Identifier: FSL-1.1-ALv2

package lockfile

import (
	"errors"
	"os"
	"strconv"

	"golang.org/x/sys/unix"
)

// chmod sets mode 0600 on the lock inode that before describes.
func chmod(parent int, name string, before *unix.Stat_t, noun Noun) error {
	// O_PATH pins the lock inode even when its mode is 0000.
	fd, err := unix.Openat(parent, name, unix.O_PATH|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return err
	}
	defer unix.Close(fd)
	if err := verifyInode(fd, before, noun); err != nil {
		return err
	}
	if err := unix.Fchmodat(fd, "", fileMode, unix.AT_EMPTY_PATH); !errors.Is(err, unix.EOPNOTSUPP) && !errors.Is(err, unix.EINVAL) {
		return err
	}
	// Kernels without fchmodat2 or AT_EMPTY_PATH can reach the same pinned
	// inode through procfs. Remove this fallback once those kernels are out of use.
	return os.Chmod("/proc/self/fd/"+strconv.Itoa(fd), fileMode)
}
