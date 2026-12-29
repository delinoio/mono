// SPDX-License-Identifier: FSL-1.1-ALv2

package logtojwt

import (
	"bytes"
	"context"
	"crypto/x509"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	jose "github.com/go-jose/go-jose/v4"
)

type responseGate struct {
	started chan context.Context
	release func()
}

type cacheFixture struct {
	now      time.Time
	elapsed  atomic.Int64
	requests atomic.Int32
	response atomic.Pointer[func(http.ResponseWriter, *http.Request)]
	config   Config
}

func newCacheFixture(t *testing.T, keys ...jose.JSONWebKey) *cacheFixture {
	t.Helper()
	f := &cacheFixture{now: time.Unix(1_800_000_000, 0).UTC()}
	f.serveKeys(t, keys...)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.requests.Add(1)
		(*f.response.Load())(w, r)
	}))
	t.Cleanup(server.Close)
	f.config = Config{
		Issuer: testIssuer, Audience: testAudience, JWKSURL: server.URL,
		Now: func() time.Time { return f.now.Add(time.Duration(f.elapsed.Load())) },
	}
	return f
}

func (f *cacheFixture) serve(status int, body []byte) {
	handler := func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(status)
		_, _ = w.Write(body)
	}
	f.response.Store(&handler)
}

func (f *cacheFixture) serveKeys(t *testing.T, keys ...jose.JSONWebKey) {
	t.Helper()
	f.serve(http.StatusOK, encodeKeys(t, keys...))
}

func (f *cacheFixture) park(t *testing.T, keys ...jose.JSONWebKey) responseGate {
	t.Helper()
	release := make(chan struct{})
	gate := responseGate{started: make(chan context.Context, 32), release: sync.OnceFunc(func() { close(release) })}
	t.Cleanup(gate.release)
	body := encodeKeys(t, keys...)
	handler := func(w http.ResponseWriter, r *http.Request) {
		gate.started <- r.Context()
		select {
		case <-release:
			_, _ = w.Write(body)
		case <-r.Context().Done():
		}
	}
	f.response.Store(&handler)
	return gate
}

func (f *cacheFixture) advance(d time.Duration) { f.elapsed.Add(int64(d)) }

func encodeKeys(t *testing.T, keys ...jose.JSONWebKey) []byte {
	t.Helper()
	body, err := json.Marshal(jose.JSONWebKeySet{Keys: keys})
	if err != nil {
		t.Fatal(err)
	}
	return body
}

func validateAsync(v *Validator, ctx context.Context, raw string) <-chan error {
	result := make(chan error, 1)
	go func() {
		_, err := v.Validate(ctx, raw)
		result <- err
	}()
	return result
}

func waitFor[T any](t *testing.T, result <-chan T) T {
	t.Helper()
	select {
	case value := <-result:
		return value
	case <-time.After(jwksStartTimeout):
		t.Fatal("timed out waiting for test signal")
		var zero T
		return zero
	}
}

func validateOK(t *testing.T, v *Validator, ctx context.Context, raw string) {
	t.Helper()
	if err := waitFor(t, validateAsync(v, ctx, raw)); err != nil {
		t.Fatal(err)
	}
}

func assertRequests(t *testing.T, f *cacheFixture, want int32) {
	t.Helper()
	if got := f.requests.Load(); got != want {
		t.Fatalf("JWKS requests = %d, want %d", got, want)
	}
}

// observedContext signals after Validate registers with singleflight and
// reaches the select on the caller context.
type observedContext struct {
	context.Context
	waiting chan struct{}
}

func (c observedContext) Done() <-chan struct{} {
	close(c.waiting)
	return c.Context.Done()
}

