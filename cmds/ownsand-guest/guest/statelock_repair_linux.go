// SPDX-License-Identifier: FSL-1.1-ALv2

package guest

import (
	"errors"
	"os"
	"strconv"

	"golang.org/x/sys/unix"
)

func chmodStateLock(parent int, before *unix.Stat_t) error {
	// O_PATH pins the inode even if the file has no read or write access.
	fd, err := unix.Openat(parent, stateLockName, unix.O_PATH|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return err
	}
	defer func() { _ = unix.Close(fd) }()
	if err := verifyStateLockInode(fd, before); err != nil {
		return err
	}
	err = unix.Fchmodat(fd, "", stateLockMode, unix.AT_EMPTY_PATH)
	if errors.Is(err, unix.EOPNOTSUPP) || errors.Is(err, unix.EINVAL) {
		// Linux kernels without fchmodat2 or AT_EMPTY_PATH can reach the
		// pinned inode through procfs. Remove this fallback when those
		// kernels are no longer supported.
		return os.Chmod("/proc/self/fd/"+strconv.Itoa(fd), stateLockMode)
	}
	return err
}
