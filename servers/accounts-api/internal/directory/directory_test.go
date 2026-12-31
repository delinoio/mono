// SPDX-License-Identifier: FSL-1.1-ALv2

package directory_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/delinoio/mono/servers/accounts-api/internal/directory"
)

func TestLogtoUser(t *testing.T) {
	t.Parallel()
	var tokens, rejectFirst atomic.Int32
	rejectFirst.Store(1)
	// firstAuth and retryAuth record the Authorization header of the forced-401
	// request and of the retry, so the test can prove the retry used the
	// replacement token and not the rejected one.
	var authMu sync.Mutex
	var firstAuth, retryAuth string
	var srvURL string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/oidc/token":
			id, secret, ok := r.BasicAuth()
			if !ok || id != "m2m" || secret != "s3cret" {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			_ = r.ParseForm()
			if r.Form.Get("grant_type") != "client_credentials" || r.Form.Get("resource") != srvURL+"/api" || r.Form.Get("scope") != "all" {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			n := tokens.Add(1)
			_ = json.NewEncoder(w).Encode(map[string]any{"access_token": "tok" + string(rune('0'+n)), "expires_in": 3600})
		case r.Method == http.MethodGet && r.URL.Path == "/api/users/u1":
			if rejectFirst.CompareAndSwap(1, 0) {
				authMu.Lock()
				firstAuth = r.Header.Get("Authorization")
				authMu.Unlock()
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			authMu.Lock()
			retryAuth = r.Header.Get("Authorization")
			authMu.Unlock()
			if retryAuth != "Bearer tok2" {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"id": "u1", "primaryEmail": "A@Example.com", "name": "Ann", "username": nil})
		case r.Method == http.MethodGet && r.URL.Path == "/api/users/u2":
			_ = json.NewEncoder(w).Encode(map[string]any{"id": "u2", "primaryEmail": nil, "name": nil})
		case r.Method == http.MethodGet && r.URL.Path == "/api/users/u3":
			_, _ = io.WriteString(w, `{"id":"u3"}`)
		case r.Method == http.MethodGet && r.URL.Path == "/api/users/null":
			_, _ = io.WriteString(w, "null")
		case r.Method == http.MethodGet && r.URL.Path == "/api/users/broken":
			w.WriteHeader(http.StatusInternalServerError)
		case r.Method == http.MethodGet && r.URL.Path == "/api/users/missing":
			w.WriteHeader(http.StatusNotFound)
			_, _ = io.WriteString(w, `{"code":"entity.not_found"}`)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()
	srvURL = srv.URL
	l := directory.NewLogto(directory.LogtoConfig{
		Endpoint: srv.URL + "/", ClientID: "m2m", ClientSecret: "s3cret",
		Logger: slog.New(slog.NewJSONHandler(io.Discard, nil)),
	})
	ctx := context.Background()
	user, err := l.User(ctx, "u1")
	if err != nil {
		t.Fatalf("User(u1) error = %v", err)
	}
	if user.PrimaryEmail != "A@Example.com" || user.Name != "Ann" {
		t.Fatalf("User(u1) = %+v", user)
	}
	if tokens.Load() != 2 {
		t.Fatalf("token requests = %d, want 2 (one renewal after 401)", tokens.Load())
	}
	authMu.Lock()
	gotFirst, gotRetry := firstAuth, retryAuth
	authMu.Unlock()
	if gotFirst != "Bearer tok1" {
		t.Fatalf("rejected request Authorization = %q, want %q", gotFirst, "Bearer tok1")
	}
	if gotRetry != "Bearer tok2" {
		t.Fatalf("retry Authorization = %q, want the replacement token %q", gotRetry, "Bearer tok2")
	}
	for _, id := range []string{"u2", "u3"} {
		user, err = l.User(ctx, id)
		if err != nil || user != (directory.User{}) {
			t.Fatalf("User(%s) = %+v, %v", id, user, err)
		}
	}
	if _, err := l.User(ctx, "null"); err == nil || err.Error() != "logto user response is not valid" {
		t.Fatalf("User(null) error = %v, want an invalid-response error", err)
	}
	if tokens.Load() != 2 {
		t.Fatalf("the cached token was not reused: %d requests", tokens.Load())
	}
	if _, err := l.User(ctx, "missing"); !errors.Is(err, directory.ErrUserNotFound) {
		t.Fatalf("User(missing) error = %v, want ErrUserNotFound", err)
	}
	if _, err := l.User(ctx, "broken"); err == nil || errors.Is(err, directory.ErrUserNotFound) {
		t.Fatalf("User(broken) error = %v, want an unavailable error", err)
	}
}

func TestLogtoUserNotFoundRequiresErrorCode(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name    string
		body    string
		missing bool
	}{
		{name: "empty"},
		{name: "plain text", body: "proxy route not found"},
		{name: "different code", body: `{"code":"route.not_found"}`},
		{name: "different key", body: `{"Code":"entity.not_found"}`},
		{name: "conflicting codes", body: `{"code":"route.not_found","code":"entity.not_found"}`},
		{name: "conflicting codes reversed", body: `{"code":"entity.not_found","code":"route.not_found"}`},
		{name: "repeated code", body: `{"code":"entity.not_found","\u0063ode":"entity.not_found"}`},
		{name: "malformed", body: `{"code":"entity.not_found"`},
		{name: "invalid UTF-8", body: `{"code":"entity.not_found","message":"` + "\xff" + `"}`},
		{name: "trailing value", body: `{"code":"entity.not_found"}{}`},
		{name: "oversized", body: `{"code":"entity.not_found"}` + strings.Repeat(" ", 1<<20)},
		{name: "confirmed missing", body: `{"code":"entity.not_found","message":"User was not found"}`, missing: true},
		{name: "nested code ignored", body: `{"details":{"code":"route.not_found"},"code":"entity.not_found"}`, missing: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/oidc/token":
					_, _ = io.WriteString(w, `{"access_token":"tok","expires_in":3600}`)
				case "/api/users/unknown":
					w.WriteHeader(http.StatusNotFound)
					_, _ = io.WriteString(w, tc.body)
				default:
					t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
					http.NotFound(w, r)
				}
			}))
			defer srv.Close()
			l := directory.NewLogto(directory.LogtoConfig{Endpoint: srv.URL})
			_, getErr := l.User(t.Context(), "unknown")
			deleteErr := l.DeleteUser(t.Context(), "unknown")
			if tc.missing {
				if !errors.Is(getErr, directory.ErrUserNotFound) {
					t.Errorf("User error = %v, want ErrUserNotFound", getErr)
				}
				if deleteErr != nil {
					t.Errorf("DeleteUser error = %v, want nil", deleteErr)
				}
				return
			}
			if getErr == nil || errors.Is(getErr, directory.ErrUserNotFound) || getErr.Error() != "logto user status 404" {
				t.Errorf("User error = %v, want a status 404 error", getErr)
			}
			if deleteErr == nil || deleteErr.Error() != "logto delete user status 404" {
				t.Errorf("DeleteUser error = %v, want a status 404 error", deleteErr)
			}
		})
	}
}

