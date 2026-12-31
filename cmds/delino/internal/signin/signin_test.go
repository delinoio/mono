// SPDX-License-Identifier: Apache-2.0

package signin_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/zalando/go-keyring"

	"github.com/delinoio/mono/cmds/delino/internal/signin"
	"github.com/delinoio/mono/cmds/delino/internal/signin/signintest"
	"github.com/delinoio/mono/cmds/internal/credstore"
)

type fixture struct {
	logto *signintest.Logto
	dir   string
	env   map[string]string
}

func newFixture(t *testing.T) *fixture {
	l := signintest.NewLogto(t)
	dir := t.TempDir()
	return &fixture{logto: l, dir: dir, env: l.Env(dir)}
}

func (f *fixture) client() *signin.Client {
	env := maps.Clone(f.env)
	return signin.New(signin.Options{LookupEnv: func(k string) (string, bool) { v, ok := env[k]; return v, ok }})
}

func (f *fixture) login(t *testing.T) signin.Session {
	t.Helper()
	s, err := f.client().Login(t.Context(), func(string, string) error { return nil }, time.Millisecond)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func (f *fixture) token(t *testing.T, s signin.Service) string {
	t.Helper()
	src, err := f.client().Source(t.Context(), s)
	if err != nil {
		t.Fatal(err)
	}
	token, err := src.Token(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	return token
}

func (f *fixture) file(t *testing.T) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(f.dir, credstore.FileName))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// One sign-in must request every service, and each service must get its own
// access token from it.
func TestOneLoginCoversEveryService(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.logto.SetPending(2)
	s := f.login(t)
	if s.UserID != signintest.UserID || s.Storage != signin.File || !slices.Equal(s.Services, []string{"ownsand", "sandrun", "sandcrew", "sandflow"}) {
		t.Fatalf("session %+v", s)
	}
	resources, scope := f.logto.Requested()
	if !slices.Equal(resources, []string{signin.OwnSand.Resource, signin.SandRun.Resource, signin.SandCrew.Resource, signin.SandFlow.Resource}) {
		t.Fatalf("requested resources %v", resources)
	}
	for _, want := range []string{"openid", "offline_access", "ownsand:use", "sandrun:use", "sandcrew:use", "sandflow:use"} {
		if !slices.Contains(strings.Fields(scope), want) {
			t.Fatalf("scope %q lacks %q", scope, want)
		}
	}
	seen := map[string]bool{}
	for _, svc := range signin.Services {
		token := f.token(t, svc)
		if token == "" || seen[token] || f.token(t, svc) != token || f.logto.Refreshes(svc.Resource) != 1 {
			t.Fatalf("%s must get and reuse its own access token", svc.Name)
		}
		seen[token] = true
	}
	if status, err := f.client().Status(t.Context()); err != nil || status.UserID != signintest.UserID {
		t.Fatalf("status %+v, %v", status, err)
	}
}

// The tenant revokes the sign-in when a spent refresh token returns, so
// concurrent commands of different services must never send the same one.
func TestConcurrentCommandsNeverReuseARefreshToken(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.login(t)
	f.logto.Hold(func(string) { time.Sleep(5 * time.Millisecond) })
	var wg sync.WaitGroup
	for i := range 12 {
		wg.Go(func() {
			src, err := f.client().Source(t.Context(), signin.Services[i%len(signin.Services)])
			if err != nil {
				t.Error(err)
				return
			}
			if _, err := src.Token(t.Context()); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	if f.logto.Revoked() {
		t.Fatal("a spent refresh token returned to the tenant")
	}
	for _, s := range signin.Services {
		if n := f.logto.Refreshes(s.Resource); n != 1 {
			t.Fatalf("%s: %d refreshes, want 1", s.Name, n)
		}
	}
}

// A caller that leaves during the token request returns at once, and Drain
// waits until the rotated token is stored.
func TestCanceledCallerKeepsTheRotatedToken(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.login(t)
	started, release := make(chan struct{}), make(chan struct{})
	f.logto.Hold(func(string) { close(started); <-release })
	c := f.client()
	src, err := c.Source(t.Context(), signin.OwnSand)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	go func() { <-started; cancel() }()
	if _, err := src.Token(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("error %v, want canceled", err)
	}
	if c.Drain(time.Millisecond) {
		t.Fatal("Drain reported no pending token request")
	}
	close(release)
	if !c.Drain(10 * time.Second) {
		t.Fatal("the token request did not finish")
	}
	signin.WaitForTokenRequests(c)
	f.logto.Hold(nil)
	f.token(t, signin.OwnSand)
	f.token(t, signin.SandRun)
	if f.logto.Revoked() || f.logto.Refreshes(signin.OwnSand.Resource) != 1 {
		t.Fatal("the rotated refresh token or the access token was lost")
	}
}

func TestCanceledCallerSendsNoRequest(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.login(t)
	src, err := f.client().Source(t.Context(), signin.OwnSand)
	if err != nil {
		t.Fatal(err)
	}
	unlock, err := (credstore.Store{Dir: f.dir}).LockRefresh(t.Context(), time.Now().Add(time.Second))
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Millisecond)
	defer cancel()
	if _, err := src.Token(ctx); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("error %v, want deadline exceeded", err)
	}
	unlock()
	if n := f.logto.Refreshes(signin.OwnSand.Resource); n != 0 {
		t.Fatalf("%d token requests after the deadline", n)
	}
}

func TestSourceFollowsTheStoredSession(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.login(t)
	removed, err := f.client().Source(t.Context(), signin.OwnSand)
	if err != nil {
		t.Fatal(err)
	}
	if revoked, err := f.client().Logout(t.Context()); err != nil || !revoked || !f.logto.Revoked() {
		t.Fatalf("logout: revoked %v, %v", revoked, err)
	}
	for range 2 {
		if _, err := removed.Token(t.Context()); !errors.Is(err, signin.ErrRemoved) {
			t.Fatalf("after logout: %v", err)
		}
	}
	if _, err := f.client().Source(t.Context(), signin.OwnSand); !errors.Is(err, signin.ErrNotSignedIn) {
		t.Fatalf("source without a sign-in: %v", err)
	}
	if _, err := os.Stat(filepath.Join(f.dir, credstore.FileName)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("credential file after logout: %v", err)
	}
	if revoked, err := f.client().Logout(t.Context()); err != nil || !revoked {
		t.Fatalf("second logout: %v, %v", revoked, err)
	}

	f.login(t)
	replaced, err := f.client().Source(t.Context(), signin.OwnSand)
	if err != nil {
		t.Fatal(err)
	}
	f.login(t)
	if _, err := replaced.Token(t.Context()); !errors.Is(err, signin.ErrReplaced) {
		t.Fatalf("after a new login: %v", err)
	}
}

// A source must also stop using an access token that is still valid.
func TestSourceWithAFreshTokenFollowsTheStoredSession(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	source := func() *signin.Source {
		t.Helper()
		f.login(t)
		src, err := f.client().Source(t.Context(), signin.OwnSand)
		if err != nil {
			t.Fatal(err)
		}
		for range 2 {
			if _, err := src.Token(t.Context()); err != nil {
				t.Fatal(err)
			}
		}
		return src
	}
	removed := source()
	if _, err := f.client().Logout(t.Context()); err != nil {
		t.Fatal(err)
	}
	if _, err := removed.Token(t.Context()); !errors.Is(err, signin.ErrRemoved) {
		t.Fatalf("after logout: %v", err)
	}
	replaced := source()
	f.login(t)
	for range 2 {
		if _, err := replaced.Token(t.Context()); !errors.Is(err, signin.ErrReplaced) {
			t.Fatalf("after a new login: %v", err)
		}
	}
	if n := f.logto.Refreshes(signin.OwnSand.Resource); n != 2 {
		t.Fatalf("%d refreshes, want 2", n)
	}
}

func TestSourceRejectsAnotherConfiguration(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	signintest.Store(t, f.dir, f.logto.URL, "session", "refresh", []string{signin.OwnSand.Resource}, nil)
	if _, err := f.client().Source(t.Context(), signin.SandRun); err == nil || !strings.Contains(err.Error(), "does not cover sandrun") {
		t.Fatalf("missing resource: %v", err)
	}
	f.env[signin.EnvLogtoEndpoint] = f.logto.URL + "/"
	if _, err := f.client().Source(t.Context(), signin.OwnSand); err != nil {
		t.Fatalf("trailing slash: %v", err)
	}
	f.env[signin.EnvLogtoEndpoint] = "https://other.example"
	if _, err := f.client().Source(t.Context(), signin.OwnSand); err == nil || !strings.Contains(err.Error(), signin.EnvLogtoEndpoint) {
		t.Fatalf("other tenant: %v", err)
	}
	delete(f.env, signin.EnvLogtoEndpoint)
	f.env[signin.EnvLogtoAppID] = "other"
	if _, err := f.client().Source(t.Context(), signin.OwnSand); err == nil || !strings.Contains(err.Error(), signin.EnvLogtoAppID) {
		t.Fatalf("other application: %v", err)
	}
}

func TestInvalidFileHidesItsContent(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	for _, content := range []string{"secret-token", "null", "{}", `{"version":9,"session_id":"secret-token"}`} {
		if err := (credstore.Store{Dir: f.dir}).Save([]byte(content)); err != nil {
			t.Fatal(err)
		}
		_, err := f.client().Source(t.Context(), signin.OwnSand)
		if err == nil || errors.Is(err, signin.ErrNotSignedIn) || strings.Contains(err.Error(), "secret-token") {
			t.Fatalf("content %q: error %v", content, err)
		}
	}
	// The file goes, but no token can be revoked, so the logout is incomplete.
	var incomplete *signin.IncompleteLogoutError
	if _, err := f.client().Logout(t.Context()); !errors.As(err, &incomplete) || strings.Contains(err.Error(), "secret-token") {
		t.Fatalf("logout of an invalid file: %v", err)
	}
	if _, err := f.client().Status(t.Context()); !errors.Is(err, signin.ErrNotSignedIn) {
		t.Fatalf("logout must remove an invalid file: %v", err)
	}
	f.login(t)
}

func TestRefreshErrorKeepsTheSignIn(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.login(t)
	before := f.file(t)
	f.logto.SetLifetime(1 << 62)
	src, err := f.client().Source(t.Context(), signin.OwnSand)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := src.Token(t.Context()); err == nil || !strings.Contains(err.Error(), "expires_in") {
		t.Fatalf("error %v", err)
	}
	if f.file(t) != before {
		t.Fatal("a rejected token response changed the credential file")
	}
}

func TestLoginStoresTheRefreshTokenInTheKeychain(t *testing.T) { //nolint:paralleltest // Not parallel: replaces the process-wide keyring.
	signin.MockKeychain(t)
	f := newFixture(t)
	delete(f.env, signin.EnvLoginStore)
	if s := f.login(t); s.Storage != signin.Keychain {
		t.Fatalf("storage %q", s.Storage)
	}
	if strings.Contains(f.file(t), "refresh_token") {
		t.Fatalf("the file holds the refresh token: %s", f.file(t))
	}
	f.token(t, signin.OwnSand)
	f.token(t, signin.SandRun)
	signin.WaitForBackgroundCleanup()
	if f.logto.Revoked() || strings.Contains(f.file(t), "refresh_token") {
		t.Fatal("the rotated refresh token did not stay in the keychain")
	}
	if revoked, err := f.client().Logout(t.Context()); err != nil || !revoked {
		t.Fatalf("logout: %v, %v", revoked, err)
	}
}

// Logout deletes the credential file first, so no later logout can revoke a
// token whose keychain entry stays.
func TestLogoutRevokesWhenTheKeychainKeepsTheEntry(t *testing.T) { //nolint:paralleltest // Not parallel: replaces the process-wide keyring.
	for _, reachable := range []bool{true, false} {
		signin.MockKeychain(t)
		f := newFixture(t)
		delete(f.env, signin.EnvLoginStore)
		if s := f.login(t); s.Storage != signin.Keychain {
			t.Fatalf("storage %q", s.Storage)
		}
		signin.FailKeychainDelete(t, errors.New("locked"))
		f.logto.FailRevocation(!reachable)
		revoked, err := f.client().Logout(t.Context())
		if err == nil || !strings.Contains(err.Error(), "delete it") || strings.Contains(err.Error(), "did not confirm") == reachable {
			t.Fatalf("reachable %v: error %v", reachable, err)
		}
		if revoked != reachable || f.logto.Revoked() != reachable {
			t.Fatalf("reachable %v: revoked %v, tenant %v", reachable, revoked, f.logto.Revoked())
		}
		if _, err := f.client().Status(t.Context()); !errors.Is(err, signin.ErrNotSignedIn) {
			t.Fatalf("status after logout: %v", err)
		}
	}
}

// countRevocations returns the number of revocation requests that reach the
// tenant from now on.
func countRevocations(f *fixture) *atomic.Int32 {
	n := new(atomic.Int32)
	f.logto.OnRevocation(func() { n.Add(1) })
	return n
}

func keychainFixture(t *testing.T) *fixture {
	t.Helper()
	signin.MockKeychain(t)
	f := newFixture(t)
	delete(f.env, signin.EnvLoginStore)
	if s := f.login(t); s.Storage != signin.Keychain {
		t.Fatalf("storage %q", s.Storage)
	}
	return f
}

// A locked or busy keychain can answer later. The file is the only reference to
// the entry, so the logout must keep it and must not claim a revocation.
func TestLogoutKeepsTheSignInWhenTheKeychainCannotBeRead(t *testing.T) { //nolint:paralleltest // Not parallel: replaces the process-wide keyring.
	for _, reachable := range []bool{true, false} {
		t.Run(fmt.Sprintf("reachable=%v", reachable), func(t *testing.T) {
			f := keychainFixture(t)
			f.logto.FailRevocation(!reachable)
			requests := countRevocations(f)
			before := f.file(t)
			// The nested test restores the keychain reads when it ends.
			t.Run("locked", func(t *testing.T) {
				signin.FailKeychainGet(t, errors.New("locked"))
				revoked, err := f.client().Logout(t.Context())
				var incomplete *signin.IncompleteLogoutError
				if revoked || !errors.As(err, &incomplete) || !strings.Contains(err.Error(), "not complete: cannot read the OS keychain") {
					t.Fatalf("revoked %v, error %v", revoked, err)
				}
			})
			if n := requests.Load(); n != 0 || f.file(t) != before {
				t.Fatalf("%d revocation requests; the file must stay", n)
			}
			revoked, err := f.client().Logout(t.Context())
			if err != nil || revoked != reachable || requests.Load() != 1 || f.logto.Revoked() != reachable {
				t.Fatalf("next logout: revoked %v, %d requests, %v", revoked, requests.Load(), err)
			}
		})
	}
}

// No later read can find the token, so the logout removes the file and reports
// that it revoked nothing.
func TestLogoutWithoutATokenSendsNoRevocation(t *testing.T) { //nolint:paralleltest // Not parallel: replaces the process-wide keyring.
	for _, tc := range []struct {
		name    string
		prepare func(t *testing.T) *fixture
		want    string
	}{
		{"missing entry", func(t *testing.T) *fixture {
			f := keychainFixture(t)
			signin.FailKeychainGet(t, keyring.ErrNotFound)
			return f
		}, "keychain holds no refresh token"},
		{"empty entry", func(t *testing.T) *fixture {
			f := keychainFixture(t)
			signin.FailKeychainGet(t, nil)
			return f
		}, "keychain holds no refresh token"},
		{"invalid file", func(t *testing.T) *fixture {
			f := newFixture(t)
			if err := (credstore.Store{Dir: f.dir}).Save([]byte("not JSON")); err != nil {
				t.Fatal(err)
			}
			return f
		}, "credential file was not valid and is deleted"},
		{"empty token in the file", func(t *testing.T) *fixture {
			f := newFixture(t)
			signintest.Store(t, f.dir, f.logto.URL, "session", "", nil, nil)
			return f
		}, "credential file was not valid and is deleted"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := tc.prepare(t)
			requests := countRevocations(f)
			revoked, err := f.client().Logout(t.Context())
			var incomplete *signin.IncompleteLogoutError
			if revoked || !errors.As(err, &incomplete) || !strings.Contains(err.Error(), tc.want) || !strings.Contains(err.Error(), "keychain") || strings.Contains(err.Error(), "did not confirm") {
				t.Fatalf("revoked %v, error %v", revoked, err)
			}
			if n := requests.Load(); n != 0 {
				t.Fatalf("%d revocation requests", n)
			}
			if _, err := f.client().Status(t.Context()); !errors.Is(err, signin.ErrNotSignedIn) {
				t.Fatalf("status after logout: %v", err)
			}
			if revoked, err := f.client().Logout(t.Context()); !revoked || err != nil || requests.Load() != 0 {
				t.Fatalf("logout without a sign-in: revoked %v, %d requests, %v", revoked, requests.Load(), err)
			}
		})
	}
}

// A read error of the file says nothing about the token, so the file stays.
func TestLogoutKeepsAFileThatItCannotRead(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	path := filepath.Join(f.dir, credstore.FileName)
	if err := os.Mkdir(path, 0o700); err != nil {
		t.Fatal(err)
	}
	revoked, err := f.client().Logout(t.Context())
	if revoked || err == nil || !strings.Contains(err.Error(), "the logout is not complete") {
		t.Fatalf("revoked %v, error %v", revoked, err)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatal(err)
	}
}

// The keychain deletion can wait for a person. An interrupt there ends the
// logout before the request, so it must not report an unconfirmed revocation.
func TestLogoutInterruptedInTheKeychainDeletionSendsNoRevocation(t *testing.T) { //nolint:paralleltest // Not parallel: replaces the process-wide keyring.
	for _, entryLeft := range []bool{false, true} {
		t.Run(fmt.Sprintf("entryLeft=%v", entryLeft), func(t *testing.T) {
			f := keychainFixture(t)
			requests := countRevocations(f)
			ctx, cancel := context.WithCancel(t.Context())
			if entryLeft {
				signin.FailKeychainDelete(t, errors.New("locked"))
				// Cancel once the file, which is deleted first, is gone.
				ctx = canceledWithout{ctx, filepath.Join(f.dir, credstore.FileName)}
			} else {
				signin.OnKeychainDeleted(t, func(string) { cancel() })
			}
			defer cancel()
			revoked, err := f.client().Logout(ctx)
			if revoked || !errors.Is(err, context.Canceled) || !strings.Contains(err.Error(), "no revocation was sent") || strings.Contains(err.Error(), "did not confirm") {
				t.Fatalf("revoked %v, error %v", revoked, err)
			}
			if n := requests.Load(); n != 0 {
				t.Fatalf("%d revocation requests", n)
			}
		})
	}
}

// canceledWithout is a context that ends when the file at path is gone.
type canceledWithout struct {
	context.Context
	path string
}

func (c canceledWithout) Err() error {
	if _, err := os.Stat(c.path); errors.Is(err, os.ErrNotExist) {
		return context.Canceled
	}
	return c.Context.Err()
}

// canceledAt is a context that ends when the file at path exists.
type canceledAt struct {
	context.Context
	path string
}

func (c canceledAt) Err() error {
	if _, err := os.Stat(c.path); err == nil {
		return context.Canceled
	}
	return c.Context.Err()
}

// An interrupt that ends the read of the previous sign-in must not look like
// a computer without one: its keychain entry would stay forever.
func TestCanceledLoginKeepsThePreviousSignIn(t *testing.T) { //nolint:paralleltest // Not parallel: replaces the process-wide keyring.
	signin.MockKeychain(t)
	f := newFixture(t)
	delete(f.env, signin.EnvLoginStore)
	f.login(t)
	before := f.file(t)
	lock := filepath.Join(f.dir, credstore.RefreshLockFileName)
	if err := os.Remove(lock); err != nil {
		t.Fatal(err)
	}
	ctx := canceledAt{t.Context(), lock}
	if _, err := f.client().Login(ctx, func(string, string) error { return nil }, time.Millisecond); !errors.Is(err, context.Canceled) {
		t.Fatalf("error %v, want canceled", err)
	}
	if f.file(t) != before {
		t.Fatal("a canceled login replaced the stored sign-in")
	}
}

// The keychain can wait for a person who then interrupts the login. Its new
// entry must go away, also when the keychain stores it after the login ended.
func TestLoginCanceledInTheKeychainKeepsThePreviousSignIn(t *testing.T) { //nolint:paralleltest // Not parallel: replaces the process-wide keyring.
	for _, late := range []bool{false, true} {
		t.Run(fmt.Sprintf("late=%v", late), func(t *testing.T) {
			signin.MockKeychain(t)
			f := newFixture(t)
			delete(f.env, signin.EnvLoginStore)
			f.login(t)
			before := f.file(t)

			ctx, cancel := context.WithCancel(t.Context())
			entry, deleted, release := "", make(chan string, 1), make(chan struct{})
			signin.OnKeychainSet(t, func(name string) {
				entry = name
				cancel()
				<-release
			})
			signin.OnKeychainDeleted(t, func(name string) { deleted <- name })
			if late {
				signin.SetKeychainCancelWait(t, time.Millisecond)
			} else {
				close(release)
			}
			s, err := f.client().Login(ctx, func(string, string) error { return nil }, time.Millisecond)
			if late {
				close(release)
			}
			if !errors.Is(err, context.Canceled) {
				t.Fatalf("session %+v, error %v, want canceled", s, err)
			}
			select {
			case name := <-deleted:
				if name != entry {
					t.Fatalf("deleted the entry %q, want the new one %q", name, entry)
				}
			case <-time.After(10 * time.Second):
				t.Fatal("the new keychain entry stays")
			}
			if _, err := signin.KeychainGet("delino", entry); !errors.Is(err, keyring.ErrNotFound) {
				t.Fatalf("read the new keychain entry: %v", err)
			}
			if f.file(t) != before {
				t.Fatal("a canceled login replaced the stored sign-in")
			}
			var stored struct {
				Entry string `json:"keychain_entry"`
			}
			if err := json.Unmarshal([]byte(before), &stored); err != nil {
				t.Fatal(err)
			}
			if token, err := signin.KeychainGet("delino", stored.Entry); err != nil || token == "" {
				t.Fatalf("read the previous keychain entry: %v", err)
			}
			if f.logto.Revoked() {
				t.Fatal("a canceled login revoked a grant that the previous sign-in can share")
			}
		})
	}
}

// A refresh spent the previous token, so an interrupt during the keychain call
// must not stop the write of the new one.
func TestRefreshCanceledInTheKeychainStoresTheRotatedToken(t *testing.T) { //nolint:paralleltest // Not parallel: replaces the process-wide keyring.
	signin.MockKeychain(t)
	f := newFixture(t)
	delete(f.env, signin.EnvLoginStore)
	f.login(t)
	ctx, cancel := context.WithCancel(t.Context())
	signin.OnKeychainSet(t, func(string) { cancel() })
	c := f.client()
	src, err := c.Source(t.Context(), signin.OwnSand)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := src.Token(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("error %v, want canceled", err)
	}
	if !c.Drain(10 * time.Second) {
		t.Fatal("the token request did not finish")
	}
	signin.WaitForTokenRequests(c)
	signin.WaitForBackgroundCleanup()
	f.token(t, signin.OwnSand)
	f.token(t, signin.SandRun)
	signin.WaitForBackgroundCleanup()
	if f.logto.Revoked() || f.logto.Refreshes(signin.OwnSand.Resource) != 1 {
		t.Fatal("the rotated refresh token or the access token was lost")
	}
}

func TestCanceledLogoutKeepsTheSignInUntilTheDeletion(t *testing.T) { //nolint:paralleltest // Not parallel: replaces the process-wide keyring.
	signin.MockKeychain(t)
	f := newFixture(t)
	delete(f.env, signin.EnvLoginStore)
	f.login(t)
	ctx, cancel := context.WithCancel(t.Context())
	signin.OnKeychainGet(t, cancel)
	if _, err := f.client().Logout(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("error %v, want canceled", err)
	}
	if revoked, err := f.client().Logout(t.Context()); err != nil || !revoked || !f.logto.Revoked() {
		t.Fatalf("the next logout: revoked %v, %v", revoked, err)
	}
}

func TestLoginFallsBackToTheFile(t *testing.T) { //nolint:paralleltest // Not parallel: replaces the process-wide keyring.
	keyring.MockInitWithError(errors.New("no keychain"))
	t.Cleanup(keyring.MockInit)
	f := newFixture(t)
	delete(f.env, signin.EnvLoginStore)
	if s := f.login(t); s.Storage != signin.File {
		t.Fatalf("storage %q", s.Storage)
	}
	f.token(t, signin.OwnSand)
	f.env[signin.EnvLoginStore] = "somewhere"
	if _, err := f.client().Login(t.Context(), func(string, string) error { return nil }, time.Millisecond); err == nil || !strings.Contains(err.Error(), signin.EnvLoginStore) {
		t.Fatalf("unknown storage: %v", err)
	}
}

func TestLogsHoldNoSecret(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.login(t)
	var log bytes.Buffer
	c := signin.New(signin.Options{
		LookupEnv: func(k string) (string, bool) { v, ok := f.env[k]; return v, ok },
		Logger:    slog.New(slog.NewTextHandler(&log, &slog.HandlerOptions{Level: slog.LevelDebug})),
	})
	src, err := c.Source(t.Context(), signin.OwnSand)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := src.Token(t.Context()); err != nil {
		t.Fatal(err)
	}
	if s := log.String(); !strings.Contains(s, "refreshed") || strings.Contains(s, "refresh-") || strings.Contains(s, "access-") {
		t.Fatalf("log %q", s)
	}
}

func TestTwoServiceLoginStillWorks(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	signintest.Store(t, f.dir, f.logto.URL, "session", "refresh", []string{signin.OwnSand.Resource, signin.SandRun.Resource}, map[string]string{signin.OwnSand.Resource: "own", signin.SandRun.Resource: "run"})
	for _, svc := range []signin.Service{signin.SandCrew, signin.SandFlow} {
		if _, err := f.client().Source(t.Context(), svc); err == nil || !strings.Contains(err.Error(), "does not cover "+svc.Name) || !strings.Contains(err.Error(), "delino login") {
			t.Fatalf("%s: %v", svc.Name, err)
		}
	}
	if f.token(t, signin.OwnSand) != "own" || f.token(t, signin.SandRun) != "run" {
		t.Fatal("legacy credentials lost")
	}
}
