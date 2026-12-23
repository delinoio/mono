// SPDX-License-Identifier: FSL-1.1-ALv2

package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/delinoio/mono/servers/accounts-api/internal/server"
)

// failingListener fails every Accept call, which makes http.Server.Serve return
// the error immediately.
type failingListener struct {
	net.Listener
	err error
}

func (l failingListener) Accept() (net.Conn, error) { return nil, l.err }

type acceptErrorOnCloseListener struct {
	net.Listener
	err error
}

func (l acceptErrorOnCloseListener) Accept() (net.Conn, error) {
	conn, err := l.Listener.Accept()
	if errors.Is(err, net.ErrClosed) {
		return nil, l.err
	}
	return conn, err
}

type closeNotifyingListener struct {
	net.Listener
	closed    chan struct{}
	closeOnce sync.Once
}

func (l *closeNotifyingListener) Close() error {
	err := l.Listener.Close()
	if err == nil {
		l.closeOnce.Do(func() { close(l.closed) })
	}
	return err
}

// readLimitedListener caps reads and records their sizes for tests that open
// one client connection.
type readLimitedListener struct {
	net.Listener
	maxReadSize int
	mu          sync.Mutex
	sizes       []int
}

func (l *readLimitedListener) Accept() (net.Conn, error) {
	conn, err := l.Listener.Accept()
	if err != nil {
		return nil, err
	}
	return &readLimitedConn{Conn: conn, listener: l}, nil
}

func (l *readLimitedListener) readSizes() []int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return slices.Clone(l.sizes)
}

type readLimitedConn struct {
	net.Conn
	listener *readLimitedListener
}

func (c *readLimitedConn) Read(p []byte) (int, error) {
	n, err := c.Conn.Read(p[:min(len(p), c.listener.maxReadSize)])
	if n > 0 {
		c.listener.mu.Lock()
		c.listener.sizes = append(c.listener.sizes, n)
		c.listener.mu.Unlock()
	}
	return n, err
}

// noStop stands in for the signal-registration stop function in tests that
// drive serve with a plain context.
func noStop() {}

func newTestListener(t *testing.T) net.Listener {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	return listener
}

// serveStopTimeout bounds how long a fixture cleanup waits for serve to return
// after its context is cancelled.
const serveStopTimeout = 5 * time.Second

// stopServe cancels the serve context and waits at most serveStopTimeout for
// serve to return. When serve stalls, it reports a test error and closes the
// listener, so that the cleanup chain (including the listener cleanup that was
// registered earlier) can proceed instead of hanging until the test binary
// times out.
func stopServe(t *testing.T, cancel context.CancelFunc, done <-chan error, listener net.Listener) {
	t.Helper()
	stopServeWithin(t.Error, cancel, done, serveStopTimeout, listener)
}

// stopServeWithin is stopServe with an injectable failure reporter and
// deadline, so that tests can exercise the stalled path.
func stopServeWithin(report func(args ...any), cancel context.CancelFunc, done <-chan error, timeout time.Duration, listener net.Listener) {
	cancel()
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case <-done:
	case <-timer.C:
		report("serve did not return during cleanup")
		_ = listener.Close()
	}
}

func newTestLogger() *slog.Logger {
	return slog.New(slog.NewJSONHandler(io.Discard, nil))
}

func TestAwaitServeReturnsServeErrorWhenContextIsAlreadyCancelled(t *testing.T) {
	acceptErr := errors.New("accept failed")
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	// Both select cases are ready; the serve error must not depend on which wins.
	for range 100 {
		serveErr := make(chan error, 1)
		serveErr <- acceptErr
		err := awaitServe(ctx, noStop, &http.Server{}, serveErr, newTestLogger(), time.Second)
		if !errors.Is(err, acceptErr) {
			t.Fatalf("awaitServe error = %v, want %v", err, acceptErr)
		}
	}
}

func TestAwaitServeIgnoresErrServerClosed(t *testing.T) {
	serveErr := make(chan error, 1)
	serveErr <- http.ErrServerClosed

	if err := awaitServe(context.Background(), noStop, &http.Server{}, serveErr, newTestLogger(), time.Second); err != nil {
		t.Fatalf("awaitServe error = %v, want nil", err)
	}
}

func TestAwaitServeIgnoresErrServerClosedAfterShutdown(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	serveErr := make(chan error, 1)
	serveErr <- http.ErrServerClosed

	if err := awaitServe(ctx, noStop, &http.Server{}, serveErr, newTestLogger(), time.Second); err != nil {
		t.Fatalf("awaitServe error = %v, want nil", err)
	}
}

func TestServeReturnsServeErrorBeforeShutdown(t *testing.T) {
	acceptErr := errors.New("accept failed")

	err := serve(context.Background(), noStop, &http.Server{}, failingListener{Listener: newTestListener(t), err: acceptErr}, newTestLogger(), time.Second)
	if !errors.Is(err, acceptErr) {
		t.Fatalf("serve error = %v, want %v", err, acceptErr)
	}
}

func TestServePublicListenerFailureCancelsRequestAtDrainDeadline(t *testing.T) {
	const timeout = 200 * time.Millisecond
	acceptErr := errors.New("public accept failed permanently")
	listener := newTestListener(t)
	started := make(chan struct{})
	release := make(chan struct{})
	t.Cleanup(func() { close(release) })
	cancelledAt := make(chan time.Time, 1)
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(started)
		select {
		case <-r.Context().Done():
			cancelledAt <- time.Now()
		case <-release:
		}
	})}
	done := runAsync(func() error {
		return serve(context.Background(), noStop, srv, acceptErrorOnCloseListener{listener, acceptErr}, newTestLogger(), timeout)
	})
	_, requestErr := getWithEarlyError(listener.Addr().String())
	if err := awaitHandlerStarted(started, requestErr, done, handlerStartTimeout); err != nil {
		t.Fatal(err)
	}
	failedAt := time.Now()
	if err := listener.Close(); err != nil {
		t.Fatalf("fail public listener: %v", err)
	}

	select {
	case err := <-done:
		if !errors.Is(err, acceptErr) || !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("serve error = %v, want both %v and %v", err, acceptErr, context.DeadlineExceeded)
		}
	case <-time.After(handlerStartTimeout):
		t.Fatal("serve did not return after the drain deadline")
	}
	select {
	case at := <-cancelledAt:
		if elapsed := at.Sub(failedAt); elapsed < timeout {
			t.Fatalf("request context cancelled %v after public listener failure, want at least %v", elapsed, timeout)
		}
	case <-time.After(handlerStartTimeout):
		t.Fatal("request context was not cancelled after the drain deadline")
	}
}

func TestServeIgnoresErrServerClosed(t *testing.T) {
	srv := &http.Server{}
	// Closing before Serve makes Serve return http.ErrServerClosed.
	if err := srv.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}

	if err := serve(context.Background(), noStop, srv, newTestListener(t), newTestLogger(), time.Second); err != nil {
		t.Fatalf("serve error = %v, want nil", err)
	}
}

func TestServeCleanShutdownReturnsNil(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	// Create the listener on the test goroutine: newTestListener calls t.Fatalf,
	// which must not run on any other goroutine.
	listener := newTestListener(t)
	done := make(chan error, 1)
	go func() {
		done <- serve(ctx, noStop, &http.Server{}, listener, newTestLogger(), time.Second)
	}()

	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("serve error = %v, want nil", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("serve did not return after the context was cancelled")
	}
}

