// SPDX-License-Identifier: Apache-2.0

package logto

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

// redirectFixtureDeadline bounds each wait of the redirect cancellation
// fixture and its cleanup. It is separate from the request context, so a
// client that ignores cancellation cannot stall the test until the Go package
// timeout.
const redirectFixtureDeadline = 5 * time.Second

// redirectStall selects the synthetic client stall that the fixture injects.
type redirectStall int

const (
	// redirectStallNone uses the client under test as it is.
	redirectStallNone redirectStall = iota
	// redirectStallBeforeArrival holds the second hop in the client until the
	// fixture releases it, so the request never reaches the destination.
	redirectStallBeforeArrival
	// redirectStallAfterArrival lets the second hop reach the destination and
	// then ignores the request cancellation until the fixture releases the
	// destination handler.
	redirectStallAfterArrival
)

var errRedirectFixtureReleased = errors.New("redirect fixture released the stalled client")

// redirectStallTransport is the controlled client stall of the fixture. It
// applies to the second hop only, which has the path /same.
type redirectStallTransport struct {
	base    *http.Transport
	stall   redirectStall
	release <-chan struct{}
}

func (s *redirectStallTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.URL.Path != "/same" {
		return s.base.RoundTrip(req)
	}
	switch s.stall {
	case redirectStallBeforeArrival:
		<-s.release
		return nil, errRedirectFixtureReleased
	case redirectStallAfterArrival:
		// Drop the cancellation of the request to model a client that
		// ignores it. The destination handler ends the request on release.
		return s.base.RoundTrip(req.WithContext(context.WithoutCancel(req.Context())))
	default:
		return s.base.RoundTrip(req)
	}
}

// redirectCancellationFixture sends one Refresh request through a redirect to
// a destination handler that holds the request open, cancels the request
// explicitly after the destination received it and expects the cancellation
// as the result. Every wait is bounded by the fixture deadline, and cleanup
// releases everything that the fixture holds before the server shuts down.
type redirectCancellationFixture struct {
	t        *testing.T
	deadline time.Duration
	server   *httptest.Server
	cfg      Config
	base     *http.Transport

	// releaseHandler frees the destination handler. releaseClient frees the
	// controlled client stall.
	releaseHandler chan struct{}
	releaseClient  chan struct{}
	atDestination  chan struct{}
	arrived        sync.Once

	ctx    context.Context
	cancel context.CancelFunc
	// result is buffered, so the worker never blocks on delivery. workerDone
	// tracks the worker separately, so cleanup can join a worker whose result
	// the test already consumed.
	result     chan error
	workerDone chan struct{}

	// closeServer closes the destination server. A test replaces it to model
	// a server shutdown that stalls.
	closeServer func()

	shutdownOnce sync.Once
	shutdownErr  error
}

// newRedirectCancellationFixture starts the destination server. It uses client
// as the client of the request when stall is redirectStallNone, and a client
// with the selected synthetic stall otherwise. The constructor registers the
// cleanup with t.
func newRedirectCancellationFixture(t *testing.T, client *http.Client, stall redirectStall, deadline time.Duration) *redirectCancellationFixture {
	t.Helper()
	f := &redirectCancellationFixture{
		t:              t,
		deadline:       deadline,
		releaseHandler: make(chan struct{}),
		releaseClient:  make(chan struct{}),
		atDestination:  make(chan struct{}),
		result:         make(chan error, 1),
		workerDone:     make(chan struct{}),
	}
	f.ctx, f.cancel = context.WithCancel(context.Background())
	f.server = httptest.NewServer(http.HandlerFunc(f.handle))
	f.closeServer = f.server.Close
	if stall != redirectStallNone {
		f.base = http.DefaultTransport.(*http.Transport).Clone()
		client = &http.Client{
			Transport: &redirectStallTransport{base: f.base, stall: stall, release: f.releaseClient},
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return nil
			},
		}
	}
	f.cfg = Config{Endpoint: f.server.URL, AppID: "test-app", HTTPClient: client}
	t.Cleanup(func() {
		if err := f.shutdown(); err != nil {
			t.Errorf("redirect cancellation fixture cleanup: %v", err)
		}
	})
	return f
}

func (f *redirectCancellationFixture) handle(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/same" {
		http.Redirect(w, r, "/same", http.StatusTemporaryRedirect)
		return
	}
	// Bound the body read with the fixture deadline, so a client that stalls
	// in the middle of the body cannot hold the handler.
	rc := http.NewResponseController(w)
	_ = rc.SetReadDeadline(time.Now().Add(f.deadline))
	_, _ = io.Copy(io.Discard, r.Body)
	_ = rc.SetReadDeadline(time.Time{})
	f.arrived.Do(func() { close(f.atDestination) })
	select {
	case <-r.Context().Done():
	case <-f.releaseHandler:
	}
}

// run reports where the fixture stalled, or whether the request did not end
// with context.Canceled after the explicit cancellation. It does not release
// the handler or the client stall, so the worker must observe the explicit
// cancellation.
func (f *redirectCancellationFixture) run() error {
	go func() {
		defer close(f.workerDone)
		_, err := f.cfg.Refresh(f.ctx, "placeholder")
		f.result <- err
	}()
	arrival := time.NewTimer(f.deadline)
	defer arrival.Stop()
	select {
	case <-f.atDestination:
		f.cancel()
	case err := <-f.result:
		return fmt.Errorf("request ended before the second hop: %v", err)
	case <-arrival.C:
		return fmt.Errorf("request did not reach the second hop within %v", f.deadline)
	}
	canceled := time.NewTimer(f.deadline)
	defer canceled.Stop()
	select {
	case err := <-f.result:
		if !errors.Is(err, context.Canceled) {
			return fmt.Errorf("got %v, want context canceled", err)
		}
		return nil
	case <-canceled.C:
		return fmt.Errorf("request did not return within %v after the explicit cancellation", f.deadline)
	}
}

