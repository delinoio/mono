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
	"log/slog"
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
	unsavedFrom    *refreshSource // Populated only after a failed write of this rotation.
}

type refreshSource struct {
	login  Login
	secret Secret
}

type record struct {
	Login
	Storage Storage
	// Generation is a random part of the keychain account name. Each write
	// uses a new one, so a call that the keychain finishes too late cannot
	// change or delete a newer secret.
	Generation string  `json:",omitempty"`
	Secret     *Secret `json:",omitempty"`
	// AbandonedGenerations names failed writes and replaced entries that
	// may still be in the keychain.
	AbandonedGenerations []string `json:",omitempty"`
}

func (r record) account() string { return r.accountFor(r.Generation) }

func (r record) accountFor(generation string) string { return r.key() + "|" + generation }

type index struct {
	Version int
	// Default is the installation that commands use without a URL.
	Default string `json:",omitempty"`
	Logins  map[string]record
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

// A test can replace these calls to control when the keychain answers.
var (
	keychainGet    = keyring.Get
	keychainSet    = keyring.Set
	keychainDelete = keyring.Delete
)

// withKeychain runs late after call finishes if the caller stopped waiting.
func withKeychain[T any](wait time.Duration, call func() (T, error), late func()) (T, error) {
	type result struct {
		value T
		err   error
	}
	done, abandoned := make(chan result), make(chan struct{})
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
	case <-time.After(wait):
		close(abandoned)
		var zero T
		return zero, errKeychainBusy
	}
}

func setKeychain(account string, payload keychainPayload) error {
	raw, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	set, deleteEntry := keychainSet, keychainDelete
	_, err = withKeychain(keychainWait,
		func() (struct{}, error) { return struct{}{}, set(program, account, string(raw)) },
		func() { _ = deleteEntry(program, account) })
	return err
}

func deleteKeychain(account string, wait time.Duration) error {
	deleteEntry := keychainDelete
	_, err := withKeychain(wait, func() (struct{}, error) { return struct{}{}, deleteEntry(program, account) }, nil)
	return err
}

func (r record) cleanAbandonedKeychainEntries(pending []string, budget time.Duration) (remaining []string, failed bool) {
	// Share the wait limit across all entries so a locked keychain cannot
	// make the caller wait another full interval for each saved generation.
	deadline := time.Now().Add(budget)
	for i, generation := range pending {
		wait := time.Until(deadline)
		if wait <= 0 {
			return append(remaining, pending[i:]...), true
		}
		if err := deleteKeychain(r.accountFor(generation), wait); err != nil {
			// The write can still arrive after a deletion reports an absent entry.
			remaining = append(remaining, generation)
			failed = failed || !errors.Is(err, keyring.ErrNotFound)
		}
	}
	return remaining, failed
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
	raw, err := withKeychain(keychainWait, func() (string, error) { return keychainGet(program, r.account()) }, nil)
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

type loginWrite uint8

const (
	explicitSave loginWrite = iota
	tokenRefresh

	// A refresh holds the index lock after the exchange. Give cleanup of
	// entries from that refresh a short wait and leave older entries for an
	// explicit save or logout.
	refreshCleanupWait = time.Second
)

// put stores one login and its secret. The caller holds the lock. It prefers
// the given storage and falls back to the file when the keychain refuses.
func (s *Store) put(x index, l Login, secret Secret, storage Storage, reason loginWrite) (Storage, error) {
	key := l.key()
	previous, exists := x.Logins[key]
	r := record{Login: l, Storage: storage}
	var generation string
	var abandoned []string
	if storage == Keychain {
		generation = rand.Text()
		r.Generation = generation
		payload := keychainPayload{Secret: secret, LogtoEndpoint: l.LogtoEndpoint, LogtoAppID: l.LogtoAppID}
		if err := setKeychain(r.account(), payload); err != nil {
			// The keychain can store the entry even when Set returns an error.
			if errors.Is(err, keyring.ErrSetDataTooBig) {
				// go-keyring reports this error before it attempts a write.
				generation = ""
			} else {
				abandoned = append(abandoned, generation)
			}
			r.Storage, r.Generation = File, ""
		}
	}
	if exists && previous.secretStorage() == Keychain {
		abandoned = append(abandoned, previous.Generation)
	}
	newlyAbandoned := len(abandoned)
	r.AbandonedGenerations = append(abandoned, previous.AbandonedGenerations...)
	if r.Storage == File {
		r.Secret = &secret
	}
	// Persist the new login and pending entries before deleting anything from
	// the previous login. Cleanup can block even after a refresh token rotates.
	x.Logins[key] = r
	if err := s.write(x); err != nil {
		if generation != "" {
			_ = deleteKeychain(r.accountFor(generation), keychainWait)
		}
		return "", err
	}
	count, budget := newlyAbandoned, min(refreshCleanupWait, keychainWait)
	if reason == explicitSave {
		count, budget = len(r.AbandonedGenerations), keychainWait
	}
	remaining, _ := r.cleanAbandonedKeychainEntries(r.AbandonedGenerations[:count], budget)
	if len(remaining) < count {
		r.AbandonedGenerations = append(remaining, r.AbandonedGenerations[count:]...)
		x.Logins[key] = r
		if err := s.write(x); err != nil {
			slog.Warn("could not update the saved keychain cleanup state", "path", s.Path())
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
	if l.Kind == Installation {
		x.Default = l.URL
	}
	return s.put(x, l, secret, s.storage, explicitSave)
}

// Removal reports what Remove did with one saved login.
type Removal struct {
	Login
	// Revoked is false when the server did not confirm the revocation. The
	// login is gone from this computer in both cases.
	Revoked bool
	// RefreshBlocked means the saved refresh token's destination could not be verified.
	RefreshBlocked bool
	// KeychainCleanupFailed means the keychain could not clean up an abandoned entry.
	KeychainCleanupFailed bool
}

// Remove revokes a saved login and then deletes it. An empty URL selects the
// default server. The lock stays held, so no refresh can restore the login.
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
		return Removal{}, err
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
	if r.secretStorage() == Keychain {
		if err := deleteKeychain(r.account(), keychainWait); err != nil && !errors.Is(err, keyring.ErrNotFound) {
			return removed, errors.New("cannot delete the login from the OS keychain. Unlock it and try again")
		}
	}
	_, removed.KeychainCleanupFailed = r.cleanAbandonedKeychainEntries(r.AbandonedGenerations, keychainWait)
	delete(x.Logins, r.key())
	if x.Default == r.URL && kind == Installation {
		x.Default = ""
	}
	return removed, s.write(x)
}

func (x index) find(kind Kind, url string) (record, error) {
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
	r, ok := x.Logins[want.key()]
	// The key selects the login. Never trust a different server in its value.
	if !ok || r.key() != want.key() {
		return record{}, ErrNotSaved
	}
	return r, nil
}
