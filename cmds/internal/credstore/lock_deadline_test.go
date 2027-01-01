// SPDX-License-Identifier: Apache-2.0

package credstore

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"testing/synctest"
	"time"

	"github.com/delinoio/mono/internal/filelock"
)

func TestLockRetryDeadline(t *testing.T) {
	t.Parallel()
	type attempt struct {
		duration time.Duration
		acquires bool
	}
	for _, tc := range []struct {
		name        string
		budget      time.Duration
		attempts    []attempt
		wantElapsed time.Duration
		wantTimeout bool
	}{
		{
			name:     "immediate attempt at deadline",
			attempts: []attempt{{acquires: true}},
		},
		{
			name:        "poll capped at remaining budget",
			budget:      lockTimeout,
			attempts:    []attempt{{duration: lockTimeout - 2*time.Millisecond}},
			wantElapsed: lockTimeout,
			wantTimeout: true,
		},
		{
			name:        "initial contention outlasts budget",
			budget:      lockTimeout,
			attempts:    []attempt{{duration: lockTimeout + 3*time.Millisecond}},
			wantElapsed: lockTimeout + 3*time.Millisecond,
			wantTimeout: true,
		},
		{
			name:        "retry acquires before deadline",
			budget:      lockPollInterval + 2*time.Millisecond,
			attempts:    []attempt{{}, {duration: time.Millisecond, acquires: true}},
			wantElapsed: lockPollInterval + time.Millisecond,
		},
		{
			name:        "retry acquires at deadline",
			budget:      lockPollInterval + 2*time.Millisecond,
			attempts:    []attempt{{}, {duration: 2 * time.Millisecond, acquires: true}},
			wantElapsed: lockPollInterval + 2*time.Millisecond,
			wantTimeout: true,
		},
		{
			name:        "retry acquires after deadline",
			budget:      lockPollInterval + 2*time.Millisecond,
			attempts:    []attempt{{}, {duration: 3 * time.Millisecond, acquires: true}},
			wantElapsed: lockPollInterval + 3*time.Millisecond,
			wantTimeout: true,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			f, err := openLockFile(filepath.Join(dir, LockFileName))
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = f.Close() })
			synctest.Test(t, func(t *testing.T) {
				start := time.Now()
				attempts := 0
				release, err := lockFileUntil(t.Context(), f, start.Add(tc.budget), func(f *os.File) (bool, error) {
					if attempts >= len(tc.attempts) {
						t.Fatal("unexpected lock attempt")
					}
					step := tc.attempts[attempts]
					attempts++
					time.Sleep(step.duration)
					if step.acquires {
						return filelock.TryLock(f)
					}
					return false, nil
				})
				if release != nil {
					defer release()
				}
				if elapsed := time.Since(start); elapsed != tc.wantElapsed {
					t.Errorf("elapsed = %v, want %v", elapsed, tc.wantElapsed)
				}
				if attempts != len(tc.attempts) {
					t.Errorf("made %d attempts, want %d", attempts, len(tc.attempts))
				}
				if tc.wantTimeout {
					if !errors.Is(err, ErrLockTimeout) || release != nil {
						t.Fatalf("got error %v and release function present = %t, want ErrLockTimeout and nil release", err, release != nil)
					}
					if err := f.Close(); !errors.Is(err, os.ErrClosed) {
						t.Fatalf("expected the lock handle to be closed, got Close error %v", err)
					}
					if !contenderAcquires(t, dir) {
						t.Fatal("a later contender could not acquire the lock after timeout")
					}
					return
				}
				if err != nil || release == nil {
					t.Fatalf("lock did not succeed: %v", err)
				}
				if contenderAcquires(t, dir) {
					t.Fatal("a contender acquired the lock while it was held")
				}
			})
		})
	}
}

