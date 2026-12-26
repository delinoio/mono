// SPDX-License-Identifier: Apache-2.0

// Package credstore stores the Logto tokens of a command-line program (the
// ownsand and SandRun CLIs) in a file in the user configuration directory that
// only the user can read: mode 0600 (directory 0700) on Linux and macOS, a
// protected user-only ACL on Windows. OS keychain storage is not used; see
// docs/cmds-ownsand-cli-foundation.md and docs/cmds-sandrun-cli-foundation.md.
package credstore

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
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

// Credentials are the stored Logto tokens. They are secrets: never print or
// log them.
type Credentials struct {
	// LogtoEndpoint and AppID identify the tenant and the application that
	// issued the tokens, so a changed configuration does not reuse them.
	LogtoEndpoint string `json:"logto_endpoint"`
	AppID         string `json:"app_id"`
	Resource      string `json:"resource"`
	// SessionID identifies one sign-in. Every login stores a new one and
	// refreshes keep it, so a refresh can tell that its session was replaced
	// by a newer login. Files written before the field existed have none;
	// they all count as one session.
	SessionID string `json:"session_id,omitempty"`
	// RefreshToken rotates on every refresh; the newest one is stored.
	RefreshToken string `json:"refresh_token"`
	AccessToken  string `json:"access_token,omitempty"`
	// AccessTokenExpiry is the absolute expiry of AccessToken.
	AccessTokenExpiry time.Time `json:"access_token_expiry,omitzero"`
}

// ErrNotFound reports that no credentials are stored.
var ErrNotFound = errors.New("credstore: no stored credentials")

// ErrReplaced reports that the stored credentials belong to another session
// than the caller expected, for example because the user signed in again.
var ErrReplaced = errors.New("credstore: the stored credentials belong to another session")

// ErrRotated reports that the stored refresh token is not the one the caller
// refreshed, because another process refreshed the same session first and
// stored its own rotation.
var ErrRotated = errors.New("credstore: the stored refresh token was rotated by another process")

// NewSessionID returns a random identifier for a new sign-in.
func NewSessionID() (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", fmt.Errorf("credstore: session id: %w", err)
	}
	return hex.EncodeToString(b[:]), nil
}

// Store is a credential file in one directory.
type Store struct {
	Dir string
	// Program is the command name that error messages tell the user to run
	// (for example "ownsand"). Empty uses generic messages.
	Program string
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

func (s Store) load(read func(string) ([]byte, error)) (*Credentials, error) {
	b, err := s.read(read)
	if err != nil {
		return nil, err
	}
	return s.decode(b)
}

func (s Store) decode(b []byte) (*Credentials, error) {
	// Decode into a pointer so a file that holds the JSON literal null is
	// detected: Unmarshal succeeds on null and leaves a value untouched, which
	// would look like empty credentials instead of an invalid file.
	var c *Credentials
	if err := json.Unmarshal(b, &c); err != nil || c == nil {
		// Never include the file content: it holds tokens.
		if s.Program == "" {
			return nil, errors.New("credstore: the credential file is not valid; sign out and sign in again")
		}
		return nil, fmt.Errorf("credstore: the credential file is not valid; run %s logout and %s login", s.Program, s.Program)
	}
	return c, nil
}

// LoadContext reads stored credentials and respects caller cancellation.
// On Windows, retryDeadline bounds waits for the store lock and retries
// after a sharing violation. A zero deadline allows one attempt at each.
// On Linux and macOS, retryDeadline has no effect, and the call stops waiting
// for a pending file read when ctx ends or after WaitLimit.
func (s Store) LoadContext(ctx context.Context, retryDeadline time.Time) (*Credentials, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	c, err := s.loadContext(ctx, retryDeadline)
	if ctxErr := ctx.Err(); ctxErr != nil {
		return nil, ctxErr
	}
	return c, err
}

// ReadContext returns the content of the credential file, for a program that
// owns the format of its record. It waits and retries like LoadContext and
// returns ErrNotFound when no credentials are stored.
func (s Store) ReadContext(ctx context.Context, retryDeadline time.Time) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	b, err := s.readContext(ctx, retryDeadline)
	if ctxErr := ctx.Err(); ctxErr != nil {
		return nil, ctxErr
	}
	return b, err
}

