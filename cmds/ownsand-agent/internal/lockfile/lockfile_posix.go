// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build !linux && !windows

package lockfile

import "golang.org/x/sys/unix"

// chmod sets mode 0600 on the lock inode that before describes.
func chmod(parent int, name string, before *unix.Stat_t, noun Noun) error {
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
		return unix.Fchmodat(parent, name, fileMode, unix.AT_SYMLINK_NOFOLLOW)
	}
	fd, err := unix.Openat(parent, name, openFlags|access, 0)
	if err != nil {
		return err
	}
	defer unix.Close(fd)
	if err := verifyInode(fd, before, noun); err != nil {
		return err
	}
	return unix.Fchmod(fd, fileMode)
}
