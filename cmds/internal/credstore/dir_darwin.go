// SPDX-License-Identifier: Apache-2.0

package credstore

import "golang.org/x/sys/unix"

func chmodStagedDir(path string) error {
	return unix.Fchmodat(unix.AT_FDCWD, path, storeDirMode, unix.AT_SYMLINK_NOFOLLOW)
}

func publishStoreDir(staged, dir string) error {
	return unix.RenameatxNp(unix.AT_FDCWD, staged, unix.AT_FDCWD, dir, unix.RENAME_EXCL)
}
