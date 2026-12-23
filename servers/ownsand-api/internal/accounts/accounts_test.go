// SPDX-License-Identifier: FSL-1.1-ALv2

package accounts

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"connectrpc.com/connect"

	accountsv1 "github.com/delinoio/mono/protos/delino/accounts/v1"
	"github.com/delinoio/mono/protos/delino/accounts/v1/accountsv1connect"
)

type clock struct {
	mu  sync.Mutex
	now time.Time
}

func (c *clock) Now() time.Time { c.mu.Lock(); defer c.mu.Unlock(); return c.now }
func (c *clock) Advance(d time.Duration) {
	c.mu.Lock()
	c.now = c.now.Add(d)
	c.mu.Unlock()
}

// tokenServer is a fake Logto token endpoint.
//
// The configuration fields below are read by the server goroutine while a test
// may change them after the server started. Set them in the struct literal
// before the first request, or later only through the set* methods, which hold
// mu. ServeHTTP takes one snapshot of the configuration under mu and never
// waits on a channel while holding the lock.
type tokenServer struct {
	t        *testing.T
	calls    atomic.Int64
	mu       sync.Mutex
	expires  int64
	status   int
	errorStr string
	// When body is set, a response writes it instead of the default valid
	// token response or OAuth error body.
	body string
	// When block is set, a request notifies entered if there is room and
	// then waits until block is closed. calls counts every request.
	block       chan struct{}
	entered     chan struct{}
	releaseOnce sync.Once
}

// release lets the held requests continue. It is safe to call twice.
func (s *tokenServer) release() {
	if block := s.snapshot().block; block != nil {
		s.releaseOnce.Do(func() { close(block) })
	}
}

// tokenServerConfig is a consistent copy of the tokenServer configuration.
type tokenServerConfig struct {
	expires  int64
	status   int
	errorStr string
	body     string
	block    chan struct{}
	entered  chan struct{}
}

func (s *tokenServer) snapshot() tokenServerConfig {
	s.mu.Lock()
	defer s.mu.Unlock()
	return tokenServerConfig{expires: s.expires, status: s.status, errorStr: s.errorStr, body: s.body, block: s.block, entered: s.entered}
}

// setStatus makes later responses use the status and the OAuth error code.
func (s *tokenServer) setStatus(status int, errorStr string) {
	s.mu.Lock()
	s.status, s.errorStr = status, errorStr
	s.mu.Unlock()
}

// setErrorStr changes the OAuth error code of later error responses.
func (s *tokenServer) setErrorStr(errorStr string) {
	s.mu.Lock()
	s.errorStr = errorStr
	s.mu.Unlock()
}

// setBody makes later responses write body. An empty body restores the default.
func (s *tokenServer) setBody(body string) {
	s.mu.Lock()
	s.body = body
	s.mu.Unlock()
}

// setGate makes later requests notify entered and wait until block is closed.
func (s *tokenServer) setGate(block, entered chan struct{}) {
	s.mu.Lock()
	s.block, s.entered = block, entered
	s.mu.Unlock()
}

// tokenPath is the path of the fake token endpoint below the server URL.
const tokenPath = "/oidc/token"

func (s *tokenServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	// The server listens on an ephemeral loopback port that other test
	// binaries of the same `go test ./...` run can also reach, and a port that
	// an earlier process released can still receive its stale requests. Count
	// and validate only the token request that the token source sends: a
	// stray request must not shift the "token-N" numbering, which the tests
	// match against, nor fail the test through the request check below.
	if r.Method != http.MethodPost || r.URL.Path != tokenPath {
		http.NotFound(w, r)
		return
	}
	n := s.calls.Add(1)
	cfg := s.snapshot()
	if err := r.ParseForm(); err != nil {
		s.t.Errorf("parse form: %v", err)
	}
	id, secret, ok := r.BasicAuth()
	if !ok || id != "client%2Fid" || secret != "s%26cret" ||
		r.PostForm.Get("grant_type") != "client_credentials" || r.PostForm.Get("resource") != Resource || r.PostForm.Get("scope") != ScopeReportUsage {
		s.t.Errorf("token request: %v %q %q %v", ok, id, secret, r.PostForm)
	}
	if cfg.block != nil {
		select {
		case cfg.entered <- struct{}{}:
		default:
		}
		<-cfg.block
	}
	w.Header().Set("Content-Type", "application/json")
	if cfg.status != 0 {
		w.WriteHeader(cfg.status)
		if cfg.body != "" {
			_, _ = w.Write([]byte(cfg.body))
			return
		}
		_, _ = fmt.Fprintf(w, `{"error":%q,"error_description":"secret-description"}`, cfg.errorStr)
		return
	}
	if cfg.body != "" {
		_, _ = w.Write([]byte(cfg.body))
		return
	}
	_, _ = fmt.Fprintf(w, `{"access_token":"token-%d","token_type":"Bearer","expires_in":%d,"scope":"accounts:report-usage"}`, n, cfg.expires)
}

func newSource(t *testing.T, ts *tokenServer, c *clock) *TokenSource {
	src, _ := newSourceAt(t, ts, c)
	return src
}

// newSourceAt is newSource that also returns the base URL of the fake token
// server.
func newSourceAt(t *testing.T, ts *tokenServer, c *clock) (*TokenSource, string) {
	srv := httptest.NewServer(ts)
	t.Cleanup(srv.Close)
	// Runs before srv.Close, so a failed test never hangs on a held request.
	t.Cleanup(ts.release)
	return NewTokenSource(TokenConfig{Endpoint: srv.URL + tokenPath, ClientID: "client/id", ClientSecret: "s&cret", HTTPClient: srv.Client(), Now: c.Now}), srv.URL
}

