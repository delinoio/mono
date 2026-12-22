// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build windows

package store

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"golang.org/x/sys/windows"

	"github.com/delinoio/mono/internal/atomicfile"
)

const (
	statusLockFile = "status.lock"
	statusWait     = time.Second
	// statusRetryDelay is the pause between two attempts of a status operation
	// that another program blocks for a short time.
	statusRetryDelay = 10 * time.Millisecond
)

func writeStatusFile(ctx context.Context, path string, data []byte) error {
	return writeStatusFileObserved(ctx, path, data, statusWait, nil)
}

// writeStatusFileObserved is writeStatusFile with a test seam: observeMove,
// when set, receives the result of every attempt to move the new report over
// the old one, on the goroutine of the writer, so a test can cancel the writer
// after a replacement fails. wait bounds the publication. Production passes
// statusWait and nil.
func writeStatusFileObserved(ctx context.Context, path string, data []byte, wait time.Duration, observeMove func(error)) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	return atomicfile.WriteFile(path, data, atomicfile.Options{Perm: 0o600, Sync: true, Replace: func(src, dst string) error {
		ctx, cancel := context.WithTimeout(ctx, wait)
		defer cancel()
		lock, err := openStatusLock(ctx, dst, windows.GENERIC_WRITE, windows.OPEN_ALWAYS)
		if err != nil {
			return err
		}
		defer windows.CloseHandle(lock)
		if err := lockStatus(ctx, lock, windows.LOCKFILE_EXCLUSIVE_LOCK); err != nil {
			return err
		}
		defer unlockStatus(lock)
		from, err := statusWindowsPath(src)
		if err != nil {
			return err
		}
		to, err := statusWindowsPath(dst)
		if err != nil {
			return err
		}
		// The temporary file is complete and synced. Never take the old
		// destination away before publishing the new one.
		return retryStatus(ctx, atomicfile.IsTransientReplaceError, func() error {
			err := windows.MoveFileEx(from, to, windows.MOVEFILE_REPLACE_EXISTING|windows.MOVEFILE_WRITE_THROUGH)
			if err != nil {
				err = &os.LinkError{Op: "MoveFileEx", Old: src, New: dst, Err: err}
			}
			if observeMove != nil {
				observeMove(err)
			}
			return err
		})
	}})
}

func readStatusFile(path string) ([]byte, error) {
	return readWindowsStatus(path, statusWait, readStatusData)
}

