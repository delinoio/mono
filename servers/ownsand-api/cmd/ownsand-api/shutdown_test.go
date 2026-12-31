// SPDX-License-Identifier: FSL-1.1-ALv2

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"
)

// acceptFailureListener accepts the first connection normally. The next Accept
// waits for a test to inject a permanent error or for the server to close.
type acceptFailureListener struct {
	net.Listener
	accepted bool
	fail     chan struct{}
	closed   chan struct{}
	err      error
}

func (l *acceptFailureListener) Accept() (net.Conn, error) {
	if !l.accepted {
		l.accepted = true
		return l.Listener.Accept()
	}
	select {
	case <-l.fail:
		return nil, l.err
	case <-l.closed:
		return nil, net.ErrClosed
	}
}

func (l *acceptFailureListener) Close() error {
	defer close(l.closed)
	return l.Listener.Close()
}

type closeErrorListener struct {
	net.Listener
	err error
}

func (l closeErrorListener) Close() error {
	_ = l.Listener.Close()
	return l.err
}

type shutdownTemporaryAcceptError struct{ error }

func (shutdownTemporaryAcceptError) Timeout() bool   { return false }
func (shutdownTemporaryAcceptError) Temporary() bool { return true }

// acceptOnShutdownListener serves one connection, then holds the next Accept
// result until Shutdown sets its flag and closes the listener.
type acceptOnShutdownListener struct {
	net.Listener
	temporaryErr error
	acceptErr    error
	closeErr     error
	accepted     bool
	waiting      chan struct{}
	closed       chan struct{}
}

func (l *acceptOnShutdownListener) Accept() (net.Conn, error) {
	if l.temporaryErr != nil {
		err := l.temporaryErr
		l.temporaryErr = nil
		return nil, err
	}
	if !l.accepted {
		l.accepted = true
		return l.Listener.Accept()
	}
	close(l.waiting)
	<-l.closed
	return nil, l.acceptErr
}

func (l *acceptOnShutdownListener) Close() error {
	defer close(l.closed)
	return errors.Join(l.Listener.Close(), l.closeErr)
}

func shutdownTestListener(t *testing.T) net.Listener {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = l.Close() })
	return l
}

func waitForShutdownTest[T any](t *testing.T, ch <-chan T) T {
	t.Helper()
	select {
	case result := <-ch:
		return result
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for shutdown test event")
		var zero T
		return zero
	}
}

// joinShutdownServer waits for a runServers goroutine to exit during fixture
// teardown. Defer it, after cancelling the server context, immediately after
// starting the goroutine: defers run before the t.Cleanup functions that stop
// the application and close the database pool, so the server's final usage
// flush cannot race with that shared teardown. A goroutine that does not exit
// is reported as a test error instead of hanging the package.
func joinShutdownServer(t *testing.T, exited <-chan struct{}) {
	t.Helper()
	select {
	case <-exited:
	case <-time.After(usageFlushTimeout + 5*time.Second):
		t.Error("runServers goroutine did not exit during test teardown")
	}
}

type shutdownResponse struct {
	body string
	err  error
}

func fetchForShutdownTest(t *testing.T, client *http.Client, l net.Listener, path string) <-chan shutdownResponse {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, "http://"+l.Addr().String()+path, nil)
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan shutdownResponse, 1)
	go func() {
		resp, err := client.Do(req)
		if err != nil {
			done <- shutdownResponse{err: err}
			return
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			done <- shutdownResponse{err: fmt.Errorf("HTTP status %d", resp.StatusCode)}
			return
		}
		body, err := io.ReadAll(resp.Body)
		done <- shutdownResponse{body: string(body), err: err}
	}()
	return done
}

func requireShutdownResponse(t *testing.T, done <-chan shutdownResponse, want string) {
	t.Helper()
	if got := waitForShutdownTest(t, done); got.err != nil || got.body != want {
		t.Fatalf("response = %q, %v, want %q", got.body, got.err, want)
	}
}

func requireShutdownPending(t *testing.T, done <-chan error) {
	t.Helper()
	select {
	case err := <-done:
		t.Fatalf("server returned with a request still open: %v", err)
	default:
	}
}

