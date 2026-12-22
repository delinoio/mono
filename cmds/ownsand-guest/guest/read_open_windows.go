// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build windows

package guest

import (
	"os"
	"syscall"
)

// openSource opens the source of a read snapshot.
//
// os.Open shares read and write but not delete. statSource opens the same file
// with delete sharing, so a stable file that another application holds open
// with delete access (and that allows reads) passes the stat and then fails
// the data open with ERROR_SHARING_VIOLATION. This open adds FILE_SHARE_DELETE
// to the sharing modes and keeps everything else of os.Open for a read: read
// access only, an existing file, a synchronous handle that a child process
// does not inherit (no security attributes), and FILE_FLAG_BACKUP_SEMANTICS,
// which lets a path that was swapped for a directory open so that the caller
// rejects it as not the validated regular file. A handle that denies read
// sharing still blocks the open, and Windows access checks still apply.
//
// CreateFile does not convert a long path as os.Open does, so the path goes
// through extendedReadPath. The returned error keeps the path that the caller
// passed, not the prefixed form. The caller compares the identity of the
// returned handle with the one that statSource read, so the validated file is
// the file that is copied.
func openSource(path string) (*os.File, error) {
	p, err := syscall.UTF16PtrFromString(extendedReadPath(path))
	if err != nil {
		return nil, &os.PathError{Op: "open", Path: path, Err: err}
	}
	h, err := syscall.CreateFile(p, syscall.GENERIC_READ,
		syscall.FILE_SHARE_READ|syscall.FILE_SHARE_WRITE|syscall.FILE_SHARE_DELETE,
		nil, syscall.OPEN_EXISTING,
		syscall.FILE_ATTRIBUTE_NORMAL|syscall.FILE_FLAG_BACKUP_SEMANTICS, 0)
	if err != nil {
		return nil, &os.PathError{Op: "open", Path: path, Err: err}
	}
	return os.NewFile(uintptr(h), path), nil
}