// startServe runs serve on a real listener and returns the server, the listener
// address and a channel that receives serve's result. The caller may read
// srv.BaseContext only after serve has returned, because serve sets it.
func startServe(ctx context.Context, t *testing.T, handler http.Handler, timeout time.Duration) (*http.Server, string, <-chan error) {
	t.Helper()
	listener := newTestListener(t)
	srv := &http.Server{Handler: handler}
	done := make(chan error, 1)
	go func() {
		done <- serve(ctx, noStop, srv, listener, newTestLogger(), timeout)
	}()
	return srv, listener.Addr().String(), done
}

// handlerStartTimeout bounds how long a drain test waits for its request to
// reach the handler before it reports a diagnostic instead of hanging.
const handlerStartTimeout = 5 * time.Second

// response is the client-side result of one background GET.
type response struct {
	status int
	body   string
	err    error
}

// getWithEarlyError sends one GET to addr in the background. The full result arrives on
// responded. When the request fails or answers with anything but 200 OK, the
// cause also arrives on requestErr, so a caller waiting for the handler to start
// can stop early. Both channels are buffered, so the goroutine never blocks.
func getWithEarlyError(addr string) (responded <-chan response, requestErr <-chan error) {
	return getWithEarlyErrorClient(http.DefaultClient, addr)
}

// getWithEarlyErrorClient is getWithEarlyError with a per-call client, so a test
// can inject a transport failure without touching http.DefaultClient.
func getWithEarlyErrorClient(client *http.Client, addr string) (responded <-chan response, requestErr <-chan error) {
	resultCh := make(chan response, 1)
	errCh := make(chan error, 1)
	go func() {
		result := response{}
		resp, err := client.Get("http://" + addr + "/")
		if err != nil {
			result.err = err
		} else {
			defer resp.Body.Close()
			body, readErr := io.ReadAll(resp.Body)
			result = response{status: resp.StatusCode, body: string(body), err: readErr}
		}
		resultCh <- result
		switch {
		case result.err != nil:
			errCh <- result.err
		case result.status != http.StatusOK:
			errCh <- fmt.Errorf("unexpected status %d", result.status)
		}
	}()
	return resultCh, errCh
}

// awaitHandlerStarted waits until the handler signals started. It returns a
// diagnostic error when the request fails first, serve exits first or timeout
// elapses, so a request that never reaches the handler cannot hang the test.
func awaitHandlerStarted(started <-chan struct{}, requestErr <-chan error, done <-chan error, timeout time.Duration) error {
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case <-started:
		return nil
	case err := <-requestErr:
		return fmt.Errorf("request failed before the handler started: %w", err)
	case err := <-done:
		return fmt.Errorf("serve returned before the handler started: %v", err)
	case <-timer.C:
		return fmt.Errorf("handler did not start within %v", timeout)
	}
}

func TestAwaitHandlerStartedReturnsNilOnceHandlerStarted(t *testing.T) {
	started := make(chan struct{})
	close(started)
	if err := awaitHandlerStarted(started, make(chan error), make(chan error), time.Second); err != nil {
		t.Fatalf("awaitHandlerStarted = %v, want nil", err)
	}
}

func TestAwaitHandlerStartedReportsEarlyRequestError(t *testing.T) {
	cause := errors.New("connection refused")
	requestErr := make(chan error, 1)
	requestErr <- cause
	err := awaitHandlerStarted(make(chan struct{}), requestErr, make(chan error), time.Minute)
	if !errors.Is(err, cause) {
		t.Fatalf("awaitHandlerStarted = %v, want it to wrap %v", err, cause)
	}
}

func TestAwaitHandlerStartedReportsEarlyServeExit(t *testing.T) {
	for _, serveErr := range []error{nil, errors.New("accept failed")} {
		done := make(chan error, 1)
		done <- serveErr
		err := awaitHandlerStarted(make(chan struct{}), make(chan error), done, time.Minute)
		if err == nil || !strings.Contains(err.Error(), "serve returned before the handler started") {
			t.Fatalf("awaitHandlerStarted with serve result %v = %v, want a serve-exit diagnostic", serveErr, err)
		}
	}
}

func TestAwaitHandlerStartedTimesOut(t *testing.T) {
	begin := time.Now()
	err := awaitHandlerStarted(make(chan struct{}), make(chan error), make(chan error), 50*time.Millisecond)
	if err == nil || !strings.Contains(err.Error(), "did not start") {
		t.Fatalf("awaitHandlerStarted = %v, want a timeout diagnostic", err)
	}
	if elapsed := time.Since(begin); elapsed > 5*time.Second {
		t.Fatalf("awaitHandlerStarted took %v, want it bounded by its timeout", elapsed)
	}
}

// roundTripperFunc adapts a function to http.RoundTripper.
type roundTripperFunc func(*http.Request) (*http.Response, error)

func (f roundTripperFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// A request that is refused never reaches a handler. The wait must surface the
// client error within the bound instead of hanging. The refusal is injected
// through the client's transport, so the test does not depend on an address
// that it no longer owns and that the operating system can hand out again.
func TestAwaitHandlerStartedReportsFailedRequestToClosedListener(t *testing.T) {
	const addr = "127.0.0.1:12345"
	refusal := &net.OpError{Op: "dial", Net: "tcp", Err: os.NewSyscallError("connect", tcpRefusalCode())}
	client := &http.Client{Transport: roundTripperFunc(func(*http.Request) (*http.Response, error) {
		return nil, refusal
	})}
	started := make(chan struct{})
	done := make(chan error)

	_, requestErr := getWithEarlyErrorClient(client, addr)
	err := awaitHandlerStarted(started, requestErr, done, handlerStartTimeout)
	if err == nil || !strings.Contains(err.Error(), "request failed before the handler started") {
		t.Fatalf("awaitHandlerStarted = %v, want a request-failure diagnostic", err)
	}
	if !errors.Is(err, refusal) {
		t.Fatalf("awaitHandlerStarted = %v, want it to wrap the injected refusal %v", err, refusal)
	}
	select {
	case <-started:
		t.Fatal("handler-start channel was signaled for a refused request")
	default:
	}
	select {
	case serveErr := <-done:
		t.Fatalf("serve-result channel was signaled with %v for a refused request", serveErr)
	default:
	}
}

func TestServeDrainsInFlightRequestWithoutCancellingItsContext(t *testing.T) {
	const waitTimeout = 5 * time.Second
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	listener := &closeNotifyingListener{Listener: newTestListener(t), closed: make(chan struct{})}
	started := make(chan struct{})
	checkContext := make(chan struct{})
	release := make(chan struct{})
	var startOnce, releaseOnce sync.Once
	// Release the handler on every exit path, including an early Fatalf, so it
	// never stays blocked after the test ends.
	releaseHandler := func() { releaseOnce.Do(func() { close(release) }) }
	t.Cleanup(releaseHandler)
	handlerCtxErr := make(chan error, 1)
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		startOnce.Do(func() { close(started) })
		select {
		case <-checkContext:
			handlerCtxErr <- r.Context().Err()
		case <-release:
			return
		}
		<-release
		_, _ = io.WriteString(w, "completed")
	})}
	done := make(chan error, 1)
	go func() {
		done <- serve(ctx, noStop, srv, listener, newTestLogger(), 5*time.Second)
	}()

	responded, requestErr := getWithEarlyError(listener.Addr().String())

	if err := awaitHandlerStarted(started, requestErr, done, handlerStartTimeout); err != nil {
		t.Fatal(err)
	}
	cancel() // the shutdown trigger

	select {
	case <-listener.closed:
	case err := <-requestErr:
		t.Fatalf("request failed while waiting for the public listener to close: %v", err)
	case err := <-done:
		t.Fatalf("serve returned %v while waiting for the public listener to close", err)
	case <-time.After(waitTimeout):
		t.Fatal("public listener did not close after the shutdown trigger")
	}

	close(checkContext)
	select {
	case err := <-handlerCtxErr:
		if err != nil {
			t.Fatalf("request context error during drain = %v, want nil", err)
		}
	case err := <-requestErr:
		t.Fatalf("request failed while waiting for its context error: %v", err)
	case err := <-done:
		t.Fatalf("serve returned %v before the handler reported its context error", err)
	case <-time.After(waitTimeout):
		t.Fatal("handler did not report its context error during drain")
	}
	select {
	case err := <-requestErr:
		t.Fatalf("request failed before handler release: %v", err)
	case err := <-done:
		t.Fatalf("serve returned %v before handler release", err)
	default:
	}

	releaseHandler()
	select {
	case got := <-responded:
		if got.err != nil || got.status != http.StatusOK || got.body != "completed" {
			t.Fatalf("response = %+v, want 200 completed", got)
		}
	case <-time.After(waitTimeout):
		t.Fatal("request did not complete after handler release")
	}
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("serve error = %v, want nil", err)
		}
	case <-time.After(waitTimeout):
		t.Fatal("serve did not return after the request completed")
	}

	// The server-lifetime context ends with the drain. Read it through
	// srv.BaseContext: a request context is released once its handler returns, so
	// it would report cancellation even without the server-lifetime cancel.
	// Receiving from done orders this read after serve set BaseContext.
	if err := srv.BaseContext(nil).Err(); err == nil {
		t.Fatal("server-lifetime context was not cancelled after a successful drain")
	}
}