// TestTokenServerIgnoresStrayRequests pins the fixture against traffic that is
// not a token request. A stray GET once took the "token-1" slot of a fixture,
// so the usage calls received "token-2", never matched the gated token, and
// the test timed out waiting for them to arrive.
func TestTokenServerIgnoresStrayRequests(t *testing.T) {
	ts := &tokenServer{t: t, expires: 3600}
	src, base := newSourceAt(t, ts, &clock{now: time.Now()})
	for _, stray := range []struct{ method, path string }{
		{http.MethodGet, tokenPath},
		{http.MethodGet, "/"},
		{http.MethodPost, "/"},
		{http.MethodHead, tokenPath},
	} {
		req, err := http.NewRequestWithContext(t.Context(), stray.method, base+stray.path, nil)
		if err != nil {
			t.Fatal(err)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("%s %s: %v", stray.method, stray.path, err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusNotFound {
			t.Fatalf("%s %s: status %d, want %d", stray.method, stray.path, resp.StatusCode, http.StatusNotFound)
		}
	}
	if got := ts.calls.Load(); got != 0 {
		t.Fatalf("stray requests were counted as %d token requests", got)
	}
	if tok, err := src.Token(t.Context()); err != nil || tok != "token-1" {
		t.Fatalf("first token = %q, %v, want token-1", tok, err)
	}
}

func TestTokenServerReleasesRequestsWithFullArrivalChannel(t *testing.T) {
	const notificationCapacity = 4
	ts := &tokenServer{
		t:       t,
		expires: 3600,
		block:   make(chan struct{}),
		entered: make(chan struct{}, notificationCapacity),
	}
	srv := httptest.NewServer(ts)
	t.Cleanup(func() {
		ts.release()
		if t.Failed() {
			// Free a slot for the fifth handler if it is stuck sending.
			select {
			case <-ts.entered:
			default:
			}
		}
		closed := make(chan struct{})
		go func() {
			srv.Close()
			close(closed)
		}()
		select {
		case <-closed:
		case <-time.After(entryTimeout):
			t.Error("token server did not close after releasing its requests")
		}
	})

	src := NewTokenSource(TokenConfig{
		Endpoint:     srv.URL + tokenPath,
		ClientID:     "client/id",
		ClientSecret: "s&cret",
		HTTPClient:   srv.Client(),
	})
	startRequest := func() <-chan tokenResult {
		result := make(chan tokenResult, 1)
		go func() {
			// Call fetch directly so every request reaches the endpoint.
			token, _, err := src.fetch(t.Context())
			result <- tokenResult{token, err}
		}()
		return result
	}

	var queued [notificationCapacity]<-chan tokenResult
	for i := range queued {
		queued[i] = startRequest()
	}
	deadline := time.Now().Add(entryTimeout)
	for len(ts.entered) < notificationCapacity {
		if time.Now().After(deadline) {
			t.Fatalf("arrival channel did not fill: %d of %d notifications", len(ts.entered), notificationCapacity)
		}
		time.Sleep(time.Millisecond)
	}

	excess := startRequest()
	deadline = time.Now().Add(entryTimeout)
	for ts.calls.Load() < notificationCapacity+1 {
		if time.Now().After(deadline) {
			t.Fatalf("token requests = %d, want %d", ts.calls.Load(), notificationCapacity+1)
		}
		time.Sleep(time.Millisecond)
	}
	ts.release()
	if r := receive(t, excess, "the fifth request"); r.err != nil || r.token != "token-5" {
		t.Fatalf("fifth request = %+v", r)
	}
	for _, result := range queued {
		if r := receive(t, result, "a queued request"); r.err != nil || r.token == "" {
			t.Fatalf("queued request = %+v", r)
		}
	}
	if got := len(ts.entered); got != notificationCapacity {
		t.Fatalf("queued notifications = %d, want %d", got, notificationCapacity)
	}
	if got := ts.calls.Load(); got != notificationCapacity+1 {
		t.Fatalf("token requests = %d, want %d", got, notificationCapacity+1)
	}
}

func TestTokenSourceCachesUntilShortlyBeforeExpiry(t *testing.T) {
	c := &clock{now: time.Date(2026, 11, 21, 10, 0, 0, 0, time.UTC)}
	ts := &tokenServer{t: t, expires: 3600}
	src := newSource(t, ts, c)
	ctx := context.Background()
	for range 3 {
		tok, err := src.Token(ctx)
		if err != nil || tok != "token-1" {
			t.Fatalf("token = %q, %v", tok, err)
		}
	}
	// Still cached just before the refresh point (expiry minus one minute).
	c.Advance(59*time.Minute - time.Second)
	if tok, _ := src.Token(ctx); tok != "token-1" {
		t.Fatalf("token before the refresh point = %q", tok)
	}
	c.Advance(time.Second)
	if tok, _ := src.Token(ctx); tok != "token-2" {
		t.Fatalf("token at the refresh point = %q", tok)
	}
	src.Invalidate()
	if tok, _ := src.Token(ctx); tok != "token-3" || ts.calls.Load() != 3 {
		t.Fatalf("token after invalidate = %q (calls %d)", tok, ts.calls.Load())
	}
}

type tokenResult struct {
	token string
	err   error
}

func tokenAsync(src *TokenSource, ctx context.Context) <-chan tokenResult {
	ch := make(chan tokenResult, 1)
	go func() {
		token, err := src.Token(ctx)
		ch <- tokenResult{token, err}
	}()
	return ch
}

func receive(t *testing.T, ch <-chan tokenResult, what string) tokenResult {
	t.Helper()
	select {
	case r := <-ch:
		return r
	case <-time.After(5 * time.Second):
		t.Fatalf("%s did not return", what)
		return tokenResult{}
	}
}

// entryTimeout bounds how long a test waits for the fake token endpoint to
// receive a request.
const entryTimeout = 5 * time.Second

// entryError waits until the fake token endpoint announces a request on
// entered. It returns a diagnostic instead when the refresh returned before
// reaching the endpoint (result holds the early token result) or no request
// arrived within timeout.
func entryError(entered <-chan struct{}, result <-chan tokenResult, phase string, timeout time.Duration) error {
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case <-entered:
		return nil
	case r := <-result:
		return fmt.Errorf("the token refresh returned before the endpoint received %s (token %q, error %v)", phase, r.token, r.err)
	case <-timer.C:
		return fmt.Errorf("the token endpoint did not receive %s within %s", phase, timeout)
	}
}

// awaitEntry fails the test with a bounded diagnostic when the expected
// request does not reach the fake token endpoint. Without it, a refresh that
// exits early would leave the test blocked on entered until the package
// timeout.
func awaitEntry(t *testing.T, entered <-chan struct{}, result <-chan tokenResult, phase string) {
	t.Helper()
	if err := entryError(entered, result, phase, entryTimeout); err != nil {
		t.Fatal(err)
	}
}

// waitForFlightWaiters blocks until n callers wait on the token request in
// progress, so a test acts only after a second caller joined the flight.
func waitForFlightWaiters(t *testing.T, src *TokenSource, n int) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for src.flightWaiters() < n {
		if time.Now().After(deadline) {
			t.Fatalf("%d callers did not wait on the token request (have %d)", n, src.flightWaiters())
		}
		time.Sleep(time.Millisecond)
	}
}

