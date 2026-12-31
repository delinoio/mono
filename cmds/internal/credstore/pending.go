// SPDX-License-Identifier: Apache-2.0

package credstore

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/delinoio/mono/internal/atomicfile"
)

const (
	pendingPrefix = "pending-"
	pendingSuffix = ".json"
	// credentialStagePrefix is the temporary name prefix that atomicfile
	// creates next to credentials.json.
	credentialStagePrefix = "." + FileName + ".tmp-"
)

// PendingPublication is one pending replacement of the credential file.
type PendingPublication struct {
	// Name is the file name in the store directory.
	Name string
	// Content is the replacement record.
	Content []byte
}

// readPendingDirFn and readPendingFileFn are the directory and file reads
// that PendingPublicationsUntil makes. They are test seams: tests wrap them to
// block a read past a deadline. Production code never reassigns them, so the
// behavior is the same as calling os.ReadDir and os.ReadFile directly.
var (
	readPendingDirFn  = os.ReadDir
	readPendingFileFn = os.ReadFile
	// removeAbandonedStageFn removes one abandoned credential stage. Tests
	// replace it to simulate a deferred open-handle stage without Windows.
	removeAbandonedStageFn = removeAbandonedStage
)

// SetPendingFileReadHookForTest replaces the pending-publication file reader
// and returns a function that restores it. Tests use it to stall or fail a
// pending read; do not run it in parallel with another pending read.
func SetPendingFileReadHookForTest(read func(string) ([]byte, error)) (restore func()) {
	previous := readPendingFileFn
	if read == nil {
		read = os.ReadFile
	}
	readPendingFileFn = read
	restored := false
	restore = func() {
		if !restored {
			restored = true
			readPendingFileFn = previous
		}
	}
	return restore
}

// PendingPublications returns the pending publications in the store
// directory. The names start with the creation time, so the order is
// chronological. A missing store directory has no pending publications.
func (s Store) PendingPublications() ([]PendingPublication, error) {
	return s.PendingPublicationsUntil(context.Background(), time.Now().Add(WaitLimit))
}

// PendingPublicationsUntil returns the pending publications in the store
// directory and stops its directory and file reads at ctx, retryDeadline or
// WaitLimit, whichever comes first. A pending entry that is not a regular file
// is an error, because reading it could block or return something other than a
// publication record.
func (s Store) PendingPublicationsUntil(ctx context.Context, retryDeadline time.Time) ([]PendingPublication, error) {
	deadline := retryDeadline
	if limit := time.Now().Add(WaitLimit); limit.Before(deadline) || deadline.IsZero() {
		deadline = limit
	}
	if d, ok := ctx.Deadline(); ok && d.Before(deadline) {
		deadline = d
	}
	entries, err := pendingIOUntil(ctx, deadline, func() ([]os.DirEntry, error) { return readPendingDirFn(s.Dir) })
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("credstore: read directory: %w", err)
	}
	var out []PendingPublication
	for _, entry := range entries {
		name := entry.Name()
		if !strings.HasPrefix(name, pendingPrefix) || !strings.HasSuffix(name, pendingSuffix) {
			continue
		}
		if !entry.Type().IsRegular() {
			return nil, fmt.Errorf("credstore: pending publication %q is not a regular file", name)
		}
		b, err := pendingIOUntil(ctx, deadline, func() ([]byte, error) {
			return readPendingFileFn(filepath.Join(s.Dir, name))
		})
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("credstore: read pending publication: %w", err)
		}
		out = append(out, PendingPublication{Name: name, Content: b})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

// pendingIOUntil runs fn and waits for its result no longer than the caller
// context, deadline or WaitLimit. A read that finishes at or after the deadline
// reports the deadline error instead of its result so a late read cannot extend
// publication work past the caller's deadline.
func pendingIOUntil[T any](ctx context.Context, deadline time.Time, fn func() (T, error)) (T, error) {
	var zero T
	if err := operationDeadlineError(ctx, deadline); err != nil {
		return zero, err
	}
	type result struct {
		value T
		err   error
	}
	done := make(chan result, 1)
	go func() {
		value, err := fn()
		done <- result{value: value, err: err}
	}()
	var expired <-chan time.Time
	if !deadline.IsZero() {
		remaining := time.Until(deadline)
		if remaining <= 0 {
			return zero, operationDeadlineError(ctx, deadline)
		}
		timer := time.NewTimer(remaining)
		defer timer.Stop()
		expired = timer.C
	}
	select {
	case r := <-done:
		if err := operationDeadlineError(ctx, deadline); err != nil {
			return zero, err
		}
		return r.value, r.err
	case <-ctx.Done():
		return zero, ctx.Err()
	case <-expired:
		return zero, operationDeadlineError(ctx, deadline)
	}
}