func TestServeCancelsRequestContextOnlyAfterShutdownDeadline(t *testing.T) {
	const timeout = 200 * time.Millisecond
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	started := make(chan struct{})
	release := make(chan struct{})
	var startOnce, releaseOnce sync.Once
	// Release the handler on every exit path, including an early Fatalf, so it
	// never stays blocked after the test ends. The expected path is the request
	// context cancellation at the shutdown deadline.
	t.Cleanup(func() { releaseOnce.Do(func() { close(release) }) })
	cancelledAt := make(chan time.Time, 1)
	_, addr, done := startServe(ctx, t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		startOnce.Do(func() { close(started) })
		select {
		case <-r.Context().Done():
			cancelledAt <- time.Now()
		case <-release:
		}
	}), timeout)

	// The request is expected to fail once the shutdown deadline cuts it off, so
	// only its early failure is used, to stop waiting for the handler.
	_, requestErr := getWithEarlyError(addr)

	if err := awaitHandlerStarted(started, requestErr, done, handlerStartTimeout); err != nil {
		t.Fatal(err)
	}
	shutdownStartedAt := time.Now()
	cancel()

	select {
	case err := <-done:
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("serve error = %v, want %v", err, context.DeadlineExceeded)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("serve did not return after the shutdown deadline")
	}
	select {
	case at := <-cancelledAt:
		if elapsed := at.Sub(shutdownStartedAt); elapsed < timeout {
			t.Fatalf("request context cancelled %v after shutdown started, want at least %v", elapsed, timeout)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("request context was not cancelled after the shutdown deadline")
	}
}

// serveThroughNewServer sends one GET to handler on a real HTTP server built by
// newServer, with the logger writing JSON to a buffer. It returns the client
// error (nil when a response arrived), the client-observed status (0 on error)
// and the decoded log records. Close waits for in-flight handlers, so every
// record is complete when it returns.
func serveThroughNewServer(t *testing.T, handler http.HandlerFunc) (clientErr error, clientStatus int, records []map[string]any) {
	t.Helper()
	var logs bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&logs, nil))
	ts := httptest.NewUnstartedServer(nil)
	ts.Config = newServer(handler, logger)
	ts.Start()
	defer ts.Close()

	resp, err := http.Get(ts.URL + "/probe")
	if err == nil {
		clientStatus = resp.StatusCode
		resp.Body.Close()
	}
	ts.Close()

	for _, line := range strings.Split(strings.TrimSpace(logs.String()), "\n") {
		if line == "" {
			continue
		}
		var record map[string]any
		if err := json.Unmarshal([]byte(line), &record); err != nil {
			t.Fatalf("log line is not JSON: %q: %v", line, err)
		}
		records = append(records, record)
	}
	return err, clientStatus, records
}

func TestNewServerSetsErrorLog(t *testing.T) {
	srv := newServer(http.NotFoundHandler(), newTestLogger())
	if srv.ErrorLog == nil {
		t.Fatal("ErrorLog is nil; net/http would write plain text to stderr")
	}
	if srv.ReadHeaderTimeout != 10*time.Second {
		t.Errorf("ReadHeaderTimeout = %v, want 10s", srv.ReadHeaderTimeout)
	}
}

func TestNewServerSetsBoundedTimeouts(t *testing.T) {
	srv := newServer(http.NotFoundHandler(), newTestLogger())
	if srv.ReadTimeout != 30*time.Second {
		t.Errorf("ReadTimeout = %v, want 30s", srv.ReadTimeout)
	}
	if srv.WriteTimeout != 30*time.Second {
		t.Errorf("WriteTimeout = %v, want 30s", srv.WriteTimeout)
	}
	if srv.IdleTimeout != 120*time.Second {
		t.Errorf("IdleTimeout = %v, want 120s", srv.IdleTimeout)
	}
	if srv.ReadTimeout < srv.ReadHeaderTimeout {
		t.Errorf("ReadTimeout %v is below ReadHeaderTimeout %v", srv.ReadTimeout, srv.ReadHeaderTimeout)
	}
}

// startShortTimeoutServer serves the real handler through newServer on a
// loopback listener, with ReadTimeout and IdleTimeout shrunk so the tests can
// observe the connection being closed. It returns the listen address and the
// captured logs.
func startShortTimeoutServer(t *testing.T, timeout time.Duration) (string, *syncBuffer, <-chan struct{}) {
	t.Helper()
	logs := &syncBuffer{}
	logger := slog.New(slog.NewJSONHandler(logs, nil))
	srv := newServer(server.NewHandler(logger), logger)
	srv.ReadTimeout = timeout
	srv.IdleTimeout = timeout
	terminal := watchConnTerminal(srv)

	listener := newTestListener(t)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- serve(ctx, noStop, srv, listener, logger, time.Second) }()
	t.Cleanup(func() { stopServe(t, cancel, done, listener) })
	return listener.Addr().String(), logs, terminal
}

// syncBuffer is a bytes.Buffer that is safe for the concurrent writes of the
// server goroutines and the reads of the test.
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

// expectClosedWithin fails unless the server closes conn (read returns EOF or a
// reset) before limit elapses. It returns how long the close took. Data the
// server sends before closing is drained and returned.
func expectClosedWithin(t *testing.T, conn net.Conn, limit time.Duration) (time.Duration, string) {
	t.Helper()
	start := time.Now()
	if err := conn.SetReadDeadline(start.Add(limit)); err != nil {
		t.Fatalf("set read deadline: %v", err)
	}
	received, err := io.ReadAll(conn)
	elapsed := time.Since(start)
	var netErr net.Error
	if errors.As(err, &netErr) && netErr.Timeout() {
		t.Fatalf("connection still open after %v, want it closed by the server", limit)
	}
	return elapsed, string(received)
}

// readDeadlinePhase names which server read deadline a SetReadDeadline call
// programs. net/http arms the header deadline when it sets up the connection
// and the whole-request deadline after it parsed the request head.
type readDeadlinePhase int

