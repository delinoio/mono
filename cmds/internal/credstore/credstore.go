// SPDX-License-Identifier: Apache-2.0

// Package credstore stores the sign-in of a command-line program in one file in
// the user configuration directory that only the user can read: mode 0600
// (directory 0700) on Linux and macOS, a protected user-only ACL on Windows.
// The program owns the format of the file. See
// docs/cmds-delino-cli-foundation.md.
package credstore

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/delinoio/mono/internal/atomicfile"
)

// FileName is the name of the credential file.
const FileName = "credentials.json"

// replaceRetryTimeout bounds the retries of a replace, read or removal that
// another program blocks for a short time on Windows.
const replaceRetryTimeout = 2 * time.Second

// ErrNotFound reports that no credentials are stored.
var ErrNotFound = errors.New("credstore: no stored credentials")

// Store is a credential file in one directory.
type Store struct {
	Dir string
}

// DefaultDir returns <user config dir>/<program>.
func DefaultDir(program string) (string, error) {
	base, err := os.UserConfigDir()
	if err != nil {
		return "", fmt.Errorf("credstore: user configuration directory: %w", err)
	}
	return filepath.Join(base, program), nil
}

// Path returns the credential file path.
func (s Store) Path() string { return filepath.Join(s.Dir, FileName) }

// read returns the content of the credential file.
func (s Store) read(read func(string) ([]byte, error)) ([]byte, error) {
	b, err := read(s.Path())
	if errors.Is(err, os.ErrNotExist) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("credstore: read: %w", err)
	}
	return b, nil
}

// Load returns the content of the credential file, or ErrNotFound when no
// credentials are stored. On Windows, retryDeadline bounds the wait for the
// store lock and the retries after a sharing violation. A zero deadline allows
// one attempt at each. On Linux and macOS, retryDeadline has no effect, and the
// call stops waiting for a pending file read when ctx ends or after WaitLimit.
func (s Store) Load(ctx context.Context, retryDeadline time.Time) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	b, err := s.loadContext(ctx, retryDeadline)
	if ctxErr := ctx.Err(); ctxErr != nil {
		return nil, ctxErr
	}
	return b, err
}

// Save replaces the credential file with content atomically. It holds the
// store lock, so it does not interleave with a Delete of another process.
func (s Store) Save(content []byte) error {
	unlock, err := s.lockDir(context.Background())
	if err != nil {
		return err
	}
	defer unlock()
	err = atomicfile.WriteFile(s.Path(), content, atomicfile.Options{
		Perm: 0o600,
		// Restrict the file before it holds a secret.
		BeforeWrite:         func(f *os.File) error { return restrictFile(f, f.Name()) },
		Sync:                true,
		ReplaceRetryTimeout: replaceRetryTimeout,
	})
	if err != nil {
		return fmt.Errorf("credstore: write: %w", err)
	}
	return nil
}

// WithLock runs fn while it holds the cross-process store lock, after it
// creates the restricted store directory. A program uses it to serialize a
// read-modify-write of another file in the store directory, such as the CLI
// settings file, with every other process that uses the same store. fn must
// only run short local file operations and must not call a Store method that
// takes the lock, because the lock is not reentrant.
func (s Store) WithLock(fn func() error) error {
	return s.WithLockContext(context.Background(), fn)
}

// WithLockContext is like WithLock. Cancellation stops the wait for the lock.
// Once fn starts, it can finish its writes or restore the previous files.
func (s Store) WithLockContext(ctx context.Context, fn func() error) error {
	unlock, err := s.lockDir(ctx)
	if err != nil {
		return err
	}
	defer unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	return fn()
}

// lockDir creates the restricted store directory and takes the store lock.
func (s Store) lockDir(ctx context.Context) (func(), error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := s.prepareDir(); err != nil {
		return nil, err
	}
	return s.lockUntil(ctx, time.Now().Add(lockTimeout))
}

func (s Store) prepareDir() error {
	if err := os.MkdirAll(s.Dir, 0o700); err != nil {
		return fmt.Errorf("credstore: create directory: %w", err)
	}
	return restrictDir(s.Dir)
}

// Delete removes the stored credentials under the store lock. It succeeds
// when none exist. The lock file stays: removing it would let two processes
// lock different files. On Windows, a short-lived handle of another program
// on the credential file delays the removal, so removeFile retries it.
func (s Store) Delete() error {
	if _, err := os.Stat(s.Dir); errors.Is(err, os.ErrNotExist) {
		return nil
	}
	unlock, err := s.lockDir(context.Background())
	if err != nil {
		return err
	}
	defer unlock()
	err = removeFile(s.Path())
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("credstore: delete: %w", err)
	}
	return nil
}
