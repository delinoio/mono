// SPDX-License-Identifier: Apache-2.0

// Package login resolves the server, bearer token and workspace of a client
// command and keeps the logins that a person chose to save.
//
// A saved login has a public part in one index file and a secret part in the
// OS keychain. Without a usable keychain the secret part stays in the index
// file, which only its owner can read. Errors never contain a secret.
package login

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/zalando/go-keyring"

	"github.com/delinoio/mono/internal/atomicfile"
)

const (
	program   = "delino-gateway"
	indexName = "logins.json"
	lockName  = "logins.lock"

	// StorageVariable selects where Save keeps a secret. Use File on a host
	// where the keychain is present but locked, such as in a scheduled job.
	StorageVariable = "DELINO_GATEWAY_LOGIN_STORE"
)

// Storage names the place of a secret.
type Storage string

const (
	Keychain Storage = "keychain"
	File     Storage = "file"
)

// Kind separates the self-hosted installation from Gateway Cloud. A token of
// one kind never resolves for the other, even at the same URL.
type Kind string

const (
	Installation Kind = "installation"
	Cloud        Kind = "cloud"
)

// Login is the public part of a saved login.
type Login struct {
	Kind Kind
	// URL is the exact server that receives the token. Resource is the Cloud
	// API resource that Logto issued the token for.
	URL      string
	Resource string `json:",omitempty"`
	// LogtoEndpoint and LogtoAppID issued the refresh token. Only that tenant
	// receives it again, whatever the current environment says.
	LogtoEndpoint string `json:",omitempty"`
	LogtoAppID    string `json:",omitempty"`
	Account       string `json:",omitempty"`
	AccountID     string `json:",omitempty"`
	// SessionID revokes a personal session of a self-hosted installation.
	SessionID string `json:",omitempty"`
	Workspace string `json:",omitempty"`
}

// Secret is the part that no command may print or log.
type Secret struct {
	Token        string
	RefreshToken string    `json:",omitempty"`
	ExpiresAt    time.Time `json:",omitzero"`
}

type keychainPayload struct {
	Secret
	LogtoEndpoint string `json:",omitempty"`
	LogtoAppID    string `json:",omitempty"`
}

type savedSecret struct {
	Secret
	refreshBlocked bool
}

type record struct {
	Login
	Storage Storage
	// Generation is a random part of the keychain account name. Each write
	// uses a new one, so a call that the keychain finishes too late cannot
	// change or delete a newer secret.
	Generation string  `json:",omitempty"`
	Secret     *Secret `json:",omitempty"`
}

func (r record) account() string { return r.accountFor(r.Generation) }

func (l Login) accountFor(generation string) string { return l.key() + "|" + generation }

type index struct {
	Version int
	// Default is the installation that commands use without a URL.
	Default string `json:",omitempty"`
	Logins  map[string]record
	// PendingKeychainWrites tracks uncommitted generations by login key, even
	// when there is no saved login yet.
	PendingKeychainWrites map[string][]string `json:",omitempty"`
}

const indexVersion = 1

var (
	errNoDirectory = errors.New("no user configuration directory. Set HOME or use the environment variables")
	// ErrNotSaved reports that no saved login matches the server.
	ErrNotSaved = errors.New("no saved login for this server")
)

// key binds a secret to its server. The keychain account name contains it, so
// a changed index cannot redirect a stored token to another server.
func (l Login) key() string { return string(l.Kind) + "|" + l.URL + "|" + l.Resource }

// Store holds the saved logins of the current user.
type Store struct {
	dir     string
	storage Storage
}

// Open locates the store. It creates nothing until the first Save.
func Open() (*Store, error) {
	base, err := os.UserConfigDir()
	if err != nil {
		return nil, errNoDirectory
	}
	s := &Store{filepath.Join(base, program), Keychain}
	switch v := Storage(os.Getenv(StorageVariable)); v {
	case "":
	case Keychain, File:
		s.storage = v
	default:
		return nil, errors.New("set " + StorageVariable + " to keychain or file")
	}
	return s, nil
}

// Path is the index file, for a notice to the user.
func (s *Store) Path() string { return filepath.Join(s.dir, indexName) }

// read reads the index. The caller holds the lock.
func (s *Store) read() (index, error) {
	return s.decode(os.ReadFile(s.Path()))
}

// readUnlocked reads the index without the lock, so that a command does not
// wait for the token refresh of another process. When a writer replaces the
// file at this moment, it waits for that writer and reads under the lock.
func (s *Store) readUnlocked(ctx context.Context) (index, error) {
	raw, err := os.ReadFile(s.Path())
	if !s.replacing(err) {
		return s.decode(raw, err)
	}
	unlock, err := s.lock(ctx)
	if err != nil {
		return index{}, err
	}
	defer unlock()
	return s.read()
}