func TestConcurrentMissSharesFetch(t *testing.T) {
	t.Parallel()
	key := newEdKey(t, "key")
	f := newCacheFixture(t, key.Public())
	gate := f.park(t, key.Public())
	v := NewValidator(f.config)
	raw := signToken(t, jose.EdDSA, key, "at+jwt", testClaims(f.now))

	const callers = 20
	var results [callers]<-chan error
	for i := range results {
		ctx := observedContext{Context: t.Context(), waiting: make(chan struct{})}
		results[i] = validateAsync(v, ctx, raw)
		waitFor(t, ctx.waiting)
	}
	first, err := waitForJWKSStart(gate.started, results[0], jwksStartTimeout)
	if err != nil {
		t.Fatal(err)
	}
	results[0] = first
	assertRequests(t, f, 1)
	gate.release()
	for _, result := range results {
		if err := waitFor(t, result); err != nil {
			t.Fatal(err)
		}
	}
	assertRequests(t, f, 1)
}

func TestCanceledWaitLeavesFetchRunning(t *testing.T) {
	t.Parallel()
	for _, canceledCaller := range []string{"waiter", "starter"} {
		t.Run(canceledCaller, func(t *testing.T) {
			key := newEdKey(t, "key")
			f := newCacheFixture(t, key.Public())
			gate := f.park(t, key.Public())
			v := NewValidator(f.config)
			raw := signToken(t, jose.EdDSA, key, "at+jwt", testClaims(f.now))
			canceledCtx, cancel := context.WithCancel(t.Context())
			defer cancel()

			leaderCtx := t.Context()
			if canceledCaller == "starter" {
				leaderCtx = canceledCtx
			}
			leader := validateAsync(v, leaderCtx, raw)
			requestCtx := waitFor(t, gate.started)
			canceled := leader
			if canceledCaller == "waiter" {
				waiter := observedContext{Context: canceledCtx, waiting: make(chan struct{})}
				canceled = validateAsync(v, waiter, raw)
				waitFor(t, waiter.waiting)
			}
			cancel()
			assertReason(t, waitFor(t, canceled), RejectUnknownKey, context.Canceled)
			if err := requestCtx.Err(); err != nil {
				t.Fatalf("fetch context ended: %v", err)
			}
			gate.release()
			if canceledCaller == "waiter" {
				if err := waitFor(t, leader); err != nil {
					t.Fatal(err)
				}
			}
			validateOK(t, v, t.Context(), raw)
			assertRequests(t, f, 1)
		})
	}
}

// endingContext runs end inside the Done call that the key lookup makes when
// it starts to wait for the shared fetch, so the test controls what is ready
// when the waiter resumes.
type endingContext struct {
	context.Context
	once sync.Once
	end  func()
}

func (c *endingContext) Done() <-chan struct{} {
	c.once.Do(c.end)
	return c.Context.Done()
}

// expiringContext is a context whose deadline passes only when expire closes
// its channel. A wall-clock deadline can pass before the key lookup of a slow
// host waits for the fetch, so the lookup never releases the fetch.
type expiringContext struct {
	context.Context
	expired chan struct{}
}

func (c expiringContext) Done() <-chan struct{} { return c.expired }

func (c expiringContext) Err() error {
	select {
	case <-c.expired:
		return context.DeadlineExceeded
	default:
		return nil
	}
}

// waitForFetchEnd blocks until the shared fetch has recorded its outcome and
// the result has had time to reach the waiters of the fetch.
func waitForFetchEnd(t *testing.T, v *Validator) {
	t.Helper()
	deadline := time.Now().Add(jwksStartTimeout)
	for {
		v.mu.Lock()
		fetching := v.fetching
		v.mu.Unlock()
		if !fetching {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("timed out waiting for the shared fetch to end")
		}
		time.Sleep(time.Millisecond)
	}
	// The singleflight group sends the result after the fetch function
	// returns. The wait lets that send finish before the waiter resumes.
	time.Sleep(20 * time.Millisecond)
}