// TestLockCallerDeadlineEqualToRetryDeadline covers a caller deadline that is
// also the retry deadline. The wait can end at that instant before the
// context timer marks the context done, and the caller still has to get its
// own deadline error and not ErrLockTimeout.
func TestLockCallerDeadlineEqualToRetryDeadline(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	held := func(*os.File) (bool, error) { return false, nil }
	for i := range 500 {
		// lockFileUntil closes the handle on timeout, so open one per attempt.
		f, err := openLockFile(filepath.Join(dir, LockFileName))
		if err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithTimeout(t.Context(), time.Millisecond)
		deadline, _ := ctx.Deadline()
		_, err = lockFileUntil(ctx, f, deadline, held)
		cancel()
		if !errors.Is(err, context.DeadlineExceeded) || errors.Is(err, ErrLockTimeout) {
			t.Fatalf("attempt %d: got %v, want the caller deadline", i, err)
		}
	}
}

// deadlineOnlyContext reports a deadline while Err stays nil. It models the
// instant at which the clock has reached the caller deadline but the context's
// own timer has not marked the context done yet.
type deadlineOnlyContext struct {
	context.Context
	deadline time.Time
}

func (c deadlineOnlyContext) Deadline() (time.Time, bool) { return c.deadline, true }

// TestLockRetrySuccessClassifiesDeadline covers a retry that takes the lock at
// or after the retry deadline. The attempt is discarded, and the error is the
// caller deadline when the caller deadline has elapsed and ErrLockTimeout
// when only the store deadline has elapsed.
func TestLockRetrySuccessClassifiesDeadline(t *testing.T) {
	t.Parallel()
	const budget = lockPollInterval + 2*time.Millisecond
	for _, tc := range []struct {
		name string
		// callerDeadline is the caller deadline after the start. Zero means
		// that it equals the retry deadline.
		callerDeadline time.Duration
		retryDuration  time.Duration
		wantDeadline   bool
		wantTimeout    bool
	}{
		{
			name:          "shared deadline reached by the retry",
			retryDuration: 2 * time.Millisecond,
			wantDeadline:  true,
		},
		{
			name:          "shared deadline passed by the retry",
			retryDuration: 3 * time.Millisecond,
			wantDeadline:  true,
		},
		{
			name:           "store deadline reached while the caller has time",
			callerDeadline: time.Hour,
			retryDuration:  2 * time.Millisecond,
			wantTimeout:    true,
		},
		{
			name:           "store deadline passed while the caller has time",
			callerDeadline: time.Hour,
			retryDuration:  3 * time.Millisecond,
			wantTimeout:    true,
		},
		{
			name:          "retry inside the shared budget",
			retryDuration: time.Millisecond,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			f, err := openLockFile(filepath.Join(dir, LockFileName))
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = f.Close() })
			synctest.Test(t, func(t *testing.T) {
				start := time.Now()
				callerDeadline := start.Add(budget)
				if tc.callerDeadline != 0 {
					callerDeadline = start.Add(tc.callerDeadline)
				}
				ctx := deadlineOnlyContext{Context: context.Background(), deadline: callerDeadline}
				attempts := 0
				release, err := lockFileUntil(ctx, f, start.Add(budget), func(f *os.File) (bool, error) {
					attempts++
					if attempts == 1 {
						return false, nil
					}
					time.Sleep(tc.retryDuration)
					return filelock.TryLock(f)
				})
				if release != nil {
					defer release()
				}
				if attempts != 2 {
					t.Errorf("made %d attempts, want 2", attempts)
				}
				if !tc.wantDeadline && !tc.wantTimeout {
					if err != nil || release == nil {
						t.Fatalf("lock did not succeed: %v", err)
					}
					if contenderAcquires(t, dir) {
						t.Fatal("a contender acquired the lock while it was held")
					}
					return
				}
				if release != nil {
					t.Fatal("got a release function with a deadline error")
				}
				if tc.wantDeadline && (!errors.Is(err, context.DeadlineExceeded) || errors.Is(err, ErrLockTimeout)) {
					t.Fatalf("got error %v, want the caller deadline", err)
				}
				if tc.wantTimeout && (!errors.Is(err, ErrLockTimeout) || errors.Is(err, context.DeadlineExceeded)) {
					t.Fatalf("got error %v, want ErrLockTimeout", err)
				}
				if err := f.Close(); !errors.Is(err, os.ErrClosed) {
					t.Fatalf("expected the lock handle to be closed, got Close error %v", err)
				}
				if !contenderAcquires(t, dir) {
					t.Fatal("a later contender could not acquire the lock after the deadline")
				}
			})
		})
	}
}
