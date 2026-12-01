// SPDX-License-Identifier: Apache-2.0

//go:build unix

package fsutil

import (
	"os"
	"syscall"
)

type tarDirectoryIdentity struct {
	device uint64
	inode  uint64
}

func identifyTarDirectory(root *os.Root, path string) (tarDirectoryIdentity, error) {
	info, err := root.Stat(path)
	if err != nil {
		return tarDirectoryIdentity{}, err
	}
	// Use the same identity as os.SameFile. The path can have several
	// spellings on a case-insensitive file system.
	stat := info.Sys().(*syscall.Stat_t)
	return tarDirectoryIdentity{device: uint64(stat.Dev), inode: uint64(stat.Ino)}, nil
}