// retryWaitTimeout bounds how long the paused-log tests wait for the profile
// retry. The correct implementation completes the retry within milliseconds;
// the bound only decides how fast a regression is reported.
const retryWaitTimeout = 2 * time.Second

func TestLogtoUserRetryDoesNotJoinCompletedRefresh(t *testing.T) {
	t.Parallel()
	f := newPausedLogFixture(t)
	f.startLeader(t)

	result, ok := f.retryWhileLogPaused(retryWaitTimeout)
	if !ok {
		t.Fatalf("User(rejected) did not return within %v while the first log call is paused; "+
			"the token log may run while the cache mutex is held", retryWaitTimeout)
	}
	if result.err != nil || result.user.Name != "Ann" {
		t.Fatalf("User(rejected) = %+v, %v, want the profile while the first log call is paused", result.user, result.err)
	}
	f.trace.check(t, 2, "Bearer tok1", "Bearer tok2")
	if result := receive(t, f.leader, "leader lookup"); result.err != nil || result.user.Name != "Ann" {
		t.Fatalf("leader lookup = %+v, %v, want the profile", result.user, result.err)
	}
}

// pausedLogFixture runs a Logto client whose first token-success log call is
// paused on a gate. Cleanup releases the gate before it waits for the lookups,
// so a failing test cannot hang on a call that waits for the gate.
type pausedLogFixture struct {
	l       *directory.Logto
	trace   *logtoRequestTrace
	ctx     context.Context
	started chan struct{}
	release chan struct{}
	once    sync.Once
	leader  <-chan userResult
	retry   <-chan userResult
	// lookups counts the lookup goroutines that cleanup waits for.
	lookups sync.WaitGroup
}

// startLookup runs one lookup that cleanup joins, also when the test already
// received its result or failed before it did.
func (f *pausedLogFixture) startLookup(userID string) <-chan userResult {
	ch := make(chan userResult, 1)
	f.lookups.Add(1)
	go func() {
		defer f.lookups.Done()
		user, err := f.l.User(f.ctx, userID)
		ch <- userResult{user: user, err: err}
	}()
	return ch
}

// releaseLog opens the gate. It is safe to call more than once.
func (f *pausedLogFixture) releaseLog() { f.once.Do(func() { close(f.release) }) }