// SavePending writes content to a new private file in the store directory and
// returns its name. It takes no lock, so a process can call it while another
// process holds the store lock. The caller removes the file after it publishes
// or discards it.
func (s Store) SavePending(content []byte) (string, error) {
	if err := s.prepareDir(); err != nil {
		return "", err
	}
	name := fmt.Sprintf("%s%020d-%s%s", pendingPrefix, time.Now().UnixNano(), rand.Text(), pendingSuffix)
	if err := writeFile(filepath.Join(s.Dir, name), content); err != nil {
		return "", fmt.Errorf("credstore: write pending publication: %w", err)
	}
	return name, nil
}

// RemovePending deletes a pending publication. A missing file is not an
// error. It accepts only a pending publication name.
func (s Store) RemovePending(name string) error {
	if !strings.HasPrefix(name, pendingPrefix) || !strings.HasSuffix(name, pendingSuffix) || filepath.Base(name) != name {
		return fmt.Errorf("credstore: invalid pending publication name")
	}
	err := os.Remove(filepath.Join(s.Dir, name))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("credstore: remove pending publication: %w", err)
	}
	return nil
}

// cleanupAbandonedStages removes temporary credential stages left by an
// interrupted or canceled writer. The caller holds the cross-process store
// lock, so another process cannot be staging credentials now: an active writer
// holds that lock until its stage is renamed or removed. Non-regular entries
// are not touched. It returns the stages that another handle still keeps open
// without delete sharing; ordinary writes continue and a later pass retries.
func (s Store) cleanupAbandonedStages(ctx context.Context, retryDeadline time.Time) (deferred []string, err error) {
	deadline := retryDeadline
	if limit := time.Now().Add(WaitLimit); limit.Before(deadline) || deadline.IsZero() {
		deadline = limit
	}
	if d, ok := ctx.Deadline(); ok && d.Before(deadline) {
		deadline = d
	}
	var errs []error
	entries, err := pendingIOUntil(ctx, deadline, func() ([]os.DirEntry, error) { return os.ReadDir(s.Dir) })
	switch {
	case errors.Is(err, os.ErrNotExist):
	case err != nil:
		errs = append(errs, fmt.Errorf("credstore: list credential stages: %w", err))
	default:
		for _, entry := range entries {
			name := entry.Name()
			if !strings.HasPrefix(name, credentialStagePrefix) || !entry.Type().IsRegular() {
				continue
			}
			path := filepath.Join(s.Dir, name)
			removed := false
			_, err := pendingIOUntil(ctx, deadline, func() (struct{}, error) {
				var rmErr error
				removed, rmErr = removeAbandonedStageFn(path)
				if rmErr != nil {
					return struct{}{}, rmErr
				}
				if removed {
					// The stage cannot name this write anymore, so a blocked
					// replacement cannot publish stale content.
					atomicfile.ReleaseReplacementStage(path)
				}
				return struct{}{}, nil
			})
			switch {
			case err != nil && !errors.Is(err, os.ErrNotExist):
				errs = append(errs, fmt.Errorf("credstore: remove abandoned credential stage: %w", err))
			case err == nil && !removed:
				deferred = append(deferred, path)
			}
		}
	}
	// Reconcile registered replacement claims against the filesystem as well,
	// so a stage removed by another cleaner between scans still releases its
	// destination turn, while a deferred stage that still exists keeps it.
	reconcileErr := atomicfile.ReconcileReplacementStages(s.Path(), func(stage string) (bool, error) {
		return pendingIOUntil(ctx, deadline, func() (bool, error) {
			_, err := os.Lstat(stage)
			if errors.Is(err, os.ErrNotExist) {
				return true, nil
			}
			return false, err
		})
	})
	if reconcileErr != nil {
		errs = append(errs, fmt.Errorf("credstore: reconcile credential replacement stages: %w", reconcileErr))
	}
	return deferred, errors.Join(errs...)
}

// RecoverStages removes abandoned credential staging files from the store
// directory. It creates nothing when the directory does not exist and stops
// waiting at ctx, retryDeadline or WaitLimit, whichever comes first.
func (s Store) RecoverStages(ctx context.Context, retryDeadline time.Time) error {
	if _, err := os.Stat(s.Dir); errors.Is(err, os.ErrNotExist) {
		return nil
	} else if err != nil {
		return fmt.Errorf("credstore: inspect store directory: %w", err)
	}
	if err := operationDeadlineError(ctx, retryDeadline); err != nil {
		return err
	}
	unlock, err := s.lockUntil(ctx, retryDeadline)
	if err != nil {
		return err
	}
	defer unlock()
	if err := operationDeadlineError(ctx, retryDeadline); err != nil {
		return err
	}
	deferred, err := s.cleanupAbandonedStages(ctx, retryDeadline)
	if err != nil {
		return err
	}
	if len(deferred) > 0 {
		names := make([]string, 0, len(deferred))
		for _, path := range deferred {
			names = append(names, filepath.Base(path))
		}
		return fmt.Errorf("%w: %s", errStageDeferred, strings.Join(names, ", "))
	}
	return nil
}