func TestTokenSourceWaiterCancelDoesNotEndTheSharedRefresh(t *testing.T) {
	c := &clock{now: time.Date(2026, 11, 21, 10, 0, 0, 0, time.UTC)}
	ts := &tokenServer{t: t, expires: 3600, block: make(chan struct{}), entered: make(chan struct{}, 4)}
	src := newSource(t, ts, c)

	first := tokenAsync(src, context.Background())
	awaitEntry(t, ts.entered, first, "the first caller's request")
	waiterCtx, cancel := context.WithCancel(context.Background())
	waiter := tokenAsync(src, waiterCtx)
	waitForFlightWaiters(t, src, 2) // the waiter joined the request before it is cancelled
	cancel()
	// The cancelled waiter returns while the request is still held open.
	if r := receive(t, waiter, "the cancelled waiter"); !errors.Is(r.err, context.Canceled) || r.token != "" {
		t.Fatalf("cancelled waiter = %+v", r)
	}
	select {
	case r := <-first:
		t.Fatalf("the first caller returned early: %+v", r)
	default:
	}
	// Invalidate does not wait for the request either.
	invalidated := make(chan struct{})
	go func() { src.Invalidate(); close(invalidated) }()
	select {
	case <-invalidated:
	case <-time.After(5 * time.Second):
		t.Fatal("Invalidate blocked behind the token request")
	}
	ts.release()
	// The first caller still gets the token of the request it started.
	if r := receive(t, first, "the first caller"); r.err != nil || r.token != "token-1" {
		t.Fatalf("first caller = %+v", r)
	}
}

// gatedDoneContext lets a test hold the waiter just before it selects
// between cancellation and refresh completion.
type gatedDoneContext struct {
	context.Context
	resume <-chan struct{}
}

func (ctx gatedDoneContext) Done() <-chan struct{} {
	<-ctx.resume
	return ctx.Context.Done()
}

func TestTokenSourceWaitersRejectCompletedRefreshAfterCancellation(t *testing.T) {
	ts := &tokenServer{t: t, expires: 3600, block: make(chan struct{}), entered: make(chan struct{}, 4)}
	src := newSource(t, ts, &clock{now: time.Now()})
	active := tokenAsync(src, context.Background())
	awaitEntry(t, ts.entered, active, "the active caller's request")

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	// Go may choose either ready select case. Use several waiters to exercise both.
	const waiterCount = 32
	resume := make(chan struct{})
	releaseWaiters := sync.OnceFunc(func() { close(resume) })
	defer releaseWaiters()
	waiterCtx := gatedDoneContext{Context: ctx, resume: resume}
	waiters := make([]<-chan tokenResult, waiterCount)
	for i := range waiters {
		waiters[i] = tokenAsync(src, waiterCtx)
	}
	waitForFlightWaiters(t, src, waiterCount+1)

	cancel()
	ts.release()
	if r := receive(t, active, "the active caller"); r.err != nil || r.token != "token-1" {
		t.Fatalf("active caller = %+v", r)
	}
	// The active caller received the token, so both select cases are ready now.
	releaseWaiters()
	for _, waiter := range waiters {
		if r := receive(t, waiter, "the canceled waiter"); r.token != "" || r.err != context.Canceled {
			t.Errorf("canceled waiter = %+v", r)
		}
	}
	if tok, err := src.Token(t.Context()); tok != "token-1" || err != nil || ts.calls.Load() != 1 {
		t.Fatalf("cached token = %q, %v (calls %d)", tok, err, ts.calls.Load())
	}
}

func TestTokenSourceWaiterDeadlineEndsWhileRefreshIsPending(t *testing.T) {
	ts := &tokenServer{t: t, expires: 3600, block: make(chan struct{}), entered: make(chan struct{}, 4)}
	src := newSource(t, ts, &clock{now: time.Now()})
	active := tokenAsync(src, context.Background())
	awaitEntry(t, ts.entered, active, "the active caller's request")

	// The deadline is controlled by the test: a wall-clock timeout could expire
	// before the waiter joins the flight on a slow scheduler, and Token then
	// returns before it registers as a waiter.
	ctx := newManualDeadlineContext(t.Context())
	waiter := tokenAsync(src, ctx)
	waitForFlightWaiters(t, src, 2)
	ctx.expire()
	if r := receive(t, waiter, "the waiter with a deadline"); r.token != "" || r.err != context.DeadlineExceeded {
		t.Fatalf("expired waiter = %+v", r)
	}
	if got := ts.calls.Load(); got != 1 {
		t.Fatalf("token requests while the refresh is held = %d, want 1", got)
	}

	ts.release()
	if r := receive(t, active, "the active caller"); r.err != nil || r.token != "token-1" {
		t.Fatalf("active caller = %+v", r)
	}
	if got := ts.calls.Load(); got != 1 {
		t.Fatalf("token requests = %d, want 1", got)
	}
}

// manualDeadlineContext reports context.DeadlineExceeded only after expire is
// called, so a test decides when a deadline ends without a wall-clock timer.
type manualDeadlineContext struct {
	context.Context
	done chan struct{}
	once sync.Once
}

func newManualDeadlineContext(parent context.Context) *manualDeadlineContext {
	return &manualDeadlineContext{Context: parent, done: make(chan struct{})}
}

func (c *manualDeadlineContext) expire() { c.once.Do(func() { close(c.done) }) }

func (c *manualDeadlineContext) Done() <-chan struct{} { return c.done }

func (c *manualDeadlineContext) Err() error {
	select {
	case <-c.done:
		return context.DeadlineExceeded
	default:
		return nil
	}
}

func TestTokenSourceRejectsCacheHitAfterCancellation(t *testing.T) {
	c := &clock{now: time.Now()}
	ts := &tokenServer{t: t, expires: 3600}
	src := newSource(t, ts, c)
	if tok, err := src.Token(t.Context()); tok != "token-1" || err != nil {
		t.Fatalf("initial token = %q, %v", tok, err)
	}

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	// End the context after Token begins to check the cached token.
	src.cfg.Now = func() time.Time {
		cancel()
		return c.Now()
	}
	if tok, err := src.Token(ctx); tok != "" || err != context.Canceled || ts.calls.Load() != 1 {
		t.Fatalf("canceled caller = %q, %v (calls %d)", tok, err, ts.calls.Load())
	}
}

