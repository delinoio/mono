// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build !linux && !windows

package store

import "golang.org/x/sys/unix"

func chmodStateDirectory(parent int, name, path string) error {
	var info unix.Stat_t
	if err := unix.Fstatat(parent, name, &info, unix.AT_SYMLINK_NOFOLLOW); err != nil {
		return err
	}
	if info.Mode&unix.S_IFMT != unix.S_IFDIR {
		return unix.ENOTDIR
	}
	if err := checkStateDirOwner(&info, path); err != nil {
		return err
	}
	// Opening an inaccessible directory can fail even for its owner.
	// Keep the final link from being followed if the entry is replaced.
	return unix.Fchmodat(parent, name, stateDirMode, unix.AT_SYMLINK_NOFOLLOW)
}