func TestCallerContextEndWinsOverReadySharedFailure(t *testing.T) {
	t.Parallel()
	// The select in key picks at random when the context of the caller and the
	// shared result are both ready, so each case repeats to cover both picks.
	const repetitions = 20
	cases := []struct {
		name string
		// context returns the context of the waiter and a function that ends it.
		context func(t *testing.T) (context.Context, func())
		want    error
	}{
		{"canceled", func(t *testing.T) (context.Context, func()) {
			ctx, cancel := context.WithCancel(t.Context())
			t.Cleanup(cancel)
			return ctx, cancel
		}, context.Canceled},
		{"deadline", func(t *testing.T) (context.Context, func()) {
			ctx := expiringContext{Context: t.Context(), expired: make(chan struct{})}
			return ctx, func() { close(ctx.expired) }
		}, context.DeadlineExceeded},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			for range repetitions {
				key := newEdKey(t, "key")
				f := newCacheFixture(t, key.Public())
				v := NewValidator(f.config)
				raw := signToken(t, jose.EdDSA, key, "at+jwt", testClaims(f.now))
				release := make(chan struct{})
				releaseFetch := sync.OnceFunc(func() { close(release) })
				started := make(chan struct{}, 1)
				handler := func(w http.ResponseWriter, _ *http.Request) {
					started <- struct{}{}
					<-release
					w.WriteHeader(http.StatusServiceUnavailable)
				}
				f.response.Store(&handler)
				t.Cleanup(releaseFetch)

				// The live caller starts the shared fetch and keeps waiting.
				live := validateAsync(v, t.Context(), raw)
				waitFor(t, started)
				base, end := tc.context(t)
				waiter := &endingContext{Context: base, end: func() {
					end()
					releaseFetch()
					waitForFetchEnd(t, v)
				}}
				got := waitFor(t, validateAsync(v, waiter, raw))
				assertReason(t, got, RejectUnknownKey, tc.want)

				// The live caller still gets the ordinary failure of the fetch.
				liveErr := waitFor(t, live)
				assertReason(t, liveErr, RejectUnknownKey, nil)
				if errors.Is(liveErr, context.Canceled) || errors.Is(liveErr, context.DeadlineExceeded) {
					t.Fatalf("live caller error = %v, want the fetch failure", liveErr)
				}
				assertRequests(t, f, 1)
			}
		})
	}
}

func TestAlreadyCanceledCallerUsesOnlyCachedKeys(t *testing.T) {
	t.Parallel()
	key := newEdKey(t, "key")
	f := newCacheFixture(t, key.Public())
	v := NewValidator(f.config)
	raw := signToken(t, jose.EdDSA, key, "at+jwt", testClaims(f.now))
	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	assertReason(t, waitFor(t, validateAsync(v, ctx, raw)), RejectUnknownKey, context.Canceled)
	assertRequests(t, f, 0)
	attempted, _ := refreshTimes(v)
	if !attempted.IsZero() {
		t.Fatalf("canceled miss set attempt time to %v", attempted)
	}
	validateOK(t, v, t.Context(), raw)
	f.advance(refreshInterval + time.Second)
	validateOK(t, v, ctx, raw)
	assertRequests(t, f, 1)
	if got, _ := refreshTimes(v); got != f.now {
		t.Fatalf("canceled cache hit changed attempt time to %v", got)
	}
}

func TestCooldownAfterFailedOrEmptyRefresh(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name        string
		status      int
		body        string
		cooldownErr error
	}{
		{"HTTP error", http.StatusInternalServerError, "", errKeySetUnavailable},
		{"empty set", http.StatusOK, `{"keys":[]}`, errUnknownKeyID},
		{"malformed JSON", http.StatusOK, `{invalid}`, errKeySetUnavailable},
	} {
		t.Run(tc.name, func(t *testing.T) {
			key := newEdKey(t, "key")
			f := newCacheFixture(t, key.Public())
			f.serve(tc.status, []byte(tc.body))
			v := NewValidator(f.config)
			raw := signToken(t, jose.EdDSA, key, "at+jwt", testClaims(f.now))

			assertReason(t, waitFor(t, validateAsync(v, t.Context(), raw)), RejectUnknownKey, nil)
			f.serveKeys(t, key.Public())
			f.advance(59 * time.Second)
			assertReason(t, waitFor(t, validateAsync(v, t.Context(), raw)), RejectUnknownKey, tc.cooldownErr)
			if result := waitFor(t, v.refresh(t.Context())); !errors.Is(result.Err, tc.cooldownErr) {
				t.Fatalf("refresh during cooldown = %v, want %v", result.Err, tc.cooldownErr)
			}
			assertRequests(t, f, 1)
			f.advance(time.Second)
			validateOK(t, v, t.Context(), raw)
			unknown := signToken(t, jose.EdDSA, newEdKey(t, "unknown"), "at+jwt", testClaims(f.now))
			assertReason(t, waitFor(t, validateAsync(v, t.Context(), unknown)), RejectUnknownKey, errUnknownKeyID)
			assertRequests(t, f, 2)
		})
	}
}