// newPausedLogFixture starts the Logto client against a fake server.
func newPausedLogFixture(t *testing.T) *pausedLogFixture {
	t.Helper()
	f := &pausedLogFixture{
		trace:   &logtoRequestTrace{},
		started: make(chan struct{}),
		release: make(chan struct{}),
	}
	handler := &pausedTokenLoadedHandler{
		Handler: slog.NewJSONHandler(io.Discard, nil),
		started: f.started,
		release: f.release,
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/oidc/token":
			f.trace.mu.Lock()
			f.trace.tokens++
			n := f.trace.tokens
			f.trace.mu.Unlock()
			_ = json.NewEncoder(w).Encode(tokenFixture(n))
		case "/api/users/rejected":
			auth := r.Header.Get("Authorization")
			f.trace.mu.Lock()
			f.trace.profiles = append(f.trace.profiles, auth)
			f.trace.mu.Unlock()
			if auth != "Bearer tok2" {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			fallthrough
		case "/api/users/u1":
			_, _ = io.WriteString(w, `{"name":"Ann"}`)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	f.l = directory.NewLogto(directory.LogtoConfig{Endpoint: srv.URL, Logger: slog.New(handler)})

	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	f.ctx = ctx
	// Cleanups run last in, first out: open the gate, cancel the lookups, wait
	// for them, and only then close the server.
	t.Cleanup(srv.Close)
	t.Cleanup(func() {
		f.releaseLog()
		cancel()
		joined := make(chan struct{})
		go func() {
			f.lookups.Wait()
			close(joined)
		}()
		select {
		case <-joined:
		case <-time.After(5 * time.Second):
			t.Error("a lookup did not return after the log gate was released")
		}
	})
	return f
}

// startLeader starts the lookup whose token refresh reaches the paused log
// call and waits until the call is paused.
func (f *pausedLogFixture) startLeader(t *testing.T) {
	t.Helper()
	f.leader = f.startLookup("u1")
	select {
	case <-f.started:
	case <-f.ctx.Done():
		t.Fatal("first token refresh did not reach the success log")
	}
}

// retryWhileLogPaused starts the lookup whose profile request is rejected and
// retried, and waits at most timeout for it. When the wait expires it releases
// the log gate and reports false; the lookup is then still running and its
// result stays readable on f.retry.
func (f *pausedLogFixture) retryWhileLogPaused(timeout time.Duration) (userResult, bool) {
	f.retry = f.startLookup("rejected")
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case result := <-f.retry:
		return result, true
	case <-timer.C:
		f.releaseLog()
		return userResult{}, false
	}
}

type pausedTokenLoadedHandler struct {
	slog.Handler
	paused  atomic.Bool
	started chan<- struct{}
	release <-chan struct{}
}

func (h *pausedTokenLoadedHandler) Handle(ctx context.Context, record slog.Record) error {
	if record.Message == "logto_management_token_loaded" && h.paused.CompareAndSwap(false, true) {
		close(h.started)
		<-h.release
	}
	return h.Handler.Handle(ctx, record)
}

func TestLogtoUserEvictsTokenRejectedOnRetry(t *testing.T) {
	t.Parallel()
	l, trace := newLogtoRejectionClient(t, func(r *http.Request) bool {
		return r.Header.Get("Authorization") == "Bearer tok3"
	})

	if _, err := l.User(t.Context(), "u1"); err == nil || err.Error() != "logto user status 401" {
		t.Fatalf("User(u1) error = %v, want logto user status 401", err)
	}
	trace.check(t, 2, "u1 Bearer tok1", "u1 Bearer tok2")

	if user, err := l.User(t.Context(), "u2"); err != nil || user.Name != "Ann" {
		t.Fatalf("User(u2) = %+v, %v, want the user", user, err)
	}
	trace.check(t, 3, "u1 Bearer tok1", "u1 Bearer tok2", "u2 Bearer tok3")
}

func TestLogtoUserLateRetryRejectionPreservesNewToken(t *testing.T) {
	t.Parallel()
	retryStarted := make(chan struct{})
	releaseRetry := make(chan struct{})
	l, trace := newLogtoRejectionClient(t, func(r *http.Request) bool {
		auth := r.Header.Get("Authorization")
		if r.URL.Path == "/api/users/u1" && auth == "Bearer tok2" {
			close(retryStarted)
			select {
			case <-releaseRetry:
			case <-r.Context().Done():
			}
		}
		return auth == "Bearer tok3"
	})
	var releaseOnce sync.Once
	unblock := func() { releaseOnce.Do(func() { close(releaseRetry) }) }
	t.Cleanup(unblock)

	delayed := startUser(t.Context(), l)
	select {
	case <-retryStarted:
	case <-time.After(5 * time.Second):
		t.Fatal("retry did not start")
	}
	trace.check(t, 2, "u1 Bearer tok1", "u1 Bearer tok2")

	if user, err := l.User(t.Context(), "u2"); err != nil || user.Name != "Ann" {
		t.Fatalf("User(u2) = %+v, %v, want the user", user, err)
	}
	trace.check(t, 3, "u1 Bearer tok1", "u1 Bearer tok2", "u2 Bearer tok2", "u2 Bearer tok3")

	unblock()
	if r := receive(t, delayed, "delayed lookup"); r.err == nil || r.err.Error() != "logto user status 401" {
		t.Fatalf("delayed lookup error = %v, want logto user status 401", r.err)
	}
	if user, err := l.User(t.Context(), "u3"); err != nil || user.Name != "Ann" {
		t.Fatalf("User(u3) = %+v, %v, want the user", user, err)
	}
	trace.check(t, 3, "u1 Bearer tok1", "u1 Bearer tok2", "u2 Bearer tok2", "u2 Bearer tok3", "u3 Bearer tok3")
}

type logtoRequestTrace struct {
	mu       sync.Mutex
	tokens   int
	profiles []string
}

func tokenFixture(n int) map[string]any {
	return map[string]any{"access_token": fmt.Sprintf("tok%d", n), "expires_in": 3600}
}

func (trace *logtoRequestTrace) check(t *testing.T, tokens int, profiles ...string) {
	t.Helper()
	trace.mu.Lock()
	defer trace.mu.Unlock()
	if trace.tokens != tokens || !slices.Equal(trace.profiles, profiles) {
		t.Fatalf("got %d token requests and profile requests %q, want %d and %q", trace.tokens, trace.profiles, tokens, profiles)
	}
}

func newLogtoRejectionClient(t *testing.T, acceptProfile func(*http.Request) bool) (*directory.Logto, *logtoRequestTrace) {
	t.Helper()
	trace := &logtoRequestTrace{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/oidc/token":
			trace.mu.Lock()
			trace.tokens++
			n := trace.tokens
			trace.mu.Unlock()
			_ = json.NewEncoder(w).Encode(tokenFixture(n))
		case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/api/users/"):
			trace.mu.Lock()
			trace.profiles = append(trace.profiles, strings.TrimPrefix(r.URL.Path, "/api/users/")+" "+r.Header.Get("Authorization"))
			trace.mu.Unlock()
			if !acceptProfile(r) {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]string{"name": "Ann"})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(srv.Close)
	return directory.NewLogto(directory.LogtoConfig{
		Endpoint: srv.URL, ClientID: "m2m", ClientSecret: "s3cret",
		Now:    func() time.Time { return time.Date(2026, time.January, 1, 0, 0, 0, 0, time.UTC) },
		Logger: slog.New(slog.NewJSONHandler(io.Discard, nil)),
	}), trace
}

// TestLogtoUserSelfHostedResource checks that a configured resource indicator
// replaces `<Endpoint>/api` in the token request, as a self-hosted Logto needs,
// while the token and profile requests still go to the endpoint.
func TestLogtoUserSelfHostedResource(t *testing.T) {
	t.Parallel()
	const resource = "https://default.logto.app/api"
	var gotResource atomic.Value
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/oidc/token":
			_ = r.ParseForm()
			gotResource.Store(r.Form.Get("resource"))
			if r.Form.Get("resource") != resource || r.Form.Get("scope") != "all" {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"access_token": "tok", "expires_in": 3600})
		case r.Method == http.MethodGet && r.URL.Path == "/api/users/u1" && r.Header.Get("Authorization") == "Bearer tok":
			_ = json.NewEncoder(w).Encode(map[string]any{"id": "u1", "primaryEmail": "a@example.com", "name": "Ann"})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()
	l := directory.NewLogto(directory.LogtoConfig{
		Endpoint: srv.URL, Resource: resource, ClientID: "m2m", ClientSecret: "s3cret",
		Logger: slog.New(slog.NewJSONHandler(io.Discard, nil)),
	})
	user, err := l.User(context.Background(), "u1")
	if err != nil {
		t.Fatalf("User(u1) error = %v (token resource %v)", err, gotResource.Load())
	}
	if user.PrimaryEmail != "a@example.com" || user.Name != "Ann" {
		t.Fatalf("User(u1) = %+v", user)
	}
}