func TestTokenSourceCallersShareOneRefreshAndTheCache(t *testing.T) {
	c := &clock{now: time.Date(2026, 11, 21, 10, 0, 0, 0, time.UTC)}
	ts := &tokenServer{t: t, expires: 3600, block: make(chan struct{}), entered: make(chan struct{}, 4)}
	src := newSource(t, ts, c)

	first := tokenAsync(src, context.Background())
	awaitEntry(t, ts.entered, first, "the first caller's request")
	second := tokenAsync(src, context.Background())
	waitForFlightWaiters(t, src, 2) // the second caller joined the request before it is released
	ts.release()
	for name, ch := range map[string]<-chan tokenResult{"first": first, "second": second} {
		if r := receive(t, ch, name); r.err != nil || r.token != "token-1" {
			t.Fatalf("%s caller = %+v", name, r)
		}
	}
	// A third caller reuses the cached token.
	if tok, err := src.Token(context.Background()); err != nil || tok != "token-1" || ts.calls.Load() != 1 {
		t.Fatalf("third caller = %q, %v (calls %d)", tok, err, ts.calls.Load())
	}
}

func TestTokenSourceCancelledCallerDoesNotStartARequest(t *testing.T) {
	c := &clock{now: time.Now()}
	ts := &tokenServer{t: t, expires: 3600}
	src := newSource(t, ts, c)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := src.Token(ctx); !errors.Is(err, context.Canceled) || ts.calls.Load() != 0 {
		t.Fatalf("cancelled caller: %v (calls %d)", err, ts.calls.Load())
	}
}

func TestTokenSourceInvalidateDuringRefreshStartsANewRefresh(t *testing.T) {
	c := &clock{now: time.Date(2026, 11, 21, 10, 0, 0, 0, time.UTC)}
	ts := &tokenServer{t: t, expires: 3600, block: make(chan struct{}), entered: make(chan struct{}, 4)}
	src := newSource(t, ts, c)

	stale := tokenAsync(src, context.Background())
	awaitEntry(t, ts.entered, stale, "the first request")
	src.Invalidate()
	fresh := tokenAsync(src, context.Background())
	awaitEntry(t, ts.entered, fresh, "a second request after the invalidation")
	ts.release()
	receive(t, stale, "the caller of the invalidated request")
	r := receive(t, fresh, "the caller of the new request")
	if r.err != nil || r.token != "token-2" {
		t.Fatalf("new request = %+v", r)
	}
	// Only the new request is cached.
	if tok, _ := src.Token(context.Background()); tok != "token-2" || ts.calls.Load() != 2 {
		t.Fatalf("cached token = %q (calls %d)", tok, ts.calls.Load())
	}
}

func TestTokenSourceShortLifetime(t *testing.T) {
	c := &clock{now: time.Date(2026, 11, 21, 10, 0, 0, 0, time.UTC)}
	ts := &tokenServer{t: t, expires: 60}
	src := newSource(t, ts, c)
	ctx := context.Background()
	if tok, _ := src.Token(ctx); tok != "token-1" {
		t.Fatal(tok)
	}
	c.Advance(29 * time.Second)
	if tok, _ := src.Token(ctx); tok != "token-1" {
		t.Fatalf("within half the lifetime: %q", tok)
	}
	c.Advance(time.Second)
	if tok, _ := src.Token(ctx); tok != "token-2" {
		t.Fatalf("after half the lifetime: %q", tok)
	}
}

func TestTokenSourceError(t *testing.T) {
	c := &clock{now: time.Now()}
	ts := &tokenServer{t: t, status: http.StatusUnauthorized, errorStr: "invalid_client"}
	src := newSource(t, ts, c)
	_, err := src.Token(context.Background())
	var te *TokenError
	if !errors.As(err, &te) || te.Status != http.StatusUnauthorized || te.Code != "invalid_client" {
		t.Fatalf("error = %v", err)
	}
	if strings.Contains(err.Error(), "s&cret") || strings.Contains(err.Error(), "secret-description") {
		t.Fatalf("the error leaks the response or the secret: %v", err)
	}
	ts.setErrorStr("<script>")
	if _, err := src.Token(context.Background()); !errors.As(err, &te) || te.Code != "" {
		t.Fatalf("unexpected error code kept: %v", err)
	}
}

// usageHandler is a fake UsageService that records the Authorization header
// and fails the first call with unauthenticated.
type usageHandler struct {
	accountsv1connect.UnimplementedUsageServiceHandler
	mu      sync.Mutex
	headers []string
}

func (h *usageHandler) ReportUsage(_ context.Context, req *connect.Request[accountsv1.ReportUsageRequest]) (*connect.Response[accountsv1.ReportUsageResponse], error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.headers = append(h.headers, req.Header().Get("Authorization"))
	if len(h.headers) == 1 {
		return nil, connect.NewError(connect.CodeUnauthenticated, errors.New("expired token"))
	}
	return connect.NewResponse(&accountsv1.ReportUsageResponse{}), nil
}

// headerSnapshot returns a copy of the recorded headers.
func (h *usageHandler) headerSnapshot() []string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]string(nil), h.headers...)
}

func TestUsageClientSendsTokenAndDropsRejectedToken(t *testing.T) {
	c := &clock{now: time.Now()}
	ts := &tokenServer{t: t, expires: 3600}
	src := newSource(t, ts, c)
	h := &usageHandler{}
	mux := http.NewServeMux()
	mux.Handle(accountsv1connect.NewUsageServiceHandler(h))
	api := httptest.NewServer(mux)
	defer api.Close()
	client := NewUsageClient(api.Client(), api.URL+"/", src)
	ctx := context.Background()
	if _, err := client.ReportUsage(ctx, connect.NewRequest(&accountsv1.ReportUsageRequest{})); connect.CodeOf(err) != connect.CodeUnauthenticated {
		t.Fatalf("first call: %v", err)
	}
	if _, err := client.ReportUsage(ctx, connect.NewRequest(&accountsv1.ReportUsageRequest{})); err != nil {
		t.Fatalf("second call: %v", err)
	}
	if headers := h.headerSnapshot(); len(headers) != 2 || headers[0] != "Bearer token-1" || headers[1] != "Bearer token-2" {
		t.Fatalf("headers = %v", headers)
	}
	// A failing token endpoint fails the call with unavailable.
	src.Invalidate()
	ts.setStatus(http.StatusServiceUnavailable, "")
	if _, err := client.ReportUsage(ctx, connect.NewRequest(&accountsv1.ReportUsageRequest{})); connect.CodeOf(err) != connect.CodeUnavailable {
		t.Fatalf("token failure: %v", err)
	}
}

