// SPDX-License-Identifier: FSL-1.1-ALv2

package main

import (
	"bytes"
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/pressly/goose/v3"

	"github.com/delinoio/mono/servers/internal/telemetry"
	"github.com/delinoio/mono/servers/sandrun-api/internal/config"
	"github.com/delinoio/mono/servers/sandrun-api/internal/secrets"
)

func TestDatabaseStartupCanceled(t *testing.T) {
	t.Parallel()

	cause := errors.New("termination signal")
	ctx, cancel := context.WithCancelCause(t.Context())
	cancel(cause)
	pingErr := fmt.Errorf("ping database: %w", context.Canceled)
	lockErr := fmt.Errorf("failed to initialize: %w", cause)
	startupErr := errors.New("database rejected the connection")
	cleanupErr := errors.Join(sql.ErrTxDone, fmt.Errorf("unlock: %w", driver.ErrBadConn), sql.ErrConnDone)

	rollbackErr := &goose.PartialError{Err: fmt.Errorf("commit: %w", errors.Join(sql.ErrTxDone, cleanupErr))}
	rollbackWithIndependentErr := &goose.PartialError{Err: errors.Join(sql.ErrTxDone, startupErr)}
	rollbackWithoutTxDone := &goose.PartialError{Err: errors.Join(driver.ErrBadConn, sql.ErrConnDone)}

	for _, tc := range []struct {
		name string
		ctx  context.Context
		err  error
		want bool
	}{
		{"canceled migration rolled back by database/sql", ctx, rollbackErr, true},
		{"canceled migration rollback with only a transaction error", ctx, &goose.PartialError{Err: sql.ErrTxDone}, true},
		{"migration rollback with an independent error", ctx, rollbackWithIndependentErr, false},
		{"migration cleanup errors without a transaction error", ctx, rollbackWithoutTxDone, false},
		{"migration rollback without a stop", t.Context(), rollbackErr, false},
		{"migration rollback after an independent deadline", ctx, &goose.PartialError{Err: errors.Join(sql.ErrTxDone, context.DeadlineExceeded)}, false},
		{"canceled ping", ctx, pingErr, true},
		{"canceled migration lock retry", ctx, lockErr, true},
		{"canceled migration with cleanup errors", ctx, fmt.Errorf("migrate: %w", errors.Join(context.Canceled, cleanupErr)), true},
		{"canceled migration with a closed pgx connection", ctx, errors.Join(context.Canceled, pgconn.ErrConnClosed), true},
		{"cancellation without a stop", t.Context(), pingErr, false},
		{"independent error overlapping a stop", ctx, startupErr, false},
		{"cancellation joined with an independent error", ctx, errors.Join(pingErr, startupErr), false},
		{"cleanup errors without cancellation", ctx, cleanupErr, false},
		{"independent deadline overlapping a stop", ctx, context.DeadlineExceeded, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := databaseStartupCanceled(tc.ctx, tc.err); got != tc.want {
				t.Errorf("databaseStartupCanceled(%v) = %v, want %v", tc.err, got, tc.want)
			}
		})
	}
}

