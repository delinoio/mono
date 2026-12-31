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
)

// PendingPublication is one pending replacement of the credential file.
type PendingPublication struct {
	// Name is the file name in the store directory.
	Name string
	// Content is the replacement record.
	Content []byte
}

// PendingPublications returns the pending publications in the store
// directory. The names start with the creation time, so the order is
// chronological. A missing store directory has no pending publications.
func (s Store) PendingPublications() ([]PendingPublication, error) {
	entries, err := os.ReadDir(s.Dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("credstore: read directory: %w", err)
	}
	var out []PendingPublication
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !strings.HasPrefix(name, pendingPrefix) || !strings.HasSuffix(name, pendingSuffix) {
			continue
		}
		b, err := os.ReadFile(filepath.Join(s.Dir, name))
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

// Update runs fn while it holds the cross-process store lock. The wait for the
// lock ends at ctx, retryDeadline or the store wait limit, whichever comes
// first. fn receives the current credential file content, or nil with exists
// false when the file is absent, and returns the content to write and whether
// to write it. fn must run only short local file operations and must not call a
// Store method that takes the store lock, because the lock is not reentrant.
func (s Store) Update(ctx context.Context, retryDeadline time.Time, fn func(current []byte, exists bool) (next []byte, write bool, err error)) error {
	if err := ctx.Err(); err != nil {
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
	if err := ctx.Err(); err != nil {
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
	next, write, err := fn(current, exists)
	if err != nil {
		return err
	}
	if !write {
		return nil
	}
	if err := writeFile(s.Path(), next); err != nil {
		return fmt.Errorf("credstore: write: %w", err)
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