func (s *Store) decode(raw []byte, err error) (index, error) {
	x := index{Version: indexVersion, Logins: map[string]record{}}
	if errors.Is(err, os.ErrNotExist) {
		return x, nil
	}
	if err != nil {
		return x, errors.New("cannot read the saved logins")
	}
	// Do not include the parser error. It can quote the file.
	x = index{}
	if json.Unmarshal(raw, &x) != nil || x.Version != indexVersion || x.Logins == nil {
		return x, fmt.Errorf("the saved logins are not valid. Remove %s and sign in again", s.Path())
	}
	return x, nil
}

// replaceWait bounds the retries of a replacement that an open reader blocks on
// Windows.
const replaceWait = 2 * time.Second

// write replaces the index atomically. The caller holds the lock.
func (s *Store) write(x index) error {
	failed := errors.New("cannot write the saved logins in " + s.dir)
	raw, err := json.Marshal(x)
	if err != nil {
		return failed
	}
	// The mode restricts the file to its owner before it holds a secret. A
	// command that reads the file must not lose a rotated refresh token, so the
	// replacement waits for it.
	if atomicfile.WriteFile(s.Path(), raw, atomicfile.Options{Perm: 0o600, Sync: true, ReplaceRetryTimeout: replaceWait}) != nil {
		return failed
	}
	return nil
}

// lockWait is longer than one token refresh, which runs under the lock.
const lockWait = refreshTimeout + 15*time.Second

// lock excludes every other process and goroutine that changes a login. The
// lock file stays, because removing it would let two processes lock different
// files. The operating system releases the lock when the process exits.
func (s *Store) lock(ctx context.Context) (func(), error) {
	failed := errors.New("cannot lock the saved logins in " + s.dir)
	if os.MkdirAll(s.dir, 0o700) != nil || os.Chmod(s.dir, 0o700) != nil {
		return nil, failed
	}
	f, err := openLock(filepath.Join(s.dir, lockName))
	if err != nil {
		return nil, failed
	}
	ctx, cancel := context.WithTimeout(ctx, lockWait)
	defer cancel()
	for {
		ok, err := tryLock(f)
		if err == nil && ok {
			return func() { _ = f.Close() }, nil
		}
		if err == nil {
			select {
			case <-ctx.Done():
				err = ctx.Err()
			case <-time.After(25 * time.Millisecond):
				continue
			}
		}
		_ = f.Close()
		if errors.Is(err, context.DeadlineExceeded) {
			return nil, errors.New("another process holds the saved logins. Try again")
		}
		return nil, failed
	}
}

// keychainWait bounds a call to the keychain, which can wait for a person to
// unlock it. An agent without a display must not hang there.
var keychainWait = 20 * time.Second

var (
	errKeychainBusy    = errors.New("the OS keychain did not answer")
	errKeychainMissing = errors.New("the OS keychain no longer has this login. Sign in again with --save")
)

// Tests can interleave calls or simulate a keychain that refuses a write.
var (
	keychainGet    = keyring.Get
	keychainSet    = keyring.Set
	keychainDelete = keyring.Delete
)

// If the deadline passes while waiting, late runs after call returns.
func withKeychain[T any](deadline time.Time, call func() (T, error), late func()) (T, error) {
	var zero T
	wait := time.Until(deadline)
	if wait <= 0 {
		return zero, errKeychainBusy
	}
	timer := time.NewTimer(wait)
	defer timer.Stop()
	type result struct {
		value T
		err   error
	}
	done := make(chan result)
	abandoned := make(chan struct{})
	go func() {
		value, err := call()
		select {
		case done <- result{value, err}:
		case <-abandoned:
			if late != nil {
				late()
			}
		}
	}()
	select {
	case r := <-done:
		return r.value, r.err
	case <-timer.C:
		close(abandoned)
		return zero, errKeychainBusy
	}
}

func setKeychain(account string, payload keychainPayload, deadline time.Time) error {
	raw, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	set, remove := keychainSet, keychainDelete
	_, err = withKeychain(deadline,
		func() (struct{}, error) { return struct{}{}, set(program, account, string(raw)) },
		// A late write can store the secret even when it returns an error.
		func() { _ = remove(program, account) },
	)
	return err
}