func TestRefreshIntervalStartsAtLoadCompletion(t *testing.T) {
	t.Parallel()
	key := newEdKey(t, "key")
	rotated := newEdKey(t, "rotated")
	f := newCacheFixture(t, key.Public())
	initial := f.park(t, key.Public())
	v := NewValidator(f.config)
	raw := signToken(t, jose.EdDSA, key, "at+jwt", testClaims(f.now))

	result := validateAsync(v, t.Context(), raw)
	waitFor(t, initial.started)
	f.advance(time.Minute)
	initial.release()
	if err := waitFor(t, result); err != nil {
		t.Fatal(err)
	}
	if attempted, loaded := refreshTimes(v); attempted != f.now || loaded != f.config.Now() {
		t.Fatalf("attempted at %v, loaded at %v", attempted, loaded)
	}

	refresh := f.park(t, rotated.Public())
	f.advance(refreshInterval)
	validateOK(t, v, t.Context(), raw)
	assertRequests(t, f, 1)
	f.advance(time.Second)
	validateOK(t, v, t.Context(), raw)
	waitFor(t, refresh.started)
	validateOK(t, v, t.Context(), raw)
	assertRequests(t, f, 2)
	refresh.release()
	validateOK(t, v, t.Context(), signToken(t, jose.EdDSA, rotated, "at+jwt", testClaims(f.now)))
	assertReason(t, waitFor(t, validateAsync(v, t.Context(), raw)), RejectUnknownKey, errUnknownKeyID)
	assertRequests(t, f, 2)
}

func TestHungEndpointBlocksOnlyUncachedKeys(t *testing.T) {
	t.Parallel()
	// Both cases hold the refresh for an uncached key. The independence case
	// uses the production fetch timeout so the deadline cannot fire while it
	// asserts that cached validation still completes; the deadline case uses a
	// short timeout and asserts only the timeout outcome.
	t.Run("cached validation completes while the refresh is held", func(t *testing.T) {
		t.Parallel()
		key := newEdKey(t, "key")
		other := newEdKey(t, "other")
		f := newCacheFixture(t, key.Public())
		v := NewValidator(f.config)
		cached := signToken(t, jose.EdDSA, key, "at+jwt", testClaims(f.now))
		uncached := signToken(t, jose.EdDSA, other, "at+jwt", testClaims(f.now))
		validateOK(t, v, t.Context(), cached)

		f.advance(minRefresh)
		gate := f.park(t, other.Public())
		result := validateAsync(v, t.Context(), uncached)
		result, err := waitForJWKSStart(gate.started, result, jwksStartTimeout)
		if err != nil {
			t.Fatal(err)
		}
		// The request stays blocked until released, so the uncached result
		// cannot be pending only because a short deadline has not yet expired.
		validateOK(t, v, t.Context(), cached)
		select {
		case err := <-result:
			t.Fatalf("uncached validation finished while the refresh was held: %v", err)
		default:
		}
		gate.release()
		if err := waitFor(t, result); err != nil {
			t.Fatal(err)
		}
		assertRequests(t, f, 2)
	})

	t.Run("held refresh times out", func(t *testing.T) {
		t.Parallel()
		key := newEdKey(t, "key")
		other := newEdKey(t, "other")
		f := newCacheFixture(t, key.Public())
		v := NewValidator(f.config)
		v.fetchTimeout = 300 * time.Millisecond
		cached := signToken(t, jose.EdDSA, key, "at+jwt", testClaims(f.now))
		uncached := signToken(t, jose.EdDSA, other, "at+jwt", testClaims(f.now))
		validateOK(t, v, t.Context(), cached)

		f.advance(minRefresh)
		gate := f.park(t, other.Public())
		result := validateAsync(v, t.Context(), uncached)
		result, err := waitForJWKSStart(gate.started, result, jwksStartTimeout)
		if err != nil {
			t.Fatal(err)
		}
		assertReason(t, waitFor(t, result), RejectUnknownKey, context.DeadlineExceeded)
		assertReason(t, waitFor(t, validateAsync(v, t.Context(), uncached)), RejectUnknownKey, errKeySetUnavailable)
		assertRequests(t, f, 2)
	})
}

