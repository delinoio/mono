// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/delinoio/mono/cmds/delino-gateway/internal/login"
	"github.com/zalando/go-keyring"
)

// Tests must never read or change the logins of the developer.
func TestMain(m *testing.M) {
	if runOther() {
		return
	}
	if os.Getenv("DELINO_GATEWAY_CLI_TEST_CHILD") == "1" {
		// TestCLIProcess supplies a complete environment to this process.
		os.Exit(m.Run())
	}
	dir, err := os.MkdirTemp("", "delino-gateway-config-")
	if err != nil {
		panic(err)
	}
	// os.UserConfigDir on macOS reads HOME.
	for _, name := range []string{"XDG_CONFIG_HOME", "AppData", "HOME"} {
		os.Setenv(name, dir)
	}
	for _, name := range []string{"DELINO_GATEWAY_TOKEN", "DELINO_GATEWAY_CLOUD_TOKEN", "DELINO_GATEWAY_URL", "DELINO_GATEWAY_WORKSPACE", "DELINO_GATEWAY_PASSWORD"} {
		os.Unsetenv(name)
	}
	keyring.MockInit()
	code := m.Run()
	os.RemoveAll(dir)
	os.Exit(code)
}

type savedServer struct {
	*httptest.Server
	t       *testing.T
	tokens  map[string]string // token to actor
	denied  map[string]bool
	revoked atomic.Int32
}

func newSavedServer(t *testing.T) *savedServer {
	t.Helper()
	dir := t.TempDir()
	for _, name := range []string{"XDG_CONFIG_HOME", "AppData", "HOME"} {
		t.Setenv(name, dir)
	}
	keyring.MockInit()
	s := &savedServer{t: t, tokens: map[string]string{}, denied: map[string]bool{}}
	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != executePath {
			t.Errorf("unexpected path %s", r.URL.Path)
		}
		var msg struct{ Action, Workspace, InputJSON string }
		if err := json.NewDecoder(r.Body).Decode(&msg); err != nil {
			t.Error(err)
		}
		reply := func(result string) {
			json.NewEncoder(w).Encode(map[string]string{"resultJson": result, "requestId": "req"})
		}
		fail := func(status int, code string) {
			w.WriteHeader(status)
			fmt.Fprintf(w, `{"code":%q}`, code)
		}
		if msg.Action == "login" {
			if !strings.Contains(msg.InputJSON, "private-password") {
				fail(http.StatusUnauthorized, "unauthenticated")
				return
			}
			s.tokens["dgs_private-session"] = "user"
			reply(`{"Actor":"user","ID":"session-id","Workspace":"ws-1","Token":"dgs_private-session","Expires":"` + time.Now().Add(time.Hour).Format(time.RFC3339) + `"}`)
			return
		}
		token := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		actor := s.tokens[token]
		switch {
		case actor == "":
			fail(http.StatusUnauthorized, "unauthenticated")
		case s.denied[token]:
			fail(http.StatusForbidden, "permission_denied")
		case msg.Action == "identity.list":
			reply(`{"Actor":"` + actor + `","Users":[{"ID":"user","Email":"me@example.org"}],"Services":[{"ID":"service","Name":"agent","ExpiresAt":"2099-01-01T00:00:00Z"}],"Workspaces":[{"ID":"ws-1"},{"ID":"ws-2"}]}`)
		case msg.Action == "session.revoke":
			if msg.InputJSON != `{"ID":"session-id"}` {
				t.Errorf("unexpected revocation %s", msg.InputJSON)
			}
			delete(s.tokens, token)
			s.revoked.Add(1)
			reply("{}")
		default:
			reply(`{"Workspace":"` + msg.Workspace + `"}`)
		}
	}))
	t.Cleanup(s.Close)
	return s
}