func deleteKeychain(account string, deadline time.Time) error {
	remove := keychainDelete
	_, err := withKeychain(deadline, func() (struct{}, error) { return struct{}{}, remove(program, account) }, nil)
	if errors.Is(err, keyring.ErrNotFound) {
		return nil
	}
	return err
}

// cleanupAbandonedKeychain returns the generations that still need cleanup.
// The whole batch shares a deadline so a locked keychain cannot delay saving
// or signing out for one timeout per abandoned write.
func (l Login) cleanupAbandonedKeychain(pending []string, deadline time.Time) []string {
	if len(pending) == 0 {
		return nil
	}
	remove, get := keychainDelete, keychainGet
	remaining, err := withKeychain(deadline, func() ([]string, error) {
		var remaining []string
		for i, generation := range pending {
			if !time.Now().Before(deadline) {
				return append(remaining, pending[i:]...), nil
			}
			account := l.accountFor(generation)
			if remove(program, account) == nil && time.Now().Before(deadline) {
				// go-keyring v0.2.8 reports success for a dismissed Secret Service
				// delete prompt. Verify absence until the backend reports dismissal.
				if _, err := get(program, account); errors.Is(err, keyring.ErrNotFound) {
					continue
				}
			}
			// An entry that was absent before deletion may still appear later.
			remaining = append(remaining, generation)
		}
		return remaining, nil
	}, nil)
	if err != nil {
		return pending
	}
	return remaining
}

func (r record) secretStorage() Storage {
	if r.Storage == File && r.Secret != nil {
		return File
	}
	return Keychain
}

func (r record) secret() (savedSecret, error) {
	if r.secretStorage() == File {
		return r.checkSecret(*r.Secret, true), nil
	}
	raw, err := withKeychain(time.Now().Add(keychainWait), func() (string, error) { return keychainGet(program, r.account()) }, nil)
	if errors.Is(err, keyring.ErrNotFound) {
		return savedSecret{}, errKeychainMissing
	}
	if err != nil {
		return savedSecret{}, errors.New("cannot read the OS keychain. Unlock it, or sign in again with --save and " + StorageVariable + "=file")
	}
	var payload keychainPayload
	if json.Unmarshal([]byte(raw), &payload) != nil || payload.Token == "" {
		return savedSecret{}, errors.New("the OS keychain entry of this login is not valid. Sign in again with --save")
	}
	return r.checkSecret(payload.Secret, payload.LogtoEndpoint == r.LogtoEndpoint && payload.LogtoAppID == r.LogtoAppID), nil
}

func (r record) checkSecret(secret Secret, bindingMatches bool) savedSecret {
	return savedSecret{
		Secret: secret,
		refreshBlocked: secret.RefreshToken != "" &&
			(r.Kind != Cloud || !bindingMatches || ValidateCloudLogto(r.logto()) != nil),
	}
}

// put stores one login and its secret. The caller holds the lock. It prefers
// the given storage and falls back to the file when the keychain refuses.
func (s *Store) put(x index, l Login, secret Secret, storage Storage) (Storage, error) {
	key := l.key()
	previous, exists := x.Logins[key]
	pending := x.PendingKeychainWrites[key]
	r := record{Login: l, Storage: storage}
	var deadline time.Time
	var attempted string
	if storage == Keychain {
		attempted = rand.Text()
		r.Generation = attempted
		// Record the attempt before the keychain can store the secret. If the
		// final index write fails, the old login and this name remain on disk.
		x.setPendingKeychainWrites(key, append(pending, attempted))
		if err := s.write(x); err != nil {
			return "", err
		}
		deadline = time.Now().Add(keychainWait)
		payload := keychainPayload{Secret: secret, LogtoEndpoint: l.LogtoEndpoint, LogtoAppID: l.LogtoAppID}
		if setKeychain(r.account(), payload, deadline) != nil {
			pending = x.PendingKeychainWrites[key]
			r.Storage, r.Generation = File, ""
		}
	}
	if exists && previous.secretStorage() == Keychain {
		// The previous entry can be deleted once the new login is published.
		pending = append(pending, previous.Generation)
	}
	x.setPendingKeychainWrites(key, pending)
	if r.Storage == File {
		r.Secret = &secret
	}
	x.Logins[key] = r
	if l.Kind == Installation {
		x.Default = l.URL
	}
	if err := s.write(x); err != nil {
		if attempted != "" {
			_ = deleteKeychain(l.accountFor(attempted), deadline)
		}
		return "", err
	}
	if storage == Keychain {
		remaining := l.cleanupAbandonedKeychain(pending, deadline)
		if len(remaining) < len(pending) {
			x.setPendingKeychainWrites(key, remaining)
			// A failed update leaves the saved login and the retry names intact.
			_ = s.write(x)
		}
	}
	return r.Storage, nil
}

