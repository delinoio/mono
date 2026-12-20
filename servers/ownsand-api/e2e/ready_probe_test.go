// SPDX-License-Identifier: FSL-1.1-ALv2

package e2e

import (
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// These tests need no database and run without OWNSAND_E2E. They drive
// pollReadyWith with a fake transport, so no network, child process or timer
// granularity decides the order of ownership and of the probes.

// roundTripFunc is a fake http.RoundTripper.
type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func okResponse(r *http.Request) *http.Response {
	return &http.Response{
		StatusCode: http.StatusOK,
		Status:     "200 OK",
		Body:       io.NopCloser(strings.NewReader("")),
		Request:    r,
	}
}

// probeRecorder records, for each probe request that reaches a fake transport,
// whether the process already owned the listener when the probe started.
type probeRecorder struct {
	mu sync.Mutex
	// owned is the ownership state that the process reports.
	owned atomic.Bool
	// transports is the number of transports that the poller created.
	transports int
	// ownedAtStart[i] is the state when the transport of probe i was created.
	ownedAtStart []bool
	// requests is the number of requests that reached a transport.
	requests int
	// onRequest runs inside the transport of probe i (0-based) and returns its
	// answer.
	onRequest func(i int, r *http.Request) (*http.Response, error)
}

func (p *probeRecorder) newTransport() http.RoundTripper {
	p.mu.Lock()
	i := p.transports
	p.transports++
	p.ownedAtStart = append(p.ownedAtStart, p.owned.Load())
	p.mu.Unlock()
	return roundTripFunc(func(r *http.Request) (*http.Response, error) {
		p.mu.Lock()
		p.requests++
		p.mu.Unlock()
		return p.onRequest(i, r)
	})
}

func (p *probeRecorder) snapshot() (transports, requests int, ownedAtStart []bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.transports, p.requests, append([]bool(nil), p.ownedAtStart...)
}

// A 200 that answers a probe which started before the process owned the
// listener cannot establish readiness, even when the ownership record appears
// while that probe is in flight. The next probe starts after ownership is
// visible and establishes readiness.
func TestPollReadyWithRejectsAnAnswerToAProbeThatStartedBeforeOwnership(t *testing.T) {
	t.Parallel()
	p := &probeRecorder{}
	p.onRequest = func(i int, r *http.Request) (*http.Response, error) {
		if i == 0 {
			// The record of the current process arrives while this probe is
			// in flight; the answer is that of the preceding listener.
			p.owned.Store(true)
		}
		return okResponse(r), nil
	}
	err := pollReadyWith("http://fixture.invalid/healthz", 30*time.Second, nil, p.owned.Load, p.newTransport)
	if err != nil {
		t.Fatalf("pollReadyWith: %v", err)
	}
	transports, requests, ownedAtStart := p.snapshot()
	if transports != 2 || requests != 2 {
		t.Fatalf("transports = %d, requests = %d, want 2 and 2 (the first answer must not count)", transports, requests)
	}
	if ownedAtStart[0] || !ownedAtStart[1] {
		t.Fatalf("ownership when each probe started = %v, want [false true]", ownedAtStart)
	}
}

// With ownership visible before the first probe, the first answer counts at
// once, and the probe does not use a transport that existed before ownership.
func TestPollReadyWithAcceptsTheFirstOwnedProbePromptly(t *testing.T) {
	t.Parallel()
	p := &probeRecorder{}
	p.owned.Store(true)
	p.onRequest = func(_ int, r *http.Request) (*http.Response, error) { return okResponse(r), nil }
	start := time.Now()
	if err := pollReadyWith("http://fixture.invalid/healthz", 30*time.Second, nil, p.owned.Load, p.newTransport); err != nil {
		t.Fatalf("pollReadyWith: %v", err)
	}
	if d := time.Since(start); d >= healthPollInterval {
		t.Fatalf("pollReadyWith took %s, want it to return without a retry delay", d)
	}
	transports, requests, ownedAtStart := p.snapshot()
	if transports != 1 || requests != 1 || !ownedAtStart[0] {
		t.Fatalf("transports = %d, requests = %d, owned at start = %v, want one owned probe on a new transport", transports, requests, ownedAtStart)
	}
}

// The ownership check runs before the first probe starts, so a probe cannot
// begin before the poller knows the state it needs.
func TestPollReadyWithChecksOwnershipBeforeEachProbe(t *testing.T) {
	t.Parallel()
	var events []string
	var mu sync.Mutex
	record := func(e string) {
		mu.Lock()
		defer mu.Unlock()
		events = append(events, e)
	}
	checks := 0
	owned := func() bool {
		checks++
		record("check")
		return checks >= 2
	}
	newTransport := func() http.RoundTripper {
		return roundTripFunc(func(r *http.Request) (*http.Response, error) {
			record("probe")
			return okResponse(r), nil
		})
	}
	if err := pollReadyWith("http://fixture.invalid/healthz", 30*time.Second, nil, owned, newTransport); err != nil {
		t.Fatalf("pollReadyWith: %v", err)
	}
	mu.Lock()
	defer mu.Unlock()
	if got, want := strings.Join(events, ","), "check,probe,check,probe"; got != want {
		t.Fatalf("events = %s, want %s", got, want)
	}
}

// The probes of the real transport use connections of their own: a connection
// that the default client left in its pool before ownership cannot carry the
// owned probe.
func TestPollReadyWhileDoesNotReuseAConnectionFromBeforeOwnership(t *testing.T) {
	t.Parallel()
	var newConns atomic.Int32
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	srv.Config.ConnState = func(_ net.Conn, state http.ConnState) {
		if state == http.StateNew {
			newConns.Add(1)
		}
	}
	srv.Start()
	t.Cleanup(srv.Close)

	// Leave a keep-alive connection in the pool of the default client.
	resp, err := http.Get(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = io.Copy(io.Discard, resp.Body)
	resp.Body.Close()
	if got := newConns.Load(); got != 1 {
		t.Fatalf("connections before the poll = %d, want 1", got)
	}
	if err := pollReadyWhile(srv.URL, 30*time.Second, nil, func() bool { return true }); err != nil {
		t.Fatalf("pollReadyWhile: %v", err)
	}
	if got := newConns.Load(); got != 2 {
		t.Fatalf("connections after the owned probe = %d, want 2 (the probe must open its own connection)", got)
	}
}

// A process that exits before a qualifying 200 fails the wait with the exit
// error and the last probe result, whatever the earlier answers said.
func TestPollReadyWithReportsTheExitAfterAnUnqualifiedAnswer(t *testing.T) {
	t.Parallel()
	exited := make(chan struct{})
	p := &probeRecorder{}
	p.onRequest = func(_ int, r *http.Request) (*http.Response, error) { return okResponse(r), nil }
	checks := 0
	owned := func() bool {
		checks++
		if checks == 2 {
			// The process exits after the first answer and before the
			// second probe can start.
			close(exited)
			p.owned.Store(true)
		}
		return p.owned.Load()
	}
	err := pollReadyWith("http://fixture.invalid/healthz", 30*time.Second, exited, owned, p.newTransport)
	if !errors.Is(err, errProcessExited) {
		t.Fatalf("pollReadyWith = %v, want errProcessExited", err)
	}
	if !strings.Contains(err.Error(), errNotOwned.Error()) {
		t.Fatalf("pollReadyWith = %q, want the last probe result (%s)", err, errNotOwned)
	}
	if _, requests, _ := p.snapshot(); requests != 1 {
		t.Fatalf("requests = %d, want 1 (no probe starts after the exit)", requests)
	}
}

// When the budget expires before a qualifying 200, the timeout error keeps the
// last useful result.
func TestPollReadyWithReportsTheTimeoutAfterAnUnqualifiedAnswer(t *testing.T) {
	t.Parallel()
	p := &probeRecorder{}
	p.onRequest = func(_ int, r *http.Request) (*http.Response, error) { return okResponse(r), nil }
	err := pollReadyWith("http://fixture.invalid/healthz", 300*time.Millisecond, nil, p.owned.Load, p.newTransport)
	if !errors.Is(err, errNotOwned) {
		t.Fatalf("pollReadyWith = %v, want the last probe result (%s)", err, errNotOwned)
	}
	if !strings.HasPrefix(err.Error(), "not healthy within 300ms: ") {
		t.Fatalf("pollReadyWith = %q, want the startup timeout diagnostic", err)
	}
}

// Without an ownership check, a timely 200 still succeeds and the poller does
// not create a transport.
func TestPollReadyWithoutOwnershipCheckKeepsTheHealthOnlyPath(t *testing.T) {
	t.Parallel()
	srv := foreignHealthServer(t)
	newTransport := func() http.RoundTripper {
		t.Error("the health-only path created a probe transport")
		return nil
	}
	if err := pollReadyWith(srv.URL, 30*time.Second, nil, nil, newTransport); err != nil {
		t.Fatalf("pollReadyWith: %v", err)
	}
}
