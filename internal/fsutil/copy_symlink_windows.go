// SPDX-License-Identifier: Apache-2.0

package fsutil

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	"golang.org/x/sys/windows"
)

func copySymlink(link, dst string, info fs.FileInfo) error {
	dstPtr, err := windows.UTF16PtrFromString(extendedSymlinkPath(dst))
	if err != nil {
		return &os.LinkError{Op: "symlink", Old: link, New: dst, Err: err}
	}
	// Keep relative targets relative to the copied link.
	target := filepath.FromSlash(link)
	if filepath.IsAbs(target) {
		target = extendedSymlinkPath(target)
	}
	targetPtr, err := windows.UTF16PtrFromString(target)
	if err != nil {
		return &os.LinkError{Op: "symlink", Old: link, New: dst, Err: err}
	}

	// The source link carries its type even if its target is missing.
	// Go omits the directory bit from FileInfo.Mode for symbolic links.
	attrs := info.Sys().(*syscall.Win32FileAttributeData)
	var flags uint32
	if attrs.FileAttributes&windows.FILE_ATTRIBUTE_DIRECTORY != 0 {
		flags = windows.SYMBOLIC_LINK_FLAG_DIRECTORY
	}
	const allowUnprivilegedCreate = 0x2 // SYMBOLIC_LINK_FLAG_ALLOW_UNPRIVILEGED_CREATE
	err = windows.CreateSymbolicLink(dstPtr, targetPtr, flags|allowUnprivilegedCreate)
	if err == windows.ERROR_INVALID_PARAMETER {
		// Windows versions before 10 version 1703 reject this flag.
		err = windows.CreateSymbolicLink(dstPtr, targetPtr, flags)
	}
	if err != nil {
		return &os.LinkError{Op: "symlink", Old: link, New: dst, Err: err}
	}
	return nil
}

// extendedSymlinkPath keeps long paths usable with CreateSymbolicLink,
// which does not get the path conversion that os.Symlink provides.
func extendedSymlinkPath(path string) string {
	path = filepath.FromSlash(path)
	if strings.HasPrefix(path, `\\?\`) || strings.HasPrefix(path, `\\.\`) || strings.HasPrefix(path, `\??\`) {
		return path
	}
	full, err := windows.FullPath(path)
	// Leave room for an 8.3 file name within the Windows MAX_PATH limit.
	const longPathLimit = 248
	if err != nil || len(full) < longPathLimit {
		return path
	}
	if strings.HasPrefix(full, `\\`) {
		return `\\?\UNC\` + full[2:]
	}
	return `\\?\` + full
}
