// SPDX-License-Identifier: Apache-2.0

//go:build windows

package credstore

import (
	"context"
	"errors"
	"os"
	"time"

	"golang.org/x/sys/windows"

	"github.com/delinoio/mono/internal/atomicfile"
)

// replaceRetryInterval is the pause between two replace attempts.
const replaceRetryInterval = 10 * time.Millisecond

// loadContext reads the credential file under the store lock. Windows can
// deny replacement while a reader has the destination open, so the reader
// must close its handle before releasing the lock.
func (s Store) loadContext(ctx context.Context, retryDeadline time.Time) ([]byte, error) {
	if retryDeadline.IsZero() {
		return s.readWithLockUntil(ctx, retryDeadline, os.ReadFile)
	}
	return s.readWithLockUntil(ctx, retryDeadline, func(path string) ([]byte, error) {
		return readFileRetry(ctx, retryDeadline, path, os.ReadFile)
	})
}

func (s Store) readWithLockUntil(ctx context.Context, retryDeadline time.Time, read func(string) ([]byte, error)) ([]byte, error) {
	unlock, err := s.lockUntil(ctx, retryDeadline)
	if errors.Is(err, os.ErrNotExist) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	defer unlock()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return s.read(read)
}

// readLocked reads the credential file while the caller already holds the
// store lock.
func (s Store) readLocked(ctx context.Context, retryDeadline time.Time) ([]byte, error) {
	return s.read(func(path string) ([]byte, error) {
		return readFileRetry(ctx, retryDeadline, path, os.ReadFile)
	})
}

// readFileRetry reads path with read. The caller holds the store lock. Another
// program can still hold an incompatible handle, so it retries sharing
// violations for a bounded interval.
func readFileRetry(ctx context.Context, deadline time.Time, path string, read func(string) ([]byte, error)) ([]byte, error) {
	retryUntil := time.Now().Add(replaceRetryTimeout)
	if !deadline.IsZero() && deadline.Before(retryUntil) {
		retryUntil = deadline
	}
	var sharingErr error
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if sharingErr != nil && !time.Now().Before(retryUntil) {
			return nil, sharingErr
		}
		data, err := read(path)
		if !errors.Is(err, windows.ERROR_SHARING_VIOLATION) {
			// A retry that finishes after the adoption deadline cannot
			// replace the sharing error that kept the read pending.
			if sharingErr != nil && !deadline.IsZero() && !time.Now().Before(deadline) {
				return nil, sharingErr
			}
			return data, err
		}
		sharingErr = err
		if !waitForRetry(ctx, retryUntil, replaceRetryInterval) {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			return nil, sharingErr
		}
	}
}

// retryTransient runs op once and, while op fails with a transient replace
// error, runs it again after a pause. Each pause is capped at the remaining
// budget, and op never starts at or after the deadline, so the call returns
// the last transient error once the timeout is used up. A nil or
// non-transient error returns at once.
func retryTransient(timeout time.Duration, sleep func(time.Duration), op func() error) error {
	deadline := time.Now().Add(timeout)
	for {
		err := op()
		if err == nil || !atomicfile.IsTransientReplaceError(err) {
			return err
		}
		remaining := time.Until(deadline)
		if remaining <= 0 {
			return err
		}
		sleep(min(replaceRetryInterval, remaining))
		if !time.Now().Before(deadline) {
			return err
		}
	}
}

// removeRetryTimeout bounds the retries of a removal that another program
// blocks for a short time. It is a variable so that tests can shorten it.
var removeRetryTimeout = replaceRetryTimeout

// removeRetrySleep pauses between two removal attempts. Tests replace it.
var removeRetrySleep = time.Sleep

// removeFile deletes path and retries for up to removeRetryTimeout while the
// removal fails with access denied or a sharing violation. A missing file is
// success, any other error returns at once, and after the timeout the last
// removal error is returned.
//
// Workaround: on Windows, DeleteFile fails with ERROR_SHARING_VIOLATION or
// ERROR_ACCESS_DENIED while another program holds the file open without
// FILE_SHARE_DELETE, for the same antivirus and indexer reasons as in
// atomicfile.ReplaceContext. The retry applies only to the credential file removal on
// Windows. Remove it together with the atomicfile.ReplaceContext retry.
func removeFile(path string) error {
	return retryTransient(removeRetryTimeout, removeRetrySleep, func() error {
		err := os.Remove(path)
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	})
}