func TestServeDrainsAfterPublicListenerFailure(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name        string
		cancelFirst bool
		forceClose  bool
		cleanupErr  error
	}{
		{name: "graceful drain"},
		{name: "forced close", forceClose: true},
		{name: "cancellation first", cancelFirst: true},
		{name: "cleanup failure", cleanupErr: errors.New("close other public listener")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			listener := &acceptFailureListener{
				Listener: shutdownTestListener(t), fail: make(chan struct{}),
				closed: make(chan struct{}), err: errors.New("permanent public accept error"),
			}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			requestStarted := make(chan struct{})
			requestCanceled := make(chan struct{})
			releaseRequest := make(chan struct{})
			logger := slog.New(slog.NewTextHandler(io.Discard, nil))
			srv := newServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				close(requestStarted)
				select {
				case <-releaseRequest:
					_, _ = io.WriteString(w, r.Proto)
				case <-r.Context().Done():
					close(requestCanceled)
				}
			}), logger)
			if tc.cleanupErr != nil {
				// The failed listener is already closed by Serve. A second
				// listener can still report a close error during Shutdown.
				other := closeErrorListener{shutdownTestListener(t), tc.cleanupErr}
				otherStarted := make(chan struct{})
				srv.BaseContext = func(l net.Listener) context.Context {
					if l == other {
						close(otherStarted)
					}
					return context.Background()
				}
				otherDone := make(chan error, 1)
				go func() { otherDone <- srv.Serve(other) }()
				waitForShutdownTest(t, otherStarted)
				t.Cleanup(func() {
					_ = srv.Close()
					if err := waitForShutdownTest(t, otherDone); !errors.Is(err, http.ErrServerClosed) {
						t.Errorf("other Serve error = %v, want http.ErrServerClosed", err)
					}
				})
			}
			var protocols http.Protocols
			protocols.SetUnencryptedHTTP2(true)
			client := &http.Client{Transport: &http.Transport{Protocols: &protocols}}
			t.Cleanup(client.CloseIdleConnections)

			timeout := 3 * time.Second
			if tc.forceClose {
				timeout = 100 * time.Millisecond
			}
			workersStopped := make(chan struct{})
			allowDrain := make(chan struct{})
			done := make(chan error, 1)
			go func() {
				done <- serve(ctx, func() {}, srv, listener, logger, timeout, func() {
					close(workersStopped)
					select {
					case <-allowDrain:
					case <-t.Context().Done():
					}
				})
			}()
			resp := fetchForShutdownTest(t, client, listener, "/")
			waitForShutdownTest(t, requestStarted)
			if tc.cancelFirst {
				cancel()
				waitForShutdownTest(t, workersStopped)
			}
			close(listener.fail)
			waitForShutdownTest(t, listener.closed)
			waitForShutdownTest(t, workersStopped)
			requireShutdownPending(t, done)
			if tc.forceClose {
				select {
				case <-requestCanceled:
					t.Fatal("request canceled before the drain could start")
				default:
				}
				start := time.Now()
				close(allowDrain)
				waitForShutdownTest(t, requestCanceled)
				if time.Since(start) < timeout {
					t.Fatal("request canceled before the HTTP drain deadline")
				}
				if got := waitForShutdownTest(t, resp); got.err == nil {
					t.Fatal("request succeeded after the forced close")
				}
			} else {
				close(allowDrain)
				close(releaseRequest)
				requireShutdownResponse(t, resp, "HTTP/2.0")
			}
			err := waitForShutdownTest(t, done)
			if !errors.Is(err, listener.err) || (tc.cleanupErr != nil && !errors.Is(err, tc.cleanupErr)) {
				t.Fatalf("serve = %v, want listener error %v and cleanup error %v", err, listener.err, tc.cleanupErr)
			}
		})
	}
}