func TestCanceledStartup(t *testing.T) {
	// The SDK reads resource settings from the process environment, so clear
	// them to keep inherited telemetry settings from failing telemetry.New
	// before the intended cancellation stage runs.
	t.Setenv("OTEL_RESOURCE_ATTRIBUTES", "")
	t.Setenv("OTEL_SERVICE_NAME", "")

	for _, tc := range []struct {
		name          string
		enableMetrics bool
		cancelAfter   int
	}{
		{name: "before first bind", enableMetrics: true, cancelAfter: 0},
		{name: "after public bind without metrics", cancelAfter: 1},
		{name: "after public bind with metrics configured", enableMetrics: true, cancelAfter: 1},
		{name: "after metrics bind", enableMetrics: true, cancelAfter: 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var logs bytes.Buffer
			tel, err := telemetry.New(t.Context(), telemetry.Options{
				ServiceName: "sandrun-api",
				Stdout:      &logs,
				LookupEnv:   func(string) (string, bool) { return "", false },
			})
			if err != nil {
				t.Fatal(err)
			}
			defer tel.Shutdown(context.Background())

			cfg := config.Config{Addr: "127.0.0.1:0", SecretKeys: &secrets.Keyring{}}
			if tc.enableMetrics {
				cfg.MetricsAddr = "127.0.0.1:0"
			}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			if tc.cancelAfter == 0 {
				cancel()
			}
			var listeners []*startupListener
			listen := func(_ context.Context, _, _ string) (net.Listener, error) {
				listener := bindStartupListener(t)
				listeners = append(listeners, listener)
				if len(listeners) == tc.cancelAfter {
					cancel()
				}
				return listener, nil
			}
			var workerCalls atomic.Int32
			stopCalls := 0
			err = startAndServe(ctx, func() { stopCalls++ }, cfg, tel, http.NotFoundHandler(),
				listen, func(_, _ context.Context) { workerCalls.Add(1) })
			if err != nil {
				t.Errorf("canceled startup returned %v, want nil", err)
			}
			if stopCalls != 1 {
				t.Errorf("stop calls = %d, want 1", stopCalls)
			}
			if calls := workerCalls.Load(); calls != 0 {
				t.Errorf("lease worker calls = %d, want 0", calls)
			}
			if len(listeners) != tc.cancelAfter {
				t.Errorf("listener binds = %d, want %d", len(listeners), tc.cancelAfter)
			}
			if logOutput := logs.String(); strings.Contains(logOutput, "server_started") ||
				strings.Contains(logOutput, "server_shutdown_started") {
				t.Errorf("logged serving or HTTP drain during canceled startup: %s", logOutput)
			}
			for _, listener := range listeners {
				listener.checkClosedWithoutServing(t)
			}
		})
	}
}

// cancelAfterErrChecks is a startup context that cancels itself right after
// its n-th Err call returns nil. It injects a cancellation at an exact point
// between two startup checks without a test hook in production code.
type cancelAfterErrChecks struct {
	context.Context
	cancel    context.CancelFunc
	remaining atomic.Int32
}

func newCancelAfterErrChecks(parent context.Context, n int32) *cancelAfterErrChecks {
	ctx, cancel := context.WithCancel(parent)
	c := &cancelAfterErrChecks{Context: ctx, cancel: cancel}
	c.remaining.Store(n)
	return c
}

func (c *cancelAfterErrChecks) Err() error {
	err := c.Context.Err()
	if c.remaining.Add(-1) == 0 {
		c.cancel()
	}
	return err
}

// TestCanceledStartupBeforeWorkerAdmission cancels startup after the final
// listener check and before the lease worker is admitted. The worker must not
// start, so no lease acquisition begins, and the bound listeners must close.
func TestCanceledStartupBeforeWorkerAdmission(t *testing.T) {
	t.Setenv("OTEL_RESOURCE_ATTRIBUTES", "")
	t.Setenv("OTEL_SERVICE_NAME", "")

	for _, tc := range []struct {
		name          string
		enableMetrics bool
		// errChecks counts the startup checks that return nil before the
		// cancellation: the entry check and one check per bound listener.
		errChecks int32
		binds     int
	}{
		{name: "after public bind without metrics", errChecks: 2, binds: 1},
		{name: "after metrics bind", enableMetrics: true, errChecks: 3, binds: 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var logs bytes.Buffer
			tel, err := telemetry.New(t.Context(), telemetry.Options{
				ServiceName: "sandrun-api",
				Stdout:      &logs,
				LookupEnv:   func(string) (string, bool) { return "", false },
			})
			if err != nil {
				t.Fatal(err)
			}
			defer tel.Shutdown(context.Background())

			cfg := config.Config{Addr: "127.0.0.1:0", SecretKeys: &secrets.Keyring{}}
			if tc.enableMetrics {
				cfg.MetricsAddr = "127.0.0.1:0"
			}
			ctx := newCancelAfterErrChecks(t.Context(), tc.errChecks)
			defer ctx.cancel()
			var listeners []*startupListener
			listen := func(_ context.Context, _, _ string) (net.Listener, error) {
				listener := bindStartupListener(t)
				listeners = append(listeners, listener)
				return listener, nil
			}
			var workerCalls atomic.Int32
			stopCalls := 0
			err = startAndServe(ctx, func() { stopCalls++ }, cfg, tel, http.NotFoundHandler(),
				listen, func(_, _ context.Context) { workerCalls.Add(1) })
			if err != nil {
				t.Errorf("canceled startup returned %v, want nil", err)
			}
			if stopCalls != 1 {
				t.Errorf("stop calls = %d, want 1", stopCalls)
			}
			if calls := workerCalls.Load(); calls != 0 {
				t.Errorf("lease worker calls = %d, want 0", calls)
			}
			if len(listeners) != tc.binds {
				t.Errorf("listener binds = %d, want %d", len(listeners), tc.binds)
			}
			if logOutput := logs.String(); strings.Contains(logOutput, "server_started") {
				t.Errorf("logged serving during canceled startup: %s", logOutput)
			}
			for _, listener := range listeners {
				listener.checkClosedWithoutServing(t)
			}
		})
	}
}