const (
	readDeadlinePhaseHeader readDeadlinePhase = iota
	readDeadlinePhaseWholeRequest
	// readDeadlinePhaseLater covers every deadline armed after the
	// whole-request deadline, for example an idle timeout.
	readDeadlinePhaseLater
	// readDeadlinePhaseCleared marks a SetReadDeadline call with the zero time,
	// which removes the deadline instead of programming a timeout.
	readDeadlinePhaseCleared
)

func (p readDeadlinePhase) String() string {
	switch p {
	case readDeadlinePhaseHeader:
		return "header"
	case readDeadlinePhaseWholeRequest:
		return "whole-request"
	case readDeadlinePhaseLater:
		return "later"
	case readDeadlinePhaseCleared:
		return "cleared"
	default:
		return fmt.Sprintf("unknown(%d)", int(p))
	}
}

// readDeadlineListener observes one loopback connection. It records every
// deadline the server programs, whenever the observer runs. Its buffers let the
// server finish before the test reads any events or drains the client socket.
type readDeadlineListener struct {
	net.Listener
	timedOut chan readDeadlineTimeout
	closed   chan struct{}
	// terminal is the watchConnTerminal channel of the server.
	terminal <-chan struct{}

	mu sync.Mutex
	// events holds every SetReadDeadline call in call order. The tests consume
	// the events that program a deadline through next.
	events []readDeadlineEvent
	next   int
	// armed counts the events that programmed a deadline. It assigns phases.
	armed int
	// current is the last deadline programmed on the connection.
	current time.Time
	// abortPending is true from just before the TCP setter installs the
	// deadline that net/http programs to abort its background read until the
	// next deadline is recorded. The aborted read can fail before record runs,
	// while current still holds the previous deadline.
	abortPending bool
	// reads holds every server read that returned bytes, in call order.
	reads []readDeadlineRead
	// pauseAfterInstall simulates a scheduler pause of the observer between the
	// moment the TCP setter installed a deadline and the moment the observer
	// records it. It is nil outside the tests of the fixture itself.
	pauseAfterInstall map[readDeadlinePhase]time.Duration
}

// readDeadlineEvent is one SetReadDeadline call.
type readDeadlineEvent struct {
	// requestedAt is sampled before the TCP setter runs, so a late observer
	// cannot move it.
	requestedAt time.Time
	// deadline is the deadline the server programmed.
	deadline time.Time
	phase    readDeadlinePhase
}

// readDeadlineRead is a server read that returned bytes.
type readDeadlineRead struct {
	// at is when the observer saw the read return.
	at time.Time
	// bytes is the number of bytes the read returned.
	bytes int
	// deadline is the deadline that applied to the read.
	deadline time.Time
}

// readDeadlineTimeout is a server read that ended with a deadline error.
type readDeadlineTimeout struct {
	// at is when the observer saw the timeout. A late observer can only move it
	// later, never earlier.
	at time.Time
	// deadline is the deadline that applied to the read.
	deadline time.Time
}

func startReadDeadlineServer(t *testing.T, headerTimeout, requestTimeout time.Duration) (string, *syncBuffer, *readDeadlineListener) {
	t.Helper()
	observed := &readDeadlineListener{
		timedOut: make(chan readDeadlineTimeout, 1),
		closed:   make(chan struct{}, 1),
	}
	addr, logs, _, _, terminal := startRejectLogServerTerminal(t, headerTimeout, time.Minute, func(srv *http.Server, listener net.Listener) net.Listener {
		srv.ReadTimeout = requestTimeout
		observed.Listener = listener
		return observed
	})
	observed.terminal = terminal
	return addr, logs, observed
}

// pauseObserverAfterInstall makes the observer stall for d after the TCP setter
// installed the deadline of phase and before the observer records it. Call it
// before the client dials.
func (l *readDeadlineListener) pauseObserverAfterInstall(phase readDeadlinePhase, d time.Duration) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.pauseAfterInstall == nil {
		l.pauseAfterInstall = make(map[readDeadlinePhase]time.Duration)
	}
	l.pauseAfterInstall[phase] = d
}

func (l *readDeadlineListener) Accept() (net.Conn, error) {
	conn, err := l.Listener.Accept()
	if err != nil {
		return nil, err
	}
	// The fixture uses a TCP listener. Embedding TCPConn also preserves CloseWrite.
	return &readDeadlineConn{TCPConn: conn.(*net.TCPConn), listener: l}, nil
}

// record stores a SetReadDeadline call. It never drops an event: whether the
// deadline is still in the future by now depends on how late the observer runs,
// and the programmed deadline does not.
func (l *readDeadlineListener) record(requestedAt, deadline time.Time) readDeadlineEvent {
	l.mu.Lock()
	defer l.mu.Unlock()
	event := readDeadlineEvent{requestedAt: requestedAt, deadline: deadline, phase: readDeadlinePhaseCleared}
	if !deadline.IsZero() {
		switch l.armed {
		case 0:
			event.phase = readDeadlinePhaseHeader
		case 1:
			event.phase = readDeadlinePhaseWholeRequest
		default:
			event.phase = readDeadlinePhaseLater
		}
		l.armed++
	}
	l.current = deadline
	l.abortPending = false
	l.events = append(l.events, event)
	return event
}

// announceInstall tells the observer that the TCP setter is about to install
// deadline. Only the deadline that aborts the background read needs it: the read
// fails as soon as the setter installs it, so the observer cannot wait for record
// to learn why the read failed.
func (l *readDeadlineListener) announceInstall(deadline time.Time) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.abortPending = deadline.Equal(netHTTPAbortReadDeadline)
}

// readAbortInProgress reports whether the deadline that aborts the background
// read is installed or is being installed.
func (l *readDeadlineListener) readAbortInProgress() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.abortPending || l.current.Equal(netHTTPAbortReadDeadline)
}

// pauseFor returns the observer pause that applies to the next programmed
// deadline.
func (l *readDeadlineListener) pauseFor(deadline time.Time) time.Duration {
	if deadline.IsZero() {
		return 0
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	switch l.armed {
	case 0:
		return l.pauseAfterInstall[readDeadlinePhaseHeader]
	case 1:
		return l.pauseAfterInstall[readDeadlinePhaseWholeRequest]
	default:
		return l.pauseAfterInstall[readDeadlinePhaseLater]
	}
}

// recordRead stores a server read that returned n bytes under the deadline that
// applied to it.
func (l *readDeadlineListener) recordRead(at time.Time, n int) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.reads = append(l.reads, readDeadlineRead{at: at, bytes: n, deadline: l.current})
}

// readsSince returns the reads that returned bytes at or after since.
func (l *readDeadlineListener) readsSince(since time.Time) []readDeadlineRead {
	l.mu.Lock()
	defer l.mu.Unlock()
	var reads []readDeadlineRead
	for _, read := range l.reads {
		if !read.at.Before(since) {
			reads = append(reads, read)
		}
	}
	return reads
}

// deadlinesProgrammedSince returns the non-zero deadlines the server requested
// at or after since.
func (l *readDeadlineListener) deadlinesProgrammedSince(since time.Time) []time.Time {
	l.mu.Lock()
	defer l.mu.Unlock()
	var deadlines []time.Time
	for _, event := range l.events {
		if event.phase != readDeadlinePhaseCleared && !event.requestedAt.Before(since) {
			deadlines = append(deadlines, event.deadline)
		}
	}
	return deadlines
}

func (l *readDeadlineListener) currentDeadline() time.Time {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.current
}