// TestServerRestoresSignalsOnFirstSignalAfterPublicListenerFailure checks that
// a public listener failure starts the drain without restoring default signal
// handling, and that the first signal during that drain restores it exactly once
// while the drain is still held open.
func TestServerRestoresSignalsOnFirstSignalAfterPublicListenerFailure(t *testing.T) {
	t.Parallel()
	listener := &acceptFailureListener{
		Listener: shutdownTestListener(t), fail: make(chan struct{}),
		closed: make(chan struct{}), err: errors.New("permanent public accept error"),
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	requestStarted := make(chan struct{})
	releaseRequest := make(chan struct{})
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	srv := newServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(requestStarted)
		select {
		case <-releaseRequest:
			_, _ = io.WriteString(w, "finished")
		case <-r.Context().Done():
		}
	}), logger)
	client := &http.Client{Transport: &http.Transport{}}
	t.Cleanup(client.CloseIdleConnections)

	stopSignalCalls := make(chan struct{}, 4)
	workersStopped := make(chan struct{})
	done := make(chan error, 1)
	go func() {
		done <- runServers(ctx, func() { stopSignalCalls <- struct{}{} }, srv, listener, logger, 3*time.Second,
			func() { close(workersStopped) }, func() {},
			&fakeUsage{drain: func(context.Context) error { return nil }}, nil, nil)
	}()
	resp := fetchForShutdownTest(t, client, listener, "/")
	waitForShutdownTest(t, requestStarted)
	close(listener.fail)
	waitForShutdownTest(t, listener.closed)
	waitForShutdownTest(t, workersStopped)
	select {
	case <-stopSignalCalls:
		t.Fatal("the listener failure restored default signal handling before a signal")
	default:
	}
	cancel()
	waitForShutdownTest(t, stopSignalCalls)
	// The request still holds the drain open, so a second signal now reaches
	// the default handler instead of waiting for the drain.
	requireShutdownPending(t, done)
	close(releaseRequest)
	requireShutdownResponse(t, resp, "finished")
	err := waitForShutdownTest(t, done)
	if !errors.Is(err, listener.err) {
		t.Fatalf("runServers = %v, want listener error %v", err, listener.err)
	}
	select {
	case <-stopSignalCalls:
		t.Fatal("default signal handling was restored more than once")
	default:
	}
}

func TestServerShutdownRetainsPublicAcceptFailure(t *testing.T) {
	t.Parallel()
	acceptErr := errors.New("permanent public accept error")
	closeErr := errors.New("public listener cleanup failed")
	flushErr := errors.New("final usage flush failed")
	closed := fmt.Errorf("public listener: %w", net.ErrClosed)
	for _, tc := range []struct {
		name         string
		acceptErr    error
		temporaryErr error
		closeErr     error
		flushErr     error
		wantErrors   []error
	}{
		{name: "permanent failure", acceptErr: acceptErr, wantErrors: []error{acceptErr}},
		{name: "cleanup and usage failure", acceptErr: acceptErr, closeErr: closeErr, flushErr: flushErr, wantErrors: []error{acceptErr, closeErr, flushErr}},
		{name: "healthy cancellation", acceptErr: closed},
		{name: "temporary failure before healthy cancellation", temporaryErr: shutdownTemporaryAcceptError{errors.New("retry public accept")}, acceptErr: closed},
	} {
		t.Run(tc.name, func(t *testing.T) {
			listener := &acceptOnShutdownListener{
				Listener: shutdownTestListener(t), temporaryErr: tc.temporaryErr, acceptErr: tc.acceptErr, closeErr: tc.closeErr,
				waiting: make(chan struct{}), closed: make(chan struct{}),
			}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			requestStarted := make(chan struct{})
			releaseRequest := make(chan struct{})
			requestFinished := make(chan struct{})
			logger := slog.New(slog.NewTextHandler(io.Discard, nil))
			srv := newServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				close(requestStarted)
				defer close(requestFinished)
				select {
				case <-releaseRequest:
					_, _ = io.WriteString(w, "finished")
				case <-r.Context().Done():
				}
			}), logger)
			usage := &fakeUsage{flushErr: tc.flushErr, drain: func(context.Context) error {
				select {
				case <-requestFinished:
				default:
					t.Error("usage drain started while the public request was still open")
				}
				return nil
			}}

			done := make(chan error, 1)
			go func() {
				done <- runServers(ctx, func() {}, srv, listener, logger, 3*time.Second, func() {}, func() {}, usage, nil, nil)
			}()
			client := &http.Client{Transport: &http.Transport{}}
			t.Cleanup(client.CloseIdleConnections)
			resp := fetchForShutdownTest(t, client, listener, "/hold")
			waitForShutdownTest(t, requestStarted)
			waitForShutdownTest(t, listener.waiting)
			cancel()
			waitForShutdownTest(t, listener.closed)
			requireShutdownPending(t, done)
			close(releaseRequest)
			requireShutdownResponse(t, resp, "finished")

			err := waitForShutdownTest(t, done)
			if !slices.Equal(usage.calls, []string{"drain", "flush"}) {
				t.Errorf("usage calls = %v, want drain then flush", usage.calls)
			}
			if len(tc.wantErrors) == 0 {
				if err != nil {
					t.Fatalf("clean shutdown: %v", err)
				}
				return
			}

			var logs bytes.Buffer
			logServerExited(slog.New(slog.NewJSONHandler(&logs, nil)), err)
			var record struct {
				Message string `json:"msg"`
				Error   string `json:"error"`
			}
			if jsonErr := json.Unmarshal(logs.Bytes(), &record); jsonErr != nil || record.Message != "server_exited" {
				t.Fatalf("server_exited record = %s, decode error = %v", logs.Bytes(), jsonErr)
			}
			for _, want := range tc.wantErrors {
				if !errors.Is(err, want) {
					t.Errorf("runServers = %v, want cause %v", err, want)
				}
				if strings.Count(record.Error, want.Error()) != 1 {
					t.Errorf("server_exited error = %q, want cause %q exactly once", record.Error, want)
				}
			}
		})
	}
}