func TestLogtoTokenFailure(t *testing.T) {
	t.Parallel()
	// The token route rejects the request; a profile request would succeed, so
	// an unexpected profile lookup is visible in the counters and in the result.
	var tokens, profiles, unexpected atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/oidc/token":
			tokens.Add(1)
			w.WriteHeader(http.StatusUnauthorized)
		case strings.HasPrefix(r.URL.Path, "/api/users/"):
			profiles.Add(1)
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"id":"u1"}`))
		default:
			unexpected.Add(1)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()
	l := directory.NewLogto(directory.LogtoConfig{
		Endpoint: srv.URL, ClientID: "m2m", ClientSecret: "wrong",
		Logger: slog.New(slog.NewJSONHandler(io.Discard, nil)),
	})
	_, err := l.User(context.Background(), "u1")
	if err == nil || errors.Is(err, directory.ErrUserNotFound) || err.Error() != "logto token status 401" {
		t.Fatalf("User() error = %v, want the token-stage error %q", err, "logto token status 401")
	}
	if got := tokens.Load(); got != 1 {
		t.Fatalf("token requests = %d, want 1", got)
	}
	if got := profiles.Load(); got != 0 {
		t.Fatalf("profile requests = %d, want 0", got)
	}
	if got := unexpected.Load(); got != 0 {
		t.Fatalf("unexpected requests = %d, want 0", got)
	}
}

// stalledTokenServer answers token requests only after release is closed and
// reports each token request that has started on started.
type stalledTokenServer struct {
	srv     *httptest.Server
	started chan struct{}
	release chan struct{}
	tokens  atomic.Int32
	once    sync.Once
}

func newStalledTokenServer(t *testing.T) *stalledTokenServer {
	t.Helper()
	s := &stalledTokenServer{started: make(chan struct{}, 8), release: make(chan struct{})}
	s.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/oidc/token":
			s.tokens.Add(1)
			s.started <- struct{}{}
			select {
			case <-s.release:
			case <-r.Context().Done():
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"access_token": "tok", "expires_in": 3600})
		case r.URL.Path == "/api/users/u1":
			_ = json.NewEncoder(w).Encode(map[string]any{"id": "u1", "primaryEmail": "a@example.com", "name": "Ann"})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(func() {
		s.unblock()
		s.srv.Close()
	})
	return s
}

func (s *stalledTokenServer) unblock() { s.once.Do(func() { close(s.release) }) }

func (s *stalledTokenServer) waitStarted(t *testing.T) {
	t.Helper()
	select {
	case <-s.started:
	case <-time.After(5 * time.Second):
		t.Fatal("token request did not start")
	}
}

func (s *stalledTokenServer) client(now func() time.Time) *directory.Logto {
	return directory.NewLogto(directory.LogtoConfig{
		Endpoint: s.srv.URL, ClientID: "m2m", ClientSecret: "s3cret", Now: now,
		Logger: slog.New(slog.NewJSONHandler(io.Discard, nil)),
	})
}

type userResult struct {
	user directory.User
	err  error
}

func startUser(ctx context.Context, l *directory.Logto) <-chan userResult {
	ch := make(chan userResult, 1)
	go func() {
		user, err := l.User(ctx, "u1")
		ch <- userResult{user: user, err: err}
	}()
	return ch
}

func receive(t *testing.T, ch <-chan userResult, what string) userResult {
	t.Helper()
	select {
	case r := <-ch:
		return r
	case <-time.After(5 * time.Second):
		t.Fatalf("%s did not return", what)
		return userResult{}
	}
}

func TestLogtoCanceledWaiterReturnsWhileRefreshRuns(t *testing.T) {
	t.Parallel()
	s := newStalledTokenServer(t)
	l := s.client(nil)

	leader := startUser(context.Background(), l)
	s.waitStarted(t)

	waiterCtx, cancelWaiter := context.WithCancel(context.Background())
	t.Cleanup(cancelWaiter)
	waiter := startUser(waiterCtx, l)
	waitWaiters(t, l, 2)
	cancelWaiter()
	if r := receive(t, waiter, "canceled waiter"); !errors.Is(r.err, context.Canceled) {
		t.Fatalf("waiter error = %v, want context.Canceled", r.err)
	}

	// The refresh of the leader is still running and finishes normally.
	select {
	case r := <-leader:
		t.Fatalf("leader returned early: %+v", r)
	case <-time.After(50 * time.Millisecond):
	}
	s.unblock()
	if r := receive(t, leader, "leader"); r.err != nil || r.user.Name != "Ann" {
		t.Fatalf("leader = %+v, want the user", r)
	}
	if got := s.tokens.Load(); got != 1 {
		t.Fatalf("token requests = %d, want 1", got)
	}
}

func TestLogtoCanceledLeaderDoesNotAbortSharedRefresh(t *testing.T) {
	t.Parallel()
	s := newStalledTokenServer(t)
	l := s.client(nil)

	leaderCtx, cancelLeader := context.WithCancel(context.Background())
	leader := startUser(leaderCtx, l)
	s.waitStarted(t)
	waiter := startUser(context.Background(), l)
	// Cancel only after both callers wait on the same pending refresh;
	// otherwise the waiter could start a second refresh after the leader's
	// cancellation and the test would not exercise the shared refresh.
	waitWaiters(t, l, 2)

	cancelLeader()
	if r := receive(t, leader, "canceled leader"); !errors.Is(r.err, context.Canceled) {
		t.Fatalf("leader error = %v, want context.Canceled", r.err)
	}
	s.unblock()
	if r := receive(t, waiter, "waiter"); r.err != nil || r.user.Name != "Ann" {
		t.Fatalf("waiter = %+v, want the user from the shared refresh", r)
	}
	if got := s.tokens.Load(); got != 1 {
		t.Fatalf("token requests = %d, want 1 (the refresh must be shared)", got)
	}
}

func TestLogtoCachedTokenIsReusedUntilExpiry(t *testing.T) {
	t.Parallel()
	s := newStalledTokenServer(t)
	s.unblock()
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	var mu sync.Mutex
	l := s.client(func() time.Time {
		mu.Lock()
		defer mu.Unlock()
		return now
	})
	for range 2 {
		if _, err := l.User(context.Background(), "u1"); err != nil {
			t.Fatal(err)
		}
	}
	if got := s.tokens.Load(); got != 1 {
		t.Fatalf("token requests = %d, want 1 while the token is valid", got)
	}
	// The fake token lives 3600 s and the client refreshes one minute early, so
	// the cutoff is issuance + 59 minutes. Pin both sides of it.
	setNow := func(d time.Duration) {
		mu.Lock()
		defer mu.Unlock()
		now = time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC).Add(d)
	}
	cutoff := time.Hour - time.Minute
	setNow(cutoff - time.Nanosecond)
	if _, err := l.User(context.Background(), "u1"); err != nil {
		t.Fatal(err)
	}
	if got := s.tokens.Load(); got != 1 {
		t.Fatalf("token requests = %d, want 1 just before the refresh cutoff", got)
	}
	setNow(cutoff)
	if _, err := l.User(context.Background(), "u1"); err != nil {
		t.Fatal(err)
	}
	if got := s.tokens.Load(); got != 2 {
		t.Fatalf("token requests = %d, want 2 exactly at the refresh cutoff", got)
	}
}

// TestLogtoTokenDeadlineStartsAtTheRequest checks that a delayed token
// response does not extend the reuse cutoff: Logto measures expires_in from
// the time it generates the response, so the cache must count from before the
// request started.
func TestLogtoTokenDeadlineStartsAtTheRequest(t *testing.T) {
	t.Parallel()
	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	var mu sync.Mutex
	now := start
	advance := func(d time.Duration) {
		mu.Lock()
		defer mu.Unlock()
		now = now.Add(d)
	}
	var tokens atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/oidc/token":
			tokens.Add(1)
			// The response needs 5 s to arrive. Logto generated it at the
			// start of the delay.
			advance(5 * time.Second)
			_ = json.NewEncoder(w).Encode(map[string]any{"access_token": "tok", "expires_in": 3600})
		case "/api/users/u1":
			_ = json.NewEncoder(w).Encode(map[string]any{"id": "u1", "primaryEmail": "a@example.com", "name": "Ann"})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()
	l := directory.NewLogto(directory.LogtoConfig{
		Endpoint: srv.URL, ClientID: "m2m", ClientSecret: "s3cret",
		Now: func() time.Time {
			mu.Lock()
			defer mu.Unlock()
			return now
		},
		Logger: slog.New(slog.NewJSONHandler(io.Discard, nil)),
	})
	if _, err := l.User(context.Background(), "u1"); err != nil {
		t.Fatal(err)
	}
	if got := tokens.Load(); got != 1 {
		t.Fatalf("token requests = %d, want 1", got)
	}
	// The server-relative cutoff is start + 1 h - 1 min. Just before it the
	// token is still reused.
	mu.Lock()
	now = start.Add(time.Hour - time.Minute - time.Second)
	mu.Unlock()
	if _, err := l.User(context.Background(), "u1"); err != nil {
		t.Fatal(err)
	}
	if got := tokens.Load(); got != 1 {
		t.Fatalf("token requests = %d, want 1 before the cutoff", got)
	}
	// 59 min 2 s after the request started is inside the margin, although it
	// is before the cutoff that counts from the arrival of the response.
	mu.Lock()
	now = start.Add(59*time.Minute + 2*time.Second)
	mu.Unlock()
	if _, err := l.User(context.Background(), "u1"); err != nil {
		t.Fatal(err)
	}
	if got := tokens.Load(); got != 2 {
		t.Fatalf("token requests = %d, want 2 after the server-relative cutoff", got)
	}
}

// waitWaiters waits until n callers have started or joined the running token
// refresh.
func waitWaiters(t *testing.T, l *directory.Logto, n int) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for l.RefreshWaiters() < n {
		if time.Now().After(deadline) {
			t.Fatalf("refresh waiters = %d, want %d", l.RefreshWaiters(), n)
		}
		time.Sleep(time.Millisecond)
	}
}

func TestLogtoFailedRefreshIsSharedByJoinedCallers(t *testing.T) {
	t.Parallel()
	var tokens atomic.Int32
	started := make(chan struct{}, 8)
	release := make(chan struct{})
	var releaseOnce sync.Once
	unblock := func() { releaseOnce.Do(func() { close(release) }) }
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/oidc/token":
			// The first request is held and fails; later ones succeed.
			if tokens.Add(1) == 1 {
				started <- struct{}{}
				select {
				case <-release:
				case <-r.Context().Done():
					return
				}
				w.WriteHeader(http.StatusServiceUnavailable)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"access_token": "tok", "expires_in": 3600})
		case "/api/users/u1":
			_ = json.NewEncoder(w).Encode(map[string]any{"id": "u1", "primaryEmail": "a@example.com", "name": "Ann"})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()
	defer unblock()
	l := directory.NewLogto(directory.LogtoConfig{
		Endpoint: srv.URL, ClientID: "m2m", ClientSecret: "s3cret",
		Logger: slog.New(slog.NewJSONHandler(io.Discard, nil)),
	})

	const callers = 3
	results := make([]<-chan userResult, 0, callers)
	results = append(results, startUser(context.Background(), l))
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("token request did not start")
	}
	for i := 1; i < callers; i++ {
		results = append(results, startUser(context.Background(), l))
	}
	// Every caller has joined the failing refresh before it ends.
	waitWaiters(t, l, callers)
	unblock()
	for i, ch := range results {
		r := receive(t, ch, "caller")
		if r.err == nil || errors.Is(r.err, directory.ErrUserNotFound) || !strings.Contains(r.err.Error(), "503") {
			t.Fatalf("caller %d error = %v, want the shared 503 token error", i, r.err)
		}
	}
	if got := tokens.Load(); got != 1 {
		t.Fatalf("token requests = %d, want 1 for the failed burst", got)
	}

	// A lookup that starts after the failure retries and caches the token.
	if r := receive(t, startUser(context.Background(), l), "retry"); r.err != nil || r.user.Name != "Ann" {
		t.Fatalf("retry = %+v, want the user", r)
	}
	if got := tokens.Load(); got != 2 {
		t.Fatalf("token requests after retry = %d, want 2", got)
	}
	if r := receive(t, startUser(context.Background(), l), "cached"); r.err != nil || r.user.Name != "Ann" {
		t.Fatalf("cached lookup = %+v, want the user", r)
	}
	if got := tokens.Load(); got != 2 {
		t.Fatalf("token requests after cached lookup = %d, want 2 (the token must be reused)", got)
	}
}

func TestLogtoCanceledWaiterDoesNotAffectSharedFailure(t *testing.T) {
	t.Parallel()
	var tokens atomic.Int32
	started := make(chan struct{}, 8)
	release := make(chan struct{})
	var releaseOnce sync.Once
	unblock := func() { releaseOnce.Do(func() { close(release) }) }
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		tokens.Add(1)
		started <- struct{}{}
		select {
		case <-release:
		case <-r.Context().Done():
			return
		}
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer srv.Close()
	defer unblock()
	l := directory.NewLogto(directory.LogtoConfig{
		Endpoint: srv.URL, ClientID: "m2m", ClientSecret: "s3cret",
		Logger: slog.New(slog.NewJSONHandler(io.Discard, nil)),
	})

	leader := startUser(context.Background(), l)
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("token request did not start")
	}
	waiterCtx, cancelWaiter := context.WithCancel(context.Background())
	waiter := startUser(waiterCtx, l)
	other := startUser(context.Background(), l)
	waitWaiters(t, l, 3)
	cancelWaiter()
	if r := receive(t, waiter, "canceled waiter"); !errors.Is(r.err, context.Canceled) {
		t.Fatalf("canceled waiter error = %v, want context.Canceled", r.err)
	}
	unblock()
	for name, ch := range map[string]<-chan userResult{"leader": leader, "other": other} {
		if r := receive(t, ch, name); r.err == nil || !strings.Contains(r.err.Error(), "503") {
			t.Fatalf("%s error = %v, want the shared 503 token error", name, r.err)
		}
	}
	if got := tokens.Load(); got != 1 {
		t.Fatalf("token requests = %d, want 1", got)
	}
}

// canceledWaiterKey marks the context of the caller that cancels itself in
// TestLogtoCanceledWaiterGetsItsContextErrorWhenFailedRefreshIsReady.
type canceledWaiterKey struct{}

func TestLogtoCanceledWaiterGetsItsContextErrorWhenFailedRefreshIsReady(t *testing.T) {
	t.Parallel()
	var tokens atomic.Int32
	started := make(chan struct{}, 8)
	release := make(chan struct{})
	var releaseOnce sync.Once
	unblock := func() { releaseOnce.Do(func() { close(release) }) }
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		tokens.Add(1)
		started <- struct{}{}
		select {
		case <-release:
		case <-r.Context().Done():
			return
		}
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer srv.Close()
	defer unblock()
	l := directory.NewLogto(directory.LogtoConfig{
		Endpoint: srv.URL, ClientID: "m2m", ClientSecret: "s3cret",
		Logger: slog.New(slog.NewJSONHandler(io.Discard, nil)),
	})
	waiterCtx, cancelWaiter := context.WithCancel(context.WithValue(context.Background(), canceledWaiterKey{}, true))
	defer cancelWaiter()
	// The marked caller ends its own context, lets the refresh fail and waits
	// until the failure is published. Both channels of its select are then
	// ready, so the result does not depend on the choice of select.
	l.SetBeforeRefreshWait(func(ctx context.Context, done <-chan struct{}) {
		if ctx.Value(canceledWaiterKey{}) == nil {
			return
		}
		cancelWaiter()
		unblock()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
		}
	})

	leader := startUser(context.Background(), l)
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("token request did not start")
	}
	other := startUser(context.Background(), l)
	waitWaiters(t, l, 2)
	waiter := startUser(waiterCtx, l)
	if r := receive(t, waiter, "canceled waiter"); !errors.Is(r.err, context.Canceled) {
		t.Fatalf("canceled waiter error = %v, want context.Canceled", r.err)
	}
	for name, ch := range map[string]<-chan userResult{"leader": leader, "other": other} {
		if r := receive(t, ch, name); r.err == nil || !strings.Contains(r.err.Error(), "503") {
			t.Fatalf("%s error = %v, want the shared 503 token error", name, r.err)
		}
	}
	if got := tokens.Load(); got != 1 {
		t.Fatalf("token requests = %d, want 1", got)
	}
}

func TestLogtoRejectsInvalidTokenLifetime(t *testing.T) {
	t.Parallel()
	maxLifetime := int64(math.MaxInt64 / int64(time.Second))
	cases := []struct {
		name      string
		expiresIn int64
		wantOK    bool
	}{
		{"ordinary", 3600, true},
		{"max representable", maxLifetime, true},
		{"max plus one", maxLifetime + 1, false},
		{"max int64", math.MaxInt64, false},
		{"zero", 0, false},
		{"negative", -1, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			var tokens atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/oidc/token":
					tokens.Add(1)
					_ = json.NewEncoder(w).Encode(map[string]any{"access_token": "secret-token", "expires_in": tc.expiresIn})
				case "/api/users/u1":
					_ = json.NewEncoder(w).Encode(map[string]any{"id": "u1", "primaryEmail": "a@example.com", "name": "Ann"})
				default:
					w.WriteHeader(http.StatusNotFound)
				}
			}))
			defer srv.Close()
			now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
			l := directory.NewLogto(directory.LogtoConfig{
				Endpoint: srv.URL, ClientID: "m2m", ClientSecret: "s3cret",
				Now:    func() time.Time { return now },
				Logger: slog.New(slog.NewJSONHandler(io.Discard, nil)),
			})
			for i := 1; i <= 2; i++ {
				_, err := l.User(context.Background(), "u1")
				if tc.wantOK {
					if err != nil {
						t.Fatalf("User() error = %v", err)
					}
					continue
				}
				if err == nil || err.Error() != "logto token response is not valid" {
					t.Fatalf("User() error = %v, want the fixed token response error", err)
				}
				// Nothing was cached: each call refreshes again.
				if got := tokens.Load(); got != int32(i) {
					t.Fatalf("token requests = %d, want %d", got, i)
				}
			}
			if tc.wantOK {
				if got := tokens.Load(); got != 1 {
					t.Fatalf("token requests = %d, want 1 (cached token reused)", got)
				}
			}
		})
	}
}

// TestLogtoRejectsIncompleteJSONBodies covers token and user responses whose
// body is not exactly one JSON value within the size bound.
func TestLogtoRejectsIncompleteJSONBodies(t *testing.T) {
	t.Parallel()
	const tokenJSON = `{"access_token":"tok","expires_in":3600}`
	const userJSON = `{"primaryEmail":"a@example.com","name":"Ann"}`
	const noEmailJSON = `{"primaryEmail":null,"name":"Ann"}`
	type body struct {
		data     string
		truncate bool // declare a longer Content-Length, then close early
	}
	oversize := func(prefix string) string {
		return prefix + strings.Repeat(" ", (1<<20)+1)
	}
	cases := []struct {
		name      string
		token     body
		user      body
		wantErr   string // empty means success
		wantEmail string
	}{
		{name: "token trailing whitespace", token: body{data: tokenJSON + " \n\t\r"}, user: body{data: userJSON}, wantEmail: "a@example.com"},
		{name: "user trailing whitespace", token: body{data: tokenJSON}, user: body{data: userJSON + " \n\t\r"}, wantEmail: "a@example.com"},
		{name: "user valid without email", token: body{data: tokenJSON}, user: body{data: noEmailJSON}},
		{name: "token trailing data", token: body{data: tokenJSON + "x"}, user: body{data: userJSON}, wantErr: "logto token response is not valid"},
		{name: "token trailing second object", token: body{data: tokenJSON + tokenJSON}, user: body{data: userJSON}, wantErr: "logto token response is not valid"},
		{name: "token truncated body", token: body{data: tokenJSON + " ", truncate: true}, user: body{data: userJSON}, wantErr: "logto token response is not valid"},
		{name: "token oversized body", token: body{data: oversize(tokenJSON)}, user: body{data: userJSON}, wantErr: "logto token response is not valid"},
		{name: "user trailing data", token: body{data: tokenJSON}, user: body{data: userJSON + "garbage"}, wantErr: "logto user response is not valid"},
		{name: "user truncated body", token: body{data: tokenJSON}, user: body{data: userJSON + " ", truncate: true}, wantErr: "logto user response is not valid"},
		{name: "user oversized body", token: body{data: tokenJSON}, user: body{data: oversize(userJSON)}, wantErr: "logto user response is not valid"},
	}
	write := func(w http.ResponseWriter, b body) {
		w.Header().Set("Content-Type", "application/json")
		if b.truncate {
			// Declare more bytes than are sent: the client sees an unexpected EOF
			// after a complete first JSON value.
			w.Header().Set("Content-Length", fmt.Sprint(len(b.data)+64))
			w.WriteHeader(http.StatusOK)
			_, _ = io.WriteString(w, b.data)
			w.(http.Flusher).Flush()
			if hj, ok := w.(http.Hijacker); ok {
				if conn, _, err := hj.Hijack(); err == nil {
					_ = conn.Close()
				}
			}
			return
		}
		_, _ = io.WriteString(w, b.data)
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/oidc/token":
					write(w, tc.token)
				case "/api/users/u1":
					write(w, tc.user)
				default:
					w.WriteHeader(http.StatusNotFound)
				}
			}))
			defer srv.Close()
			l := directory.NewLogto(directory.LogtoConfig{
				Endpoint: srv.URL, ClientID: "m2m", ClientSecret: "s3cret",
				Logger: slog.New(slog.NewJSONHandler(io.Discard, nil)),
			})
			user, err := l.User(context.Background(), "u1")
			if tc.wantErr != "" {
				if err == nil || err.Error() != tc.wantErr {
					t.Fatalf("User() error = %v, want %q", err, tc.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("User() error = %v", err)
			}
			if user.PrimaryEmail != tc.wantEmail {
				t.Fatalf("PrimaryEmail = %q, want %q", user.PrimaryEmail, tc.wantEmail)
			}
		})
	}
}

// syncBuffer is a bytes.Buffer that log handlers can write from several
// goroutines.
type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// TestLogtoRedirectPolicy checks that the default client follows a redirect
// within the configured origin and refuses a redirect that changes the scheme,
// host name or port, so that a foreign origin never receives a request, and
// that the error and the log record hold no credential or redirect target.
func TestLogtoRedirectPolicy(t *testing.T) {
	t.Parallel()
	const secret = "s3cret-redirect-probe"
	const tokenValue = "tok-redirect-probe"

	type target struct {
		name string
		// location builds the redirect target from the URL of the configured
		// server and the URL of the foreign server.
		location func(home, foreign *url.URL) string
		// follow is true when the redirect stays on the configured origin.
		follow bool
	}
	targets := []target{
		{name: "same origin path", follow: true, location: func(home, _ *url.URL) string { return home.String() + "/moved" }},
		{name: "same origin relative path", follow: true, location: func(_, _ *url.URL) string { return "/moved" }},
		{name: "other port", location: func(_, foreign *url.URL) string { return foreign.String() + "/moved" }},
		{name: "other host name", location: func(home, _ *url.URL) string { return "http://localhost:" + home.Port() + "/moved" }},
		{name: "other scheme", location: func(home, _ *url.URL) string { return "https://" + home.Host + "/moved" }},
	}
	type request struct {
		name string
		// path is the path on the configured server that redirects.
		path string
		// wantErr is the error when the redirect is refused.
		wantErr string
	}
	requests := []request{
		{name: "token", path: "/oidc/token", wantErr: "logto token status 307"},
		{name: "profile", path: "/api/users/u1", wantErr: "logto user status 307"},
	}
	for _, tg := range targets {
		for _, rq := range requests {
			t.Run(tg.name+"/"+rq.name, func(t *testing.T) {
				t.Parallel()
				var foreignRequests atomic.Int32
				foreign := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					foreignRequests.Add(1)
					w.WriteHeader(http.StatusOK)
				}))
				defer foreign.Close()
				foreignURL, err := url.Parse(foreign.URL)
				if err != nil {
					t.Fatal(err)
				}

				var home *url.URL
				var movedRequests atomic.Int32
				srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					switch {
					case r.URL.Path == "/moved" && r.Method == http.MethodPost:
						// The 307 redirect repeats the token request with its
						// credentials.
						movedRequests.Add(1)
						if id, pw, ok := r.BasicAuth(); !ok || id != "m2m" || pw != secret {
							w.WriteHeader(http.StatusUnauthorized)
							return
						}
						_ = json.NewEncoder(w).Encode(map[string]any{"access_token": tokenValue, "expires_in": 3600})
					case r.URL.Path == "/moved":
						movedRequests.Add(1)
						if r.Header.Get("Authorization") != "Bearer "+tokenValue {
							w.WriteHeader(http.StatusUnauthorized)
							return
						}
						_ = json.NewEncoder(w).Encode(map[string]any{"name": "Ann"})
					case r.URL.Path == "/oidc/token" && rq.path == "/oidc/token":
						w.Header().Set("Location", tg.location(home, foreignURL))
						w.WriteHeader(http.StatusTemporaryRedirect)
					case r.URL.Path == "/oidc/token":
						_ = json.NewEncoder(w).Encode(map[string]any{"access_token": tokenValue, "expires_in": 3600})
					case r.URL.Path == rq.path:
						w.Header().Set("Location", tg.location(home, foreignURL))
						w.WriteHeader(http.StatusTemporaryRedirect)
					case r.URL.Path == "/api/users/u1":
						_ = json.NewEncoder(w).Encode(map[string]any{"name": "Ann"})
					default:
						w.WriteHeader(http.StatusNotFound)
					}
				}))
				defer srv.Close()
				home, err = url.Parse(srv.URL)
				if err != nil {
					t.Fatal(err)
				}

				logs := &syncBuffer{}
				l := directory.NewLogto(directory.LogtoConfig{
					Endpoint: srv.URL, ClientID: "m2m", ClientSecret: secret,
					Logger: slog.New(slog.NewJSONHandler(logs, nil)),
				})
				user, err := l.User(context.Background(), "u1")

				if foreignRequests.Load() != 0 {
					t.Fatalf("foreign origin received %d requests, want 0", foreignRequests.Load())
				}
				if tg.follow {
					if err != nil || user.Name != "Ann" || movedRequests.Load() == 0 {
						t.Fatalf("User() = %+v, %v after %d moved requests, want a followed redirect", user, err, movedRequests.Load())
					}
					if strings.Contains(logs.String(), "logto_management_redirect_refused") {
						t.Fatalf("log = %s, want no refused redirect", logs.String())
					}
					return
				}
				if err == nil || err.Error() != rq.wantErr {
					t.Fatalf("User() error = %v, want %q", err, rq.wantErr)
				}
				if !strings.Contains(logs.String(), `"msg":"logto_management_redirect_refused"`) || !strings.Contains(logs.String(), `"status":307`) {
					t.Fatalf("log = %s, want logto_management_redirect_refused with status 307", logs.String())
				}
				location := tg.location(home, foreignURL)
				for _, text := range []string{err.Error(), logs.String()} {
					for _, forbidden := range []string{secret, tokenValue, "Bearer", "Authorization", location, foreignURL.Host, "localhost", "/moved"} {
						if strings.Contains(text, forbidden) {
							t.Fatalf("%q contains %q, want no credential or redirect target", text, forbidden)
						}
					}
				}
			})
		}
	}
}

// TestLogtoRedirectLimit checks that the default client keeps the limit of 10
// redirects within the configured origin.
func TestLogtoRedirectLimit(t *testing.T) {
	t.Parallel()
	var requests atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		http.Redirect(w, r, "/oidc/token", http.StatusTemporaryRedirect)
	}))
	defer srv.Close()
	l := directory.NewLogto(directory.LogtoConfig{
		Endpoint: srv.URL, ClientID: "m2m", ClientSecret: "s3cret",
		Logger: slog.New(slog.NewJSONHandler(io.Discard, nil)),
	})
	_, err := l.User(context.Background(), "u1")
	if err == nil || !strings.Contains(err.Error(), "stopped after 10 redirects") {
		t.Fatalf("User() error = %v, want the redirect limit", err)
	}
	// The policy of net/http stops before the 11th request, as the default
	// policy does.
	if got := requests.Load(); got != 10 {
		t.Fatalf("server received %d requests, want 10", got)
	}
}
