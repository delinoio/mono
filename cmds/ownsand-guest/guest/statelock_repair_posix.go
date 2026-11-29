// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build unix && !linux

package guest

import "golang.org/x/sys/unix"

func chmodStateLock(parent int, before *unix.Stat_t) error {
	var access int
	switch {
	case before.Mode&0o400 != 0:
		access = unix.O_RDONLY
	case before.Mode&0o200 != 0:
		access = unix.O_WRONLY
	default:
		// An ordinary open cannot give us a descriptor without owner
		// access. Use the pinned private directory without following the
		// final link. The caller verifies the inode after reopening.
		return unix.Fchmodat(parent, stateLockName, stateLockMode, unix.AT_SYMLINK_NOFOLLOW)
	}
	fd, err := unix.Openat(parent, stateLockName, stateLockOpenFlags|access|unix.O_CLOEXEC, 0)
	if err != nil {
		return err
	}
	defer func() { _ = unix.Close(fd) }()
	if err := verifyStateLockInode(fd, before); err != nil {
		return err
	}
	return unix.Fchmod(fd, stateLockMode)
}
