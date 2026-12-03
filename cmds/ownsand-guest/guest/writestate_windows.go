// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build windows

package guest

import (
	"errors"
	"io/fs"
	"os"
	"syscall"
)

// fileIdentity names a file independent of its path: the volume serial number
// (Device) and the 64-bit file index (Index) of GetFileInformationByHandle on
// Windows guests. The helper records it with the staging file of a write, so
// that a later helper process deletes the path only while it still holds the
// file that the helper created. It uses only the standard syscall package.
//
// Limit: a file system may give a freed file index to the next new file, so a
// replacement that reuses the index of the removed staging file is not told
// apart from it.
type fileIdentity struct {
	Device uint64 `json:"device"`
	Index  uint64 `json:"index"`
}

func identityOfHandle(h syscall.Handle) (fileIdentity, error) {
	var info syscall.ByHandleFileInformation
	if err := syscall.GetFileInformationByHandle(h, &info); err != nil {
		return fileIdentity{}, err
	}
	return fileIdentity{
		Device: uint64(info.VolumeSerialNumber),
		Index:  uint64(info.FileIndexHigh)<<32 | uint64(info.FileIndexLow),
	}, nil
}

// isAbsentError reports whether err shows that the looked-up path does not
// exist. The Windows mapping of missing paths is unchanged.
func isAbsentError(err error) bool { return errors.Is(err, fs.ErrNotExist) }

// identityOfFile returns the identity of an open file.
func identityOfFile(f *os.File) (fileIdentity, error) {
	return identityOfHandle(syscall.Handle(f.Fd()))
}

// identityOfPath returns the identity of the file at path without following
// a reparse point at the final element. The handle asks for no access and
// shares every mode, so it neither fails on nor blocks a file that is open
// elsewhere.
func identityOfPath(path string) (fileIdentity, error) {
	// Match the long paths that os.OpenFile accepts when it creates staging.
	p, err := syscall.UTF16PtrFromString(extendedPath(path))
	if err != nil {
		return fileIdentity{}, err
	}
	h, err := syscall.CreateFile(p, 0,
		syscall.FILE_SHARE_READ|syscall.FILE_SHARE_WRITE|syscall.FILE_SHARE_DELETE,
		nil, syscall.OPEN_EXISTING,
		syscall.FILE_FLAG_BACKUP_SEMANTICS|syscall.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if err != nil {
		return fileIdentity{}, &os.PathError{Op: "open", Path: path, Err: err}
	}
	defer syscall.CloseHandle(h)
	return identityOfHandle(h)
}

// syncDirectoryEntries does nothing on Windows guests: NTFS offers no
// directory flush through the standard library, and the file sync of a record
// already flushes the file metadata that its rename depends on. Remove this
// no-op when a documented Windows directory flush is adopted.
func syncDirectoryEntries(string) error { return nil }
