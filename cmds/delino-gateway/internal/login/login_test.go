// SPDX-License-Identifier: Apache-2.0

package login

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"runtime"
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
	if _, err := keyring.Get(program, old); !errors.Is(err, keyring.ErrNotFound) {
		t.Fatal("the keychain kept a replaced login")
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

func TestStuckKeychain(t *testing.T) {
	setup(t, "")
	old := keychainWait
	keychainWait = 10 * time.Millisecond
	t.Cleanup(func() { keychainWait = old })
	block := make(chan struct{})
	t.Cleanup(func() { close(block) })
	if _, err := withKeychain(func() (string, error) { <-block; return "late", nil }); !errors.Is(err, errKeychainBusy) {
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
	save(t, s, l, secret)
	for range 2 {
		c := resolve(t, Request{Kind: Cloud})
		if c.Token != "access-1" || !c.Renews || c.Workspace != "ws" || time.Until(c.ExpiresAt) < time.Minute {
			t.Fatalf("refresh gave %+v", c)
		}
	}
	if err := RevokeCloud(t.Context(), l, Secret{RefreshToken: "refresh-1"}); err != nil || !f.revoked {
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
