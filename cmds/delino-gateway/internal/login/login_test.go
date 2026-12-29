// SPDX-License-Identifier: Apache-2.0

package login

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/zalando/go-keyring"
)

const server = "https://gateway.example.org"

func setup(t *testing.T, storage Storage) *Store {
	t.Helper()
	dir := t.TempDir()
	// UserConfigDir reads a different variable on each platform.
	for _, name := range []string{"XDG_CONFIG_HOME", "HOME", "AppData"} {
		t.Setenv(name, dir)
	}
	for _, name := range []string{"DELINO_GATEWAY_TOKEN", "DELINO_GATEWAY_URL", "DELINO_GATEWAY_WORKSPACE", "DELINO_GATEWAY_CLOUD_TOKEN"} {
		t.Setenv(name, "")
	}
	t.Setenv(StorageVariable, string(storage))
	keyring.MockInit()
	s, err := Open()
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func save(t *testing.T, s *Store, l Login, secret Secret) Storage {
	t.Helper()
	storage, err := s.Save(t.Context(), l, secret)
	if err != nil {
		t.Fatal(err)
	}
	return storage
}

func resolve(t *testing.T, q Request) Connection {
	t.Helper()
	c, err := Resolve(t.Context(), q)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestBaseURL(t *testing.T) {
	for raw, want := range map[string]string{
		"https://Gateway.Example.org:443/": server,
		"https://gateway.example.org/a/":   server + "/a",
		"https://gateway.example.org:8443": server + ":8443",
		"http://127.0.0.1:80":              "http://127.0.0.1",
		"http://[::1]:8080/":               "http://[::1]:8080",
	} {
		if got, err := BaseURL(raw); err != nil || got != want {
			t.Errorf("%s resolved to %q, %v", raw, got, err)
		}
	}
	for _, raw := range []string{"http://gateway.example.org", "https://user:pass@gateway.example.org", "https://gateway.example.org?a", "gateway.example.org", ""} {
		if _, err := BaseURL(raw); err == nil {
			t.Errorf("accepted %q", raw)
		}
	}
}

func TestResolutionOrder(t *testing.T) {
	s := setup(t, Keychain)
	if c := resolve(t, Request{}); c != (Connection{URL: DefaultURL, Source: None}) {
		t.Fatalf("unexpected default %+v", c)
	}
	if c := resolve(t, Request{Kind: Cloud}); c != (Connection{Kind: Cloud, URL: CloudURL, Source: None}) {
		t.Fatalf("unexpected Cloud default %+v", c)
	}
	save(t, s, Login{Kind: Installation, URL: server, Workspace: "saved-ws", Account: "me"}, Secret{Token: "saved"})
	want := Connection{URL: server, Token: "saved", Workspace: "saved-ws", Source: Saved, Account: "me"}
	if c := resolve(t, Request{}); c != want {
		t.Fatalf("saved login gave %+v", c)
	}
	if c := resolve(t, Request{URL: "https://GATEWAY.example.org/", Workspace: "flag"}); c.Token != "saved" || c.Workspace != "flag" {
		t.Fatalf("flags gave %+v", c)
	}
	t.Setenv("DELINO_GATEWAY_WORKSPACE", "env-ws")
	if c := resolve(t, Request{}); c.Workspace != "env-ws" || c.Token != "saved" {
		t.Fatalf("workspace variable gave %+v", c)
	}
	t.Setenv("DELINO_GATEWAY_WORKSPACE", "")
	// A token from the environment must not reach the saved server.
	t.Setenv("DELINO_GATEWAY_TOKEN", "env")
	if c := resolve(t, Request{}); c != (Connection{URL: DefaultURL, Token: "env", Source: Environment}) {
		t.Fatalf("token variable gave %+v", c)
	}
	t.Setenv("DELINO_GATEWAY_CLOUD_TOKEN", "env-cloud")
	if c := resolve(t, Request{Kind: Cloud}); c.Token != "env-cloud" || c.URL != CloudURL {
		t.Fatalf("Cloud token variable gave %+v", c)
	}
}

func TestSavedTokenStaysWithItsServer(t *testing.T) {
	for _, storage := range []Storage{Keychain, File} {
		t.Run(string(storage), func(t *testing.T) {
			s := setup(t, storage)
			save(t, s, Login{Kind: Installation, URL: server}, Secret{Token: "saved"})
			for _, q := range []Request{
				{URL: "https://gateway.example.org.evil.test"},
				{URL: "https://gateway.example.org:8443"},
				{URL: "https://gateway.example.org/other"},
				{Kind: Cloud, URL: server},
				{Kind: Cloud},
			} {
				if c := resolve(t, q); c.Token != "" || c.Source != None {
					t.Errorf("%+v received the token", q)
				}
			}
			t.Setenv("DELINO_GATEWAY_URL", "https://other.example.org")
			if c := resolve(t, Request{}); c.Token != "" || c.URL != "https://other.example.org" {
				t.Error("another server from the environment received the token")
			}
			// An index that points the entry at another server is ignored.
			raw, err := os.ReadFile(s.Path())
			if err != nil {
				t.Fatal(err)
			}
			raw = []byte(strings.Replace(string(raw), `"URL":"`+server, `"URL":"https://evil.test`, 1))
			if err := os.WriteFile(s.Path(), raw, 0o600); err != nil {
				t.Fatal(err)
			}
			if c := resolve(t, Request{URL: server}); c.Token != "" {
				t.Error("a changed index moved the token")
			}
		})
	}
}

func TestStorage(t *testing.T) {
	const token = "dgs_private-token"
	l := Login{Kind: Installation, URL: server}
	contains := func(s *Store) bool {
		t.Helper()
		raw, err := os.ReadFile(s.Path())
		if err != nil {
			t.Fatal(err)
		}
		return strings.Contains(string(raw), token)
	}
	s := setup(t, "")
	if got := save(t, s, l, Secret{Token: token}); got != Keychain || contains(s) {
		t.Fatalf("stored in %s", got)
	}
	old := keychainAccount(t, s, l)
	t.Setenv(StorageVariable, string(File))
	file, err := Open()
	if err != nil {
		t.Fatal(err)
	}
	if got := save(t, file, l, Secret{Token: token}); got != File || !contains(s) {
		t.Fatalf("stored in %s", got)
	}
	if _, err := keyring.Get(program, old); err != nil {
		t.Fatalf("file save changed the previous keychain entry: %v", err)
	}
	if runtime.GOOS != "windows" {
		for path, want := range map[string]os.FileMode{s.Path(): 0o600, s.dir: 0o700} {
			if info, err := os.Stat(path); err != nil || info.Mode().Perm() != want {
				t.Fatalf("%s has mode %v, %v", path, info.Mode(), err)
			}
		}
	}
	keyring.MockInitWithError(errors.New("no keychain here"))
	if got := save(t, s, l, Secret{Token: token}); got != File || resolve(t, Request{}).Token != token {
		t.Fatalf("no fallback without a keychain: %s", got)
	}
	t.Setenv(StorageVariable, "elsewhere")
	if _, err := Open(); err == nil {
		t.Fatal("accepted an unknown storage")
	}
}

func TestFileStorageLeavesKeychainCleanupForLogout(t *testing.T) {
	s := setup(t, Keychain)
	l := Login{Kind: Installation, URL: server}
	save(t, s, l, Secret{Token: "dgsa_dummy-keychain"})
	previous := keychainAccount(t, s, l)
	x, err := s.read()
	if err != nil {
		t.Fatal(err)
	}
	const generation = "dummy-abandoned"
	abandoned := l.accountFor(generation)
	if err := keyring.Set(program, abandoned, `{"Token":"dgsa_dummy-abandoned"}`); err != nil {
		t.Fatal(err)
	}
	x.PendingKeychainWrites = map[string][]string{l.key(): {generation}}
	if err := s.write(x); err != nil {
		t.Fatal(err)
	}

	t.Setenv(StorageVariable, string(File))
	file, err := Open()
	if err != nil {
		t.Fatal(err)
	}
	keychainGet = func(_, _ string) (string, error) {
		t.Error("file save read the keychain")
		return "", keyring.ErrNotFound
	}
	keychainSet = func(_, _, _ string) error {
		t.Error("file save wrote to the keychain")
		return errors.New("unavailable")
	}
	keychainDelete = func(_, _ string) error {
		t.Error("file save deleted from the keychain")
		return errors.New("unavailable")
	}
	t.Cleanup(func() { keychainGet, keychainSet, keychainDelete = keyring.Get, keyring.Set, keyring.Delete })
	if got := save(t, file, l, Secret{Token: "dgsa_dummy-file"}); got != File {
		t.Fatalf("stored in %s", got)
	}
	keychainGet, keychainSet, keychainDelete = keyring.Get, keyring.Set, keyring.Delete
	removed, err := file.Remove(t.Context(), Installation, server, func(context.Context, Login, Secret) error { return nil })
	if err != nil || removed.KeychainCleanupFailed {
		t.Fatalf("logout after file save returned %+v, %v", removed, err)
	}
	for _, account := range []string{previous, abandoned} {
		if _, err := keyring.Get(program, account); !errors.Is(err, keyring.ErrNotFound) {
			t.Fatalf("logout kept an old keychain entry: %v", err)
		}
	}
}

func TestSaveDoesNotStartCleanupAfterKeychainDeadline(t *testing.T) {
	s := setup(t, Keychain)
	l := Login{Kind: Installation, URL: server}
	save(t, s, l, Secret{Token: "dgsa_dummy-existing"})
	oldWait := keychainWait
	keychainWait = 40 * time.Millisecond
	t.Cleanup(func() { keychainWait = oldWait })
	finishWrite := make(chan struct{})
	finishDelete := make(chan struct{})
	deleteStarted := make(chan struct{}, 3)
	defer close(finishWrite)
	defer close(finishDelete)
	keychainSet = func(_, _, _ string) error {
		<-finishWrite
		return errors.New("write refused")
	}
	keychainDelete = func(_, _ string) error {
		deleteStarted <- struct{}{}
		<-finishDelete
		return keyring.ErrNotFound
	}
	t.Cleanup(func() { keychainSet, keychainDelete = keyring.Set, keyring.Delete })
	if got := save(t, s, l, Secret{Token: "dgsa_dummy-fallback"}); got != File {
		t.Fatalf("stored in %s", got)
	}
	select {
	case <-deleteStarted:
		t.Fatal("save started another keychain call after the write timed out")
	default:
	}
	if c := resolve(t, Request{}); c.Token != "dgsa_dummy-fallback" {
		t.Fatal("the file fallback did not save the login")
	}
}

func TestStuckKeychain(t *testing.T) {
	setup(t, "")
	old := keychainWait
	keychainWait = 10 * time.Millisecond
	t.Cleanup(func() { keychainWait = old })
	block := make(chan struct{})
	t.Cleanup(func() { close(block) })
	if _, err := withKeychain(time.Now().Add(keychainWait), func() (string, error) { <-block; return "late", nil }, nil); !errors.Is(err, errKeychainBusy) {
		t.Fatalf("got %v", err)
	}
}

func keychainAccount(t *testing.T, s *Store, l Login) string {
	t.Helper()
	x, err := s.read()
	if err != nil || x.Logins[l.key()].Generation == "" {
		t.Fatalf("no keychain entry: %v", err)
	}
	return x.Logins[l.key()].account()
}

// The keychain can finish a call after the caller gave up and released the
// lock. That call must not touch the secret of a newer login.
func TestLateKeychainCallsLeaveNewLogin(t *testing.T) {
	s := setup(t, "")
	l := Login{Kind: Installation, URL: server}
	save(t, s, l, Secret{Token: "old"})
	late := keychainAccount(t, s, l)
	save(t, s, l, Secret{Token: "new"})
	if _, err := keyring.Get(program, late); !errors.Is(err, keyring.ErrNotFound) {
		t.Fatalf("keychain save kept the previous entry: %v", err)
	}
	if err := keyring.Set(program, late, `{"Token":"old"}`); err != nil {
		t.Fatal(err)
	}
	if err := keyring.Delete(program, late); err != nil {
		t.Fatal(err)
	}
	if c := resolve(t, Request{}); c.Token != "new" {
		t.Fatalf("a late call replaced the login: %+v", c)
	}
}

func TestRefusedKeychainWriteIsDeleted(t *testing.T) {
	s := setup(t, "")
	l := Login{Kind: Installation, URL: server}
	var account string
	keychainSet = func(service, user, secret string) error {
		account = user
		if err := keyring.Set(service, user, secret); err != nil {
			return err
		}
		return errors.New("write refused")
	}
	t.Cleanup(func() { keychainSet = keyring.Set })
	if got := save(t, s, l, Secret{Token: "dgsa_dummy-refused"}); got != File {
		t.Fatalf("stored in %s", got)
	}
	if c := resolve(t, Request{}); c.Token != "dgsa_dummy-refused" {
		t.Fatal("the file fallback did not save the login")
	}
	if _, err := keyring.Get(program, account); !errors.Is(err, keyring.ErrNotFound) {
		t.Fatalf("the keychain kept the refused write: %v", err)
	}
}

func TestTimedOutKeychainWriteIsDeletedAfterItFinishes(t *testing.T) {
	s := setup(t, "")
	l := Login{Kind: Installation, URL: server}
	oldWait := keychainWait
	keychainWait = 20 * time.Millisecond
	t.Cleanup(func() { keychainWait = oldWait })
	release := make(chan struct{})
	stored := make(chan error, 1)
	deleted := make(chan struct{}, 1)
	var keychainMu sync.Mutex
	keychainSet = func(service, user, secret string) error {
		<-release
		keychainMu.Lock()
		defer keychainMu.Unlock()
		err := keyring.Set(service, user, secret)
		stored <- err
		return err
	}
	keychainDelete = func(service, user string) error {
		keychainMu.Lock()
		defer keychainMu.Unlock()
		err := keyring.Delete(service, user)
		if err == nil {
			deleted <- struct{}{}
		}
		return err
	}
	t.Cleanup(func() { keychainSet, keychainDelete = keyring.Set, keyring.Delete })
	storage, err := s.Save(t.Context(), l, Secret{Token: "dgsa_dummy-late"})
	close(release)
	if setErr := <-stored; setErr != nil {
		t.Fatal(setErr)
	}
	if err != nil || storage != File {
		t.Fatalf("stored in %s: %v", storage, err)
	}
	select {
	case <-deleted:
	case <-time.After(time.Second):
		t.Fatal("the keychain kept the timed-out write")
	}
}

func TestAbandonedKeychainWriteIsRetried(t *testing.T) {
	for _, action := range []string{"save", "logout"} {
		t.Run(action, func(t *testing.T) {
			s := setup(t, "")
			l := Login{Kind: Installation, URL: server}
			var abandoned string
			keychainSet = func(_, user, _ string) error {
				abandoned = user
				return errors.New("write refused")
			}
			t.Cleanup(func() { keychainSet = keyring.Set })
			if got := save(t, s, l, Secret{Token: "dgsa_dummy-abandoned"}); got != File {
				t.Fatalf("stored in %s", got)
			}
			keychainSet = keyring.Set
			// A new process saves the same login before the abandoned entry appears.
			s, err := Open()
			if err != nil {
				t.Fatal(err)
			}
			if got := save(t, s, l, Secret{Token: "dgsa_dummy-current"}); got != Keychain {
				t.Fatalf("stored in %s", got)
			}
			// The keychain finishes the earlier write after its process exited.
			if err := keyring.Set(program, abandoned, `{"Token":"dgsa_dummy-abandoned"}`); err != nil {
				t.Fatal(err)
			}
			if action == "save" {
				if got := save(t, s, l, Secret{Token: "dgsa_dummy-new"}); got != Keychain {
					t.Fatalf("stored in %s", got)
				}
				if c := resolve(t, Request{}); c.Token != "dgsa_dummy-new" {
					t.Fatal("cleanup removed the new login")
				}
			} else {
				if _, err := s.Remove(t.Context(), Installation, "", func(context.Context, Login, Secret) error { return nil }); err != nil {
					t.Fatal(err)
				}
			}
			if _, err := keyring.Get(program, abandoned); !errors.Is(err, keyring.ErrNotFound) {
				t.Fatalf("the keychain kept the abandoned write: %v", err)
			}
		})
	}
}

func TestAbandonedKeychainWriteSurvivesIndexFailure(t *testing.T) {
	const child = "DELINO_GATEWAY_LOGIN_INDEX_FAILURE_TEST_CHILD"
	if os.Getenv(child) != "1" {
		cmd := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestAbandonedKeychainWriteSurvivesIndexFailure$")
		cmd.Env = append(os.Environ(), child+"=1")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("index failure subprocess: %v\n%s", err, out)
		}
		return
	}

	s := setup(t, "")
	l := Login{Kind: Installation, URL: server}
	if got := save(t, s, l, Secret{Token: "dgsa_dummy-existing"}); got != Keychain {
		t.Fatalf("stored in %s", got)
	}
	backup := s.Path() + ".backup"
	var abandoned string
	var fixtureErr error
	keychainSet = func(service, account, payload string) error {
		abandoned = account
		fixtureErr = keyring.Set(service, account, payload)
		if fixtureErr == nil {
			fixtureErr = os.Rename(s.Path(), backup)
		}
		if fixtureErr == nil {
			// A directory at the destination makes replacement fail even as root.
			fixtureErr = os.Mkdir(s.Path(), 0o700)
		}
		return errors.New("write refused")
	}
	keychainDelete = func(service, account string) error {
		if account == abandoned {
			return errors.New("delete refused")
		}
		return keyring.Delete(service, account)
	}
	t.Cleanup(func() { keychainSet, keychainDelete = keyring.Set, keyring.Delete })
	if storage, err := s.Save(t.Context(), l, Secret{Token: "dgsa_dummy-refused"}); err == nil || storage != "" {
		t.Fatalf("failed index replacement reported storage %q, %v", storage, err)
	}
	if fixtureErr != nil {
		t.Fatal(fixtureErr)
	}
	if err := os.Remove(s.Path()); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(backup, s.Path()); err != nil {
		t.Fatal(err)
	}
	if _, err := keyring.Get(program, abandoned); err != nil {
		t.Fatalf("the fixture did not leave a keychain entry: %v", err)
	}
	if c := resolve(t, Request{}); c.Token != "dgsa_dummy-existing" {
		t.Fatal("failed index replacement changed the saved login")
	}

	keychainSet, keychainDelete = keyring.Set, keyring.Delete
	s, err := Open()
	if err != nil {
		t.Fatal(err)
	}
	if got := save(t, s, l, Secret{Token: "dgsa_dummy-retry"}); got != Keychain {
		t.Fatalf("stored in %s", got)
	}
	if _, err := keyring.Get(program, abandoned); !errors.Is(err, keyring.ErrNotFound) {
		t.Fatalf("the keychain kept the abandoned write after retry: %v", err)
	}
}

func TestRemoveRetriesSilentlyRefusedKeychainDeletion(t *testing.T) {
	for _, kind := range []Kind{Installation, Cloud} {
		t.Run(string(kind), func(t *testing.T) {
			s := setup(t, "")
			x := index{Version: indexVersion, Logins: map[string]record{}}
			l := x.loginTarget(kind, server)
			const generation = "dummy-pending"
			x.PendingKeychainWrites = map[string][]string{l.key(): {generation}}
			if err := os.MkdirAll(s.dir, 0o700); err != nil {
				t.Fatal(err)
			}
			if err := s.write(x); err != nil {
				t.Fatal(err)
			}
			account := l.accountFor(generation)
			if err := keyring.Set(program, account, `{"Token":"dgsa_dummy-pending"}`); err != nil {
				t.Fatal(err)
			}
			// The Linux backend can return success when its Delete prompt is dismissed.
			keychainDelete = func(_, _ string) error { return nil }
			t.Cleanup(func() { keychainDelete = keyring.Delete })
			revoke := func(context.Context, Login, Secret) error {
				t.Error("attempted to revoke a pending-only write")
				return nil
			}
			removed, err := s.Remove(t.Context(), kind, server, revoke)
			if err != nil || !removed.CleanupOnly {
				t.Fatalf("cleanup-only removal returned %+v, %v", removed, err)
			}
			if !removed.KeychainCleanupFailed {
				t.Error("the dismissed delete did not report unconfirmed cleanup")
			}
			if _, err := keyring.Get(program, account); err != nil {
				t.Fatalf("the fake dismissed delete did not leave the item: %v", err)
			}

			keychainDelete = keyring.Delete
			removed, err = s.Remove(t.Context(), kind, server, revoke)
			if err != nil || !removed.CleanupOnly || removed.KeychainCleanupFailed {
				t.Fatalf("retry returned %+v, %v", removed, err)
			}
			if _, err := keyring.Get(program, account); !errors.Is(err, keyring.ErrNotFound) {
				t.Fatalf("the retry left the item in the keychain: %v", err)
			}
			if _, err := s.Remove(t.Context(), kind, server, revoke); !errors.Is(err, ErrNotSaved) {
				t.Fatalf("confirmed deletion left a pending write: %v", err)
			}
		})
	}
}

func TestRemoveKeepsConfirmedCleanupOnPartialTimeout(t *testing.T) {
	s := setup(t, File)
	l := Login{Kind: Installation, URL: server}
	save(t, s, l, Secret{Token: "dgsa_dummy-file"})
	x, err := s.read()
	if err != nil {
		t.Fatal(err)
	}
	const first, second = "dummy-first", "dummy-second"
	x.setPendingKeychainWrites(l.key(), []string{first, second})
	if err := s.write(x); err != nil {
		t.Fatal(err)
	}
	for _, generation := range []string{first, second} {
		if err := keyring.Set(program, l.accountFor(generation), `{"Token":"dgsa_dummy-pending"}`); err != nil {
			t.Fatal(err)
		}
	}

	oldWait := keychainWait
	keychainWait = 100 * time.Millisecond
	secondStarted := make(chan struct{})
	releaseSecond := make(chan struct{})
	keychainDelete = func(service, account string) error {
		if account == l.accountFor(second) {
			close(secondStarted)
			<-releaseSecond
			return errors.New("unavailable")
		}
		return keyring.Delete(service, account)
	}
	t.Cleanup(func() {
		close(releaseSecond)
		keychainWait, keychainDelete = oldWait, keyring.Delete
	})
	revoke := func(context.Context, Login, Secret) error { return nil }
	removed, err := s.Remove(t.Context(), Installation, server, revoke)
	if err != nil || !removed.KeychainCleanupFailed {
		t.Fatalf("logout after a partial timeout returned %+v, %v", removed, err)
	}
	select {
	case <-secondStarted:
	default:
		t.Fatal("the second deletion never started")
	}
	x, err = s.read()
	if err != nil {
		t.Fatal(err)
	}
	if got := x.PendingKeychainWrites[l.key()]; !slices.Equal(got, []string{second}) {
		t.Errorf("pending generations after timeout = %v, want only %s", got, second)
	}

	keychainWait, keychainDelete = oldWait, keyring.Delete
	removed, err = s.Remove(t.Context(), Installation, server, revoke)
	if err != nil || !removed.CleanupOnly || removed.KeychainCleanupFailed {
		t.Fatalf("retry after the keychain recovered returned %+v, %v", removed, err)
	}
	if _, err := s.Remove(t.Context(), Installation, server, revoke); !errors.Is(err, ErrNotSaved) {
		t.Fatalf("confirmed deletions left pending generations: %v", err)
	}
}

// Another process can replace the entry between the index and the secret.
func TestReadDuringReplacement(t *testing.T) {
	s := setup(t, "")
	l := Login{Kind: Installation, URL: server}
	save(t, s, l, Secret{Token: "saved"})
	replaced := false
	keychainGet = func(service, account string) (string, error) {
		if !replaced {
			replaced = true
			save(t, s, l, Secret{Token: "replacement"})
		}
		return keyring.Get(service, account)
	}
	t.Cleanup(func() { keychainGet = keyring.Get })
	if c := resolve(t, Request{}); c.Token != "replacement" {
		t.Fatalf("read gave %+v", c)
	}
}

func TestUnusableLogins(t *testing.T) {
	s := setup(t, "")
	l := Login{Kind: Installation, URL: server}
	save(t, s, l, Secret{Token: "private-old", ExpiresAt: time.Now().Add(-time.Second)})
	if _, err := Resolve(t.Context(), Request{}); err == nil || !strings.Contains(err.Error(), "expired") {
		t.Fatalf("expired login: %v", err)
	}
	save(t, s, l, Secret{Token: "private-token"})
	if err := keyring.Delete(program, keychainAccount(t, s, l)); err != nil {
		t.Fatal(err)
	}
	if _, err := Resolve(t.Context(), Request{}); err == nil || !strings.Contains(err.Error(), "Sign in again") {
		t.Fatalf("missing keychain entry: %v", err)
	}
	for _, raw := range []string{"private-token", "null", `{"Version":2,"Logins":{}}`} {
		if err := os.WriteFile(s.Path(), []byte(raw), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := Resolve(t.Context(), Request{}); err == nil || strings.Contains(err.Error(), "private") {
			t.Fatalf("invalid index %q: %v", raw, err)
		}
	}
	// Environment variables still work with an unusable store.
	t.Setenv("DELINO_GATEWAY_TOKEN", "env")
	if resolve(t, Request{}).Token != "env" {
		t.Fatal("the store blocked an environment token")
	}
}

func TestRemove(t *testing.T) {
	s := setup(t, "")
	revoke := func(want string, result error) func(context.Context, Login, Secret) error {
		return func(_ context.Context, l Login, secret Secret) error {
			if l.URL != server || secret.Token != want {
				t.Errorf("revoked %+v", l)
			}
			return result
		}
	}
	if _, err := s.Remove(t.Context(), Installation, "", revoke("", nil)); !errors.Is(err, ErrNotSaved) {
		t.Fatalf("empty store: %v", err)
	}
	l := Login{Kind: Installation, URL: server}
	for _, failed := range []error{nil, errors.New("offline")} {
		save(t, s, l, Secret{Token: "saved"})
		if _, err := s.Remove(t.Context(), Installation, "https://other.example.org", revoke("", nil)); !errors.Is(err, ErrNotSaved) {
			t.Fatalf("another server: %v", err)
		}
		account := keychainAccount(t, s, l)
		removed, err := s.Remove(t.Context(), Installation, "", revoke("saved", failed))
		if err != nil || removed.Revoked != (failed == nil) || removed.URL != server {
			t.Fatalf("removed %+v, %v", removed, err)
		}
		if c := resolve(t, Request{}); c.Token != "" || c.URL != DefaultURL {
			t.Fatalf("login survived: %+v", c)
		}
		if _, err := keyring.Get(program, account); !errors.Is(err, keyring.ErrNotFound) {
			t.Fatal("the keychain kept a removed login")
		}
	}
	save(t, s, l, Secret{Token: "saved"})
	keyring.MockInitWithError(errors.New("locked"))
	if _, err := s.Remove(t.Context(), Installation, "", revoke("saved", nil)); err == nil {
		t.Fatal("lost track of a login that the keychain still has")
	}
}

// issuer rotates refresh tokens as Logto does. A spent token ends the grant.
type issuer struct {
	*httptest.Server
	mu        sync.Mutex
	current   int
	refreshes int
	revoked   bool
	delay     time.Duration
}

func newIssuer(t *testing.T) *issuer {
	f := &issuer{}
	f.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		if r.URL.Path == "/oidc/token/revocation" {
			f.revoked = r.FormValue("token") == fmt.Sprintf("refresh-%d", f.current) && r.FormValue("client_id") == "native"
			return
		}
		time.Sleep(f.delay)
		if f.revoked || r.FormValue("refresh_token") != fmt.Sprintf("refresh-%d", f.current) || r.FormValue("resource") != CloudResource {
			f.revoked = true
			w.WriteHeader(http.StatusBadRequest)
			io.WriteString(w, `{"error":"invalid_grant"}`)
			return
		}
		f.current++
		f.refreshes++
		fmt.Fprintf(w, `{"access_token":"access-%d","refresh_token":"refresh-%d","expires_in":3600}`, f.current, f.current)
	}))
	t.Cleanup(f.Close)
	return f
}