// readStatusData reads the report through openStatusData.
func readStatusData(path string) ([]byte, error) {
	f, err := openStatusData(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return io.ReadAll(f)
}

// openStatusData opens the report for reading with delete sharing.
//
// Workaround: os.Open on Windows does not set FILE_SHARE_DELETE, so an ordinary
// read makes the deletion of the report fail with ERROR_SHARING_VIOLATION, for
// example in the local wipe of a device removal. Scope: the data handle of
// status.json. Remove it when os.Open shares delete access.
func openStatusData(path string) (*os.File, error) {
	name, err := statusWindowsPath(path)
	if err != nil {
		return nil, err
	}
	// As os.Open does, FILE_FLAG_BACKUP_SEMANTICS lets a directory at path open,
	// so that its read fails. Without it the open fails with
	// ERROR_ACCESS_DENIED, which the reader takes for a publication in progress.
	handle, err := windows.CreateFile(name, windows.GENERIC_READ,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		nil, windows.OPEN_EXISTING, windows.FILE_ATTRIBUTE_NORMAL|windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
	if err != nil {
		return nil, &os.PathError{Op: "open", Path: path, Err: err}
	}
	return os.NewFile(uintptr(handle), path), nil
}

// readWindowsStatus reads the report and waits at most wait for a
// publication in progress. Production passes statusWait; tests that check the
// wait order, not its bound, pass a longer wait.
func readWindowsStatus(path string, wait time.Duration, read func(string) ([]byte, error)) ([]byte, error) {
	return readWindowsStatusObserved(path, wait, read, nil)
}

// readWindowsStatusObserved is readWindowsStatus with a test seam: observeLock,
// when set, receives the result of every attempt to take the shared lock, so
// a test can tell that the reader contended with a publisher before the
// publisher releases the lock. Production passes nil.
func readWindowsStatusObserved(path string, wait time.Duration, read func(string) ([]byte, error), observeLock func(error)) ([]byte, error) {
	data, err := read(path)
	if !errors.Is(err, fs.ErrNotExist) && !atomicfile.IsTransientReplaceError(err) {
		return data, err
	}
	// Windows can return FILE_NOT_FOUND while a replacement is in progress.
	// The writer holds the exclusive lock across the move. An ordinary read
	// needs no lock, but a failed open must recheck under a shared lock before
	// reporting absence. Keep this workaround while Windows can expose the
	// rename gap. Readers never create the lock file.
	ctx, cancel := context.WithTimeout(context.Background(), wait)
	defer cancel()
	lock, lockErr := openStatusLock(ctx, path, windows.GENERIC_READ, windows.OPEN_EXISTING)
	if errors.Is(lockErr, fs.ErrNotExist) {
		return data, err
	}
	if lockErr != nil {
		return nil, lockErr
	}
	defer windows.CloseHandle(lock)
	if err := lockStatusObserved(ctx, lock, 0, observeLock); err != nil {
		return nil, err
	}
	defer unlockStatus(lock)
	err = retryStatus(ctx, atomicfile.IsTransientReplaceError, func() error {
		data, err = read(path)
		return err
	})
	return data, err
}

func openStatusLock(ctx context.Context, path string, access, disposition uint32) (windows.Handle, error) {
	path = filepath.Join(filepath.Dir(path), statusLockFile)
	name, err := statusWindowsPath(path)
	if err != nil {
		return windows.InvalidHandle, err
	}
	// Reset can delete this file even while a status reader holds it.
	var handle windows.Handle
	err = retryStatus(ctx, atomicfile.IsTransientReplaceError, func() error {
		handle, err = windows.CreateFile(name, access,
			windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
			nil, disposition, windows.FILE_ATTRIBUTE_NORMAL, 0)
		return err
	})
	if err != nil {
		return windows.InvalidHandle, &os.PathError{Op: "open status lock", Path: path, Err: err}
	}
	return handle, nil
}

func lockStatus(ctx context.Context, handle windows.Handle, flags uint32) error {
	return lockStatusObserved(ctx, handle, flags, nil)
}

// lockStatusObserved takes the status lock and passes the result of each
// LockFileEx attempt to observe when it is not nil.
func lockStatusObserved(ctx context.Context, handle windows.Handle, flags uint32, observe func(error)) error {
	isBusy := func(err error) bool { return errors.Is(err, windows.ERROR_LOCK_VIOLATION) }
	err := retryStatus(ctx, isBusy, func() error {
		err := windows.LockFileEx(handle, flags|windows.LOCKFILE_FAIL_IMMEDIATELY, 0, 1, 0, new(windows.Overlapped))
		if observe != nil {
			observe(err)
		}
		return err
	})
	if err != nil {
		return fmt.Errorf("store: lock status publication: %w", err)
	}
	return nil
}

func unlockStatus(handle windows.Handle) {
	_ = windows.UnlockFileEx(handle, 0, 1, 0, new(windows.Overlapped))
}

func retryStatus(ctx context.Context, retry func(error) bool, operation func() error) error {
	var lastErr error
	for {
		if err := ctx.Err(); err != nil {
			return errors.Join(lastErr, err)
		}
		lastErr = operation()
		if !retry(lastErr) {
			return lastErr
		}
		timer := time.NewTimer(statusRetryDelay)
		select {
		case <-ctx.Done():
			timer.Stop()
		case <-timer.C:
		}
	}
}

// The Win32 calls need extended paths for long names, as os.Rename does.
func statusWindowsPath(path string) (*uint16, error) {
	full, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	switch {
	case len(full) < 248, strings.HasPrefix(full, `\\?\`), strings.HasPrefix(full, `\\.\`), strings.HasPrefix(full, `\??\`):
	case strings.HasPrefix(full, `\\`):
		full = `\\?\UNC\` + full[2:]
	default:
		full = `\\?\` + full
	}
	return windows.UTF16PtrFromString(full)
}