// TestRunAdmittedWorkers checks the admission check in the worker goroutine:
// a canceled startup context skips the workers, and a live one runs them with
// the worker context, which a startup cancellation does not end.
func TestRunAdmittedWorkers(t *testing.T) {
	t.Parallel()

	t.Run("canceled startup skips the workers", func(t *testing.T) {
		t.Parallel()
		startupCtx, cancel := context.WithCancel(t.Context())
		cancel()
		calls := 0
		runAdmittedWorkers(startupCtx, context.Background(), func(_, _ context.Context) { calls++ })
		if calls != 0 {
			t.Errorf("worker calls = %d, want 0", calls)
		}
	})
	t.Run("live startup runs the workers with the worker context", func(t *testing.T) {
		t.Parallel()
		startupCtx, cancel := context.WithCancel(t.Context())
		defer cancel()
		workersCtx, stopWorkers := context.WithCancel(t.Context())
		defer stopWorkers()
		var gotStartup, got context.Context
		runAdmittedWorkers(startupCtx, workersCtx, func(startup, ctx context.Context) { gotStartup, got = startup, ctx })
		if got != workersCtx {
			t.Errorf("worker context = %v, want the worker context", got)
		}
		cancel()
		if got.Err() != nil {
			t.Errorf("worker context ended with the startup context: %v", got.Err())
		}
		// The workers must see a cancellation that arrives after the admission.
		if gotStartup.Err() == nil {
			t.Error("the workers did not get the startup context")
		}
	})
}

// TestStartAndServeAdmitsAndDrainsWorkers checks that a successful startup
// admits the lease worker, keeps it running while the HTTP server drains after
// a stop signal, and waits for it before returning.
func TestStartAndServeAdmitsAndDrainsWorkers(t *testing.T) {
	t.Setenv("OTEL_RESOURCE_ATTRIBUTES", "")
	t.Setenv("OTEL_SERVICE_NAME", "")

	tel, err := telemetry.New(t.Context(), telemetry.Options{
		ServiceName: "sandrun-api",
		Stdout:      io.Discard,
		LookupEnv:   func(string) (string, bool) { return "", false },
	})
	if err != nil {
		t.Fatal(err)
	}
	defer tel.Shutdown(context.Background())

	cfg := config.Config{Addr: "127.0.0.1:0", SecretKeys: &secrets.Keyring{}}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	listen := func(_ context.Context, _, _ string) (net.Listener, error) { return net.Listen("tcp", "127.0.0.1:0") }
	started := make(chan struct{})
	var workerExited atomic.Bool
	done := make(chan error, 1)
	go func() {
		done <- startAndServe(ctx, func() {}, cfg, tel, http.NotFoundHandler(), listen, func(_, workersCtx context.Context) {
			close(started)
			<-workersCtx.Done()
			workerExited.Store(true)
		})
	}()
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("lease worker was not admitted")
	}
	if workerExited.Load() {
		t.Fatal("lease worker stopped before the stop signal")
	}
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Errorf("startAndServe returned %v, want nil", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("startAndServe did not return after the stop signal")
	}
	if !workerExited.Load() {
		t.Error("startAndServe returned before the lease worker stopped")
	}
}