// WriteContent replaces the credential file with content, under the store lock
// and with the same access rules as Save.
func (s Store) WriteContent(content []byte) error {
	unlock, err := s.lockDir()
	if err != nil {
		return err
	}
	defer unlock()
	return s.writeContent(content)
}

// Save writes the credentials atomically to a user-only file. It holds the
// store lock, so it does not interleave with a Delete or SaveIfSession of
// another process.
func (s Store) Save(c *Credentials) error {
	unlock, err := s.lockDir()
	if err != nil {
		return err
	}
	defer unlock()
	return s.write(c)
}

// SaveIfSession writes c only when the stored credentials still belong to
// the session sessionID, which the caller read before a slow operation such
// as a token refresh. It returns ErrNotFound when the credentials were
// removed (the user signed out) and ErrReplaced when another session replaced
// them (the user signed in again); in both cases it writes nothing. The
// comparison and the write happen under the store lock.
func (s Store) SaveIfSession(sessionID string, c *Credentials) error {
	unlock, err := s.lockDir()
	if err != nil {
		return err
	}
	defer unlock()
	cur, err := s.load(readFile)
	if err != nil {
		return err
	}
	if cur.SessionID != sessionID {
		return ErrReplaced
	}
	return s.write(c)
}

// SaveIfCurrent writes c only when the stored credentials are still the
// generation that the caller refreshed: they belong to the session sessionID
// and hold the refresh token refreshToken, which the caller sent to the token
// endpoint. It is the compare-and-swap of a token refresh: Logto rotates the
// refresh token, so a result derived from an older refresh token must never
// replace the newer rotation that another process stored meanwhile. It
// returns ErrNotFound when the credentials were removed, ErrReplaced when
// another session replaced them and ErrRotated when the same session holds a
// different refresh token; in every case it writes nothing and the caller
// reloads the stored credentials with Load. The comparison and the write
// happen under the store lock.
func (s Store) SaveIfCurrent(sessionID, refreshToken string, c *Credentials) error {
	unlock, err := s.lockDir()
	if err != nil {
		return err
	}
	defer unlock()
	cur, err := s.load(readFile)
	if err != nil {
		return err
	}
	if cur.SessionID != sessionID {
		return ErrReplaced
	}
	if cur.RefreshToken != refreshToken {
		return ErrRotated
	}
	return s.write(c)
}

// WithLock runs fn while it holds the cross-process store lock, after it
// creates the restricted store directory. A program uses it to serialize a
// read-modify-write of another file in the store directory, such as the CLI
// settings file, with every other process that uses the same store. fn must
// only run short local file operations and must not call a Store method that
// takes the lock, because the lock is not reentrant.
func (s Store) WithLock(fn func() error) error {
	unlock, err := s.lockDir()
	if err != nil {
		return err
	}
	defer unlock()
	return fn()
}

// lockDir creates the restricted store directory and takes the store lock.
func (s Store) lockDir() (func(), error) {
	if err := s.prepareDir(); err != nil {
		return nil, err
	}
	return s.lock()
}

func (s Store) prepareDir() error {
	if err := os.MkdirAll(s.Dir, 0o700); err != nil {
		return fmt.Errorf("credstore: create directory: %w", err)
	}
	return restrictDir(s.Dir)
}

// write replaces the credential file atomically. The caller holds the lock.
func (s Store) write(c *Credentials) error {
	b, err := json.Marshal(c)
	if err != nil {
		return fmt.Errorf("credstore: encode: %w", err)
	}
	return s.writeContent(b)
}

func (s Store) writeContent(b []byte) error {
	err := atomicfile.WriteFile(s.Path(), b, atomicfile.Options{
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

// Delete removes the stored credentials under the store lock. It succeeds
// when none exist. The lock file stays: removing it would let two processes
// lock different files. On Windows, a short-lived handle of another program
// on the credential file delays the removal, so removeFile retries it.
func (s Store) Delete() error {
	if _, err := os.Stat(s.Dir); errors.Is(err, os.ErrNotExist) {
		return nil
	}
	unlock, err := s.lockDir()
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