// invoke captures the result and the notices, and checks both for a secret.
func invoke(t *testing.T, input string, args ...string) (string, string, error) {
	t.Helper()
	o, err := parse(args)
	if err != nil {
		return "", "", err
	}
	var out, notice bytes.Buffer
	switch {
	case o.args[0] == "cloud":
		err = o.cloud(t.Context(), strings.NewReader(input), &out, &notice)
	case o.args[0] == "login" && (o.save || o.token):
		err = o.saveLogin(t.Context(), strings.NewReader(input), &out, &notice)
	case o.args[0] == "logout":
		err = o.logout(t.Context(), &out, &notice)
	default:
		err = run(t.Context(), o, strings.NewReader(input), &out, nil)
	}
	if text := out.String() + notice.String() + fmt.Sprint(err); strings.Contains(text, "private-") || strings.Contains(text, "dgsa_private") {
		t.Fatalf("%v disclosed a secret: %s", args, text)
	}
	return out.String(), notice.String(), err
}

func decodeAccount(t *testing.T, raw string) account {
	t.Helper()
	var a account
	if err := json.Unmarshal([]byte(raw), &a); err != nil {
		t.Fatalf("%q: %v", raw, err)
	}
	return a
}

func TestSavedSession(t *testing.T) {
	s := newSavedServer(t)
	out, notice, err := invoke(t, "private-password\n", "login", "me@example.org", "--save", "--url", s.URL, "--json")
	a := decodeAccount(t, out)
	if err != nil || a.Server != s.URL || a.Account != "me@example.org" || a.Workspace != "ws-1" || a.Storage != login.Keychain || a.ExpiresAt.IsZero() || !strings.Contains(notice, "keychain") {
		t.Fatalf("login gave %s %s %v", out, notice, err)
	}
	// The saved server and workspace are the defaults of later commands.
	if out, _, err := invoke(t, "", "rpc", "policy.get", "--json"); err != nil || out != "{\"Workspace\":\"ws-1\"}\n" {
		t.Fatalf("rpc gave %s %v", out, err)
	}
	if out, _, err := invoke(t, "", "rpc", "policy.get", "--json", "--workspace", "ws-2"); err != nil || out != "{\"Workspace\":\"ws-2\"}\n" {
		t.Fatalf("rpc gave %s %v", out, err)
	}
	out, _, err = invoke(t, "", "whoami", "--json")
	if a := decodeAccount(t, out); err != nil || a.Source != login.Saved || a.Account != "me@example.org" || a.Workspace != "ws-1" || a.ExpiresAt.IsZero() {
		t.Fatalf("whoami gave %s %v", out, err)
	}
	if _, _, err := invoke(t, "", "cloud", "rpc", "usage.get", "--url", s.URL); err == nil {
		t.Fatal("Cloud used an installation login")
	}
	out, notice, err = invoke(t, "", "logout", "--json")
	if err != nil || !strings.Contains(out, `"Revoked":true`) || notice != "" || s.revoked.Load() != 1 {
		t.Fatalf("logout gave %s %s %v", out, notice, err)
	}
	if _, _, err := invoke(t, "", "logout"); err == nil {
		t.Fatal("signed out twice")
	}
	if _, _, err := invoke(t, "", "whoami", "--url", s.URL); err == nil || !strings.Contains(err.Error(), "not signed in") {
		t.Fatalf("whoami after logout: %v", err)
	}
}

func TestSavedLoginFailures(t *testing.T) {
	s := newSavedServer(t)
	if _, _, err := invoke(t, "wrong\n", "login", "me@example.org", "--save", "--url", s.URL); err == nil {
		t.Fatal("saved a rejected login")
	}
	// The new session must not stay open when it cannot be saved.
	if _, _, err := invoke(t, "private-password\n", "login", "me@example.org", "--save", "--url", s.URL, "--workspace", "missing"); err == nil || !strings.Contains(err.Error(), "nothing was saved") || s.revoked.Load() != 1 {
		t.Fatalf("invisible workspace: %v", err)
	}
	for _, args := range [][]string{
		{"rpc", "policy.get", "--save"}, {"whoami", "--token"}, {"login", "--save"}, {"login", "--token"}, {"login", "me@example.org", "--token"},
		{"login", "dgsa_private", "--token", "--save"}, {"cloud", "list", "--save"}, {"cloud", "login", "dgsa_private", "--token", "--save"}, {"cloud", "login", "--token"}, {"whoami", "extra"},
	} {
		if _, _, err := invoke(t, "dgsa_x", append(args, "--url", s.URL)...); err == nil {
			t.Errorf("accepted %v", args)
		}
	}
	if _, _, err := invoke(t, "", "whoami", "--url", s.URL); err == nil {
		t.Fatal("a failed login was saved")
	}
	if out, _, err := invoke(t, "", "login", "me@example.org", "--save", "--help"); err != nil || out != help {
		t.Fatal("help did not replace the command")
	}
}

