// SPDX-License-Identifier: Apache-2.0

//go:build windows

package login

import (
	"errors"
	"os"
	"path/filepath"

	"golang.org/x/sys/windows"

	"github.com/delinoio/mono/internal/atomicfile"
)

// replacing reports whether a file operation on the index failed with err
// possibly because a writer replaces the index at this moment.
//
// Workaround: on Windows, opening a file that a rename replaces can fail with
// access denied, a sharing violation or file not found. The Go toolchain treats
// the same errors as temporary (cmd/internal/robustio). Scope: access to the
// index without the lock. Remove it when the index is no longer replaced by a
// rename.
func (s *Store) replacing(err error) bool {
	if errors.Is(err, os.ErrNotExist) {
		// Every writer creates the lock file first. Without it, nothing was
		// ever saved.
		_, lockErr := os.Stat(filepath.Join(s.dir, lockName))
		return lockErr == nil
	}
	return atomicfile.IsTransientReplaceError(err)
}

func openLock(path string) (*os.File, error) {
	return os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0o600)
}

// tryLock reports false when another handle holds the lock.
func tryLock(f *os.File) (bool, error) {
	err := windows.LockFileEx(windows.Handle(f.Fd()), windows.LOCKFILE_EXCLUSIVE_LOCK|windows.LOCKFILE_FAIL_IMMEDIATELY, 0, 1, 0, new(windows.Overlapped))
	if errors.Is(err, windows.ERROR_LOCK_VIOLATION) {
		return false, nil
	}
	return err == nil, err
}