func TestRefreshRechecksCooldown(t *testing.T) {
	t.Parallel()
	key := newEdKey(t, "key")
	f := newCacheFixture(t, key.Public())
	v := NewValidator(f.config)
	validateOK(t, v, t.Context(), signToken(t, jose.EdDSA, key, "at+jwt", testClaims(f.now)))

	result := waitFor(t, v.refresh(t.Context()))
	if !errors.Is(result.Err, errUnknownKeyID) {
		t.Fatalf("refresh during cooldown = %v, want unknown key", result.Err)
	}
	assertRequests(t, f, 1)
}

func TestJWKSFile(t *testing.T) {
	t.Parallel()
	key := newEdKey(t, "key")
	f := newCacheFixture(t, key.Public())
	path := filepath.Join(t.TempDir(), "jwks.json")
	f.config.JWKSFile = path
	var logs bytes.Buffer
	f.config.Logger = slog.New(slog.NewJSONHandler(&logs, nil))
	v := NewValidator(f.config)
	raw := signToken(t, jose.EdDSA, key, "at+jwt", testClaims(f.now))

	assertReason(t, waitFor(t, validateAsync(v, t.Context(), raw)), RejectUnknownKey, os.ErrNotExist)
	if !strings.Contains(logs.String(), "logto_jwks_fetch_failed") {
		t.Fatalf("missing file did not log a fetch failure: %s", &logs)
	}
	if err := os.WriteFile(path, encodeKeys(t, key.Public()), 0o600); err != nil {
		t.Fatal(err)
	}
	assertReason(t, waitFor(t, validateAsync(v, t.Context(), raw)), RejectUnknownKey, errKeySetUnavailable)
	f.advance(minRefresh)
	validateOK(t, v, t.Context(), raw)
	assertRequests(t, f, 0)
}

func TestJWKSRefreshShape(t *testing.T) {
	t.Parallel()
	key := newEdKey(t, "key")
	unknown := newEdKey(t, "unknown")
	for _, tc := range []struct {
		name     string
		body     string
		wantLoad bool
	}{
		{"missing keys", `{}`, false},
		{"null keys", `{"keys":null}`, false},
		{"empty array", `{"keys":[]}`, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newCacheFixture(t, key.Public())
			v := NewValidator(f.config)
			raw := signToken(t, jose.EdDSA, key, "at+jwt", testClaims(f.now))
			miss := signToken(t, jose.EdDSA, unknown, "at+jwt", testClaims(f.now))
			validateOK(t, v, t.Context(), raw)
			f.advance(minRefresh)
			f.serve(http.StatusOK, []byte(tc.body))
			assertReason(t, waitFor(t, validateAsync(v, t.Context(), miss)), RejectUnknownKey, nil)
			wantLoaded := f.now
			if tc.wantLoad {
				wantLoaded = f.config.Now()
				assertReason(t, waitFor(t, validateAsync(v, t.Context(), raw)), RejectUnknownKey, errUnknownKeyID)
			} else {
				validateOK(t, v, t.Context(), raw)
			}
			if attempted, loaded := refreshTimes(v); attempted != f.config.Now() || loaded != wantLoaded {
				t.Fatalf("attempted at %v, loaded at %v; want %v and %v", attempted, loaded, f.config.Now(), wantLoaded)
			}
			assertRequests(t, f, 2)
		})
	}
}

