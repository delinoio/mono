// SPDX-License-Identifier: Apache-2.0

package logto

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"sync"
	"syscall"
	"testing"
	"testing/synctest"
	"time"
)

// timeoutError is a net.Error that reports a timeout.
type timeoutError struct{}

func (timeoutError) Error() string   { return "i/o timeout" }
func (timeoutError) Timeout() bool   { return true }
func (timeoutError) Temporary() bool { return true }

// dialRecorder is an http.Client transport that fails the first failures
// connection attempts with err and then connects to the real server. It
// disables keep-alive, so every request dials, and records when each dial
// started.
type dialRecorder struct {
	mu       sync.Mutex
	starts   []time.Time
	failures int
	err      error
}

func (d *dialRecorder) dialContext(ctx context.Context, network, addr string) (net.Conn, error) {
	d.mu.Lock()
	d.starts = append(d.starts, time.Now())
	n := len(d.starts)
	d.mu.Unlock()
	if n <= d.failures {
		return nil, d.err
	}
	var dialer net.Dialer
	return dialer.DialContext(ctx, network, addr)
}

func (d *dialRecorder) client() *http.Client {
	return &http.Client{Transport: &http.Transport{DialContext: d.dialContext, DisableKeepAlives: true}}
}

func (d *dialRecorder) dials() []time.Time {
	d.mu.Lock()
	defer d.mu.Unlock()
	return append([]time.Time(nil), d.starts...)
}

// proxyConnect wraps err like net/http does when it fails to connect to the
// proxy of a request.
func proxyConnect(err error) error {
	return &net.OpError{Op: "proxyconnect", Net: "tcp", Err: err}
}

func dialTimeout() error {
	return &net.OpError{Op: "dial", Net: "tcp", Err: timeoutError{}}
}

// requireGaps checks that dial i+1 started at least min[i] after dial i.
// Timers never fire early, so lower bounds do not depend on the timer
// granularity or on the load of the machine.
func requireGaps(t *testing.T, starts []time.Time, min ...time.Duration) {
	t.Helper()
	if len(starts) != len(min)+1 {
		t.Fatalf("%d dials, want %d", len(starts), len(min)+1)
	}
	for i, m := range min {
		if gap := starts[i+1].Sub(starts[i]); gap < m {
			t.Fatalf("dials %d and %d are %v apart, want at least %v", i+1, i+2, gap, m)
		}
	}
}

