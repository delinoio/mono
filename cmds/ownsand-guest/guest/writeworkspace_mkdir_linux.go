// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build linux

package guest

import (
	"errors"
	"os"
	"strconv"

	"golang.org/x/sys/unix"
)

// repairWriteWorkspaceMode gives the workspace in the pinned parent mode 0700,
// whatever the umask removed. O_PATH pins the inode without needing any access
// bit, so it works for a mask such as 0400.
func repairWriteWorkspaceMode(parent int, name string, origin workspaceOrigin) error {
	fd, err := unix.Openat(parent, name, unix.O_PATH|unix.O_NOFOLLOW|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
	if err != nil {
		if isWriteWorkspaceTypeError(err) {
			return errWriteWorkspaceRejected
		}
		return err
	}
	defer func() { _ = unix.Close(fd) }()
	var pinned unix.Stat_t
	if err := unix.Fstat(fd, &pinned); err != nil {
		return err
	}
	if !ownedPrivateWorkspaceEntry(&pinned) {
		return errWriteWorkspaceRejected
	}
	if pinned.Mode&0o777 == uint32(writeReservationDirMode) {
		return nil
	}
	err = unix.Fchmodat(fd, "", uint32(writeReservationDirMode), unix.AT_EMPTY_PATH)
	if errors.Is(err, unix.EOPNOTSUPP) || errors.Is(err, unix.EINVAL) {
		// Linux kernels without fchmodat2 or AT_EMPTY_PATH can reach the
		// pinned inode through procfs. Without procfs the change fails and
		// nothing is changed. Remove this fallback when those kernels are no
		// longer supported.
		err = os.Chmod("/proc/self/fd/"+strconv.Itoa(fd), writeReservationDirMode)
	}
	if err != nil {
		if origin == createdWorkspace {
			// Do not leave a directory that the helper cannot use. A removal
			// failure leaves it for the next acquisition to repair.
			removePinnedWorkspace(parent, name, &pinned)
		}
		return err
	}
	return nil
}
