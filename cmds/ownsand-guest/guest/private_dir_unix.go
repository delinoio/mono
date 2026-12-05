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

// privateFileMode is the mode of every file that the helper creates for its
// own state and later reopens, such as a read snapshot.
const privateFileMode = 0o600

// repairPrivateDir gives a directory that the helper just created itself, for
// example with os.MkdirTemp, mode 0700 regardless of the process umask. A
// restrictive umask such as 0200 would otherwise leave it without owner write
// access, so the helper could not create the snapshot inside it.
func repairPrivateDir(dir string) error {
	return os.Chmod(dir, privateDirMode)
}

// repairPrivateFile gives an open file that the helper just created mode 0600
// regardless of the process umask. A restrictive umask such as 0400 would
// otherwise leave a snapshot without owner read access, so the helper could not
// reopen it for the chunk reads.
func repairPrivateFile(f *os.File) error {
	return f.Chmod(privateFileMode)
}
