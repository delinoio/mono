// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build !linux && !windows

package images

import "golang.org/x/sys/unix"

// chmodLockFile sets mode 0600 on the lock inode that before describes. It is
// a port of the non-Linux Unix enrollment lock repair in package store.
func chmodLockFile(parent int, name string, before *unix.Stat_t) error {
	var access int
	switch {
	case before.Mode&0o400 != 0:
		access = unix.O_RDONLY
	case before.Mode&0o200 != 0:
		access = unix.O_WRONLY
	default:
		// With mode 0000, an ordinary open cannot give us a descriptor.
		// Use the pinned private directory and never follow the final link.
		// The caller checks the inode again when it reopens the file.
		return unix.Fchmodat(parent, name, lockFileMode, unix.AT_SYMLINK_NOFOLLOW)
	}
	fd, err := unix.Openat(parent, name, lockFileOpenFlags|access, 0)
	if err != nil {
		return err
	}
	defer unix.Close(fd)
	if err := verifyLockFileInode(fd, before); err != nil {
		return err
	}
	return unix.Fchmod(fd, lockFileMode)
}