// Update runs fn while it holds the cross-process store lock. Before it reads
// the credential it removes abandoned credential staging files left by
// canceled or exited writers; another process cannot be staging a credential
// while this call holds the lock. The wait for the lock, the credential read,
// the abandoned-stage recovery and the staging write end at ctx, retryDeadline
// or the store wait limit, whichever comes first, and the write keeps its
// retries and final replacement within the same deadline. A stage or
// replacement that finishes after the caller stops waiting does not replace
// the credential file with stale content.
// fn receives the current credential file content, or nil with exists false
// when the file is absent, and returns the content to write and whether to
// write it. fn must run only short local file operations and must not call a
// Store method that takes the store lock, because the lock is not reentrant.
func (s Store) Update(ctx context.Context, retryDeadline time.Time, fn func(current []byte, exists bool) (next []byte, write bool, err error)) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := operationDeadlineError(ctx, retryDeadline); err != nil {
		return err
	}
	if err := s.prepareDir(); err != nil {
		return err
	}
	unlock, err := s.lockUntil(ctx, retryDeadline)
	if err != nil {
		return err
	}
	defer unlock()
	if err := operationDeadlineError(ctx, retryDeadline); err != nil {
		return err
	}
	if _, err := s.cleanupAbandonedStages(ctx, retryDeadline); err != nil {
		return err
	}
	current, err := s.readLocked(ctx, retryDeadline)
	exists := true
	switch {
	case errors.Is(err, ErrNotFound):
		current, exists = nil, false
	case err != nil:
		return err
	}
	if err := operationDeadlineError(ctx, retryDeadline); err != nil {
		return err
	}
	next, write, err := fn(current, exists)
	if err != nil {
		return err
	}
	if !write {
		return nil
	}
	if err := operationDeadlineError(ctx, retryDeadline); err != nil {
		return err
	}
	if err := writeFileContext(ctx, retryDeadline, s.Path(), next); err != nil {
		return fmt.Errorf("credstore: write: %w", err)
	}
	return nil
}

// operationDeadlineError classifies an operation deadline. A finished caller
// context wins, including a caller deadline that has elapsed before ctx.Err
// reports it. Otherwise only the store deadline expired, which is
// ErrLockTimeout. A zero retryDeadline has no store deadline.
func operationDeadlineError(ctx context.Context, retryDeadline time.Time) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if d, ok := ctx.Deadline(); ok && !time.Now().Before(d) {
		return context.DeadlineExceeded
	}
	if !retryDeadline.IsZero() && !time.Now().Before(retryDeadline) {
		return ErrLockTimeout
	}
	return nil
}

func writeFile(path string, content []byte) error {
	return atomicfile.WriteFile(path, content, atomicfile.Options{
		Perm: 0o600,
		// Restrict the file before it holds a secret.
		BeforeWrite:         func(f *os.File) error { return restrictFile(f, f.Name()) },
		Sync:                true,
		ReplaceRetryTimeout: replaceRetryTimeout,
	})
}

// writeFileContext replaces path with content. Its staging write, sync and
// final rename retries end at ctx, the operation deadline or the store wait
// limit, whichever comes first. A stage that finishes after the caller stops
// waiting removes its temporary file and does not replace path.
func writeFileContext(ctx context.Context, deadline time.Time, path string, content []byte) error {
	effective := time.Now().Add(WaitLimit)
	if !deadline.IsZero() && deadline.Before(effective) {
		effective = deadline
	}
	if d, ok := ctx.Deadline(); ok && d.Before(effective) {
		effective = d
	}
	err := atomicfile.WriteFileContext(ctx, effective, path, content, atomicfile.Options{
		Perm: 0o600,
		// Restrict the file before it holds a secret.
		BeforeWrite:         func(f *os.File) error { return restrictFile(f, f.Name()) },
		Sync:                true,
		ReplaceRetryTimeout: replaceRetryTimeout,
	})
	if err != nil {
		if deadlineErr := operationDeadlineError(ctx, effective); deadlineErr != nil {
			return deadlineErr
		}
	}
	return err
}
