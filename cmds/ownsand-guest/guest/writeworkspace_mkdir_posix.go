// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build unix && !linux

package guest

import (
	"golang.org/x/sys/unix"
)

// repairWriteWorkspaceMode gives the workspace in the pinned parent mode 0700,
// whatever the umask removed.
//
// A directory that the umask left readable by its owner is opened without
// following links, compared with the entry that was inspected, and changed
// through the descriptor. A directory without owner read access cannot be
// opened by an ordinary open, and these systems have no descriptor that pins it
// without access, so the mode is changed relative to the pinned parent without
// following a final link, right after the inspection. In that case a
// replacement between the inspection and the change by an account that can
// write the destination directory is still possible, but only when the
// replacement is a directory of this account with no group or other access.
// Remove the second path when a descriptor without access, such as O_SEARCH
// on every supported system, is available.
func repairWriteWorkspaceMode(parent int, name string, origin workspaceOrigin) error {
	var before unix.Stat_t
	if err := unix.Fstatat(parent, name, &before, unix.AT_SYMLINK_NOFOLLOW); err != nil {
		return err
	}
	if !ownedPrivateWorkspaceEntry(&before) {
		return errWriteWorkspaceRejected
	}
	if uint32(before.Mode)&0o777 == uint32(writeReservationDirMode) {
		return nil
	}
	var err error
	if before.Mode&0o400 != 0 {
		err = repairReadableWriteWorkspace(parent, name, &before)
	} else {
		err = unix.Fchmodat(parent, name, uint32(writeReservationDirMode), unix.AT_SYMLINK_NOFOLLOW)
	}
	if err != nil {
		if err != errWriteWorkspaceRejected && origin == createdWorkspace {
			// Do not leave a directory that the helper cannot use. A removal
			// failure leaves it for the next acquisition to repair.
			removePinnedWorkspace(parent, name, &before)
		}
		return err
	}
	return nil
}

func repairReadableWriteWorkspace(parent int, name string, before *unix.Stat_t) error {
	fd, err := unix.Openat(parent, name, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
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
	if !sameWriteWorkspaceInode(before, &pinned) || !ownedPrivateWorkspaceEntry(&pinned) {
		return errWriteWorkspaceRejected
	}
	return unix.Fchmod(fd, uint32(writeReservationDirMode))
}
