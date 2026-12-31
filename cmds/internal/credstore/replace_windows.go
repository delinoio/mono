// SPDX-License-Identifier: Apache-2.0

//go:build windows

package credstore

import (
	"context"
	"errors"
	"io"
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
	return s.readWithLockUntil(ctx, retryDeadline, func(path string) ([]byte, error) {
		return readPathWithin(ctx, retryDeadline, path, !retryDeadline.IsZero())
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
	return s.readResult(read(s.Path()))
}

func (s Store) readResult(data []byte, err error) ([]byte, error) {
	if err == nil {
		return data, nil
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) || errors.Is(err, ErrLockTimeout) {
		return nil, err
	}
	return s.read(func(string) ([]byte, error) { return data, err })
}

// readLocked reads the credential file while the caller already holds the
// store lock. The read stops at ctx, retryDeadline or WaitLimit, whichever
// comes first, cancels a stalled overlapped read and closes its handle before
// the caller releases the store lock.
func (s Store) readLocked(ctx context.Context, retryDeadline time.Time) ([]byte, error) {
	return s.readResult(readPathWithin(ctx, retryDeadline, s.Path(), true))
}

// lockedFile is the file interface of a Windows credential read. The file is
// opened for overlapped I/O so a stalled read can be canceled and its handle
// closed before the store lock is released.
type lockedFile interface {
	io.ReadCloser
	SetReadDeadline(time.Time) error
}

// openLockedFile opens the credential file for overlapped I/O. It is a test
// seam: tests replace it to stall a read deterministically.
var openLockedFile = func(path string) (lockedFile, error) {
	f, err := os.OpenFile(path, os.O_RDONLY|windows.FILE_FLAG_OVERLAPPED, 0)
	if err != nil {
		return nil, err
	}
	return f, nil
}

// readPathWithin reads path under the store lock and stops at ctx,
// retryDeadline or WaitLimit, whichever comes first. retrySharing allows
// another attempt after a sharing violation until the short replace retry
// timeout or retryDeadline.
func readPathWithin(ctx context.Context, retryDeadline time.Time, path string, retrySharing bool) ([]byte, error) {
	limit := time.Now().Add(WaitLimit)
	if !retryDeadline.IsZero() && retryDeadline.Before(limit) {
		limit = retryDeadline
	}
	if d, ok := ctx.Deadline(); ok && d.Before(limit) {
		limit = d
	}
	if err := readWaitError(ctx, retryDeadline, limit); err != nil {
		return nil, err
	}
	retryUntil := time.Now().Add(replaceRetryTimeout)
	if !retryDeadline.IsZero() && retryDeadline.Before(retryUntil) {
		retryUntil = retryDeadline
	}
	var sharingErr error
	for {
		if err := readWaitError(ctx, retryDeadline, limit); err != nil {
			return nil, err
		}
		if sharingErr != nil && (!retrySharing || !time.Now().Before(retryUntil)) {
			return nil, sharingErr
		}
		f, err := openLockedFileWithin(ctx, retryDeadline, limit, path)
		if err != nil {
			if retrySharing && errors.Is(err, windows.ERROR_SHARING_VIOLATION) {
				sharingErr = err
				if !time.Now().Before(retryUntil) {
					return nil, sharingErr
				}
				if !waitForRetry(ctx, retryUntil, replaceRetryInterval) {
					if waitErr := operationDeadlineError(ctx, retryDeadline); waitErr != nil {
						return nil, waitErr
					}
					return nil, sharingErr
				}
				continue
			}
			if sharingErr != nil && !retryDeadline.IsZero() && !time.Now().Before(retryDeadline) {
				return nil, sharingErr
			}
			return nil, err
		}
		data, err := readOpenedLockedFile(ctx, retryDeadline, limit, f)
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) || errors.Is(err, ErrLockTimeout) {
			return nil, err
		}
		if sharingErr != nil && !retryDeadline.IsZero() && !time.Now().Before(retryDeadline) {
			return nil, sharingErr
		}
		return data, err
	}
}

func readWaitError(ctx context.Context, retryDeadline, limit time.Time) error {
	if err := operationDeadlineError(ctx, retryDeadline); err != nil {
		return err
	}
	if !time.Now().Before(limit) {
		return errReadTimeout
	}
	return nil
}

// openLockedFileWithin opens path in a goroutine so a stalled CreateFile call
// does not keep the caller waiting past its deadline. The goroutine closes a
// late file handle when the caller already stopped waiting.
//
// Workaround: Windows CreateFile has no cancellation for a pending open. The
// goroutine finishes when the filesystem answers and then closes the handle.
// Remove this when the open can be canceled directly.
func openLockedFileWithin(ctx context.Context, retryDeadline, limit time.Time, path string) (lockedFile, error) {
	if err := readWaitError(ctx, retryDeadline, limit); err != nil {
		return nil, err
	}
	type result struct {
		f   lockedFile
		err error
	}
	done := make(chan result)
	stop := make(chan struct{})
	defer close(stop)
	go func() {
		f, err := openLockedFile(path)
		if err == nil {
			if waitErr := readWaitError(ctx, retryDeadline, limit); waitErr != nil {
				_ = f.Close()
				f = nil
				err = waitErr
			}
		}
		select {
		case done <- result{f: f, err: err}:
		case <-stop:
			if f != nil {
				_ = f.Close()
			}
		}
	}()
	timer := time.NewTimer(time.Until(limit))
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-timer.C:
		if err := readWaitError(ctx, retryDeadline, limit); err != nil {
			return nil, err
		}
		return nil, errReadTimeout
	case r := <-done:
		if r.err == nil {
			if err := readWaitError(ctx, retryDeadline, limit); err != nil {
				_ = r.f.Close()
				return nil, err
			}
		}
		return r.f, r.err
	}
}