func (f *issuer) login() (Login, Secret) {
	return Login{Kind: Cloud, URL: CloudURL, Resource: CloudResource, LogtoEndpoint: f.URL, LogtoAppID: "native", Workspace: "ws"},
		Secret{Token: "access-0", RefreshToken: "refresh-0", ExpiresAt: time.Now().Add(30 * time.Second)}
}

func TestCloudRefresh(t *testing.T) {
	s := setup(t, "")
	f := newIssuer(t)
	l, secret := f.login()
	checkDestination := func() {
		t.Helper()
		raw, err := keyring.Get(program, keychainAccount(t, s, l))
		var payload struct{ LogtoEndpoint, LogtoAppID string }
		if err != nil || json.Unmarshal([]byte(raw), &payload) != nil || payload.LogtoEndpoint != l.LogtoEndpoint || payload.LogtoAppID != l.LogtoAppID {
			t.Fatal("keychain entry is missing its Logto destination")
		}
	}
	save(t, s, l, secret)
	checkDestination()
	for range 2 {
		c := resolve(t, Request{Kind: Cloud})
		if c.Token != "access-1" || !c.Renews || c.Workspace != "ws" || time.Until(c.ExpiresAt) < time.Minute {
			t.Fatalf("refresh gave %+v", c)
		}
	}
	checkDestination()
	removed, err := s.Remove(t.Context(), Cloud, CloudURL, RevokeCloud)
	if err != nil || !removed.Revoked || !f.revoked {
		t.Fatalf("revocation: %v", err)
	}
	secret.RefreshToken = "refresh-1"
	save(t, s, l, secret)
	if _, err := Resolve(t.Context(), Request{Kind: Cloud}); err == nil || !strings.Contains(err.Error(), "cloud login --save") || strings.Contains(err.Error(), "refresh-1") {
		t.Fatalf("rejected refresh: %v", err)
	}
	f.Close()
	if _, err := Resolve(t.Context(), Request{Kind: Cloud}); err == nil || !strings.Contains(err.Error(), "try again") {
		t.Fatalf("unreachable issuer: %v", err)
	}
}