func tokenServer(t *testing.T, responses ...string) *httptest.Server {
	t.Helper()
	var mu sync.Mutex
	n := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		i := min(n, len(responses)-1)
		n++
		mu.Unlock()
		if responses[i] == "" {
			fmt.Fprint(w, `{"access_token":"a","refresh_token":"r","expires_in":60}`)
			return
		}
		w.WriteHeader(http.StatusBadRequest)
		fmt.Fprint(w, responses[i])
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestPollTokenDialTimeoutDoublesTheIntervalEachTime(t *testing.T) {
	srv := tokenServer(t, "")
	rec := &dialRecorder{failures: 2, err: dialTimeout()}
	cfg := Config{Endpoint: srv.URL, AppID: "app", HTTPClient: rec.client()}
	const base = 50 * time.Millisecond
	tok, err := cfg.PollToken(context.Background(), &DeviceAuthorization{DeviceCode: "d", ExpiresIn: 60}, base)
	if err != nil || tok == nil || tok.RefreshToken != "r" {
		t.Fatalf("%v %v", tok, err)
	}
	// The first wait is the base interval, then it doubles after each timeout.
	requireGaps(t, rec.dials(), 2*base, 4*base)
}

func TestPollTokenProxyDialTimeoutDoublesTheIntervalAndKeepsIt(t *testing.T) {
	srv := tokenServer(t, `{"error":"authorization_pending"}`, "")
	rec := &dialRecorder{failures: 1, err: proxyConnect(dialTimeout())}
	cfg := Config{Endpoint: srv.URL, AppID: "app", HTTPClient: rec.client()}
	const base = 50 * time.Millisecond
	tok, err := cfg.PollToken(context.Background(), &DeviceAuthorization{DeviceCode: "d", ExpiresIn: 60}, base)
	if err != nil || tok == nil || tok.RefreshToken != "r" {
		t.Fatalf("%v %v", tok, err)
	}
	// dial 1 times out at the proxy, request 2 is authorization_pending and
	// request 3 succeeds; both waits after the timeout use the doubled interval.
	requireGaps(t, rec.dials(), 2*base, 2*base)
}

func TestPollTokenDialTimeoutIntervalIsKeptForLaterPolls(t *testing.T) {
	srv := tokenServer(t, `{"error":"authorization_pending"}`, "")
	rec := &dialRecorder{failures: 1, err: dialTimeout()}
	cfg := Config{Endpoint: srv.URL, AppID: "app", HTTPClient: rec.client()}
	const base = 50 * time.Millisecond
	tok, err := cfg.PollToken(context.Background(), &DeviceAuthorization{DeviceCode: "d", ExpiresIn: 60}, base)
	if err != nil || tok == nil {
		t.Fatalf("%v %v", tok, err)
	}
	// dial 1 times out, request 2 is authorization_pending, request 3 succeeds.
	requireGaps(t, rec.dials(), 2*base, 2*base)
}

func TestPollTokenDialTimeoutExpiryDuringBackoffSendsNoRequest(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		type attempt struct {
			method string
			path   string
			active bool
			at     time.Duration
		}
		start := time.Now()
		var attempts []attempt
		transport := roundTripFunc(func(req *http.Request) (*http.Response, error) {
			attempts = append(attempts, attempt{
				method: req.Method,
				path:   req.URL.Path,
				active: req.Context() != nil && req.Context().Err() == nil,
				at:     time.Since(start),
			})
			return nil, dialTimeout()
		})
		cfg := Config{Endpoint: "https://issuer.example", AppID: "app", HTTPClient: &http.Client{Transport: transport}}
		const base = 400 * time.Millisecond
		type result struct {
			tok *Token
			err error
			at  time.Duration
		}
		done := make(chan result, 1)
		go func() {
			tok, err := cfg.PollToken(context.Background(), &DeviceAuthorization{DeviceCode: "d", ExpiresIn: 1}, base)
			done <- result{tok: tok, err: err, at: time.Since(start)}
		}()

		// The first poll happens after the base interval. The retry interval
		// then doubles to 800 ms, which would put the next poll at 1200 ms,
		// after the one-second grant expires. Stop just before the expiry:
		// polling is still waiting and has made one request.
		time.Sleep(time.Second - time.Nanosecond)
		synctest.Wait()
		select {
		case r := <-done:
			t.Fatalf("polling returned at %v, before the grant expired at %v: %v", r.at, time.Second, r.err)
		default:
		}
		if len(attempts) != 1 {
			t.Fatalf("%d token requests before expiry, want 1: %+v", len(attempts), attempts)
		}
		if got := attempts[0]; got.method != http.MethodPost || got.path != "/oidc/token" || !got.active || got.at != base {
			t.Fatalf("attempt = %+v, want an active POST /oidc/token at %v", got, base)
		}

		// The grant expires one second after the start, during the backoff.
		r := <-done
		if r.tok != nil || !errors.Is(r.err, ErrExpired) {
			t.Fatalf("got token %v and error %v, want no token and ErrExpired", r.tok, r.err)
		}
		if r.at != time.Second {
			t.Fatalf("polling returned at %v, want exactly %v", r.at, time.Second)
		}
		// Let any later timer fire: no retry may follow the expiry.
		time.Sleep(time.Second)
		synctest.Wait()
		if len(attempts) != 1 {
			t.Fatalf("%d token requests after expiry, want 1: %+v", len(attempts), attempts)
		}
	})
}

func TestPollTokenDialTimeoutCallerCancelDuringBackoffReturnsCallerError(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()

		dials := 0
		transport := roundTripFunc(func(*http.Request) (*http.Response, error) {
			dials++
			return nil, dialTimeout()
		})
		cfg := Config{Endpoint: "https://issuer.example", AppID: "app", HTTPClient: &http.Client{Transport: transport}}
		const base = time.Second
		result := make(chan error, 1)
		go func() {
			_, err := cfg.PollToken(ctx, &DeviceAuthorization{DeviceCode: "d", ExpiresIn: 60}, base)
			result <- err
		}()

		// Pass the first poll and the original retry interval. Stop just
		// before the doubled interval ends, with the retry timer still active.
		time.Sleep(3*base - time.Nanosecond)
		synctest.Wait()
		if dials != 1 {
			t.Fatalf("%d dials before cancellation, want 1", dials)
		}
		select {
		case err := <-result:
			t.Fatalf("polling returned before cancellation: %v", err)
		default:
		}

		canceledAt := time.Now()
		cancel()
		err := <-result
		if elapsed := time.Since(canceledAt); elapsed != 0 {
			t.Errorf("polling returned %v after cancellation, want no advance of the retry timer", elapsed)
		}
		if !errors.Is(err, context.Canceled) || errors.Is(err, ErrExpired) {
			t.Errorf("got %v, want caller cancellation", err)
		}
		if dials != 1 {
			t.Fatalf("%d dials after cancellation, want 1", dials)
		}
	})
}