// TestCanceledStartupReportsMetricsBindFailure checks that a metrics bind
// failure is returned, not swallowed, when startup is canceled by the same
// event, and that neither the public listener nor the workers are left running.
func TestCanceledStartupReportsMetricsBindFailure(t *testing.T) {
	t.Setenv("OTEL_RESOURCE_ATTRIBUTES", "")
	t.Setenv("OTEL_SERVICE_NAME", "")

	tel, err := telemetry.New(t.Context(), telemetry.Options{
		ServiceName: "sandrun-api",
		Stdout:      io.Discard,
		LookupEnv:   func(string) (string, bool) { return "", false },
	})
	if err != nil {
		t.Fatal(err)
	}
	defer tel.Shutdown(context.Background())

	errBind := errors.New("metrics bind failed")
	cfg := config.Config{Addr: "127.0.0.1:0", MetricsAddr: "127.0.0.1:0", SecretKeys: &secrets.Keyring{}}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	var listeners []*startupListener
	listen := func(_ context.Context, _, _ string) (net.Listener, error) {
		if len(listeners) == 1 {
			cancel()
			return nil, errBind
		}
		listener := bindStartupListener(t)
		listeners = append(listeners, listener)
		return listener, nil
	}
	var workerCalls atomic.Int32
	err = startAndServe(ctx, func() {}, cfg, tel, http.NotFoundHandler(),
		listen, func(_, _ context.Context) { workerCalls.Add(1) })
	if !errors.Is(err, errBind) {
		t.Errorf("startAndServe error = %v, want %v", err, errBind)
	}
	if calls := workerCalls.Load(); calls != 0 {
		t.Errorf("lease worker calls = %d, want 0", calls)
	}
	if len(listeners) != 1 {
		t.Fatalf("listener binds = %d, want 1", len(listeners))
	}
	listeners[0].checkClosedWithoutServing(t)
}

// TestServeH2CAndShutdown checks that the server speaks HTTP/2 without TLS
// (prior knowledge), which gRPC clients of the server streams need behind Caddy, and
// that a cancelled context drains it.
func TestServeH2CAndShutdown(t *testing.T) {
	const (
		requestTimeout = 5 * time.Second
		drainTimeout   = time.Second
		joinTimeout    = 5 * time.Second
	)
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	logger := slog.New(slog.NewJSONHandler(io.Discard, nil))
	srv := newServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, r.Proto)
	}), logger)
	ctx, cancel := context.WithCancel(context.Background())
	drained := false
	done := make(chan error, 1)
	stopAndJoin := sync.OnceFunc(func() {
		cancel()
		select {
		case err := <-done:
			if err != nil {
				t.Errorf("serve: %v", err)
			}
		case <-time.After(joinTimeout):
			_ = srv.Close()
			_ = listener.Close()
			select {
			case err := <-done:
				t.Errorf("serve exceeded the shutdown deadline and exited after force close (result: %v)", err)
			case <-time.After(drainTimeout):
				t.Error("serve exceeded the shutdown deadline and did not exit after force close")
				return
			}
		}
		if !drained {
			t.Error("beforeDrain did not run")
		}
	})
	t.Cleanup(stopAndJoin)

	var protocols http.Protocols
	protocols.SetUnencryptedHTTP2(true)
	client := &http.Client{
		Transport: &http.Transport{Protocols: &protocols},
		Timeout:   requestTimeout,
	}
	t.Cleanup(client.CloseIdleConnections)
	go func() {
		done <- serve(ctx, func() {}, srv, listener, logger, drainTimeout, func() { drained = true })
	}()

	resp, err := client.Get("http://" + listener.Addr().String() + "/")
	if err != nil {
		t.Fatal(err)
	}
	body, err := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if err != nil {
		t.Fatalf("read response body: %v", err)
	}
	stopAndJoin()
	if string(body) != "HTTP/2.0" {
		t.Fatalf("protocol = %q", body)
	}
}

