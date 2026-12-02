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
)

func TestLockRetryDeadline(t *testing.T) {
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
						return tryLockFile(f)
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
