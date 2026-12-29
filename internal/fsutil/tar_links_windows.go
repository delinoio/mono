// SPDX-License-Identifier: Apache-2.0

package fsutil

import (
	"io/fs"
	"os"
	"strings"
	"syscall"
)

func repairTarDirectoryLink(root *os.Root, name string) (err error) {
	defer recoverTarRootPanic(&err)

	// Lstat must inspect the link itself even if its header ended in a slash.
	name = strings.TrimRight(name, `/\`)
	info, err := root.Lstat(name)
	if err != nil {
		return err
	}
	if info.Mode()&fs.ModeSymlink == 0 {
		return nil
	}
	if info.Sys().(*syscall.Win32FileAttributeData).FileAttributes&syscall.FILE_ATTRIBUTE_DIRECTORY != 0 {
		return nil
	}

	// Root.Symlink creates a file link when the target directory is still
	// missing. Create the link again now that the directory is in place.
	target, err := root.Readlink(name)
	if err != nil {
		return err
	}
	if err := root.Remove(name); err != nil {
		return err
	}
	return root.Symlink(target, name)
}
