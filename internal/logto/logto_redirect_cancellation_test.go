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

	// releaseHandler frees the destination handler.
	releaseHandler chan struct{}
	atDestination  chan struct{}
	arrived        sync.Once

	ctx    context.Context
	cancel context.CancelFunc
	// result is buffered, so the worker never blocks on delivery. workerDone
	// tracks the worker separately, so cleanup can join a worker whose result
	// the test already consumed.
	result     chan error
	workerDone chan struct{}

	shutdownOnce sync.Once
	shutdownErr  error
}

// newRedirectCancellationFixture starts the destination server. It uses client
// as the client of the request and registers the cleanup with t.
func newRedirectCancellationFixture(t *testing.T, client *http.Client, deadline time.Duration) *redirectCancellationFixture {
	t.Helper()
	f := &redirectCancellationFixture{
		t:              t,
		deadline:       deadline,
		releaseHandler: make(chan struct{}),
		atDestination:  make(chan struct{}),
		result:         make(chan error, 1),
		workerDone:     make(chan struct{}),
	}
	f.ctx, f.cancel = context.WithCancel(context.Background())
	f.server = httptest.NewServer(http.HandlerFunc(f.handle))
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
// the handler, so the worker must observe the explicit cancellation.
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

// shutdown releases the handler and the held loopback connections, then joins the worker and the server within the fixture
// deadline. It is safe to call more than once.
func (f *redirectCancellationFixture) shutdown() error {
	f.shutdownOnce.Do(func() {
		var failures []string
		// Release the handler first. The explicit cancellation is the only
		// release that run needs, so this fallback comes after the healthy
		// assertions.
		close(f.releaseHandler)
		f.cancel()
		f.server.CloseClientConnections()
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
			f.server.Close()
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
