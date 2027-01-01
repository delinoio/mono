// SPDX-License-Identifier: Apache-2.0

package credstore

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/delinoio/mono/internal/filelock"
)

// LockFileName is the name of the lock file that serializes access to the
// credential store across processes. It never holds a secret.
const LockFileName = "credentials.lock"

// RefreshLockFileName is the name of the lock file of LockRefresh. It never
// holds a secret.
const RefreshLockFileName = "refresh.lock"

// lockTimeout bounds the wait for the store lock. Holders only run local file
// operations, so a longer wait means that a holder is stuck.
const lockTimeout = 30 * time.Second

// WaitLimit is the longest wait that a context-aware load grants itself: for
// the store lock on Windows and for the file read on Linux and macOS. Callers
// bound Load retry deadlines with it.
const WaitLimit = lockTimeout

// lockPollInterval is the pause between attempts to take a held lock.
const lockPollInterval = 5 * time.Millisecond

// ErrLockTimeout reports that the wait for the credential store lock reached
// its deadline.
var ErrLockTimeout = errors.New("credstore: timed out waiting for the credential store lock")

// lock takes the cross-process store lock and returns a function that
// releases it. The store directory must exist. The lock is
// an advisory OS file lock on a separate lock file, so the credential file
// can still be replaced atomically while the lock is held, and the OS
// releases the lock when the process exits.
func (s Store) lock() (func(), error) {
	return s.lockUntil(context.Background(), time.Now().Add(lockTimeout))
}

func (s Store) lockUntil(ctx context.Context, retryDeadline time.Time) (func(), error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	f, err := openLockFile(filepath.Join(s.Dir, LockFileName))
	if err != nil {
		return nil, fmt.Errorf("credstore: open lock file: %w", err)
	}
	if limit := time.Now().Add(lockTimeout); limit.Before(retryDeadline) {
		retryDeadline = limit
	}
	return lockFileUntil(ctx, f, retryDeadline, tryLockFileFn)
}

// LockRefresh takes a second cross-process lock of the store and returns the
// function that releases it. A program holds it while it spends a rotating
// refresh token: from the read of the token, through the network request, to
// the write of its replacement. The store lock stays free meanwhile, so other
// processes can still read the credentials. Take LockRefresh before any call
// that takes the store lock, never after it. The wait ends at the
// cancellation of ctx or at retryDeadline, whichever comes first.
func (s Store) LockRefresh(ctx context.Context, retryDeadline time.Time) (func(), error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := s.prepareDir(); err != nil {
		return nil, err
	}
	f, err := openLockFile(filepath.Join(s.Dir, RefreshLockFileName))
	if err != nil {
		return nil, fmt.Errorf("credstore: open refresh lock file: %w", err)
	}
	return lockFileUntil(ctx, f, retryDeadline, tryLockFileFn)
}

// tryLockFileFn is the lock attempt that lockUntil makes. It is a test seam:
// tests wrap it to observe that a contender made a failed attempt on a held
// lock. Production code never reassigns it, so behavior is the same as
// calling filelock.TryLock directly.
var tryLockFileFn = filelock.TryLock

func lockFileUntil(ctx context.Context, f *os.File, retryDeadline time.Time, tryLock func(*os.File) (bool, error)) (func(), error) {
	release := func() {
		_ = unlockFile(f)
		_ = f.Close()
	}
	// Allow one immediate attempt, including during a final credential read
	// at the retry deadline.
	ok, err := tryLock(f)
	for err == nil && !ok {
		if !waitForRetry(ctx, retryDeadline, lockPollInterval) {
			_ = f.Close()
			return nil, lockDeadlineError(ctx)
		}
		ok, err = tryLock(f)
		if ok && !time.Now().Before(retryDeadline) {
			// The attempt succeeded at or after the deadline. Give the lock
			// back and report the deadline the same way as a declined retry.
			release()
			return nil, lockDeadlineError(ctx)
		}
	}
	if err != nil {
		_ = f.Close()
		return nil, fmt.Errorf("credstore: lock: %w", err)
	}
	return release, nil
}

// lockDeadlineError classifies the end of the wait for the store lock at the
// retry deadline. A finished caller context wins. The retry deadline can equal
// the caller deadline, and the clock can reach that instant before the
// context's own timer marks the context done, so ctx.Err is still nil. The
// caller deadline wins that tie too. Otherwise only the store deadline
// expired, which is ErrLockTimeout.
func lockDeadlineError(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if d, ok := ctx.Deadline(); ok && !time.Now().Before(d) {
		return context.DeadlineExceeded
	}
	return ErrLockTimeout
}

// waitForRetry reports whether another attempt can start after the delay.
func waitForRetry(ctx context.Context, deadline time.Time, delay time.Duration) bool {
	remaining := time.Until(deadline)
	if remaining <= 0 {
		return false
	}
	timer := time.NewTimer(min(remaining, delay))
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return ctx.Err() == nil && time.Now().Before(deadline)
	}
}
