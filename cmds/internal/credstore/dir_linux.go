// SPDX-License-Identifier: Apache-2.0

package credstore

import "golang.org/x/sys/unix"

func chmodStagedDir(path string) error {
	fd, err := unix.Open(path, unix.O_PATH|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return err
	}
	defer func() { _ = unix.Close(fd) }()
	return chmodPathFD(fd, storeDirMode)
}

func publishStoreDir(staged, dir string) error {
	return unix.Renameat2(unix.AT_FDCWD, staged, unix.AT_FDCWD, dir, unix.RENAME_NOREPLACE)
}
