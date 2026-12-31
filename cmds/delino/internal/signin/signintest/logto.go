// SPDX-License-Identifier: Apache-2.0

// Package signintest provides a fake Logto tenant and a stored sign-in for
// tests of the delino command.
package signintest

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/delinoio/mono/cmds/delino/internal/signin"
	"github.com/delinoio/mono/cmds/internal/credstore"
)

// AppID is the application that the fake tenant accepts.
const AppID = "delino-cli"

// UserID is the user who signs in.
const UserID = "user-1"

// Logto is a tenant that follows the token rules of Logto: it rotates the
// refresh token on every use, revokes the sign-in when a spent one returns and
// issues an access token only for a resource of the device authorization.
type Logto struct {
	URL string

	mu sync.Mutex
	// Pending is the number of polls that find the authorization pending.
	pending   int
	resources []string
	scope     string
	current   string
	revoked   bool
	noRevoke  bool
	onRevoke  func()
	issued    int
	hold      func(resource string)
	refreshes map[string]int
	lifetime  int
	access    string
	// keepRefresh makes refresh responses keep the current refresh token and
	// omit its replacement, as a tenant may do.
	keepRefresh bool
}

// NewLogto starts a tenant.
func NewLogto(t testing.TB) *Logto {
	l := &Logto{refreshes: map[string]int{}, lifetime: 3600}
	srv := httptest.NewServer(http.HandlerFunc(l.serve))
	t.Cleanup(srv.Close)
	l.URL = srv.URL
	return l
}

// SetPending makes the next n polls report a pending authorization.
func (l *Logto) SetPending(n int) { l.mu.Lock(); defer l.mu.Unlock(); l.pending = n }

// SetLifetime sets expires_in of later access tokens.
func (l *Logto) SetLifetime(seconds int) { l.mu.Lock(); defer l.mu.Unlock(); l.lifetime = seconds }

// SetAccessToken makes the tenant issue token in place of a numbered one.
func (l *Logto) SetAccessToken(token string) { l.mu.Lock(); defer l.mu.Unlock(); l.access = token }

// SetKeepRefreshToken makes refresh responses omit a replacement refresh token,
// so the caller keeps the current one.
func (l *Logto) SetKeepRefreshToken(keep bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.keepRefresh = keep
}

// Hold runs f in every refresh request, after the tenant spent the token and
// before it answers.
func (l *Logto) Hold(f func(resource string)) { l.mu.Lock(); defer l.mu.Unlock(); l.hold = f }

// Refreshes returns the number of refresh requests for resource.
func (l *Logto) Refreshes(resource string) int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.refreshes[resource]
}

// Revoked reports whether the sign-in was revoked.
func (l *Logto) Revoked() bool { l.mu.Lock(); defer l.mu.Unlock(); return l.revoked }

// FailRevocation makes later revocation requests fail.
func (l *Logto) FailRevocation(fail bool) { l.mu.Lock(); defer l.mu.Unlock(); l.noRevoke = fail }

// OnRevocation runs f in every revocation request before the tenant answers.
func (l *Logto) OnRevocation(f func()) { l.mu.Lock(); defer l.mu.Unlock(); l.onRevoke = f }

// Requested returns the resources and the scope of the last device
// authorization.
func (l *Logto) Requested() ([]string, string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return slices.Clone(l.resources), l.scope
}

// Env returns the variables that select the tenant and a credential file in
// dir.
func (l *Logto) Env(dir string) map[string]string {
	return map[string]string{
		signin.EnvConfigDir: dir, signin.EnvLogtoEndpoint: l.URL, signin.EnvLogtoAppID: AppID,
		signin.EnvLoginStore: string(signin.File),
	}
}