func TestTokenSourceInvalidateTokenDropsOnlyTheRejectedToken(t *testing.T) {
	c := &clock{now: time.Date(2026, 11, 21, 10, 0, 0, 0, time.UTC)}
	ts := &tokenServer{t: t, expires: 3600}
	src := newSource(t, ts, c)
	ctx := context.Background()
	if tok, _ := src.Token(ctx); tok != "token-1" {
		t.Fatal(tok)
	}
	// A rejection of a token that is not cached, and an empty token, change
	// nothing.
	src.InvalidateToken("token-0")
	src.InvalidateToken("")
	if tok, _ := src.Token(ctx); tok != "token-1" || ts.calls.Load() != 1 {
		t.Fatalf("after a rejection of another token: %q (calls %d)", tok, ts.calls.Load())
	}
	// A rejection of the cached token drops it and allows a refresh.
	src.InvalidateToken("token-1")
	if tok, _ := src.Token(ctx); tok != "token-2" || ts.calls.Load() != 2 {
		t.Fatalf("after a rejection of the cached token: %q (calls %d)", tok, ts.calls.Load())
	}
	// The rejection of the superseded token is late and changes nothing.
	src.InvalidateToken("token-1")
	if tok, _ := src.Token(ctx); tok != "token-2" || ts.calls.Load() != 2 {
		t.Fatalf("after a late rejection: %q (calls %d)", tok, ts.calls.Load())
	}
}

// gatedUsageHandler is a fake UsageService that holds each call with the
// gated Authorization header until the test sends on reject, and then fails
// it with unauthenticated. A call with another header succeeds at once.
type gatedUsageHandler struct {
	accountsv1connect.UnimplementedUsageServiceHandler
	gated   string
	arrived chan struct{}
	reject  chan struct{}
	mu      sync.Mutex
	headers []string
}

func (h *gatedUsageHandler) ReportUsage(ctx context.Context, req *connect.Request[accountsv1.ReportUsageRequest]) (*connect.Response[accountsv1.ReportUsageResponse], error) {
	auth := req.Header().Get("Authorization")
	h.mu.Lock()
	h.headers = append(h.headers, auth)
	h.mu.Unlock()
	if auth != h.gated {
		return connect.NewResponse(&accountsv1.ReportUsageResponse{}), nil
	}
	h.arrived <- struct{}{}
	select {
	case <-h.reject:
		return nil, connect.NewError(connect.CodeUnauthenticated, errors.New("expired token"))
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// headerSnapshot returns a copy of the recorded headers.
func (h *gatedUsageHandler) headerSnapshot() []string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]string(nil), h.headers...)
}

func (h *gatedUsageHandler) lastHeader() string {
	headers := h.headerSnapshot()
	return headers[len(headers)-1]
}

// lateRejectionFixture runs two usage calls that both carry token-1, held by
// the fake API. Rejecting them one at a time reproduces a rejection that
// arrives after another call already replaced the token.
type lateRejectionFixture struct {
	ts     *tokenServer
	src    *TokenSource
	h      *gatedUsageHandler
	client accountsv1connect.UsageServiceClient
	calls  [2]chan error
}

func newGatedUsageClient(t *testing.T, src *TokenSource) (*gatedUsageHandler, accountsv1connect.UsageServiceClient) {
	t.Helper()
	h := &gatedUsageHandler{gated: "Bearer token-1", arrived: make(chan struct{}, 2), reject: make(chan struct{})}
	mux := http.NewServeMux()
	mux.Handle(accountsv1connect.NewUsageServiceHandler(h))
	api := httptest.NewServer(mux)
	t.Cleanup(api.Close)
	// Runs before api.Close, so a failed test never hangs on a held call.
	t.Cleanup(func() { close(h.reject) })
	return h, NewUsageClient(api.Client(), api.URL+"/", src)
}

func newLateRejectionFixture(t *testing.T) *lateRejectionFixture {
	t.Helper()
	c := &clock{now: time.Now()}
	f := &lateRejectionFixture{ts: &tokenServer{t: t, expires: 3600}}
	f.src = newSource(t, f.ts, c)
	f.h, f.client = newGatedUsageClient(t, f.src)
	for i := range f.calls {
		f.calls[i] = make(chan error, 1)
		go func() {
			_, err := f.client.ReportUsage(context.Background(), connect.NewRequest(&accountsv1.ReportUsageRequest{}))
			f.calls[i] <- err
		}()
	}
	for range f.calls {
		select {
		case <-f.h.arrived:
		case <-time.After(5 * time.Second):
			t.Fatal("a call with the first token did not reach the API")
		}
	}
	return f
}

// rejectOne makes the API reject one held call and returns that call's error.
func (f *lateRejectionFixture) rejectOne(t *testing.T) error {
	t.Helper()
	rpcErr, fixtureErr := f.waitForRejection(5 * time.Second)
	if fixtureErr != nil {
		t.Fatal(fixtureErr)
	}
	return rpcErr
}

func (f *lateRejectionFixture) waitForRejection(timeout time.Duration) (rpcErr, fixtureErr error) {
	timer := time.NewTimer(timeout)
	defer timer.Stop()

	select {
	case f.h.reject <- struct{}{}:
	case <-timer.C:
		return nil, errors.New("timed out sending the rejection to the fake API")
	}

	select {
	case err := <-f.calls[0]:
		return err, nil
	case err := <-f.calls[1]:
		return err, nil
	case <-timer.C:
		return nil, errors.New("timed out waiting for the rejected RPC result")
	}
}

func TestLateRejectionFixtureDeadline(t *testing.T) {
	const timeout = 20 * time.Millisecond

	t.Run("no rejection recipient", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			f := &lateRejectionFixture{
				h:     &gatedUsageHandler{reject: make(chan struct{})},
				calls: [2]chan error{make(chan error, 1), make(chan error, 1)},
			}
			f.calls[0] <- errors.New("early RPC result")

			start := time.Now()
			rpcErr, fixtureErr := f.waitForRejection(timeout)
			if rpcErr != nil || fixtureErr == nil || fixtureErr.Error() != "timed out sending the rejection to the fake API" {
				t.Fatalf("RPC error = %v, fixture error = %v", rpcErr, fixtureErr)
			}
			if elapsed := time.Since(start); elapsed != timeout {
				t.Fatalf("send wait = %v, want %v", elapsed, timeout)
			}
		})
	})

	t.Run("no RPC result", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			f := &lateRejectionFixture{
				h:     &gatedUsageHandler{reject: make(chan struct{})},
				calls: [2]chan error{make(chan error, 1), make(chan error, 1)},
			}
			go func() {
				time.Sleep(timeout / 2)
				<-f.h.reject
			}()

			start := time.Now()
			rpcErr, fixtureErr := f.waitForRejection(timeout)
			if rpcErr != nil || fixtureErr == nil || fixtureErr.Error() != "timed out waiting for the rejected RPC result" {
				t.Fatalf("RPC error = %v, fixture error = %v", rpcErr, fixtureErr)
			}
			if elapsed := time.Since(start); elapsed != timeout {
				t.Fatalf("combined send and result wait = %v, want %v", elapsed, timeout)
			}
		})
	})
}