func TestServerShutdownAfterMetricsFailureOrSignal(t *testing.T) {
	t.Parallel()
	type shutdownOrder int
	const (
		metricsOnly shutdownOrder = iota
		metricsFirst
		signalFirst
		signalOnly
	)
	for _, tc := range []struct {
		name           string
		order          shutdownOrder
		metricsEnabled bool
	}{
		{name: "metrics failure alone", order: metricsOnly, metricsEnabled: true},
		{name: "metrics then signal", order: metricsFirst, metricsEnabled: true},
		{name: "signal then metrics", order: signalFirst, metricsEnabled: true},
		{name: "signal with metrics", order: signalOnly, metricsEnabled: true},
		{name: "signal without metrics", order: signalOnly},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			stopSignalCalled := make(chan struct{})
			workersStopped := make(chan struct{})
			publicDraining := make(chan struct{})
			requestStarted := make(chan struct{})
			releaseRequest := make(chan struct{})
			requestFinished := make(chan struct{})
			metricsOpenAtFlushEntry := make(chan bool, 1)
			releaseFlush := make(chan struct{})
			var logs bytes.Buffer
			logger := slog.New(slog.NewJSONHandler(&logs, nil))
			public := shutdownTestListener(t)
			srv := newServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/healthz" {
					_, _ = io.WriteString(w, "ok")
					return
				}
				close(requestStarted)
				defer close(requestFinished)
				select {
				case <-releaseRequest:
					_, _ = io.WriteString(w, "finished")
				case <-r.Context().Done():
				}
			}), logger)
			srv.RegisterOnShutdown(func() { close(publicDraining) })

			var metricsListener net.Listener
			var metricsSrv *http.Server
			var failingMetrics *acceptFailureListener
			if tc.metricsEnabled {
				failingMetrics = &acceptFailureListener{
					Listener: shutdownTestListener(t), fail: make(chan struct{}),
					closed: make(chan struct{}), err: errors.New("permanent metrics accept error"),
				}
				metricsListener = failingMetrics
				metricsSrv = &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					_, _ = io.WriteString(w, "metric 1\n")
				})}
			}
			healthyMetrics := tc.metricsEnabled && tc.order == signalOnly
			usage := &fakeUsage{drain: func(context.Context) error {
				select {
				case <-requestFinished:
				default:
					t.Error("usage drain started while a public request was still open")
				}
				if healthyMetrics {
					select {
					case <-failingMetrics.closed:
						t.Error("healthy metrics listener closed before usage drain")
					default:
					}
				}
				return nil
			}}
			if healthyMetrics {
				usage.flush = func(flushCtx context.Context) error {
					select {
					case <-failingMetrics.closed:
						metricsOpenAtFlushEntry <- false
						return nil
					default:
						metricsOpenAtFlushEntry <- true
					}
					select {
					case <-releaseFlush:
					case <-failingMetrics.closed:
					case <-flushCtx.Done():
						return fmt.Errorf("waiting to release final usage flush: %w", flushCtx.Err())
					case <-t.Context().Done():
						return t.Context().Err()
					}
					// Release and listener closure can both be ready.
					select {
					case <-failingMetrics.closed:
						return errors.New("healthy metrics listener closed during final usage flush")
					default:
						return nil
					}
				}
			}
			if tc.order == metricsOnly {
				usage.flushErr = errors.New("final usage flush failed")
			}

			done := make(chan error, 1)
			go func() {
				done <- runServers(ctx, func() { close(stopSignalCalled) }, srv, public, logger, 3*time.Second,
					func() { close(workersStopped) }, func() {}, usage, metricsSrv, metricsListener)
			}()
			client := &http.Client{Transport: &http.Transport{}}
			t.Cleanup(client.CloseIdleConnections)
			requireShutdownResponse(t, fetchForShutdownTest(t, client, public, "/healthz"), "ok")
			if tc.metricsEnabled {
				requireShutdownResponse(t, fetchForShutdownTest(t, client, metricsListener, "/metrics"), "metric 1\n")
			}
			resp := fetchForShutdownTest(t, client, public, "/hold")
			waitForShutdownTest(t, requestStarted)
			switch tc.order {
			case metricsOnly, metricsFirst:
				close(failingMetrics.fail)
			case signalFirst, signalOnly:
				cancel()
			}
			waitForShutdownTest(t, publicDraining)
			select {
			case <-workersStopped:
			default:
				t.Fatal("public drain started before workers stopped")
			}
			switch tc.order {
			case metricsFirst:
				select {
				case <-stopSignalCalled:
					t.Fatal("metrics failure removed the signal handler before a signal")
				default:
				}
				cancel()
			case signalFirst:
				close(failingMetrics.fail)
				waitForShutdownTest(t, failingMetrics.closed)
			}
			requireShutdownPending(t, done)
			close(releaseRequest)
			requireShutdownResponse(t, resp, "finished")
			if healthyMetrics {
				if !waitForShutdownTest(t, metricsOpenAtFlushEntry) {
					t.Error("healthy metrics listener closed before final usage flush")
				}
				close(releaseFlush)
			}
			err := waitForShutdownTest(t, done)
			if tc.order == signalOnly {
				if err != nil {
					t.Fatalf("clean shutdown: %v", err)
				}
			} else {
				if !errors.Is(err, failingMetrics.err) || (usage.flushErr != nil && !errors.Is(err, usage.flushErr)) {
					t.Fatalf("runServers = %v, want metrics error %v and usage error %v", err, failingMetrics.err, usage.flushErr)
				}
				if strings.Count(err.Error(), failingMetrics.err.Error()) != 1 ||
					strings.Count(logs.String(), `"msg":"metrics_server_failed"`) != 1 {
					t.Errorf("want one metrics error in the result and one failure log, got %v and %s", err, &logs)
				}
			}
			if !slices.Equal(usage.calls, []string{"drain", "flush"}) {
				t.Errorf("usage calls = %v, want drain then flush", usage.calls)
			}
			if tc.metricsEnabled {
				waitForShutdownTest(t, failingMetrics.closed)
			}
		})
	}
}

