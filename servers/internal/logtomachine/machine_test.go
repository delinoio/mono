// SPDX-License-Identifier: FSL-1.1-ALv2

package logtomachine

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

const (
	fixtureID       = "fixture-client-id"
	fixtureSecret   = "fixture-client-secret"
	fixtureResource = "https://fixture-resource.example"
	fixtureScope    = "fixture:scope"
	fixtureToken    = "fixture-access-token"
	fixtureGrant    = `{"access_token":"fixture-access-token","expires_in":120,"token_type":"Bearer"}`
)

type tokenFailureLog struct {
	Message  string `json:"msg"`
	Level    string `json:"level"`
	Resource string `json:"resource"`
	Scope    string `json:"scope"`
	Kind     string `json:"kind"`
	Status   *int   `json:"status"`
}

func captureTokenLogs(t *testing.T) *bytes.Buffer {
	t.Helper()
	logs := new(bytes.Buffer)
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(logs, nil)))
	t.Cleanup(func() { slog.SetDefault(previous) })
	return logs
}

func assertTokenFailureLog(t *testing.T, logs *bytes.Buffer, kind string, status int, endpoint string) {
	t.Helper()
	for _, forbidden := range []string{endpoint, fixtureID, fixtureSecret, fixtureToken} {
		if strings.Contains(logs.String(), forbidden) {
			t.Fatalf("log contains sensitive fixture data: %s", logs)
		}
	}
	var got tokenFailureLog
	if err := json.Unmarshal(logs.Bytes(), &got); err != nil {
		t.Fatalf("want exactly one JSON record: %v, got %q", err, logs)
	}
	if got.Message != "logto_machine_token_failed" || got.Level != "WARN" ||
		got.Resource != fixtureResource || got.Scope != fixtureScope || got.Kind != kind {
		t.Fatalf("unexpected failure log: %+v", got)
	}
	if status == 0 && got.Status != nil || status != 0 && (got.Status == nil || *got.Status != status) {
		t.Fatalf("want status %d (zero means absent), got %s", status, logs)
	}
}

type tokenTransport func(*http.Request) (*http.Response, error)