// shutdown releases the handler, the client stall and the held loopback
// connections, then joins the worker and the server within the fixture
// deadline. It is safe to call more than once.
func (f *redirectCancellationFixture) shutdown() error {
	f.shutdownOnce.Do(func() {
		var failures []string
		// Release the gates first. The explicit cancellation is the only
		// release that run needs, so this fallback comes after the healthy
		// assertions.
		close(f.releaseHandler)
		close(f.releaseClient)
		f.cancel()
		f.server.CloseClientConnections()
		if f.base != nil {
			f.base.CloseIdleConnections()
		}
		// One deadline context bounds both waits. Its Done channel stays
		// closed after expiry, so the server wait cannot outlive a budget
		// that the worker wait already used up.
		budget, stop := context.WithTimeout(context.Background(), f.deadline)
		defer stop()
		select {
		case <-f.workerDone:
		case <-budget.Done():
			failures = append(failures, fmt.Sprintf("the worker did not exit within %v after the release", f.deadline))
		}
		closed := make(chan struct{})
		go func() {
			defer close(closed)
			f.closeServer()
		}()
		select {
		case <-closed:
		case <-budget.Done():
			failures = append(failures, fmt.Sprintf("the server did not shut down within %v after the release", f.deadline))
		}
		if len(failures) > 0 {
			f.shutdownErr = errors.New(strings.Join(failures, "; "))
		}
	})
	return f.shutdownErr
}

// TestLogtoRedirectCancellationFixtureStalls covers the failure reports of the
// fixture with controlled client stalls. The healthy paths run in
// TestLogtoRedirectsStayOnTenantOrigin.
func TestLogtoRedirectCancellationFixtureStalls(t *testing.T) {
	t.Parallel()
	// A short deadline keeps the stalled phases fast. The cleanup budget is
	// the same deadline, so the stalled worker and server must exit quickly
	// after the release.
	const deadline = 200 * time.Millisecond
	tests := []struct {
		name  string
		stall redirectStall
		want  string
	}{
		{"stall before arrival", redirectStallBeforeArrival, "did not reach the second hop"},
		{"stall after arrival", redirectStallAfterArrival, "did not return within"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			fixture := newRedirectCancellationFixture(t, nil, tt.stall, deadline)
			err := fixture.run()
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("got %v, want a diagnostic that contains %q", err, tt.want)
			}
			// The test has not consumed the result yet, and the worker is
			// still stalled in the client. Cleanup must release and join it.
			if err := fixture.shutdown(); err != nil {
				t.Fatalf("cleanup did not release the stall: %v", err)
			}
			select {
			case <-fixture.workerDone:
			default:
				t.Fatal("the worker was still running after cleanup")
			}
		})
	}

	t.Run("early result", func(t *testing.T) {
		t.Parallel()
		// A closed server port fails the request before any hop arrives.
		fixture := newRedirectCancellationFixture(t, nil, redirectStallNone, deadline)
		fixture.cfg.Endpoint = "http://127.0.0.1:1"
		err := fixture.run()
		if err == nil || !strings.Contains(err.Error(), "request ended before the second hop") {
			t.Fatalf("got %v, want the early result diagnostic", err)
		}
	})
}

// TestRedirectCancellationFixtureShutdownSharesDeadline checks that one
// deadline bounds the worker wait and the server wait together. The worker
// never exits and the server shutdown stalls, so cleanup must report both
// failures after about one deadline, and not wait for the server without a
// bound.
func TestRedirectCancellationFixtureShutdownSharesDeadline(t *testing.T) {
	t.Parallel()
	const deadline = 200 * time.Millisecond
	server := httptest.NewServer(http.NotFoundHandler())
	unblock := make(chan struct{})
	f := &redirectCancellationFixture{
		t:              t,
		deadline:       deadline,
		server:         server,
		releaseHandler: make(chan struct{}),
		releaseClient:  make(chan struct{}),
		// workerDone is never closed, so the worker wait uses the budget.
		workerDone: make(chan struct{}),
		cancel:     func() {},
		closeServer: func() {
			<-unblock
			server.Close()
		},
	}
	// Release the stalled server shutdown goroutine and the server, so the
	// test leaks neither.
	t.Cleanup(func() { close(unblock) })

	done := make(chan error, 1)
	start := time.Now()
	go func() { done <- f.shutdown() }()
	select {
	case err := <-done:
		if elapsed := time.Since(start); elapsed > 5*deadline {
			t.Errorf("shutdown took %v, want about one deadline of %v", elapsed, deadline)
		}
		if err == nil ||
			!strings.Contains(err.Error(), "the worker did not exit") ||
			!strings.Contains(err.Error(), "the server did not shut down") {
			t.Fatalf("got %v, want both the worker and the server failure", err)
		}
	case <-time.After(10 * deadline):
		t.Fatal("shutdown waited for the stalled server without a deadline")
	}
}