var errPublicAccept = errors.New("permanent public accept failure")

// After one real connection, the accept loop selects a permanent error.
// The test can release it directly or wait until the server closes the listener.
type acceptFailureListener struct {
	net.Listener
	accepted     bool
	failure      error
	failureReady chan struct{}
	release      <-chan struct{}
	closed       chan struct{}
	closeOnce    sync.Once
}

func newAcceptFailureListener(t *testing.T, listener net.Listener, failure error, release <-chan struct{}) *acceptFailureListener {
	t.Helper()
	l := &acceptFailureListener{
		Listener: listener, failure: failure, release: release,
		failureReady: make(chan struct{}), closed: make(chan struct{}),
	}
	t.Cleanup(func() { _ = l.Close() })
	return l
}

func (l *acceptFailureListener) Accept() (net.Conn, error) {
	if !l.accepted {
		l.accepted = true
		return l.Listener.Accept()
	}
	close(l.failureReady)
	select {
	case <-l.release:
	case <-l.closed:
	}
	return nil, l.failure
}

func (l *acceptFailureListener) Close() error {
	err := l.Listener.Close()
	l.closeOnce.Do(func() { close(l.closed) })
	return err
}

func TestServeDrainsAfterPublicListenerFailure(t *testing.T) {
	for _, tc := range []struct {
		name         string
		signalFirst  bool
		shutdownGate bool
		forceClose   bool
		h2c          bool
	}{
		{name: "active request completes"},
		{name: "active request exceeds drain deadline", forceClose: true},
		{name: "cancellation overlaps public listener failure", signalFirst: true},
		{name: "shutdown closes listener before Accept returns", signalFirst: true, shutdownGate: true},
		{name: "shutdown closes listener before Accept returns and forces drain", signalFirst: true, shutdownGate: true, forceClose: true},
		{name: "active h2c request completes", h2c: true},
		{name: "active h2c request exceeds drain deadline", forceClose: true, h2c: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			wait := func(done <-chan struct{}, event string) {
				t.Helper()
				select {
				case <-done:
				case <-ctx.Done():
					t.Fatalf("timed out waiting for %s", event)
				}
			}
			tcp, err := net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = tcp.Close() })
			failAccept := make(chan struct{})
			failListener := sync.OnceFunc(func() { close(failAccept) })
			var releaseFailure <-chan struct{} = failAccept
			if tc.shutdownGate {
				releaseFailure = nil
			}
			listener := newAcceptFailureListener(t, tcp, errPublicAccept, releaseFailure)

			requestStarted := make(chan struct{})
			finishRequest := make(chan struct{})
			releaseRequest := sync.OnceFunc(func() { close(finishRequest) })
			defer releaseRequest()
			requestCanceled := make(chan struct{})
			var logs bytes.Buffer
			logger := slog.New(slog.NewJSONHandler(&logs, nil))
			srv := newServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				close(requestStarted)
				select {
				case <-finishRequest:
					_, _ = io.WriteString(w, "drained")
				case <-r.Context().Done():
					close(requestCanceled)
				}
			}), logger)
			shutdownStarted := make(chan struct{})
			srv.RegisterOnShutdown(func() { close(shutdownStarted) })
			serveCtx, signal := context.WithCancel(ctx)
			defer signal()
			signalStopped := make(chan struct{})
			workersStopping := make(chan struct{})
			workersStopped := make(chan struct{})
			releaseWorkers := sync.OnceFunc(func() { close(workersStopped) })
			defer releaseWorkers()
			drainTimeout := 2 * time.Second
			if tc.forceClose {
				drainTimeout = 30 * time.Millisecond
			}
			done := make(chan error, 1)
			go func() {
				done <- serve(serveCtx, func() { close(signalStopped) }, srv, listener, logger, drainTimeout, func() {
					close(workersStopping)
					<-workersStopped
				})
			}()

			request, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+tcp.Addr().String(), nil)
			if err != nil {
				t.Fatal(err)
			}
			var protocols http.Protocols
			protocols.SetHTTP1(!tc.h2c)
			protocols.SetUnencryptedHTTP2(tc.h2c)
			client := &http.Client{Transport: &http.Transport{Protocols: &protocols}}
			defer client.CloseIdleConnections()
			response := make(chan error, 1)
			go func() {
				resp, err := client.Do(request)
				if err == nil {
					body, readErr := io.ReadAll(resp.Body)
					_ = resp.Body.Close()
					err = readErr
					if err == nil && (resp.StatusCode != http.StatusOK || string(body) != "drained") {
						err = fmt.Errorf("unexpected response: %s %q", resp.Status, body)
					}
				}
				response <- err
			}()
			wait(requestStarted, "active HTTP request")
			wait(listener.failureReady, "pending public Accept failure")
			if tc.signalFirst {
				signal()
				wait(signalStopped, "signal handler removal")
				wait(workersStopping, "lease worker shutdown after cancellation")
			}
			if !tc.shutdownGate {
				failListener()
				wait(listener.closed, "Serve closing the failed listener")
				select {
				case <-workersStopping:
				case err := <-done:
					t.Fatalf("serve returned before stopping lease workers: %v", err)
				case <-ctx.Done():
					t.Fatal("serve did not stop lease workers")
				}
			}
			select {
			case <-shutdownStarted:
				t.Fatal("HTTP drain started before lease workers stopped")
			default:
			}
			if !tc.signalFirst {
				select {
				case <-signalStopped:
					t.Fatal("listener failure removed the signal handler")
				default:
				}
			}
			releaseWorkers()
			wait(listener.closed, "listener closure")
			wait(shutdownStarted, "HTTP drain")
			if !tc.forceClose {
				select {
				case err := <-done:
					t.Fatalf("serve returned with an active request: %v", err)
				default:
				}
				releaseRequest()
			}

			select {
			case err := <-response:
				if tc.forceClose && (err == nil || ctx.Err() != nil) {
					t.Fatalf("HTTP request error = %v, want a connection error before the client deadline", err)
				}
				if !tc.forceClose && err != nil {
					t.Fatalf("active request failed during drain: %v", err)
				}
			case <-ctx.Done():
				t.Fatal("no HTTP response or connection close")
			}
			if tc.forceClose {
				wait(requestCanceled, "request context cancellation after forced close")
			}
			select {
			case err := <-done:
				if !errors.Is(err, errPublicAccept) {
					t.Fatalf("serve error = %v, want the original listener error", err)
				}
			case <-ctx.Done():
				t.Fatal("serve did not return after draining")
			}
			if strings.Contains(logs.String(), "server_shutdown_completed") {
				t.Fatalf("serve logged a successful shutdown after the listener failure: %s", &logs)
			}
		})
	}
}