func TestServerShutdownRetainsMetricsAcceptFailure(t *testing.T) {
	t.Parallel()
	acceptErr := errors.New("permanent metrics accept error")
	publicCloseErr := errors.New("public listener close failed")
	metricsCloseErr := errors.New("metrics listener close failed")
	flushErr := errors.New("final usage flush failed")
	closed := fmt.Errorf("metrics listener: %w", net.ErrClosed)
	for _, tc := range []struct {
		name            string
		acceptErr       error
		temporaryErr    error
		publicCloseErr  error
		metricsCloseErr error
		flushErr        error
		wantErrors      []error
	}{
		{name: "permanent failure", acceptErr: acceptErr, wantErrors: []error{acceptErr}},
		{
			name: "combined failures", acceptErr: acceptErr,
			publicCloseErr: publicCloseErr, metricsCloseErr: metricsCloseErr, flushErr: flushErr,
			wantErrors: []error{acceptErr, publicCloseErr, metricsCloseErr, flushErr},
		},
		{name: "wrapped listener closure", acceptErr: closed},
		{
			name: "temporary failure before healthy cancellation", acceptErr: closed,
			temporaryErr: shutdownTemporaryAcceptError{errors.New("retry metrics accept")},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			metrics := &acceptOnShutdownListener{
				Listener: shutdownTestListener(t), waiting: make(chan struct{}), closed: make(chan struct{}),
				temporaryErr: tc.temporaryErr, acceptErr: tc.acceptErr, closeErr: tc.metricsCloseErr,
			}
			public := shutdownTestListener(t)
			if tc.publicCloseErr != nil {
				public = closeErrorListener{Listener: public, err: tc.publicCloseErr}
			}
			var logs bytes.Buffer
			logger := slog.New(slog.NewJSONHandler(&logs, nil))
			handler := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				_, _ = io.WriteString(w, "ok")
			})
			srv := newServer(handler, logger)
			metricsSrv := &http.Server{Handler: handler}
			checkMetricsOpen := func(context.Context) error {
				select {
				case <-metrics.closed:
					t.Error("metrics listener closed before usage processing finished")
				default:
				}
				return nil
			}
			usage := &fakeUsage{drain: checkMetricsOpen, flush: checkMetricsOpen, flushErr: tc.flushErr}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			done := make(chan error, 1)
			go func() {
				done <- runServers(ctx, func() {}, srv, public, logger, 3*time.Second, func() {}, func() {}, usage, metricsSrv, metrics)
			}()

			client := &http.Client{Transport: &http.Transport{}}
			t.Cleanup(client.CloseIdleConnections)
			requireShutdownResponse(t, fetchForShutdownTest(t, client, public, "/healthz"), "ok")
			requireShutdownResponse(t, fetchForShutdownTest(t, client, metrics, "/metrics"), "ok")
			waitForShutdownTest(t, metrics.waiting)
			cancel()

			err := waitForShutdownTest(t, done)
			if !slices.Equal(usage.calls, []string{"drain", "flush"}) {
				t.Errorf("usage calls = %v, want drain then flush", usage.calls)
			}
			finalizeRun(logger, err, nil)
			if len(tc.wantErrors) == 0 {
				if err != nil || strings.Contains(logs.String(), "metrics_server_failed") {
					t.Fatalf("clean shutdown = %v, logs = %s", err, &logs)
				}
				return
			}
			for _, want := range tc.wantErrors {
				if !errors.Is(err, want) {
					t.Errorf("runServers = %v, want cause %v", err, want)
				}
			}
			var failed, exited int
			records := json.NewDecoder(&logs)
			for records.More() {
				var record struct {
					Message string `json:"msg"`
					Error   string `json:"error"`
				}
				if err := records.Decode(&record); err != nil {
					t.Fatal(err)
				}
				switch record.Message {
				case "metrics_server_failed":
					failed++
					if record.Error != acceptErr.Error() {
						t.Errorf("metrics_server_failed error = %q, want %q", record.Error, acceptErr)
					}
				case "server_exited":
					exited++
					for _, want := range tc.wantErrors {
						if strings.Count(record.Error, want.Error()) != 1 {
							t.Errorf("server_exited error = %q, want cause %q exactly once", record.Error, want)
						}
					}
				}
			}
			if failed != 1 || exited != 1 {
				t.Errorf("got %d metrics_server_failed and %d server_exited events, want one each", failed, exited)
			}
		})
	}
}