// netHTTPAbortReadDeadline is the deadline (net/http's aLongTimeAgo) that
// net/http programs to abort its background read once a handler returns on a
// keep-alive connection. The aborted read fails with a deadline error that is
// not a server read timeout, so the fixture does not report it as one. Keep this
// in sync with net/http; the keep-alive header timeout test fails if it drifts.
var netHTTPAbortReadDeadline = time.Unix(1, 0)

type readDeadlineConn struct {
	*net.TCPConn
	listener *readDeadlineListener
}

func (c *readDeadlineConn) SetReadDeadline(deadline time.Time) error {
	requestedAt := time.Now()
	c.listener.announceInstall(deadline)
	if err := c.TCPConn.SetReadDeadline(deadline); err != nil {
		c.listener.announceInstall(time.Time{})
		return err
	}
	if pause := c.listener.pauseFor(deadline); pause > 0 {
		time.Sleep(pause)
	}
	c.listener.record(requestedAt, deadline)
	return nil
}

func (c *readDeadlineConn) Read(p []byte) (int, error) {
	n, err := c.TCPConn.Read(p)
	at := time.Now()
	if n > 0 {
		c.listener.recordRead(at, n)
	}
	if errors.Is(err, os.ErrDeadlineExceeded) {
		// The abort deadline may not be recorded yet, so ask the observer
		// before the deadline: reading current first would report the previous
		// deadline as a server read timeout.
		if !c.listener.readAbortInProgress() {
			select {
			case c.listener.timedOut <- readDeadlineTimeout{at: at, deadline: c.listener.currentDeadline()}:
			default:
			}
		}
	}
	return n, err
}

func (c *readDeadlineConn) Close() error {
	err := c.TCPConn.Close()
	if err == nil {
		c.listener.closed <- struct{}{}
	}
	return err
}

var errClosedWithoutReadTimeout = errors.New("server closed the connection without a read timeout")

func (l *readDeadlineListener) readTimeoutAfterClose(limit time.Duration) (readDeadlineTimeout, error) {
	select {
	case <-l.closed:
	case <-time.After(limit):
		return readDeadlineTimeout{}, fmt.Errorf("server did not close the connection within %v", limit)
	}
	// Read publishes its timeout before returning control to the server.
	select {
	case timeout := <-l.timedOut:
		return timeout, nil
	default:
		return readDeadlineTimeout{}, errClosedWithoutReadTimeout
	}
}

// nextDeadline returns the next deadline the server programmed and fails the
// test unless it belongs to phase. Calls that clear the deadline are skipped.
func (l *readDeadlineListener) nextDeadline(t *testing.T, phase readDeadlinePhase) readDeadlineEvent {
	t.Helper()
	l.mu.Lock()
	defer l.mu.Unlock()
	for l.next < len(l.events) {
		event := l.events[l.next]
		l.next++
		if event.phase == readDeadlinePhaseCleared {
			continue
		}
		if event.phase != phase {
			t.Fatalf("server programmed a %s read deadline, want the %s read deadline", event.phase, phase)
		}
		return event
	}
	t.Fatalf("server did not program a %s read deadline", phase)
	return readDeadlineEvent{}
}

// readTimeoutViolation reports why a server read timeout does not match the
// deadline programmed for it. The timeout must not end before that deadline,
// and the header deadline must have been programmed at least minimum ahead of
// its request. Both comparisons use values fixed when the server acted, so a
// late observer cannot change the result.
func readTimeoutViolation(initial readDeadlineEvent, timeout readDeadlineTimeout, minimum time.Duration) error {
	if timeout.at.Before(timeout.deadline) {
		return fmt.Errorf("server read timed out %v before its programmed deadline", timeout.deadline.Sub(timeout.at))
	}
	if programmed := initial.deadline.Sub(initial.requestedAt); programmed < minimum {
		return fmt.Errorf("server programmed the header deadline only %v ahead of its request, want at least %v", programmed, minimum)
	}
	return nil
}

func (l *readDeadlineListener) assertReadTimeout(t *testing.T, limit, minimum time.Duration) (readDeadlineEvent, readDeadlineTimeout) {
	t.Helper()
	timeout, err := l.readTimeoutAfterClose(limit)
	if err != nil {
		t.Fatal(err)
	}
	initial := l.nextDeadline(t, readDeadlinePhaseHeader)
	if err := readTimeoutViolation(initial, timeout, minimum); err != nil {
		t.Error(err)
	}
	return initial, timeout
}

// stalledRequestBodyCase starts a server with a stalled request body and checks
// the header and whole-request deadlines. pauses stalls the observer after the
// TCP setter installed the deadline of each phase listed.
func stalledRequestBodyCase(t *testing.T, pauses map[readDeadlinePhase]time.Duration) {
	t.Helper()
	const headerTimeout = 200 * time.Millisecond
	const requestTimeout = 300 * time.Millisecond
	const waitLimit = 10 * requestTimeout
	addr, _, observed := startReadDeadlineServer(t, headerTimeout, requestTimeout)
	for phase, pause := range pauses {
		observed.pauseObserverAfterInstall(phase, pause)
	}

	conn := dialRaw(t, addr)
	// Full headers with a declared body, then no body bytes.
	if _, err := io.WriteString(conn, "POST /healthz HTTP/1.1\r\nHost: test\r\nContent-Length: 100\r\n\r\n"); err != nil {
		t.Fatalf("write: %v", err)
	}

	initial, timeout := observed.assertReadTimeout(t, waitLimit, requestTimeout/2)
	body := observed.nextDeadline(t, readDeadlinePhaseWholeRequest)
	// The whole-request deadline follows header parsing. net/http can anchor
	// the header deadline earlier, when it sets up the connection.
	const minimumShift = (requestTimeout - headerTimeout) / 2
	if shift := body.deadline.Sub(initial.deadline); shift < minimumShift {
		t.Errorf("whole-request deadline shifted by %v, want at least %v", shift, minimumShift)
	}
	if !timeout.deadline.Equal(body.deadline) {
		t.Errorf("server read timed out against deadline %v, want the whole-request deadline %v", timeout.deadline, body.deadline)
	}
	if timeout.at.Before(body.deadline) {
		t.Error("server read timed out before the whole-request deadline")
	}
	expectClosedWithin(t, conn, waitLimit)
}

func TestNewServerClosesConnectionWithStalledRequestBody(t *testing.T) {
	stalledRequestBodyCase(t, nil)
}

// TestReadDeadlineObserverPausedAfterInstallKeepsDeadlines stalls the observer
// for longer than the deadline it just installed. The fixture must still keep
// the deadline with its phase and must not report an early timeout.
func TestReadDeadlineObserverPausedAfterInstallKeepsDeadlines(t *testing.T) {
	const headerTimeout = 200 * time.Millisecond
	const requestTimeout = 300 * time.Millisecond
	const pastDeadline = 100 * time.Millisecond

	t.Run("header deadline", func(t *testing.T) {
		const waitLimit = 10 * headerTimeout
		addr, _, observed := startReadDeadlineServer(t, headerTimeout, time.Minute)
		observed.pauseObserverAfterInstall(readDeadlinePhaseHeader, headerTimeout+pastDeadline)
		conn := dialRaw(t, addr)

		initial, timeout := observed.assertReadTimeout(t, waitLimit, headerTimeout/2)
		if !timeout.deadline.Equal(initial.deadline) {
			t.Errorf("server read timed out against deadline %v, want the header deadline %v", timeout.deadline, initial.deadline)
		}
		expectClosedWithin(t, conn, waitLimit)
	})

	t.Run("whole-request deadline", func(t *testing.T) {
		stalledRequestBodyCase(t, map[readDeadlinePhase]time.Duration{
			readDeadlinePhaseHeader:       0,
			readDeadlinePhaseWholeRequest: requestTimeout + pastDeadline,
		})
	})
}

