// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build unix

package guest

import (
	"errors"
	"io/fs"
	"os"
	"syscall"
)

// fileIdentity names a file independent of its path: the device and the inode
// on Unix guests. The helper records it with the staging file of a write, so
// that a later helper process deletes the path only while it still holds the
// file that the helper created.
//
// Limit: a file system may give a freed inode number to the next new file, so
// a replacement that reuses the inode number of the removed staging file is
// not told apart from it.
type fileIdentity struct {
	Device uint64 `json:"device"`
	Index  uint64 `json:"index"`
}

func identityOfInfo(info fs.FileInfo) (fileIdentity, error) {
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return fileIdentity{}, errors.ErrUnsupported
	}
	return fileIdentity{Device: uint64(st.Dev), Index: uint64(st.Ino)}, nil //nolint:unconvert // the field types differ between Unix systems
}

// isAbsentError reports whether err shows that the looked-up path does not
// exist. On Unix a lookup below a path element that is a regular file fails
// with ENOTDIR, which errors.Is does not map to fs.ErrNotExist. A record
// whose staging or reservation path lies below such an element can never be
// reached again, so cleanup treats it as absent and retires the record.
// Transient errors (EIO and similar) are not absence.
func isAbsentError(err error) bool {
	return errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENOTDIR)
}

// identityOfFile returns the identity of an open file.
func identityOfFile(f *os.File) (fileIdentity, error) {
	info, err := f.Stat()
	if err != nil {
		return fileIdentity{}, err
	}
	return identityOfInfo(info)
}

// identityOfPath returns the identity of the file at path without following
// a symbolic link at the final element.
func identityOfPath(path string) (fileIdentity, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return fileIdentity{}, err
	}
	return identityOfInfo(info)
}

// syncDirectoryEntries flushes the entries of a directory (a file created or
// renamed in it) to stable storage. A file sync does not do that: after a
// power loss, a record that was synced but whose rename was not can be gone.
//
// A file system that cannot synchronize a directory (EINVAL or ENOTSUP) has
// no stronger guarantee to offer, so that answer is not an error. Every other
// failure is returned.
func syncDirectoryEntries(path string) error {
	d, err := os.Open(path)
	if err != nil {
		return err
	}
	serr := syncDirectoryFile(d)
	cerr := d.Close()
	if serr != nil {
		return serr
	}
	return cerr
}

// syncDirectoryFile flushes an open directory with the policy of
// syncDirectoryEntries: EINVAL and ENOTSUP are not errors.
func syncDirectoryFile(d *os.File) error {
	if err := d.Sync(); err != nil && !errors.Is(err, syscall.EINVAL) && !errors.Is(err, syscall.ENOTSUP) {
		return err
	}
	return nil
}