// TestServerShutdownRetainsListenerCloseFailure covers a listener that fails
// both Accept and Close. Serve closes the listener itself after a permanent
// Accept error, so the Close error must survive whether that failure or a
// termination signal starts the shutdown, and it must appear exactly once.
func TestServerShutdownRetainsListenerCloseFailure(t *testing.T) {
	t.Parallel()
	acceptErr := errors.New("permanent listener accept error")
	closeErr := errors.New("listener close failed")
	for _, listenerName := range []string{"public", "metrics"} {
		for _, trigger := range []string{"listener failure", "signal"} {
			t.Run(listenerName+" "+trigger, func(t *testing.T) {
				var failing net.Listener
				var failNow func()
				waiting := make(chan struct{})
				if trigger == "listener failure" {
					l := &acceptFailureListener{
						Listener: shutdownTestListener(t), fail: make(chan struct{}), closed: make(chan struct{}), err: acceptErr,
					}
					failing = closeErrorListener{Listener: l, err: closeErr}
					failNow = func() { close(l.fail) }
				} else {
					l := &acceptOnShutdownListener{
						Listener: shutdownTestListener(t), acceptErr: acceptErr, closeErr: closeErr,
						waiting: make(chan struct{}), closed: make(chan struct{}),
					}
					failing = l
					waiting = l.waiting
				}
				public, metrics := failing, net.Listener(nil)
				var metricsSrv *http.Server
				handler := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
					_, _ = io.WriteString(w, "ok")
				})
				if listenerName == "metrics" {
					public, metrics = shutdownTestListener(t), failing
					metricsSrv = &http.Server{Handler: handler}
				}

				var logs bytes.Buffer
				logger := slog.New(slog.NewJSONHandler(&logs, nil))
				ctx, cancel := context.WithCancel(t.Context())
				exited := make(chan struct{})
				done := make(chan error, 1)
				go func() {
					defer close(exited)
					done <- runServers(ctx, func() {}, newServer(handler, logger), public, logger, 3*time.Second,
						func() {}, func() {}, &fakeUsage{drain: func(context.Context) error { return nil }}, metricsSrv, metrics)
				}()
				// Cancel before joining, so that an early t.Fatal does not leave the
				// join waiting on a server that is still serving.
				defer func() {
					cancel()
					joinShutdownServer(t, exited)
				}()

				client := &http.Client{Transport: &http.Transport{}}
				t.Cleanup(client.CloseIdleConnections)
				target, path := public, "/healthz"
				if metrics != nil {
					requireShutdownResponse(t, fetchForShutdownTest(t, client, public, "/healthz"), "ok")
					target, path = metrics, "/metrics"
				}
				requireShutdownResponse(t, fetchForShutdownTest(t, client, target, path), "ok")
				if trigger == "listener failure" {
					failNow()
				} else {
					waitForShutdownTest(t, waiting)
					cancel()
				}

				err := waitForShutdownTest(t, done)
				for _, want := range []error{acceptErr, closeErr} {
					if !errors.Is(err, want) {
						t.Errorf("runServers = %v, want cause %v", err, want)
					}
				}
				finalizeRun(logger, err, nil)
				var exitedRecords int
				records := json.NewDecoder(&logs)
				for records.More() {
					var record struct {
						Message string `json:"msg"`
						Error   string `json:"error"`
					}
					if err := records.Decode(&record); err != nil {
						t.Fatal(err)
					}
					if record.Message != "server_exited" {
						continue
					}
					exitedRecords++
					for _, want := range []error{acceptErr, closeErr} {
						if strings.Count(record.Error, want.Error()) != 1 {
							t.Errorf("server_exited error = %q, want cause %q exactly once", record.Error, want)
						}
					}
				}
				if exitedRecords != 1 {
					t.Errorf("got %d server_exited events, want one", exitedRecords)
				}
			})
		}
	}
}
