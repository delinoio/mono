// SPDX-License-Identifier: FSL-1.1-ALv2

package store

import (
	"errors"
	"os"
	"strconv"

	"golang.org/x/sys/unix"
)

func chmodStateDirectory(parent int, name, path string) error {
	// O_PATH pins a directory even when its mode denies all owner access.
	fd, err := unix.Openat(parent, name, unix.O_PATH|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return err
	}
	defer unix.Close(fd)

	var info unix.Stat_t
	if err := unix.Fstat(fd, &info); err != nil {
		return err
	}
	if err := checkStateDirOwner(&info, path); err != nil {
		return err
	}

	err = unix.Fchmodat(fd, "", stateDirMode, unix.AT_EMPTY_PATH)
	if errors.Is(err, unix.EOPNOTSUPP) || errors.Is(err, unix.EINVAL) {
		// Linux kernels without fchmodat2 or AT_EMPTY_PATH can reach the
		// same open directory through procfs. Remove this fallback when the
		// minimum supported kernel supports fchmodat2 with AT_EMPTY_PATH.
		return os.Chmod("/proc/self/fd/"+strconv.Itoa(fd), stateDirMode)
	}
	return err
}