func TestPollTokenOtherTransportFailuresEndThePolling(t *testing.T) {
	refused := &net.OpError{Op: "dial", Net: "tcp", Err: syscall.ECONNREFUSED}
	readTimeout := &net.OpError{Op: "read", Net: "tcp", Err: timeoutError{}}
	for name, failure := range map[string]error{
		"connection refused":     refused,
		"non-timeout dial error": errors.New("dial failed"),
		"read timeout":           readTimeout,
		"proxy refused":          proxyConnect(refused),
		"proxy read timeout":     proxyConnect(readTimeout),
	} {
		t.Run(name, func(t *testing.T) {
			srv := tokenServer(t, "")
			rec := &dialRecorder{failures: 10, err: failure}
			cfg := Config{Endpoint: srv.URL, AppID: "app", HTTPClient: rec.client()}
			_, err := cfg.PollToken(context.Background(), &DeviceAuthorization{DeviceCode: "d", ExpiresIn: 60}, time.Millisecond)
			if err == nil || errors.Is(err, ErrExpired) || errors.Is(err, context.Canceled) {
				t.Fatalf("got %v", err)
			}
			if n := len(rec.dials()); n != 1 {
				t.Fatalf("%d dials, want 1", n)
			}
		})
	}
}

func TestPollTokenResponseTimeoutEndsThePolling(t *testing.T) {
	// The fake clock of the bubble makes the client timeout start and end at
	// known instants, however long the machine takes to dispatch the request.
	synctest.Test(t, func(t *testing.T) {
		const (
			base          = time.Second
			clientTimeout = 100 * time.Millisecond
			lifetime      = time.Minute
		)
		var attempts, entries int
		var method, path string
		// handle is the in-memory server: the request reaches it, and it
		// withholds the response until the request ends.
		handle := func(req *http.Request) (*http.Response, error) {
			entries++
			<-req.Context().Done()
			return nil, req.Context().Err()
		}
		transport := roundTripFunc(func(req *http.Request) (*http.Response, error) {
			attempts++
			method, path = req.Method, req.URL.Path
			return handle(req)
		})
		cfg := Config{Endpoint: "https://issuer.example", AppID: "app", HTTPClient: &http.Client{Transport: transport, Timeout: clientTimeout}}

		ctx, cancel := context.WithCancel(context.Background())
		type result struct {
			tok *Token
			err error
			at  time.Duration
		}
		start := time.Now()
		done := make(chan result, 1)
		exited := make(chan struct{})
		// A failed assertion must not leave the polling blocked in the bubble.
		defer func() {
			cancel()
			<-exited
		}()
		go func() {
			defer close(exited)
			tok, err := cfg.PollToken(ctx, &DeviceAuthorization{DeviceCode: "d", ExpiresIn: int(lifetime / time.Second)}, base)
			done <- result{tok: tok, err: err, at: time.Since(start)}
		}()

		// The client timeout starts with the request, after the base interval.
		// Stop just before it ends.
		time.Sleep(base + clientTimeout - time.Nanosecond)
		synctest.Wait()
		select {
		case r := <-done:
			t.Fatalf("polling returned at %v, before the client timeout: %v", r.at, r.err)
		default:
		}
		if attempts != 1 || entries != 1 {
			t.Fatalf("%d attempts and %d handler entries before the timeout, want 1 each", attempts, entries)
		}
		if method != http.MethodPost || path != "/oidc/token" {
			t.Fatalf("got %s %s, want POST /oidc/token", method, path)
		}

		// Only the response takes longer than the client timeout, which is not
		// a connection-establishment timeout.
		r := <-done
		if r.at != base+clientTimeout {
			t.Fatalf("polling returned at %v, want %v: %v", r.at, base+clientTimeout, r.err)
		}
		var ne net.Error
		if r.tok != nil || !errors.As(r.err, &ne) || !ne.Timeout() || isDialTimeout(r.err) || errors.Is(r.err, ErrExpired) {
			t.Fatalf("got token %v and error %v, want no token and a response timeout", r.tok, r.err)
		}
		if err := ctx.Err(); err != nil {
			t.Fatalf("caller context ended: %v", err)
		}
		// Pass the rest of the device grant: no retry may follow.
		time.Sleep(lifetime)
		synctest.Wait()
		if attempts != 1 || entries != 1 {
			t.Fatalf("%d attempts and %d handler entries after the timeout, want 1 each", attempts, entries)
		}
	})
}

func TestIsDialTimeout(t *testing.T) {
	wrapped := fmt.Errorf("logto: /oidc/token: %w", &net.OpError{Op: "dial", Err: timeoutError{}})
	if !isDialTimeout(wrapped) {
		t.Fatal("a wrapped dial timeout was not detected")
	}
	if !isDialTimeout(fmt.Errorf("logto: %w", proxyConnect(&net.OpError{Op: "dial", Err: timeoutError{}}))) {
		t.Fatal("a wrapped dial timeout of the proxy was not detected")
	}
	if !isDialTimeout(errors.Join(errors.New("x"), proxyConnect(&net.OpError{Op: "dial", Err: timeoutError{}}))) {
		t.Fatal("a joined dial timeout of the proxy was not detected")
	}
	if isDialTimeout(proxyConnect(&net.OpError{Op: "dial", Err: syscall.ECONNREFUSED})) {
		t.Fatal("a refused connection to the proxy was detected as a dial timeout")
	}
	if isDialTimeout(nil) || isDialTimeout(errors.New("x")) || isDialTimeout(context.DeadlineExceeded) {
		t.Fatal("a non-dial error was detected as a dial timeout")
	}
}