// followUpTimeout bounds each synchronous follow-up call. A follow-up that
// wrongly carries the gated token is held by the fake API; the bound turns that
// hang into a local error before the fixture cleanup releases the gate.
const followUpTimeout = 5 * time.Second

// reportUsageWithin makes one usage call under its own timeout that is
// cancelled after the call.
func reportUsageWithin(t *testing.T, client accountsv1connect.UsageServiceClient, timeout time.Duration) error {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), timeout)
	defer cancel()
	_, err := client.ReportUsage(ctx, connect.NewRequest(&accountsv1.ReportUsageRequest{}))
	return err
}

// followUpBudget is the deadline of a follow-up that the fake API holds. It
// leaves room for the request to reach the handler before it expires.
const followUpBudget = time.Second

// heldCallError waits until the fake API announces a held call on arrived and
// then returns the RPC error of that call. It returns a fixture error instead
// when the call returned without reaching the handler, because such a result
// says nothing about the gate. Each wait is bounded by timeout.
func heldCallError(arrived <-chan struct{}, result <-chan error, timeout time.Duration) (rpcErr, fixtureErr error) {
	timer := time.NewTimer(timeout)
	defer timer.Stop()

	select {
	case <-arrived:
	case err := <-result:
		// Both channels can be ready when this goroutine runs late.
		select {
		case <-arrived:
			return err, nil
		default:
			return nil, fmt.Errorf("missing arrival: the call returned before the fake API received it: %v", err)
		}
	case <-timer.C:
		return nil, fmt.Errorf("missing arrival: the fake API did not receive the call within %s", timeout)
	}

	select {
	case err := <-result:
		return err, nil
	case <-timer.C:
		return nil, fmt.Errorf("the held call did not return within %s", timeout)
	}
}

func TestUsageClientFollowUpOnTheGatedTokenFailsWithinTheBound(t *testing.T) {
	f := newLateRejectionFixture(t)
	// The cache still holds token-1, so this follow-up reaches the gate and is
	// held until its own timeout ends it.
	start := time.Now()
	result := make(chan error, 1)
	go func() { result <- reportUsageWithin(t, f.client, followUpBudget) }()
	err, fixtureErr := heldCallError(f.h.arrived, result, followUpTimeout)
	if fixtureErr != nil {
		t.Fatal(fixtureErr)
	}
	if err == nil || connect.CodeOf(err) != connect.CodeDeadlineExceeded {
		t.Fatalf("follow-up on the gated token: %v, want a deadline error", err)
	}
	if elapsed := time.Since(start); elapsed > followUpTimeout {
		t.Fatalf("follow-up on the gated token took %v, want less than %v", elapsed, followUpTimeout)
	}
	// Cleanup closes the gate; the held calls must not block fixture shutdown.
}

func TestUsageClientFollowUpThatExpiresBeforeEntryIsReportedAsMissingArrival(t *testing.T) {
	f := newLateRejectionFixture(t)
	// A spent budget ends the call before it can reach the handler.
	result := make(chan error, 1)
	result <- reportUsageWithin(t, f.client, 0)
	rpcErr, fixtureErr := heldCallError(f.h.arrived, result, followUpTimeout)
	if rpcErr != nil || fixtureErr == nil || !strings.Contains(fixtureErr.Error(), "missing arrival: the call returned before the fake API received it") {
		t.Fatalf("RPC error = %v, fixture error = %v", rpcErr, fixtureErr)
	}
}

func TestUsageClientLateRejectionKeepsTheReplacementToken(t *testing.T) {
	f := newLateRejectionFixture(t)
	if err := f.rejectOne(t); connect.CodeOf(err) != connect.CodeUnauthenticated {
		t.Fatalf("first rejection: %v", err)
	}
	// A later call gets and caches the replacement token.
	if err := reportUsageWithin(t, f.client, followUpTimeout); err != nil {
		t.Fatalf("call with the replacement: %v", err)
	}
	if got := f.h.lastHeader(); got != "Bearer token-2" || f.ts.calls.Load() != 2 {
		t.Fatalf("replacement call used %q (token requests %d)", got, f.ts.calls.Load())
	}
	// The token endpoint is down from now on, and the late rejection of the
	// first token arrives.
	f.ts.setStatus(http.StatusServiceUnavailable, "temporarily_unavailable")
	if err := f.rejectOne(t); connect.CodeOf(err) != connect.CodeUnauthenticated {
		t.Fatalf("late rejection: %v", err)
	}
	if err := reportUsageWithin(t, f.client, followUpTimeout); err != nil {
		t.Fatalf("call after the late rejection: %v", err)
	}
	if got := f.h.lastHeader(); got != "Bearer token-2" || f.ts.calls.Load() != 2 {
		t.Fatalf("call after the late rejection used %q (token requests %d)", got, f.ts.calls.Load())
	}
}

func TestUsageClientLateRejectionKeepsTheReplacementRefreshInProgress(t *testing.T) {
	f := newLateRejectionFixture(t)
	if err := f.rejectOne(t); connect.CodeOf(err) != connect.CodeUnauthenticated {
		t.Fatalf("first rejection: %v", err)
	}
	// Hold the replacement token request. No token request is in progress
	// here, so setting the gate cannot race with the endpoint.
	f.ts.setGate(make(chan struct{}), make(chan struct{}, 4))
	replacement := tokenAsync(f.src, context.Background())
	awaitEntry(t, f.ts.entered, replacement, "the replacement request")
	if err := f.rejectOne(t); connect.CodeOf(err) != connect.CodeUnauthenticated {
		t.Fatalf("late rejection: %v", err)
	}
	f.ts.release()
	if r := receive(t, replacement, "the replacement request"); r.err != nil || r.token != "token-2" {
		t.Fatalf("replacement = %+v", r)
	}
	// The replacement request still caches its token, and the late rejection
	// did not start a third request.
	if tok, err := f.src.Token(context.Background()); err != nil || tok != "token-2" || f.ts.calls.Load() != 2 {
		t.Fatalf("cached token = %q, %v (token requests %d)", tok, err, f.ts.calls.Load())
	}
}