func TestReadTimeoutViolationDetectsReadEndingBeforeItsDeadline(t *testing.T) {
	t.Parallel()
	const minimum = 100 * time.Millisecond
	requestedAt := time.Now()
	deadline := requestedAt.Add(200 * time.Millisecond)
	initial := readDeadlineEvent{requestedAt: requestedAt, deadline: deadline, phase: readDeadlinePhaseHeader}
	for _, tc := range []struct {
		name    string
		initial readDeadlineEvent
		timeout readDeadlineTimeout
		wantErr bool
	}{
		{"timeout at the deadline", initial, readDeadlineTimeout{at: deadline, deadline: deadline}, false},
		{"timeout long after the deadline", initial, readDeadlineTimeout{at: deadline.Add(time.Hour), deadline: deadline}, false},
		{"timeout just before the deadline", initial, readDeadlineTimeout{at: deadline.Add(-time.Millisecond), deadline: deadline}, true},
		{"timeout right after the request", initial, readDeadlineTimeout{at: requestedAt, deadline: deadline}, true},
		{
			"deadline programmed too close to its request",
			readDeadlineEvent{requestedAt: requestedAt, deadline: requestedAt.Add(minimum / 2), phase: readDeadlinePhaseHeader},
			readDeadlineTimeout{at: requestedAt.Add(minimum), deadline: requestedAt.Add(minimum / 2)},
			true,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if err := readTimeoutViolation(tc.initial, tc.timeout, minimum); (err != nil) != tc.wantErr {
				t.Errorf("readTimeoutViolation error = %v, want error: %t", err, tc.wantErr)
			}
		})
	}
}

func TestReadDeadlineListenerDetectsEarlyClose(t *testing.T) {
	t.Parallel()
	const waitLimit = 5 * time.Second
	addr, _, observed := startReadDeadlineServer(t, time.Minute, 2*time.Minute)
	conn := dialRaw(t, addr)
	// EOF at the start of the request makes the server close its socket while
	// the header deadline is still in the future.
	if err := conn.(*net.TCPConn).CloseWrite(); err != nil {
		t.Fatalf("close client write side: %v", err)
	}
	if _, err := observed.readTimeoutAfterClose(waitLimit); !errors.Is(err, errClosedWithoutReadTimeout) {
		t.Fatalf("wait for server timeout and close: got %v, want %v", err, errClosedWithoutReadTimeout)
	}
	observed.nextDeadline(t, readDeadlinePhaseHeader)
	expectClosedWithin(t, conn, waitLimit)
}

func TestNewServerClosesIdleKeepAliveConnection(t *testing.T) {
	const timeout = 300 * time.Millisecond
	const waitLimit = 10 * timeout
	for _, tc := range []struct {
		name                   string
		waitForCloseBeforeRead bool
	}{
		{"prompt client read", false},
		{"client read after server close", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// Each subtest serves just one connection on its own listener.
			var idleAt, closedAt time.Time
			closed := make(chan struct{})
			var observed *idleDeadlineListener
			addr, logs, _, _ := startRejectLogServerWithShutdown(t, readHeaderTimeout, timeout, func(srv *http.Server, listener net.Listener) net.Listener {
				// Keep the ReadTimeout of newServer. Go falls back to it when
				// IdleTimeout is zero, so a shrunk ReadTimeout would let the
				// fallback pass this test.
				if srv.ReadTimeout != productionReadTimeout {
					t.Fatalf("ReadTimeout = %v, want the constructor value %v", srv.ReadTimeout, productionReadTimeout)
				}
				if srv.IdleTimeout != timeout {
					t.Fatalf("IdleTimeout = %v, want %v", srv.IdleTimeout, timeout)
				}
				observed = newIdleDeadlineListener(listener)
				productionConnState := srv.ConnState
				srv.ConnState = func(conn net.Conn, state http.ConnState) {
					at := time.Now()
					productionConnState(conn, state)
					switch state {
					case http.StateIdle:
						idleAt = at
						observed.markIdle(at)
					case http.StateClosed:
						closedAt = at
						close(closed)
					}
				}
				return observed
			})

			conn, err := net.DialTimeout("tcp", addr, waitLimit)
			if err != nil {
				t.Fatalf("dial: %v", err)
			}
			defer conn.Close()
			if err := conn.SetWriteDeadline(time.Now().Add(waitLimit)); err != nil {
				t.Fatalf("set write deadline: %v", err)
			}
			reader := bufio.NewReader(conn)
			if _, err := io.WriteString(conn, "GET /healthz HTTP/1.1\r\nHost: test\r\n\r\n"); err != nil {
				t.Fatalf("write: %v", err)
			}
			status, body := readResponse(t, conn, reader)
			if status != http.StatusOK || strings.TrimSpace(body) != `{"status":"ok"}` {
				t.Fatalf("healthz = %d %q, want 200 {\"status\":\"ok\"}", status, body)
			}

			deadline := time.Now().Add(waitLimit)
			if err := conn.SetReadDeadline(deadline); err != nil {
				t.Fatalf("set read deadline: %v", err)
			}
			awaitServerClose := func() {
				select {
				case <-closed:
				case <-time.After(time.Until(deadline)):
					t.Fatalf("server did not report StateClosed within %v", waitLimit)
				}
			}
			if tc.waitForCloseBeforeRead {
				awaitServerClose()
			}
			if _, err := reader.ReadByte(); !errors.Is(err, io.EOF) && !isConnReset(err) {
				t.Fatalf("read after health response: %v, want EOF or connection reset", err)
			}
			if !tc.waitForCloseBeforeRead {
				// The client can see EOF before the server runs ConnState.
				awaitServerClose()
			}
			if idleAt.IsZero() {
				t.Fatal("server did not report StateIdle before StateClosed")
			}
			if elapsed := closedAt.Sub(idleAt); elapsed < timeout/2 {
				t.Errorf("server closed the idle connection after %v, want at least %v", elapsed, timeout/2)
			}
			// The server armed a deadline for the idle connection before it
			// closed it, so this receive does not wait.
			armed := observed.await(t, waitLimit)
			if err := idleDeadlineViolation(armed.idleAt, armed.deadline, timeout); err != nil {
				t.Errorf("idle read deadline: %v", err)
			}
			if records := requestRecords(t, logs); len(records) != 1 {
				t.Errorf("http_request records = %d, want 1; logs: %s", len(records), logs.String())
			}
		})
	}
}