// SignIn stores a sign-in for every service in dir. accessTokens maps a
// resource to a token that is valid for one hour.
func (l *Logto) SignIn(t testing.TB, dir string, accessTokens map[string]string) {
	t.Helper()
	l.mu.Lock()
	l.resources = nil
	for _, s := range signin.Services {
		l.resources = append(l.resources, s.Resource)
	}
	l.issued++
	l.current, l.revoked = fmt.Sprintf("refresh-%d", l.issued), false
	refresh, resources, session := l.current, l.resources, fmt.Sprintf("session-%d", l.issued)
	l.mu.Unlock()
	Store(t, dir, l.URL, session, refresh, resources, accessTokens)
}

// Store writes a sign-in to dir without a tenant.
func Store(t testing.TB, dir, endpoint, session, refresh string, resources []string, accessTokens map[string]string) {
	t.Helper()
	type token struct {
		Token  string    `json:"token"`
		Expiry time.Time `json:"expiry"`
	}
	tokens := map[string]token{}
	for resource, value := range accessTokens {
		tokens[resource] = token{value, time.Now().Add(time.Hour)}
	}
	b, err := json.Marshal(map[string]any{
		"version": 1, "session_id": session, "logto_endpoint": endpoint, "app_id": AppID, "user_id": UserID,
		"resources": resources, "refresh_token": refresh, "access_tokens": tokens,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := (credstore.Store{Dir: dir}).Save(b); err != nil {
		t.Fatal(err)
	}
}

func (l *Logto) serve(w http.ResponseWriter, r *http.Request) {
	_ = r.ParseForm()
	w.Header().Set("Content-Type", "application/json")
	fail := func(code string) {
		w.WriteHeader(http.StatusBadRequest)
		fmt.Fprintf(w, `{"error":%q}`, code)
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if r.Form.Get("client_id") != AppID {
		fail("invalid_client")
		return
	}
	switch {
	case r.URL.Path == "/oidc/device/auth":
		l.resources, l.scope = r.Form["resource"], r.Form.Get("scope")
		fmt.Fprint(w, `{"device_code":"dev-secret","user_code":"ABCD-EFGH","verification_uri":"https://login.example/device","expires_in":60,"interval":0}`)
	case r.URL.Path == "/oidc/token/revocation":
		if l.onRevoke != nil {
			l.onRevoke()
		}
		if l.noRevoke {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		if r.Form.Get("token") == l.current {
			l.revoked = true
		}
	case r.Form.Get("grant_type") == "urn:ietf:params:oauth:grant-type:device_code":
		if l.pending > 0 {
			l.pending--
			fail("authorization_pending")
			return
		}
		l.issued++
		l.current, l.revoked = fmt.Sprintf("refresh-%d", l.issued), false
		claims := base64.RawURLEncoding.EncodeToString([]byte(`{"sub":"` + UserID + `"}`))
		fmt.Fprintf(w, `{"access_token":"opaque","refresh_token":%q,"id_token":"e30.%s.sig","expires_in":3600}`, l.current, claims)
	case r.Form.Get("grant_type") == "refresh_token":
		resource := r.Form.Get("resource")
		l.refreshes[resource]++
		if l.revoked || r.Form.Get("refresh_token") != l.current {
			l.revoked = true
			fail("invalid_grant")
			return
		}
		if !slices.Contains(l.resources, resource) {
			fail("invalid_target")
			return
		}
		l.issued++
		replacement := ""
		if !l.keepRefresh {
			l.current = fmt.Sprintf("refresh-%d", l.issued)
			replacement = l.current
		}
		access := l.access
		if access == "" {
			access = fmt.Sprintf("access-%d", l.issued)
		}
		answer := fmt.Sprintf(`{"access_token":%q,"refresh_token":%q,"expires_in":%d}`, access, replacement, l.lifetime)
		if hold := l.hold; hold != nil {
			l.mu.Unlock()
			hold(resource)
			l.mu.Lock()
		}
		fmt.Fprint(w, answer)
	default:
		w.WriteHeader(http.StatusNotFound)
	}
}
