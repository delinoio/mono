// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build unix

package guest

import (
	"errors"
	"os"
	"path/filepath"
	"syscall"
)

// privateDirMode is the mode of every directory that the helper creates for
// its own state.
const privateDirMode = 0o700

// mkdirPrivateAll creates dir and its missing parents like os.MkdirAll, and
// gives each directory that this call created mode 0700 regardless of the
// process umask. A restrictive umask such as 0200 would otherwise leave the
// new directory without owner write access, so the helper could not create
// its lock or snapshot directories inside it. It never changes the mode of a
// directory that already exists, and it does not touch the process umask.
func mkdirPrivateAll(dir string) error {
	info, err := os.Stat(dir)
	if err == nil {
		if info.IsDir() {
			return nil
		}
		return &os.PathError{Op: "mkdir", Path: dir, Err: syscall.ENOTDIR}
	}
	if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if parent := filepath.Dir(dir); parent != dir {
		if err := mkdirPrivateAll(parent); err != nil {
			return err
		}
	}
	if err := os.Mkdir(dir, privateDirMode); err != nil {
		// A concurrent creator won the race: accept a directory, as MkdirAll does.
		if lstat, serr := os.Lstat(dir); serr == nil && lstat.IsDir() {
			return nil
		}
		return err
	}
	// Mkdir applied the umask, so restore the owner access it may have removed.
	return os.Chmod(dir, privateDirMode)
}
