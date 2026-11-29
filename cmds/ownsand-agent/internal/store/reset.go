// SPDX-License-Identifier: FSL-1.1-ALv2

package store

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const resetEnrollmentLockWait = 45 * time.Second

// CleanupLock holds exclusive access to the state directory for device removal.
// Call Close after cleanup, confirmation and reset return.
type CleanupLock struct {
	store  *Store
	unlock func()
}

// LockCleanup waits for enrollment, admitted image builds and other cleanup.
func (s *Store) LockCleanup(ctx context.Context) (*CleanupLock, error) {
	unlock, err := s.LockEnrollment(ctx)
	if err != nil {
		return nil, err
	}
	return &CleanupLock{store: s, unlock: unlock}, nil
}

// Close releases the cleanup lock.
func (l *CleanupLock) Close() {
	l.unlock()
}

// WipeLocalData deletes the sandbox records, cleanup markers, snapshots, VM
// files, base images, update downloads and exec records. It keeps the identity
// and agent.json.
func (l *CleanupLock) WipeLocalData() error {
	s := l.store
	for _, sub := range stateSubdirs {
		if err := removeAll(s.Path(sub)); err != nil {
			return err
		}
		if err := os.MkdirAll(s.Path(sub), 0o700); err != nil {
			return err
		}
	}
	for _, f := range []string{ExecsFile, StatusFile} {
		if err := os.Remove(s.Path(f)); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}
	return nil
}

// Reset deletes the remaining state under the held cleanup lock.
func (l *CleanupLock) Reset() error {
	return resetContents(l.store.dir)
}

// ResetDir deletes the state directory contents, including the identity,
// while holding the enrollment lock. The directory and lock file stay.
// ResetDir needs no Store and works when the runtime layout is damaged.
//
// An absent directory counts as empty. If the lock cannot be acquired, no
// entries are removed. Once the lock is held, ResetDir attempts every
// deletion and returns all failures together.
func ResetDir(dir string) error {
	return ResetDirBeforeWipe(dir, nil)
}

// ResetDirBeforeWipe calls beforeWipe under the enrollment lock. If the
// callback fails, reset returns its error and leaves the state in place.
func ResetDirBeforeWipe(dir string, beforeWipe func() error) error {
	ctx, cancel := context.WithTimeout(context.Background(), resetEnrollmentLockWait)
	defer cancel()
	return resetDirContext(ctx, dir, beforeWipe)
}

// ResetDirContext is like ResetDir and uses ctx to bound the lock wait.
func ResetDirContext(ctx context.Context, dir string) error {
	return resetDirContext(ctx, dir, nil)
}

func resetDirContext(ctx context.Context, dir string, beforeWipe func() error) error {
	if dir == "" {
		return errors.New("store: state directory is required")
	}
	closeRoot, err := prepareResetDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer closeRoot()

	unlock, err := acquireEnrollmentLock(ctx, dir, enrollmentExclusive)
	if err != nil {
		return err
	}
	defer unlock()
	if beforeWipe != nil {
		if err := beforeWipe(); err != nil {
			return err
		}
	}
	return resetContents(dir)
}

func resetContents(dir string) error {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return fmt.Errorf("store: read state directory: %w", err)
	}
	var errs []error
	for _, e := range entries {
		path := filepath.Join(dir, e.Name())
		// A process waiting on the open file must still share this lock
		// with processes that open it after reset.
		if e.Name() == EnrollmentLockFile {
			continue
		}
		if strings.EqualFold(e.Name(), EnrollmentLockFile) {
			// The lock can have different casing on a case-insensitive volume.
			lock, lockErr := os.Lstat(filepath.Join(dir, EnrollmentLockFile))
			entry, entryErr := e.Info()
			if err := errors.Join(lockErr, entryErr); err != nil {
				errs = append(errs, err)
				continue
			}
			if os.SameFile(lock, entry) {
				continue
			}
		}
		if err := removeAll(path); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}