func (f tokenTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

func TestTokenFailureLogs(t *testing.T) { //nolint:paralleltest // Not parallel: replaces the default logger.
	for _, tc := range []struct {
		name         string
		kind         string
		status       int
		body         string
		transportErr error
		badEndpoint  bool
	}{
		{name: "invalid request", kind: "request", badEndpoint: true},
		{name: "request timeout", kind: "timeout", transportErr: context.DeadlineExceeded},
		{name: "transport error", kind: "transport", transportErr: errors.New(fixtureSecret)},
		{name: "rejected", kind: "status", status: 401, body: `{"error":"invalid_client","error_description":"fixture-client-secret"}`},
		{name: "malformed JSON", kind: "decode", body: fixtureToken},
		{name: "invalid grant", kind: "invalid_grant", body: `{"access_token":"fixture-access-token","expires_in":0,"token_type":"Bearer"}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			logs := captureTokenLogs(t)
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				if tc.status != 0 {
					w.WriteHeader(tc.status)
				}
				_, _ = io.WriteString(w, tc.body)
			}))
			t.Cleanup(srv.Close)
			endpoint := srv.URL + "/fixture-token-endpoint"
			if tc.badEndpoint {
				endpoint += "/%"
			}
			m := New(endpoint, fixtureID, fixtureSecret, fixtureResource, fixtureScope)
			if tc.transportErr != nil {
				m.client.Transport = tokenTransport(func(*http.Request) (*http.Response, error) {
					return nil, tc.transportErr
				})
			}
			if token, err := m.Token(t.Context()); token != "" || err == nil || err.Error() != "Logto client credentials grant failed" {
				t.Fatalf("expected sanitized failure, got token %q and error %v", token, err)
			}
			assertTokenFailureLog(t, logs, tc.kind, tc.status, srv.URL)
		})
	}
}

func TestShortTokenResponseBody(t *testing.T) { //nolint:paralleltest // Not parallel: replaces the default logger.
	for _, tc := range []struct {
		kind          string
		missingLength int
	}{
		{kind: "decode"},
		{kind: "transport", missingLength: 20},
	} {
		t.Run(tc.kind, func(t *testing.T) {
			logs := captureTokenLogs(t)
			const partialJSON = `{"access_token":"fixture-access-token"`
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Length", strconv.Itoa(len(partialJSON)+tc.missingLength))
				_, _ = io.WriteString(w, partialJSON)
			}))
			t.Cleanup(srv.Close)
			m := New(srv.URL, fixtureID, fixtureSecret, fixtureResource, fixtureScope)
			if _, err := m.Token(t.Context()); err == nil || err.Error() != "Logto client credentials grant failed" {
				t.Fatalf("expected sanitized failure, got %v", err)
			}
			assertTokenFailureLog(t, logs, tc.kind, 0, srv.URL)
		})
	}
}

type joinedTokenContext struct {
	context.Context
	joined chan<- struct{}
}

func (c joinedTokenContext) Done() <-chan struct{} {
	// Token checks Done after registering this waiter with singleflight.
	c.joined <- struct{}{}
	return c.Context.Done()
}

func TestConcurrentTokenFailureLogsOnce(t *testing.T) { //nolint:paralleltest // Not parallel: replaces the default logger.
	logs := captureTokenLogs(t)
	release := make(chan struct{})
	var requests atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		requests.Add(1)
		<-release
		w.WriteHeader(http.StatusUnauthorized)
	}))
	t.Cleanup(srv.Close)
	const waiters = 8
	joined := make(chan struct{}, waiters)
	ctx := joinedTokenContext{t.Context(), joined}
	m := New(srv.URL, fixtureID, fixtureSecret, fixtureResource, fixtureScope)
	var wg sync.WaitGroup
	for range waiters {
		wg.Go(func() {
			if _, err := m.Token(ctx); err == nil {
				t.Error("expected failed token request")
			}
		})
	}
	for range waiters {
		<-joined
	}
	close(release)
	wg.Wait()
	if requests.Load() != 1 {
		t.Fatalf("want one token request, got %d", requests.Load())
	}
	assertTokenFailureLog(t, logs, "status", http.StatusUnauthorized, srv.URL)
}

func TestSuccessfulAndCachedTokenCallsDoNotLog(t *testing.T) { //nolint:paralleltest // Not parallel: replaces the default logger.
	logs := captureTokenLogs(t)
	var requests atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		requests.Add(1)
		_, _ = io.WriteString(w, fixtureGrant)
	}))
	t.Cleanup(srv.Close)
	m := New(srv.URL, fixtureID, fixtureSecret, fixtureResource, fixtureScope)
	for range 2 {
		if token, err := m.Token(t.Context()); token != fixtureToken || err != nil {
			t.Fatalf("expected fixture token, got %q and error %v", token, err)
		}
	}
	if requests.Load() != 1 || logs.Len() != 0 {
		t.Fatalf("want one request and no logs, got %d requests and %q", requests.Load(), logs)
	}
}

func TestMachineTokens(t *testing.T) {
	t.Parallel()
	var n atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id, secret, ok := r.BasicAuth()
		if !ok || id != "client" || secret != "secret" || r.Method != "POST" || r.FormValue("scope") != "sandrun:act-for-user" || r.FormValue("resource") != "https://sandrun.api.delino.io" || r.FormValue("grant_type") != "client_credentials" {
			t.Error("bad token request")
		}
		if n.Add(1) == 2 {
			http.Error(w, "secret", 500)
			return
		}
		_, _ = io.WriteString(w, `{"access_token":"token","expires_in":120,"token_type":"Bearer"}`)
	}))
	defer srv.Close()
	m := New(srv.URL, "client", "secret", "https://sandrun.api.delino.io", "sandrun:act-for-user")
	now := time.Now()
	m.now = func() time.Time { return now }
	ctx := t.Context()
	var wg sync.WaitGroup
	for range 30 {
		wg.Go(func() {
			if v, err := m.Token(ctx); v != "token" || err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	now = now.Add(59 * time.Second)
	if _, err := m.Token(ctx); err != nil || n.Load() != 1 {
		t.Fatal(n.Load(), err)
	}
	now = now.Add(time.Second)
	if _, err := m.Token(ctx); err == nil || err.Error() != "Logto client credentials grant failed" {
		t.Fatal("expected sanitized failure")
	}
	if _, err := m.Token(ctx); err != nil || n.Load() != 3 {
		t.Fatal(n.Load(), err)
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := m.Token(cancelled); err != context.Canceled {
		t.Error(err)
	}
}

func TestSeparateResourceAndScope(t *testing.T) {
	t.Parallel()
	var n atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n.Add(1)
		resource, scope := r.FormValue("resource"), r.FormValue("scope")
		_, _ = io.WriteString(w, `{"access_token":"`+resource+"/"+scope+`","expires_in":3600,"token_type":"Bearer"}`)
	}))
	defer srv.Close()
	for _, request := range []struct{ resource, scope string }{
		{"run", "delegate"},
		{"crew", "delegate"},
		{"crew", "assistant"},
	} {
		grant := New(srv.URL, "client", "secret", request.resource, request.scope)
		for range 2 {
			token, err := grant.Token(t.Context())
			if err != nil || token != request.resource+"/"+request.scope {
				t.Fatal("incorrect grant", err)
			}
		}
	}
	if n.Load() != 3 {
		t.Fatal("token fetches", n.Load())
	}
}

func TestNoRedirect(t *testing.T) {
	t.Parallel()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/" {
			t.Error("followed token redirect")
		}
		http.Redirect(w, r, "/other", http.StatusTemporaryRedirect)
	}))
	defer srv.Close()
	if _, err := New(srv.URL, "client", "secret", "resource", "scope").Token(t.Context()); err == nil {
		t.Fatal("redirect accepted")
	}
}