// sendRejection hands the rejection to the fake API's held call. The send
// blocks until the handler receives it, so it is bounded: if the call already
// returned (for example because the request failed after it signalled its
// arrival), the early result is reported at once, and a handler that never
// receives fails the fixture after timeout instead of hanging the test.
func sendRejection(h *gatedUsageHandler, report <-chan error, timeout time.Duration) error {
	timer := time.NewTimer(timeout)
	defer timer.Stop()

	select {
	case h.reject <- struct{}{}:
		return nil
	case err := <-report:
		return fmt.Errorf("ReportUsage returned before the rejection was sent: %v", err)
	case <-timer.C:
		return errors.New("timed out sending the rejection to the fake API")
	}
}

func TestSendRejectionFixtureBounds(t *testing.T) {
	const timeout = 20 * time.Millisecond

	t.Run("receiver holds the call", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			h := &gatedUsageHandler{reject: make(chan struct{})}
			got := make(chan struct{})
			go func() {
				<-h.reject
				close(got)
			}()
			if err := sendRejection(h, make(chan error, 1), timeout); err != nil {
				t.Fatalf("sendRejection: %v", err)
			}
			<-got
		})
	})

	t.Run("worker already returned", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			h := &gatedUsageHandler{reject: make(chan struct{})}
			report := make(chan error, 1)
			report <- errors.New("early worker result")

			start := time.Now()
			err := sendRejection(h, report, timeout)
			if err == nil || !strings.Contains(err.Error(), "early worker result") {
				t.Fatalf("sendRejection = %v, want the early worker result", err)
			}
			if elapsed := time.Since(start); elapsed != 0 {
				t.Fatalf("early result wait = %v, want none", elapsed)
			}
			// The cleanup of newGatedUsageClient still runs.
			close(h.reject)
		})
	})

	t.Run("no receiver and no result", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			h := &gatedUsageHandler{reject: make(chan struct{})}

			start := time.Now()
			err := sendRejection(h, make(chan error, 1), timeout)
			if err == nil || err.Error() != "timed out sending the rejection to the fake API" {
				t.Fatalf("sendRejection = %v", err)
			}
			if elapsed := time.Since(start); elapsed != timeout {
				t.Fatalf("send wait = %v, want %v", elapsed, timeout)
			}
		})
	})
}

func TestUsageClientRejectionKeepsTheTimeBasedRefreshInProgress(t *testing.T) {
	c := &clock{now: time.Now()}
	ts := &tokenServer{t: t, expires: 3600}
	src := newSource(t, ts, c)
	h, client := newGatedUsageClient(t, src)
	ctx := t.Context()
	report := make(chan error, 1)
	go func() {
		_, err := client.ReportUsage(ctx, connect.NewRequest(&accountsv1.ReportUsageRequest{}))
		report <- err
	}()
	select {
	case <-h.arrived:
	case err := <-report:
		t.Fatalf("ReportUsage returned before reaching Accounts with token-1: %v", err)
	case <-time.After(entryTimeout):
		t.Fatal("ReportUsage with token-1 did not reach Accounts")
	}

	ts.setGate(make(chan struct{}), make(chan struct{}, 4))
	c.Advance(59 * time.Minute)
	refresh := tokenAsync(src, ctx)
	awaitEntry(t, ts.entered, refresh, "the time-based refresh")

	if err := sendRejection(h, report, entryTimeout); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-report:
		if connect.CodeOf(err) != connect.CodeUnauthenticated {
			t.Fatalf("ReportUsage rejection = %v", err)
		}
	case <-time.After(entryTimeout):
		t.Fatal("ReportUsage did not return after Accounts rejected token-1")
	}

	waiter := tokenAsync(src, ctx)
	waitForFlightWaiters(t, src, 2)
	ts.release()
	if r := receive(t, refresh, "the caller that started the refresh"); r.err != nil || r.token != "token-2" {
		t.Fatalf("refresh = %+v", r)
	}
	if r := receive(t, waiter, "the caller that joined the refresh"); r.err != nil || r.token != "token-2" {
		t.Fatalf("waiter = %+v", r)
	}
	if tok, err := src.Token(ctx); err != nil || tok != "token-2" || ts.calls.Load() != 2 {
		t.Fatalf("cached token = %q, %v (token requests %d)", tok, err, ts.calls.Load())
	}
}