// TestNewServerIdleDeadlineFallsBackToReadTimeout is the control of
// TestNewServerClosesIdleKeepAliveConnection. With a zero IdleTimeout, Go arms
// the idle read deadline from ReadTimeout. The control checks the armed
// deadline instead of waiting for a closure after productionReadTimeout, and
// requires the short-idle assertion of the keep-alive test to fail on it.
func TestNewServerIdleDeadlineFallsBackToReadTimeout(t *testing.T) {
	const shortIdle = 300 * time.Millisecond
	const waitLimit = 10 * time.Second
	var observed *idleDeadlineListener
	addr, _, _, _ := startRejectLogServerWithShutdown(t, readHeaderTimeout, 0, func(srv *http.Server, listener net.Listener) net.Listener {
		if srv.ReadTimeout != productionReadTimeout {
			t.Fatalf("ReadTimeout = %v, want the constructor value %v", srv.ReadTimeout, productionReadTimeout)
		}
		observed = newIdleDeadlineListener(listener)
		productionConnState := srv.ConnState
		srv.ConnState = func(conn net.Conn, state http.ConnState) {
			at := time.Now()
			productionConnState(conn, state)
			if state == http.StateIdle {
				observed.markIdle(at)
			}
		}
		return observed
	})

	conn, err := net.DialTimeout("tcp", addr, waitLimit)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer conn.Close()
	if err := conn.SetDeadline(time.Now().Add(waitLimit)); err != nil {
		t.Fatalf("set deadline: %v", err)
	}
	if _, err := io.WriteString(conn, "GET /healthz HTTP/1.1\r\nHost: test\r\n\r\n"); err != nil {
		t.Fatalf("write: %v", err)
	}
	status, body := readResponse(t, conn, bufio.NewReader(conn))
	if status != http.StatusOK || strings.TrimSpace(body) != `{"status":"ok"}` {
		t.Fatalf("healthz = %d %q, want 200 {\"status\":\"ok\"}", status, body)
	}

	armed := observed.await(t, waitLimit)
	if err := idleDeadlineViolation(armed.idleAt, armed.deadline, shortIdle); err == nil {
		t.Errorf("the short-idle assertion accepted the deadline armed %v after StateIdle, want it to fail when IdleTimeout is zero", armed.deadline.Sub(armed.idleAt))
	}
	if err := idleDeadlineViolation(armed.idleAt, armed.deadline, productionReadTimeout); err != nil {
		t.Errorf("idle read deadline with zero IdleTimeout: %v, want it to follow ReadTimeout %v", err, productionReadTimeout)
	}
}

func TestNewServerLogsHandlerPanicAsStructuredError(t *testing.T) {
	// The panic value must not be http.ErrAbortHandler, which net/http does not log.
	clientErr, _, records := serveThroughNewServer(t, func(http.ResponseWriter, *http.Request) {
		panic("boom")
	})
	if clientErr == nil {
		t.Fatal("client got a response, want the aborted connection")
	}
	if len(records) != 1 {
		t.Fatalf("got %d log records, want 1: %v", len(records), records)
	}
	record := records[0]
	if record["level"] != "ERROR" {
		t.Errorf("level = %v, want ERROR", record["level"])
	}
	msg, _ := record["msg"].(string)
	if !strings.Contains(msg, "http: panic serving") || !strings.Contains(msg, "boom") {
		t.Errorf("msg = %q, want the net/http panic report for boom", msg)
	}
}

func TestNewServerLogsSuperfluousWriteHeaderAsStructuredError(t *testing.T) {
	clientErr, status, records := serveThroughNewServer(t, func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		w.WriteHeader(http.StatusTeapot)
	})
	if clientErr != nil {
		t.Fatalf("client error = %v, want a response", clientErr)
	}
	if status != http.StatusOK {
		t.Errorf("client status = %d, want the first committed status 200", status)
	}
	if len(records) != 1 {
		t.Fatalf("got %d log records, want 1: %v", len(records), records)
	}
	if records[0]["level"] != "ERROR" {
		t.Errorf("level = %v, want ERROR", records[0]["level"])
	}
	msg, _ := records[0]["msg"].(string)
	if !strings.Contains(msg, "superfluous response.WriteHeader") {
		t.Errorf("msg = %q, want the superfluous WriteHeader report", msg)
	}
}

func TestNewServerKeepsErrAbortHandlerSilent(t *testing.T) {
	clientErr, _, records := serveThroughNewServer(t, func(http.ResponseWriter, *http.Request) {
		panic(http.ErrAbortHandler)
	})
	if clientErr == nil {
		t.Fatal("client got a response, want the aborted connection")
	}
	if len(records) != 0 {
		t.Errorf("got log records %v, want none for http.ErrAbortHandler", records)
	}
}

func TestNewServerDisablesGeneralOptionsHandler(t *testing.T) {
	srv := newServer(http.NotFoundHandler(), newTestLogger())
	if !srv.DisableGeneralOptionsHandler {
		t.Error("DisableGeneralOptionsHandler = false; net/http would answer OPTIONS * before the request logger")
	}
}

// startRequestLogServer serves the production handler through newServer with
// its production timeouts on a loopback listener and returns the listen
// address and the captured logs.
func startRequestLogServer(t *testing.T) (string, *syncBuffer) {
	t.Helper()
	addr, logs, _ := startRequestLogServerWithClosed(t)
	return addr, logs
}

// startRequestLogServerWithClosed is startRequestLogServer and also returns a
// channel that receives one value each time the server has finished handling a
// closed connection, that is after the production ConnState hook has run for
// http.StateClosed. A test that must assert the absence of a record after a
// client disconnect waits on it instead of sleeping.
func startRequestLogServerWithClosed(t *testing.T) (string, *syncBuffer, <-chan struct{}) {
	t.Helper()
	return startRequestLogServerOnListener(t, newTestListener(t))
}

func startRequestLogServerOnListener(t *testing.T, listener net.Listener) (string, *syncBuffer, <-chan struct{}) {
	t.Helper()
	logs := &syncBuffer{}
	logger := slog.New(slog.NewJSONHandler(logs, nil))
	srv := newServer(server.NewHandler(logger), logger)

	closed := make(chan struct{}, 16)
	productionConnState := srv.ConnState
	srv.ConnState = func(c net.Conn, state http.ConnState) {
		productionConnState(c, state)
		if state == http.StateClosed {
			select {
			case closed <- struct{}{}:
			default:
			}
		}
	}

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- serve(ctx, noStop, srv, listener, logger, time.Second) }()
	t.Cleanup(func() { stopServe(t, cancel, done, listener) })
	return listener.Addr().String(), logs, closed
}

// requestRecords decodes the http_request records among the JSON log lines.
func requestRecords(t *testing.T, logs *syncBuffer) []map[string]any {
	t.Helper()
	var records []map[string]any
	for _, line := range strings.Split(strings.TrimSpace(logs.String()), "\n") {
		if line == "" {
			continue
		}
		var record map[string]any
		if err := json.Unmarshal([]byte(line), &record); err != nil {
			t.Fatalf("log line is not JSON: %q: %v", line, err)
		}
		if record["msg"] == "http_request" {
			records = append(records, record)
		}
	}
	return records
}