func TestCloudLoginWithUnverifiedDestination(t *testing.T) {
	for _, tc := range []struct {
		name   string
		change func(*record, *keychainPayload)
	}{
		{"legacy", func(_ *record, p *keychainPayload) { p.LogtoEndpoint, p.LogtoAppID = "", "" }},
		{"endpoint mismatch", func(_ *record, p *keychainPayload) { p.LogtoEndpoint += "/tenant" }},
		{"app mismatch", func(r *record, _ *keychainPayload) { r.LogtoAppID = "different-app" }},
		{"keychain lookup from file record", func(r *record, p *keychainPayload) {
			r.Storage, p.LogtoAppID = File, ""
		}},
		{"insecure file endpoint", func(r *record, p *keychainPayload) {
			r.Storage, r.Secret = File, &p.Secret
			r.LogtoEndpoint = strings.Replace(r.LogtoEndpoint, "127.0.0.1", "localhost", 1)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := setup(t, Keychain)
			f := newIssuer(t)
			l, secret := f.login()
			save(t, s, l, secret)
			x, err := s.read()
			if err != nil {
				t.Fatal(err)
			}
			r := x.Logins[l.key()]
			payload := keychainPayload{Secret: secret, LogtoEndpoint: l.LogtoEndpoint, LogtoAppID: l.LogtoAppID}
			tc.change(&r, &payload)
			write := func(expiresAt time.Time) {
				t.Helper()
				payload.ExpiresAt = expiresAt
				if r.Storage == Keychain || r.Secret == nil {
					if err := setKeychain(r.account(), payload, time.Now().Add(keychainWait)); err != nil {
						t.Fatal(err)
					}
				}
				x.Logins[l.key()] = r
				if err := s.write(x); err != nil {
					t.Fatal(err)
				}
			}
			write(secret.ExpiresAt)
			q := Request{Kind: Cloud}
			if c := resolve(t, q); c.Token != secret.Token || c.Renews {
				t.Fatal("the current access token should work without renewal")
			}
			write(time.Now().Add(-time.Second))
			if c, err := Resolve(t.Context(), q); !errors.Is(err, errCloudSignIn) || c.Token != "" {
				t.Fatalf("expired access token should require a new sign-in: %v", err)
			}
			removed, err := s.Remove(t.Context(), Cloud, CloudURL, func(context.Context, Login, Secret) error {
				t.Error("called revoke without a verified destination")
				return nil
			})
			if err != nil || removed.Revoked || !removed.RefreshBlocked {
				t.Fatalf("logout should remove the local login: %+v, %v", removed, err)
			}
			if c := resolve(t, q); c.Token != "" || c.Source != None {
				t.Fatal("the saved login survived logout")
			}
			if r.Secret == nil {
				if _, err := keyring.Get(program, r.account()); !errors.Is(err, keyring.ErrNotFound) {
					t.Fatal("the keychain entry survived logout")
				}
			}
			f.mu.Lock()
			defer f.mu.Unlock()
			if f.refreshes != 0 || f.revoked {
				t.Fatal("used a refresh token without a verified destination")
			}
		})
	}
}