func TestJWKSResponseSizeCap(t *testing.T) {
	t.Parallel()
	key := newEdKey(t, "key")
	unknown := newEdKey(t, "unknown")
	// Trailing whitespace keeps the padded body valid JSON, so only the size
	// check can reject it.
	padded := func(size int) []byte {
		body := encodeKeys(t, unknown.Public())
		return append(body, bytes.Repeat([]byte(" "), size-len(body))...)
	}
	for _, tc := range []struct {
		name     string
		body     []byte
		wantLoad bool
	}{
		{"exact limit", padded(maxJWKSBytes), true},
		{"limit plus one", padded(maxJWKSBytes + 1), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newCacheFixture(t, key.Public())
			v := NewValidator(f.config)
			raw := signToken(t, jose.EdDSA, key, "at+jwt", testClaims(f.now))
			miss := signToken(t, jose.EdDSA, unknown, "at+jwt", testClaims(f.now))
			validateOK(t, v, t.Context(), raw)
			f.advance(minRefresh)
			f.serve(http.StatusOK, tc.body)
			if tc.wantLoad {
				validateOK(t, v, t.Context(), miss)
				if _, loaded := refreshTimes(v); loaded != f.config.Now() {
					t.Fatalf("loaded at %v, want %v", loaded, f.config.Now())
				}
				return
			}
			wantLoaded := f.now
			assertReason(t, waitFor(t, validateAsync(v, t.Context(), miss)), RejectUnknownKey, nil)
			validateOK(t, v, t.Context(), raw)
			if attempted, loaded := refreshTimes(v); attempted != f.config.Now() || loaded != wantLoaded {
				t.Fatalf("attempted at %v, loaded at %v; want %v and %v", attempted, loaded, f.config.Now(), wantLoaded)
			}
			// The cooldown still applies after the rejected response.
			f.serveKeys(t, unknown.Public())
			assertReason(t, waitFor(t, validateAsync(v, t.Context(), miss)), RejectUnknownKey, errKeySetUnavailable)
			assertRequests(t, f, 2)
		})
	}
}

func TestJWKSOversizedErrorOmitsBody(t *testing.T) {
	t.Parallel()
	f := newCacheFixture(t)
	secret := "secret-jwks-marker"
	f.serve(http.StatusOK, append([]byte(secret), bytes.Repeat([]byte("x"), maxJWKSBytes)...))
	v := NewValidator(f.config)
	_, err := v.fetch(t.Context())
	if !errors.Is(err, errJWKSTooLarge) || strings.Contains(err.Error(), secret) {
		t.Fatalf("fetch error = %v, want fixed size error without body", err)
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

type failingBody struct{ err error }

func (b failingBody) Read([]byte) (int, error) { return 0, b.err }
func (failingBody) Close() error               { return nil }

type timeoutError struct{}

func (timeoutError) Error() string   { return "i/o timeout" }
func (timeoutError) Timeout() bool   { return true }
func (timeoutError) Temporary() bool { return true }

// TestJWKSFetchFailureLogOmitsEndpointDetails checks that the failure record
// carries a classification and the HTTP status only. The configured URL, its
// query values and the nested error text stay out of the record, while the
// returned error keeps the underlying cause.
func TestJWKSFetchFailureLogOmitsEndpointDetails(t *testing.T) {
	t.Parallel()
	const marker = "SYNTHETIC-QUERY-MARKER"
	endpoint := "https://jwks.example.invalid/jwks?token=" + marker
	readErr := errors.New("read failure " + marker)
	otherErr := errors.New("other failure " + marker)
	response := func(status int, body io.ReadCloser) func(*http.Request) (*http.Response, error) {
		return func(r *http.Request) (*http.Response, error) {
			return &http.Response{StatusCode: status, Body: body, Header: http.Header{}, Request: r}, nil
		}
	}
	for _, tc := range []struct {
		name       string
		transport  func(*http.Request) (*http.Response, error)
		wantKind   string
		wantStatus float64
		wantErr    error
	}{
		{"timeout", func(*http.Request) (*http.Response, error) { return nil, timeoutError{} }, "timeout", 0, nil},
		{"deadline", func(*http.Request) (*http.Response, error) { return nil, context.DeadlineExceeded }, "timeout", 0, context.DeadlineExceeded},
		{"canceled", func(*http.Request) (*http.Response, error) { return nil, context.Canceled }, "canceled", 0, context.Canceled},
		{"dial", func(*http.Request) (*http.Response, error) {
			return nil, &net.OpError{Op: "dial", Net: "tcp", Err: errors.New("connection refused")}
		}, "dial", 0, nil},
		{"dns", func(*http.Request) (*http.Response, error) {
			return nil, &net.DNSError{Err: "no such host", Name: "jwks.example.invalid"}
		}, "dial", 0, nil},
		{"tls", func(*http.Request) (*http.Response, error) { return nil, x509.UnknownAuthorityError{} }, "tls", 0, nil},
		{"status", response(http.StatusServiceUnavailable, io.NopCloser(strings.NewReader(marker))), "status", http.StatusServiceUnavailable, nil},
		{"read", response(http.StatusOK, failingBody{err: readErr}), "read", 0, readErr},
		{"too large", response(http.StatusOK, io.NopCloser(bytes.NewReader(bytes.Repeat([]byte("x"), maxJWKSBytes+1)))), "too_large", 0, errJWKSTooLarge},
		{"other", func(*http.Request) (*http.Response, error) { return nil, otherErr }, "other", 0, otherErr},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			var logs bytes.Buffer
			v := NewValidator(Config{
				Issuer: testIssuer, Audience: testAudience, JWKSURL: endpoint,
				Client: &http.Client{Transport: roundTripFunc(tc.transport)},
				Logger: slog.New(slog.NewJSONHandler(&logs, nil)),
			})
			_, err := v.load(t.Context())
			if err == nil {
				t.Fatal("load succeeded, want a fetch error")
			}
			if tc.wantErr != nil && !errors.Is(err, tc.wantErr) {
				t.Fatalf("load error = %v, want %v in the chain", err, tc.wantErr)
			}
			if strings.Contains(logs.String(), marker) || strings.Contains(logs.String(), "example.invalid") {
				t.Fatalf("log record contains endpoint details: %s", &logs)
			}
			var record map[string]any
			if err := json.Unmarshal(logs.Bytes(), &record); err != nil {
				t.Fatalf("log record is not one JSON object: %v: %s", err, &logs)
			}
			if record["msg"] != "logto_jwks_fetch_failed" || record["kind"] != tc.wantKind {
				t.Fatalf("record = %v, want logto_jwks_fetch_failed with kind %q", record, tc.wantKind)
			}
			if _, hasError := record["error"]; hasError {
				t.Fatalf("record has an error attribute: %v", record)
			}
			status, hasStatus := record["status"].(float64)
			if hasStatus != (tc.wantStatus != 0) || status != tc.wantStatus {
				t.Fatalf("record status = %v (present %v), want %v", status, hasStatus, tc.wantStatus)
			}
		})
	}
}

