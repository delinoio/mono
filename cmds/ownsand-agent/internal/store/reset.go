// SPDX-License-Identifier: FSL-1.1-ALv2

package store

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/lockfile"
)

const resetEnrollmentLockWait = 45 * time.Second

// readStateDir lists the state directory for deletion. A test replaces it to
// emulate a case-insensitive listing on a case-sensitive volume.
var readStateDir = os.ReadDir

// lockStateDirForReset takes the enrollment lock of the reset. A test replaces
// it to record that a rejected state root takes no lock.
var lockStateDirForReset = acquireEnrollmentLock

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
		if err := recreateStateSubdir(s.Path(sub)); err != nil {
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

// FinishRemoval deletes the state of a device whose removal the control plane
// confirmed, under the held cleanup lock. It deletes every entry except the
// enrollment lock and agent.json, including the identity, and attempts all of
// them even when one fails. It deletes agent.json, which holds the confirmed
// removal record, only after every other deletion succeeded. A failure or an
// interruption therefore leaves the confirmed record for the next start.
func (l *CleanupLock) FinishRemoval() error {
	return finishRemovalContents(l.store.dir)
}

// ConfirmedRemoval reports whether agent.json holds a confirmed removal
// record. A missing or unreadable agent.json counts as no record, so that the
// ordinary start reports it as before.
func (s *Store) ConfirmedRemoval() bool {
	state, err := s.LoadAgent()
	return err == nil && state.Removal.Confirmed
}

// FinishConfirmedRemoval finishes the final deletion of a confirmed removal
// without the control plane. It takes the cleanup lock and checks the record
// again under it, so a concurrent process that finished the deletion or a new
// enrollment is not touched. It reports whether it finished a confirmed
// removal and returns the deletion errors of an unfinished one.
func (s *Store) FinishConfirmedRemoval(ctx context.Context) (bool, error) {
	if !s.ConfirmedRemoval() {
		return false, nil
	}
	lock, err := s.LockCleanup(ctx)
	if err != nil {
		return false, err
	}
	defer lock.Close()
	return s.FinishConfirmedRemovalLocked()
}

// FinishConfirmedRemovalLocked is FinishConfirmedRemoval for a caller that
// already holds the enrollment lock, such as enrollment.
func (s *Store) FinishConfirmedRemovalLocked() (bool, error) {
	if !s.ConfirmedRemoval() {
		return false, nil
	}
	if err := finishRemovalContents(s.dir); err != nil {
		return false, err
	}
	return true, nil
}

// RestoreLayoutLocked creates the state directory and its inventory
// subdirectories again with the owner-only layout, for a caller that holds the
// enrollment lock. A finished confirmed removal deletes the subdirectories, and
// enrollment calls this before it writes the new identity, so that status can
// report empty inventories before the agent service starts. Existing
// directories and their contents stay.
func (s *Store) RestoreLayoutLocked() error {
	return prepareStateLayout(s.dir)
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

// ResolveStateDir returns the physical state root that Open, PrepareDir and
// reset use for dir. A missing root resolves to its would-be path. Callers
// that address paths inside the state directory, such as the Firecracker VM
// directory, must use this root so they match what reset deletes. On Windows
// it returns dir unchanged.
func ResolveStateDir(dir string) (string, error) {
	if dir == "" {
		return "", errors.New("store: state directory is required")
	}
	return resolveStateDir(dir)
}

func resetDirContext(ctx context.Context, dir string, beforeWipe func() error) error {
	if dir == "" {
		return errors.New("store: state directory is required")
	}
	// Resolve the root once, like Open does, so validation, the lock,
	// enumeration and deletion all address the directory that the enrolled
	// agent uses. Lexical cleaning of ".." beside a symlinked parent can
	// otherwise select a different directory and lock file.
	dir, err := ResolveStateDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("store: resolve state directory: %w", err)
	}
	closeRoot, err := prepareResetDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer closeRoot()

	unlock, err := lockStateDirForReset(ctx, dir, lockfile.Exclusive)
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
	return deleteContents(dir, "")
}

// finishRemovalContents deletes everything except the enrollment lock and
// agent.json, and then agent.json.
func finishRemovalContents(dir string) error {
	if err := deleteContents(dir, AgentFile); err != nil {
		return err
	}
	if err := removeAll(filepath.Join(dir, AgentFile)); err != nil {
		return err
	}
	return nil
}

// deleteContents deletes the entries of dir except the enrollment lock and
// the entry named keep (when not empty). It attempts every deletion.
func deleteContents(dir, keep string) error {
	entries, err := readStateDir(dir)
	if err != nil {
		return fmt.Errorf("store: read state directory: %w", err)
	}
	// Without an entry of the exact name, a case variant of keep can be the
	// kept file itself.
	keepListed := slices.ContainsFunc(entries, func(e fs.DirEntry) bool { return e.Name() == keep })
	var errs []error
	for _, e := range entries {
		path := filepath.Join(dir, e.Name())
		if keep != "" && e.Name() == keep {
			continue
		}
		if keep != "" && !keepListed && strings.EqualFold(e.Name(), keep) {
			// On a case-insensitive volume the record can be stored under a
			// different casing, such as Agent.json, and the canonical path
			// still resolves to it. Keep that entry too, because deleting it
			// first would lose the record that a retry needs. On a
			// case-sensitive volume the canonical path is another file or
			// missing, so the variant is an ordinary entry. A variant beside
			// an entry of the exact name is a separate entry even when it is
			// a hard link to the record: the last step removes only the exact
			// name, so it is deleted here.
			same, err := sameEntryAsCanonical(dir, keep, e)
			if err != nil {
				errs = append(errs, err)
				continue
			}
			if same {
				continue
			}
		}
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

// sameEntryAsCanonical reports whether the directory entry e, whose name equals
// keep only up to case, is the file that the canonical path dir/keep resolves
// to. A missing canonical path means that e is a distinct entry. The caller
// asks only when the listing has no entry named keep, because a hard link
// beside that entry is also the same file.
func sameEntryAsCanonical(dir, keep string, e fs.DirEntry) (bool, error) {
	canonical, err := os.Lstat(filepath.Join(dir, keep))
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	entry, err := e.Info()
	if err != nil {
		return false, err
	}
	return os.SameFile(canonical, entry), nil
}