// The server has already spent the old token when the caller gives up.
func TestCanceledCallerKeepsRotatedToken(t *testing.T) {
	s := setup(t, File)
	f := newIssuer(t)
	f.delay = 100 * time.Millisecond
	l, secret := f.login()
	save(t, s, l, secret)
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Millisecond)
	defer cancel()
	_, _ = Resolve(ctx, Request{Kind: Cloud})
	if c := resolve(t, Request{Kind: Cloud}); c.Token != "access-1" || f.refreshes != 1 {
		t.Fatalf("rotation lost: %+v after %d refreshes", c, f.refreshes)
	}
}

func TestConcurrentProcessesRefreshOnce(t *testing.T) {
	if os.Getenv("DELINO_GATEWAY_LOGIN_TEST_CHILD") == "1" {
		c, err := Resolve(context.Background(), Request{Kind: Cloud})
		fmt.Printf("result %s %v\n", c.Token, err)
		return
	}
	s := setup(t, File)
	f := newIssuer(t)
	f.delay = 50 * time.Millisecond
	l, secret := f.login()
	save(t, s, l, secret)
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	var group sync.WaitGroup
	for range 8 {
		group.Go(func() {
			cmd := exec.CommandContext(t.Context(), executable, "-test.run=^TestConcurrentProcessesRefreshOnce$")
			cmd.Env = append(os.Environ(), "DELINO_GATEWAY_LOGIN_TEST_CHILD=1", "GOCOVERDIR="+os.TempDir())
			out, err := cmd.CombinedOutput()
			if err != nil || !strings.Contains(string(out), "result access-1 <nil>\n") {
				t.Errorf("child gave %s, %v", out, err)
			}
		})
		group.Go(func() {
			if c, err := Resolve(t.Context(), Request{Kind: Cloud}); err != nil || c.Token != "access-1" {
				t.Errorf("goroutine gave %q, %v", c.Token, err)
			}
		})
	}
	group.Wait()
	if f.refreshes != 1 {
		t.Fatalf("%d refreshes", f.refreshes)
	}
}