// TestJWKSFetchFailureKeepsCacheAndCooldown checks that the classified log
// record does not change the refresh outcome: the cached keys stay and the
// cooldown starts.
func TestJWKSFetchFailureKeepsCacheAndCooldown(t *testing.T) {
	t.Parallel()
	key := newEdKey(t, "key")
	f := newCacheFixture(t, key.Public())
	var logs bytes.Buffer
	f.config.Logger = slog.New(slog.NewJSONHandler(&logs, nil))
	v := NewValidator(f.config)
	raw := signToken(t, jose.EdDSA, key, "at+jwt", testClaims(f.now))
	validateOK(t, v, t.Context(), raw)

	// An uncached key waits for the failed fetch, so the log is complete
	// when the result arrives.
	f.advance(minRefresh)
	f.serve(http.StatusInternalServerError, nil)
	unknown := signToken(t, jose.EdDSA, newEdKey(t, "unknown"), "at+jwt", testClaims(f.now))
	assertReason(t, waitFor(t, validateAsync(v, t.Context(), unknown)), RejectUnknownKey, nil)
	validateOK(t, v, t.Context(), raw)
	assertReason(t, waitFor(t, validateAsync(v, t.Context(), unknown)), RejectUnknownKey, errKeySetUnavailable)
	assertRequests(t, f, 2)
	if !strings.Contains(logs.String(), `"kind":"status"`) || !strings.Contains(logs.String(), `"status":500`) {
		t.Fatalf("log = %s, want status classification with status 500", &logs)
	}
}

func refreshTimes(v *Validator) (attempted, loaded time.Time) {
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.attemptedAt, v.fetchedAt
}