func TestSavedServiceToken(t *testing.T) {
	s := newSavedServer(t)
	s.tokens["dgsa_private-view"], s.tokens["dgsa_private-use"] = "service", "service"
	s.denied["dgsa_private-use"] = true
	for _, input := range []string{"", "dgs_private-session", "dgsa_private a", "dgsa_private-view\ndgsa_private-view", "dgsa_private-unknown", "dgsa_private" + strings.Repeat("x", 1024)} {
		if _, _, err := invoke(t, input, "login", "--token", "--save", "--url", s.URL); err == nil {
			t.Errorf("saved %q", input)
		}
	}
	out, _, err := invoke(t, "dgsa_private-view\n", "login", "--token", "--save", "--url", s.URL, "--workspace", "ws-2", "--json")
	if a := decodeAccount(t, out); err != nil || a.Account != "agent" || a.Workspace != "ws-2" || a.ExpiresAt.Year() != 2099 {
		t.Fatalf("login gave %s %v", out, err)
	}
	// A service without the view permission cannot name itself.
	out, _, err = invoke(t, "dgsa_private-use\n", "login", "--token", "--save", "--url", s.URL, "--workspace", "ws-2", "--json")
	if a := decodeAccount(t, out); err != nil || a.Workspace != "ws-2" {
		t.Fatalf("login gave %s %v", out, err)
	}
	if out, _, err := invoke(t, "", "whoami", "--json"); err != nil || decodeAccount(t, out).Workspace != "ws-2" {
		t.Fatalf("whoami gave %s %v", out, err)
	}
	out, notice, err := invoke(t, "", "logout", "--json")
	if err != nil || !strings.Contains(out, `"Revoked":false`) || !strings.Contains(notice, "service.revoke") || s.revoked.Load() != 0 {
		t.Fatalf("logout gave %s %s %v", out, notice, err)
	}
}

func TestLogoutWarnsWhenAbandonedKeychainCleanupFails(t *testing.T) {
	const child = "DELINO_GATEWAY_LOGOUT_CLEANUP_TEST_CHILD"
	if os.Getenv(child) != "1" {
		cmd := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestLogoutWarnsWhenAbandonedKeychainCleanupFails$")
		cmd.Env = append(os.Environ(), child+"=1")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("logout subprocess: %v\n%s", err, out)
		}
		return
	}
	for _, state := range []string{"unavailable", "entry not found"} {
		t.Run(state, func(t *testing.T) {
			s := newSavedServer(t)
			s.tokens["dgsa_private-fixture"] = "service"
			keyring.MockInitWithError(errors.New("private-keychain-error"))
			out, notice, err := invoke(t, "dgsa_private-fixture\n", "login", "--token", "--save", "--url", s.URL, "--json")
			if err != nil || decodeAccount(t, out).Storage != login.File || !strings.Contains(notice, "Saved the login without encryption") {
				t.Fatalf("file fallback gave %s %s %v", out, notice, err)
			}
			if state == "entry not found" {
				keyring.MockInit()
			}
			out, notice, err = invoke(t, "", "logout", "--json")
			if err != nil || !strings.Contains(out, `"Revoked":false`) || !strings.Contains(notice, "could not confirm that every previous write was deleted from the OS keychain") {
				t.Fatalf("logout gave %s %s %v", out, notice, err)
			}
			if _, _, err := invoke(t, "", "logout"); err == nil {
				t.Fatal("the saved login survived logout")
			}
		})
	}
}