// TestServerClosesConnectionWithBlockedWrites checks that the server bounds a
// socket write that blocks: a server stream whose peer stopped reading
// would otherwise keep its handler forever.
func TestServerClosesConnectionWithBlockedWrites(t *testing.T) {
	srv := newServer(http.NotFoundHandler(), slog.New(slog.NewJSONHandler(io.Discard, nil)))
	if srv.HTTP2 == nil || srv.HTTP2.WriteByteTimeout != writeByteTimeout || writeByteTimeout <= 0 {
		t.Fatalf("HTTP2 config = %+v, want WriteByteTimeout %v", srv.HTTP2, writeByteTimeout)
	}
}

// TestHookMode: the binary is the spawn-runner hook under the hook name
// (the link in the hooks directory) or with it as the first argument.
func TestHookMode(t *testing.T) {
	for args, want := range map[string]bool{
		"/tmp/tc1/hooks/spawn-runner":               true,
		"/usr/local/bin/sandrun-api spawn-runner":   true,
		"/usr/local/bin/sandrun-api":                false,
		"/usr/local/bin/sandrun-api serve --x=y":    false,
		"spawn-runner-other":                        false,
		"/usr/local/bin/sandrun-api x spawn-runner": false,
	} {
		if got := hookMode(strings.Fields(args)); got != want {
			t.Errorf("%q: %v", args, got)
		}
	}
}