// readOpenedLockedFile reads f and stops the caller wait at ctx, retryDeadline
// or limit, whichever comes first. The read runs in a goroutine that owns f
// and closes it when the read returns. Go's Windows poller waits for I/O
// completion after cancellation, so a driver that delays cancellation
// completion must not keep the caller waiting. The caller releases the store
// lock when it stops waiting; a later replacement retries a sharing violation
// while that handle closes.
func readOpenedLockedFile(ctx context.Context, retryDeadline, limit time.Time, f lockedFile) ([]byte, error) {
	if err := readWaitError(ctx, retryDeadline, limit); err != nil {
		_ = f.Close()
		return nil, err
	}
	remaining := time.Until(limit)
	if remaining <= 0 {
		_ = f.Close()
		if err := readWaitError(ctx, retryDeadline, limit); err != nil {
			return nil, err
		}
		return nil, errReadTimeout
	}
	type result struct {
		data []byte
		err  error
	}
	done := make(chan result, 1)
	go func() {
		data, err := readOpenedLockedFileSync(ctx, retryDeadline, limit, f)
		done <- result{data: data, err: err}
	}()
	timer := time.NewTimer(remaining)
	defer timer.Stop()
	expired := timer.C
	select {
	case r := <-done:
		if r.err == nil {
			if err := readWaitError(ctx, retryDeadline, limit); err != nil {
				return nil, err
			}
		}
		return r.data, r.err
	case <-ctx.Done():
		if err := operationDeadlineError(ctx, retryDeadline); err != nil {
			return nil, err
		}
		return nil, context.Canceled
	case <-expired:
		if err := readWaitError(ctx, retryDeadline, limit); err != nil {
			return nil, err
		}
		return nil, context.DeadlineExceeded
	}
}

func readOpenedLockedFileSync(ctx context.Context, retryDeadline, limit time.Time, f lockedFile) ([]byte, error) {
	defer func() { _ = f.Close() }()
	if err := readWaitError(ctx, retryDeadline, limit); err != nil {
		return nil, err
	}
	if err := f.SetReadDeadline(limit); err != nil {
		return nil, err
	}
	if ctx.Done() != nil {
		stop := context.AfterFunc(ctx, func() { _ = f.SetReadDeadline(time.Now()) })
		defer stop()
	}
	data, err := io.ReadAll(f)
	if err != nil {
		if waitErr := readWaitError(ctx, retryDeadline, limit); waitErr != nil && errors.Is(err, os.ErrDeadlineExceeded) {
			return nil, waitErr
		}
		return nil, err
	}
	if err := readWaitError(ctx, retryDeadline, limit); err != nil {
		return nil, err
	}
	return data, nil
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