func TestLogoutWithURLCleansUpPendingOnlyKeychainWrite(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{"XDG_CONFIG_HOME", "AppData", "HOME"} {
		t.Setenv(name, dir)
	}
	keyring.MockInit()
	var requests atomic.Int32
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		requests.Add(1)
		w.WriteHeader(http.StatusBadRequest)
	}))
	t.Cleanup(s.Close)
	store, err := login.Open()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(store.Path()), 0o700); err != nil {
		t.Fatal(err)
	}
	installationKey := "installation|" + s.URL + "|"
	cloudKey := "cloud|" + s.URL + "|" + login.CloudResource
	// A failed first save leaves the pending generation without a login record.
	const generation = "dummy-generation"
	index := fmt.Sprintf(`{"Version":1,"Logins":{},"PendingKeychainWrites":{%q:[%q],%q:[%q]}}`, installationKey, generation, cloudKey, generation)
	if err := os.WriteFile(store.Path(), []byte(index), 0o600); err != nil {
		t.Fatal(err)
	}
	account := installationKey + "|" + generation
	if err := keyring.Set("delino-gateway", account, `{"Token":"dgsa_private-pending"}`); err != nil {
		t.Fatal(err)
	}
	if _, _, err := invoke(t, "", "logout"); !errors.Is(err, login.ErrNotSaved) {
		t.Fatalf("logout without a default login: %v", err)
	}
	if _, notice, err := invoke(t, "", "logout", "--url", s.URL, "--json"); err != nil || notice != "" {
		t.Fatalf("logout with a pending write gave %q, %v", notice, err)
	}
	if _, err := keyring.Get("delino-gateway", account); !errors.Is(err, keyring.ErrNotFound) {
		t.Fatalf("keychain kept the pending installation write: %v", err)
	}
	if _, _, err := invoke(t, "", "logout", "--url", s.URL); !errors.Is(err, login.ErrNotSaved) {
		t.Fatalf("logout after cleanup: %v", err)
	}
	// The Cloud write for the same URL remains separate. Its entry has yet to appear.
	if _, notice, err := invoke(t, "", "cloud", "logout", "--url", s.URL); err != nil || !strings.Contains(notice, "could not confirm that every previous write was deleted") {
		t.Fatalf("cloud logout with an unconfirmed write gave %q, %v", notice, err)
	}
	if requests.Load() != 0 {
		t.Fatal("logout contacted the server for a pending-only write")
	}
}

func TestSavedCloudServiceToken(t *testing.T) {
	s := newSavedServer(t)
	s.tokens["dgsa_private-agent"] = "service"
	if _, _, err := invoke(t, "dgsa_private-unknown", "cloud", "login", "--token", "--save", "--url", s.URL); err == nil {
		t.Fatal("saved a rejected token")
	}
	out, _, err := invoke(t, "dgsa_private-agent\n", "cloud", "login", "--token", "--save", "--url", s.URL, "--json")
	if a := decodeAccount(t, out); err != nil || a.Account != "agent" || a.Workspace != "ws-1" || a.ExpiresAt.Year() != 2099 || a.Renews {
		t.Fatalf("login gave %s %v", out, err)
	}
	if out, _, err := invoke(t, "", "cloud", "rpc", "status.get", "--url", s.URL, "--json"); err != nil || out != "{\"Workspace\":\"ws-1\"}\n" {
		t.Fatalf("rpc gave %s %v", out, err)
	}
	if out, _, err := invoke(t, "", "cloud", "whoami", "--url", s.URL, "--json"); err != nil || decodeAccount(t, out).Source != login.Saved {
		t.Fatalf("whoami gave %s %v", out, err)
	}
	out, notice, err := invoke(t, "", "cloud", "logout", "--url", s.URL, "--json")
	if err != nil || !strings.Contains(out, `"Revoked":false`) || !strings.Contains(notice, "service.revoke") {
		t.Fatalf("logout gave %s %s %v", out, notice, err)
	}
}

func TestEnvironmentWinsOverSavedLogin(t *testing.T) {
	s := newSavedServer(t)
	s.tokens["env-token"] = "service"
	t.Setenv(login.StorageVariable, "file")
	t.Setenv("DELINO_GATEWAY_URL", s.URL)
	out, notice, err := invoke(t, "private-password\n", "login", "me@example.org", "--save")
	if err != nil || !strings.Contains(notice, "without encryption") || !strings.Contains(out, "file") {
		t.Fatalf("login gave %s %s %v", out, notice, err)
	}
	t.Setenv("DELINO_GATEWAY_TOKEN", "env-token")
	out, _, err = invoke(t, "", "whoami", "--json")
	if a := decodeAccount(t, out); err != nil || a.Source != login.Environment || a.Account != "agent" {
		t.Fatalf("whoami gave %s %v", out, err)
	}
	if out, _, err := invoke(t, "", "rpc", "policy.get", "--json"); err != nil || out != "{\"Workspace\":\"\"}\n" {
		t.Fatalf("a saved workspace reached an environment token: %s %v", out, err)
	}
}