func TestTokenSourceRejectsMalformedSuccessfulResponse(t *testing.T) {
	bodies := map[string]string{
		"expires_in as a string":    `{"access_token":"leaked-token","token_type":"Bearer","expires_in":"3600"}`,
		"token_type as a number":    `{"access_token":"leaked-token","token_type":7,"expires_in":3600}`,
		"access_token as an object": `{"access_token":{"v":"leaked-token"},"token_type":"Bearer","expires_in":3600}`,
		"truncated document":        `{"access_token":"leaked-token","token_type":"Bearer"`,
	}
	for name, body := range bodies {
		t.Run(name, func(t *testing.T) {
			c := &clock{now: time.Date(2026, 11, 21, 10, 0, 0, 0, time.UTC)}
			ts := &tokenServer{t: t, expires: 3600, body: body}
			src := newSource(t, ts, c)
			ctx := context.Background()
			tok, err := src.Token(ctx)
			if err == nil || tok != "" {
				t.Fatalf("token = %q, %v", tok, err)
			}
			var te *TokenError
			if errors.As(err, &te) {
				t.Fatalf("a malformed 200 response is no OAuth error: %v", err)
			}
			for _, leak := range []string{"leaked-token", "s&cret", "3600", "Bearer"} {
				if strings.Contains(err.Error(), leak) {
					t.Fatalf("the error leaks %q: %v", leak, err)
				}
			}
			// Nothing was cached: the next call asks the endpoint again,
			// and a valid response then succeeds.
			if _, err := src.Token(ctx); err == nil || ts.calls.Load() != 2 {
				t.Fatalf("second call: %v (calls %d)", err, ts.calls.Load())
			}
			ts.setBody("")
			if tok, err := src.Token(ctx); err != nil || tok != "token-3" {
				t.Fatalf("token after a valid response = %q, %v", tok, err)
			}
			if tok, _ := src.Token(ctx); tok != "token-3" || ts.calls.Load() != 3 {
				t.Fatalf("valid token is cached: %q (calls %d)", tok, ts.calls.Load())
			}
		})
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

func TestTokenSourceResponseSizeLimit(t *testing.T) {
	t.Parallel()

	const valid = `{"access_token":"initial-token","token_type":"Bearer","expires_in":3600}`
	const oauthError = `{"error":"invalid_client","error_description":"private detail"}`
	for _, tc := range []struct {
		name          string
		status        int
		body          string
		size          int
		contentLength int64
		wantErrorCode string
	}{
		{name: "below limit", status: http.StatusOK, body: valid, size: maxTokenResponse - 1, contentLength: -1},
		{name: "at limit", status: http.StatusOK, body: valid, size: maxTokenResponse, contentLength: -1},
		{name: "above limit", status: http.StatusOK, body: valid, size: maxTokenResponse * 2, contentLength: -1},
		{name: "above limit with short declared length", status: http.StatusOK, body: valid, size: maxTokenResponse + 1, contentLength: int64(len(valid))},
		{name: "above limit OAuth error", status: http.StatusUnauthorized, body: oauthError, size: maxTokenResponse * 2, contentLength: -1},
		{name: "at limit OAuth error", status: http.StatusUnauthorized, body: oauthError, size: maxTokenResponse, contentLength: -1, wantErrorCode: "invalid_client"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			body := strings.NewReader(tc.body + strings.Repeat(" ", tc.size-len(tc.body)))
			calls := 0
			client := &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
				calls++
				if calls == 1 {
					return &http.Response{StatusCode: tc.status, ContentLength: tc.contentLength, Body: io.NopCloser(body)}, nil
				}
				return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(`{"access_token":"retry-token"}`))}, nil
			})}
			src := NewTokenSource(TokenConfig{Endpoint: "http://token.test", HTTPClient: client})
			ctx := t.Context()
			token, err := src.Token(ctx)
			if read, want := tc.size-body.Len(), min(tc.size, maxTokenResponse+1); read != want {
				t.Errorf("read %d bytes, want %d", read, want)
			}
			if tc.status != http.StatusOK {
				want := TokenError{Status: tc.status, Code: tc.wantErrorCode}
				var tokenErr *TokenError
				if token != "" || !errors.As(err, &tokenErr) || *tokenErr != want || err.Error() != want.Error() {
					t.Fatalf("token = %q, error = %v, want empty token and %q", token, err, want.Error())
				}
				return
			}
			wantToken, wantCalls := "initial-token", 1
			if tc.size > maxTokenResponse {
				if token != "" || err != errMalformedTokenResponse {
					t.Fatalf("token = %q, error = %v, want empty token and %q", token, err, errMalformedTokenResponse)
				}
				wantToken, wantCalls = "retry-token", 2
			} else if token != wantToken || err != nil {
				t.Fatalf("token = %q, error = %v, want %q", token, err, wantToken)
			}
			for range 2 {
				if token, err := src.Token(ctx); token != wantToken || err != nil || calls != wantCalls {
					t.Fatalf("token = %q, error = %v, fetches = %d, want %q after %d fetches", token, err, calls, wantToken, wantCalls)
				}
			}
		})
	}
}

func TestTokenSourceAcceptsValidDocumentWithoutTokenTypeOrExpiry(t *testing.T) {
	c := &clock{now: time.Date(2026, 11, 21, 10, 0, 0, 0, time.UTC)}
	ts := &tokenServer{t: t, body: `{"access_token":"plain-token"}`}
	src := newSource(t, ts, c)
	ctx := context.Background()
	if tok, err := src.Token(ctx); err != nil || tok != "plain-token" {
		t.Fatalf("token = %q, %v", tok, err)
	}
	// A missing expiry caches the token for 2*refreshMargin, refreshed
	// at half of that (one minute).
	c.Advance(refreshMargin - time.Second)
	if _, err := src.Token(ctx); err != nil || ts.calls.Load() != 1 {
		t.Fatalf("within the brief lifetime: %v (calls %d)", err, ts.calls.Load())
	}
	c.Advance(time.Second)
	if _, err := src.Token(ctx); err != nil || ts.calls.Load() != 2 {
		t.Fatalf("after the brief lifetime: %v (calls %d)", err, ts.calls.Load())
	}
}

func TestTokenSourceIgnoresDecodeErrorOfAnErrorResponse(t *testing.T) {
	c := &clock{now: time.Now()}
	ts := &tokenServer{t: t, status: http.StatusBadRequest, errorStr: "invalid_scope"}
	src := newSource(t, ts, c)
	var te *TokenError
	if _, err := src.Token(context.Background()); !errors.As(err, &te) || te.Status != http.StatusBadRequest || te.Code != "invalid_scope" {
		t.Fatalf("error = %v", err)
	}
	// A type mismatch next to a valid code still yields the code, and an
	// undecodable body yields none, without a decode diagnostic.
	ts.setBody(`{"error":"invalid_client","expires_in":"x"}`)
	if _, err := src.Token(context.Background()); !errors.As(err, &te) || te.Code != "invalid_client" {
		t.Fatalf("error with a type mismatch = %v", err)
	}
	ts.setBody(`not json`)
	if _, err := src.Token(context.Background()); !errors.As(err, &te) || te.Status != http.StatusBadRequest || te.Code != "" {
		t.Fatalf("error with an undecodable body = %v", err)
	}
}

func TestEntryErrorReportsAnEarlyRefreshResult(t *testing.T) {
	entered := make(chan struct{}, 1)
	result := make(chan tokenResult, 1)
	result <- tokenResult{err: errors.New("token endpoint unreachable")}
	err := entryError(entered, result, "the first request", time.Minute)
	if err == nil || !strings.Contains(err.Error(), "returned before the endpoint received the first request") || !strings.Contains(err.Error(), "error token endpoint unreachable") {
		t.Fatalf("diagnostic = %v", err)
	}
}

func TestEntryErrorReportsAMissingRequest(t *testing.T) {
	start := time.Now()
	err := entryError(make(chan struct{}, 1), make(chan tokenResult, 1), "a second request", 20*time.Millisecond)
	if err == nil || !strings.Contains(err.Error(), "did not receive a second request") {
		t.Fatalf("diagnostic = %v", err)
	}
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Fatalf("the wait was not bounded: %s", elapsed)
	}
}

func TestEntryErrorAcceptsAnAnnouncedRequest(t *testing.T) {
	entered := make(chan struct{}, 1)
	entered <- struct{}{}
	if err := entryError(entered, make(chan tokenResult, 1), "a request", time.Minute); err != nil {
		t.Fatalf("diagnostic = %v", err)
	}
}