// TestNewServerLogsEveryRequestShape sends raw HTTP/1.1 requests, which a Go
// client cannot produce for "OPTIONS *", to a server built by newServer. Each
// request must get the expected response and exactly one http_request record.
func TestNewServerLogsEveryRequestShape(t *testing.T) {
	for _, tc := range []struct {
		name        string
		request     string
		wantStatus  int
		wantMethod  string
		wantPath    string
		wantRecordB int
		wantBody    string
	}{
		{"OPTIONS *", "OPTIONS * HTTP/1.1\r\nHost: test\r\nConnection: close\r\n\r\n", http.StatusOK, "OPTIONS", "*", 0, ""},
		{"OPTIONS * with Origin", "OPTIONS * HTTP/1.1\r\nHost: test\r\nOrigin: https://example.test\r\nConnection: close\r\n\r\n", http.StatusOK, "OPTIONS", "*", 0, ""},
		{"OPTIONS * with small body", "OPTIONS * HTTP/1.1\r\nHost: test\r\nContent-Length: 4\r\nConnection: close\r\n\r\nbody", http.StatusOK, "OPTIONS", "*", 0, ""},
		{"GET /healthz", "GET /healthz HTTP/1.1\r\nHost: test\r\nConnection: close\r\n\r\n", http.StatusOK, "GET", "/healthz", len(`{"status":"ok"}` + "\n"), `{"status":"ok"}` + "\n"},
		{"GET /missing", "GET /missing HTTP/1.1\r\nHost: test\r\nConnection: close\r\n\r\n", http.StatusNotFound, "GET", "/missing", len("404 page not found\n"), "404 page not found\n"},
		{"OPTIONS /healthz", "OPTIONS /healthz HTTP/1.1\r\nHost: test\r\nConnection: close\r\n\r\n", http.StatusMethodNotAllowed, "OPTIONS", "/healthz", len("Method Not Allowed\n"), "Method Not Allowed\n"},
		{"GET *", "GET * HTTP/1.1\r\nHost: test\r\nConnection: close\r\n\r\n", http.StatusBadRequest, "GET", "*", -1, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			addr, logs := startRequestLogServer(t)
			conn, err := net.Dial("tcp", addr)
			if err != nil {
				t.Fatalf("dial: %v", err)
			}
			defer conn.Close()
			if _, err := io.WriteString(conn, tc.request); err != nil {
				t.Fatalf("write: %v", err)
			}
			if err := conn.SetReadDeadline(time.Now().Add(5 * time.Second)); err != nil {
				t.Fatalf("set read deadline: %v", err)
			}
			resp, err := http.ReadResponse(bufio.NewReader(conn), nil)
			if err != nil {
				t.Fatalf("read response: %v", err)
			}
			body, err := io.ReadAll(resp.Body)
			resp.Body.Close()
			if err != nil {
				t.Fatalf("read body: %v", err)
			}
			if resp.StatusCode != tc.wantStatus {
				t.Errorf("status = %d, want %d", resp.StatusCode, tc.wantStatus)
			}
			if tc.wantBody != "" || tc.wantRecordB == 0 {
				if string(body) != tc.wantBody {
					t.Errorf("body = %q, want %q", body, tc.wantBody)
				}
			}
			if tc.wantRecordB == 0 {
				// Only the empty OPTIONS * responses declare a zero length.
				if got := resp.Header.Get("Content-Length"); got != "0" {
					t.Errorf("Content-Length = %q, want 0", got)
				}
				if got := resp.Header.Values("Vary"); !slices.Contains(got, "Origin") {
					t.Errorf("Vary = %q, want an Origin token", got)
				}
			}

			// The record is written before the response is finished, and the
			// server closed the connection, so it is complete here.
			records := requestRecords(t, logs)
			if len(records) != 1 {
				t.Fatalf("got %d http_request records, want exactly 1: %v", len(records), records)
			}
			record := records[0]
			if record["method"] != tc.wantMethod || record["path"] != tc.wantPath || record["status"] != float64(tc.wantStatus) {
				t.Errorf("unexpected request log: %v", record)
			}
			if tc.wantRecordB >= 0 && record["bytes"] != float64(tc.wantRecordB) {
				t.Errorf("logged bytes = %v, want %d", record["bytes"], tc.wantRecordB)
			}
			if duration, ok := record["duration_ms"].(float64); !ok || duration < 0 {
				t.Errorf("duration_ms = %v, want a non-negative number", record["duration_ms"])
			}
		})
	}
}

// TestNewServerGeneralOptionsBodyIsBounded checks that the OPTIONS * body limit
// of net/http survives moving the request into the logged handler: a body of
// at most 4 KiB keeps the connection reusable, a larger one closes it even
// though the handler runs behind the request logger's response writer wrapper.
func TestNewServerGeneralOptionsBodyIsBounded(t *testing.T) {
	const bodyLimit = 4 << 10

	t.Run("small body keeps the connection", func(t *testing.T) {
		addr, logs := startRequestLogServer(t)
		conn, err := net.Dial("tcp", addr)
		if err != nil {
			t.Fatalf("dial: %v", err)
		}
		defer conn.Close()
		reader := bufio.NewReader(conn)
		for range 2 {
			request := fmt.Sprintf("OPTIONS * HTTP/1.1\r\nHost: test\r\nContent-Length: %d\r\n\r\n", bodyLimit) + strings.Repeat("x", bodyLimit)
			if _, err := io.WriteString(conn, request); err != nil {
				t.Fatalf("write: %v", err)
			}
			if err := conn.SetReadDeadline(time.Now().Add(5 * time.Second)); err != nil {
				t.Fatalf("set read deadline: %v", err)
			}
			resp, err := http.ReadResponse(reader, nil)
			if err != nil {
				t.Fatalf("read response on a reused connection: %v", err)
			}
			_, _ = io.Copy(io.Discard, resp.Body)
			resp.Body.Close()
			if resp.StatusCode != http.StatusOK || resp.Close {
				t.Fatalf("response = %d close=%v, want 200 on a kept-alive connection", resp.StatusCode, resp.Close)
			}
		}
		if got := len(requestRecords(t, logs)); got != 2 {
			t.Errorf("got %d http_request records, want 2", got)
		}
	})

	t.Run("oversized body closes the connection", func(t *testing.T) {
		addr, logs := startRequestLogServer(t)
		conn, err := net.Dial("tcp", addr)
		if err != nil {
			t.Fatalf("dial: %v", err)
		}
		defer conn.Close()
		// No Connection: close, so only the body limit can end the connection.
		bodySize := bodyLimit + 1
		request := fmt.Sprintf("OPTIONS * HTTP/1.1\r\nHost: test\r\nContent-Length: %d\r\n\r\n", bodySize) + strings.Repeat("x", bodySize)
		if _, err := io.WriteString(conn, request); err != nil {
			t.Fatalf("write: %v", err)
		}

		_, received := expectClosedWithin(t, conn, 5*time.Second)
		if !strings.HasPrefix(received, "HTTP/1.1 200 OK\r\n") || !strings.Contains(received, "Connection: close\r\n") {
			t.Errorf("response = %q, want a 200 with Connection: close", received)
		}
		records := requestRecords(t, logs)
		if len(records) != 1 || records[0]["method"] != "OPTIONS" || records[0]["path"] != "*" || records[0]["status"] != float64(http.StatusOK) {
			t.Errorf("unexpected request logs: %v", records)
		}
	})
}

func TestStopServeReturnsPromptlyOnNormalTeardown(t *testing.T) {
	t.Parallel()
	listener := newTestListener(t)
	done := make(chan error, 1)
	done <- nil
	var reported bool
	start := time.Now()
	stopServeWithin(func(...any) { reported = true }, func() {}, done, time.Minute, listener)
	if reported {
		t.Fatal("stopServe reported a failure for a serve that had returned")
	}
	if elapsed := time.Since(start); elapsed > 5*time.Second {
		t.Fatalf("stopServe took %v for a returned serve", elapsed)
	}
}

func TestStopServeFailsAndClosesListenerWhenServeStalls(t *testing.T) {
	t.Parallel()
	listener := &closeNotifyingListener{Listener: newTestListener(t), closed: make(chan struct{})}
	done := make(chan error) // never receives: serve is stalled
	var messages []string
	cancelled := false
	start := time.Now()
	stopServeWithin(func(args ...any) { messages = append(messages, fmt.Sprint(args...)) }, func() { cancelled = true }, done, 50*time.Millisecond, listener)
	if !cancelled {
		t.Error("stopServe did not cancel the serve context")
	}
	if len(messages) != 1 {
		t.Fatalf("reported %d failures, want 1: %v", len(messages), messages)
	}
	if elapsed := time.Since(start); elapsed > 5*time.Second {
		t.Fatalf("stopServe took %v, want it bounded by the deadline", elapsed)
	}
	// Check closure without blocking: Accept on a listener that is still open
	// would hang until the package timeout instead of failing the test.
	select {
	case <-listener.closed:
	default:
		t.Fatal("listener was not closed after a stalled serve; want it closed")
	}
}