func TestSavedCloudLogin(t *testing.T) {
	s := newSavedServer(t)
	s.tokens["access-1"], s.tokens["access-2"] = "user", "user"
	var authorizations, refreshes, revocations atomic.Int32
	issuer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/oidc/device/auth":
			authorizations.Add(1)
			io.WriteString(w, `{"device_code":"private-device","user_code":"ABCD","verification_uri":"https://example.test/device","expires_in":30}`)
		case r.URL.Path == "/oidc/token/revocation":
			if r.FormValue("token") != "private-refresh-2" {
				t.Error("revoked a spent refresh token")
			}
			revocations.Add(1)
		case r.FormValue("grant_type") == "refresh_token":
			n := refreshes.Add(1)
			if r.FormValue("refresh_token") != fmt.Sprintf("private-refresh-%d", n-1) {
				t.Error("sent a spent refresh token")
			}
			// The first token is due for renewal at once.
			fmt.Fprintf(w, `{"access_token":"access-%d","refresh_token":"private-refresh-%d","expires_in":%d}`, n, n, 30+3600*(n-1))
		default:
			io.WriteString(w, `{"refresh_token":"private-refresh-0"}`)
		}
	}))
	defer issuer.Close()
	t.Setenv("DELINO_GATEWAY_LOGTO_APP_ID", "native")
	cloudPollInterval = time.Millisecond
	t.Cleanup(func() { cloudPollInterval = 0 })
	t.Setenv("DELINO_GATEWAY_LOGTO_ENDPOINT", strings.Replace(issuer.URL, "127.0.0.1", "localhost", 1))
	if _, _, err := invoke(t, "", "cloud", "login", "--save", "--url", s.URL); err == nil || !strings.Contains(err.Error(), "loopback IP address") || authorizations.Load() != 0 {
		t.Fatalf("login should reject the Logto endpoint before starting authorization: %v", err)
	}
	t.Setenv("DELINO_GATEWAY_LOGTO_ENDPOINT", issuer.URL)
	out, notice, err := invoke(t, "", "cloud", "login", "--save", "--url", s.URL, "--json")
	if a := decodeAccount(t, out); err != nil || a.Workspace != "ws-1" || !a.Renews || !strings.Contains(notice, "ABCD") || strings.Contains(out+notice, "access-1") {
		t.Fatalf("login gave %s %s %v", out, notice, err)
	}
	// Later commands do not need the sign-in settings.
	t.Setenv("DELINO_GATEWAY_LOGTO_ENDPOINT", "")
	t.Setenv("DELINO_GATEWAY_LOGTO_APP_ID", "")
	for range 2 {
		if out, _, err := invoke(t, "", "cloud", "rpc", "usage.get", "--url", s.URL, "--json"); err != nil || out != "{\"Workspace\":\"ws-1\"}\n" {
			t.Fatalf("rpc gave %s %v", out, err)
		}
	}
	if refreshes.Load() != 2 {
		t.Fatalf("%d refreshes", refreshes.Load())
	}
	if _, _, err := invoke(t, "", "cloud", "whoami"); err == nil {
		t.Fatal("the production server received a login of another server")
	}
	if out, _, err := invoke(t, "", "cloud", "whoami", "--url", s.URL, "--json"); err != nil || !decodeAccount(t, out).Renews {
		t.Fatalf("whoami gave %s %v", out, err)
	}
	if out, _, err := invoke(t, "", "cloud", "logout", "--url", s.URL, "--json"); err != nil || !strings.Contains(out, `"Revoked":true`) || revocations.Load() != 1 {
		t.Fatalf("logout gave %s %v", out, err)
	}
}