// Save stores a login for its exact server and reports where the secret is.
// The most recent installation becomes the default server.
func (s *Store) Save(ctx context.Context, l Login, secret Secret) (Storage, error) {
	if secret.Token == "" || l.URL == "" {
		return "", errors.New("incomplete login")
	}
	if l.Kind == Cloud && secret.RefreshToken != "" {
		if err := ValidateCloudLogto(l.logto()); err != nil {
			return "", err
		}
	}
	unlock, err := s.lock(ctx)
	if err != nil {
		return "", err
	}
	defer unlock()
	x, err := s.read()
	if err != nil {
		return "", err
	}
	return s.put(x, l, secret, s.storage)
}

// Removal reports what Remove did with one saved login.
type Removal struct {
	Login
	// Revoked is false when the server did not confirm the revocation. The
	// login is gone from this computer in both cases.
	Revoked bool
	// RefreshBlocked means the saved refresh token's destination could not be verified.
	RefreshBlocked bool
	// CleanupOnly means there was only an abandoned write to clean up.
	CleanupOnly bool
	// KeychainCleanupFailed means deletion of an abandoned write was unconfirmed.
	KeychainCleanupFailed bool
}

// Remove revokes and deletes a saved login and cleans up abandoned writes. An
// empty URL selects the default server. The lock stays held, so no refresh can
// restore the login.
func (s *Store) Remove(ctx context.Context, kind Kind, url string, revoke func(context.Context, Login, Secret) error) (Removal, error) {
	if _, err := os.Stat(s.Path()); errors.Is(err, os.ErrNotExist) && !s.replacing(err) {
		return Removal{}, ErrNotSaved
	}
	unlock, err := s.lock(ctx)
	if err != nil {
		return Removal{}, err
	}
	defer unlock()
	x, err := s.read()
	if err != nil {
		return Removal{}, err
	}
	r, err := x.find(kind, url)
	if err != nil {
		target := x.loginTarget(kind, url)
		if len(x.PendingKeychainWrites[target.key()]) == 0 {
			return Removal{}, err
		}
		removed := Removal{Login: target, CleanupOnly: true, KeychainCleanupFailed: x.cleanupPendingKeychainWrites(target)}
		return removed, s.write(x)
	}
	removed := Removal{Login: r.Login}
	if secret, err := r.secret(); err == nil {
		removed.RefreshBlocked = secret.refreshBlocked
		if !removed.RefreshBlocked {
			call, cancel := context.WithTimeout(ctx, refreshTimeout)
			removed.Revoked = revoke(call, r.Login, secret.Secret) == nil
			cancel()
		}
	}
	if r.secretStorage() == Keychain && deleteKeychain(r.account(), time.Now().Add(keychainWait)) != nil {
		return removed, errors.New("cannot delete the login from the OS keychain. Unlock it and try again")
	}
	removed.KeychainCleanupFailed = x.cleanupPendingKeychainWrites(r.Login)
	delete(x.Logins, r.key())
	if x.Default == r.URL && kind == Installation {
		x.Default = ""
	}
	return removed, s.write(x)
}

// cleanupPendingKeychainWrites keeps any unconfirmed entries for a later retry.
func (x *index) cleanupPendingKeychainWrites(l Login) bool {
	key := l.key()
	remaining := l.cleanupAbandonedKeychain(x.PendingKeychainWrites[key], time.Now().Add(keychainWait))
	x.setPendingKeychainWrites(key, remaining)
	return len(remaining) != 0
}

func (x *index) setPendingKeychainWrites(key string, pending []string) {
	if len(pending) == 0 {
		delete(x.PendingKeychainWrites, key)
		return
	}
	if x.PendingKeychainWrites == nil {
		x.PendingKeychainWrites = make(map[string][]string)
	}
	x.PendingKeychainWrites[key] = pending
}

func (x index) loginTarget(kind Kind, url string) Login {
	if url == "" {
		url = CloudURL
		if kind == Installation {
			url = x.Default
		}
	}
	want := Login{Kind: kind, URL: url}
	if kind == Cloud {
		want.Resource = CloudResource
	}
	return want
}

func (x index) find(kind Kind, url string) (record, error) {
	want := x.loginTarget(kind, url)
	r, ok := x.Logins[want.key()]
	// The key selects the login. Never trust a different server in its value.
	if !ok || r.key() != want.key() {
		return record{}, ErrNotSaved
	}
	return r, nil
}
