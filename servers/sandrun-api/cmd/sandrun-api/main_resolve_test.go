// SPDX-License-Identifier: FSL-1.1-ALv2

package main

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"sync/atomic"
	"testing"
	"time"

	"github.com/delinoio/mono/servers/internal/telemetry"
	"github.com/delinoio/mono/servers/sandrun-api/internal/config"
	"github.com/delinoio/mono/servers/sandrun-api/internal/secrets"
)

const resolveTestTimeout = 5 * time.Second

func newResolveTestTelemetry(t *testing.T) *telemetry.Telemetry {
	t.Helper()
	// The SDK reads resource settings from the process environment.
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
	t.Cleanup(func() { _ = tel.Shutdown(context.Background()) })
	return tel
}

// blockedResolution simulates a bind that waits for a hostname lookup: it
// reports entry, then returns only when the startup context ends, with the
// error shape that net.ListenConfig.Listen returns for a canceled lookup.
func blockedResolution(ctx context.Context, entered chan<- struct{}) (net.Listener, error) {
	close(entered)
	<-ctx.Done()
	return nil, &net.OpError{Op: "listen", Net: "tcp", Err: ctx.Err()}
}

// TestCanceledStartupDuringAddressResolution cancels startup while the public
// or the metrics bind is still resolving its hostname. Startup must return
// success without waiting for the lookup, start no workers and leave no
// listener open.
func TestCanceledStartupDuringAddressResolution(t *testing.T) { //nolint:paralleltest // Not parallel: newResolveTestTelemetry changes the process environment.
	for _, tc := range []struct {
		name          string
		blockedBind   int // 1-based index of the bind that blocks
		enableMetrics bool
	}{
		{name: "public bind", blockedBind: 1},
		{name: "metrics bind", blockedBind: 2, enableMetrics: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tel := newResolveTestTelemetry(t)
			cfg := config.Config{Addr: "127.0.0.1:0", SecretKeys: &secrets.Keyring{}}
			if tc.enableMetrics {
				cfg.MetricsAddr = "metrics.invalid:0"
			}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()

			entered := make(chan struct{})
			var listeners []*startupListener
			listen := func(ctx context.Context, _, _ string) (net.Listener, error) {
				if len(listeners)+1 == tc.blockedBind {
					return blockedResolution(ctx, entered)
				}
				listener := bindStartupListener(t)
				listeners = append(listeners, listener)
				return listener, nil
			}
			var workerCalls atomic.Int32
			var stopCalls atomic.Int32
			done := make(chan error, 1)
			go func() {
				done <- startAndServe(ctx, func() { stopCalls.Add(1) }, cfg, tel, http.NotFoundHandler(),
					listen, func(_, _ context.Context) { workerCalls.Add(1) })
			}()

			select {
			case <-entered:
			case err := <-done:
				t.Fatalf("startAndServe returned %v before the blocked bind began", err)
			case <-time.After(resolveTestTimeout):
				t.Fatal("startAndServe did not reach the blocked bind")
			}
			select {
			case err := <-done:
				t.Fatalf("startAndServe returned %v while the lookup was pending and startup was not canceled", err)
			case <-time.After(50 * time.Millisecond):
			}
			cancel()
			select {
			case err := <-done:
				if err != nil {
					t.Errorf("canceled startup returned %v, want nil", err)
				}
			case <-time.After(resolveTestTimeout):
				t.Fatal("startAndServe did not return after cancellation during address resolution")
			}
			if got := stopCalls.Load(); got != 1 {
				t.Errorf("stop calls = %d, want 1", got)
			}
			if calls := workerCalls.Load(); calls != 0 {
				t.Errorf("lease worker calls = %d, want 0", calls)
			}
			if len(listeners) != tc.blockedBind-1 {
				t.Fatalf("listener binds = %d, want %d", len(listeners), tc.blockedBind-1)
			}
			for _, listener := range listeners {
				listener.checkClosedWithoutServing(t)
			}
		})
	}
}

// TestListenFailureOverlappingStopKeepsDiagnostics checks that a bind failure
// that is not the cancellation itself is returned even when the stop signal
// arrives with it, for the public and for the metrics listener.
func TestListenFailureOverlappingStopKeepsDiagnostics(t *testing.T) { //nolint:paralleltest // Not parallel: newResolveTestTelemetry changes the process environment.
	errBind := errors.New("bind failed")
	for _, tc := range []struct {
		name          string
		failingBind   int
		enableMetrics bool
	}{
		{name: "public bind", failingBind: 1},
		{name: "metrics bind", failingBind: 2, enableMetrics: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tel := newResolveTestTelemetry(t)
			cfg := config.Config{Addr: "127.0.0.1:0", SecretKeys: &secrets.Keyring{}}
			if tc.enableMetrics {
				cfg.MetricsAddr = "127.0.0.1:0"
			}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			var listeners []*startupListener
			listen := func(_ context.Context, _, _ string) (net.Listener, error) {
				if len(listeners)+1 == tc.failingBind {
					cancel()
					return nil, errBind
				}
				listener := bindStartupListener(t)
				listeners = append(listeners, listener)
				return listener, nil
			}
			var workerCalls atomic.Int32
			err := startAndServe(ctx, func() {}, cfg, tel, http.NotFoundHandler(),
				listen, func(_, _ context.Context) { workerCalls.Add(1) })
			if !errors.Is(err, errBind) {
				t.Errorf("startAndServe error = %v, want %v", err, errBind)
			}
			if calls := workerCalls.Load(); calls != 0 {
				t.Errorf("lease worker calls = %d, want 0", calls)
			}
			for _, listener := range listeners {
				listener.checkClosedWithoutServing(t)
			}
		})
	}
}

// TestListenCanceled checks the rule that decides whether a bind failure is
// the stop itself.
func TestListenCanceled(t *testing.T) {
	t.Parallel()
	canceledCtx, cancel := context.WithCancel(t.Context())
	cancel()
	errOther := errors.New("address in use")
	wrapped := &net.OpError{Op: "listen", Net: "tcp", Err: context.Canceled}
	for _, tc := range []struct {
		name string
		ctx  context.Context
		err  error
		want bool
	}{
		{name: "canceled bind after a stop", ctx: canceledCtx, err: wrapped, want: true},
		{name: "canceled bind without a stop", ctx: t.Context(), err: wrapped, want: false},
		{name: "independent error after a stop", ctx: canceledCtx, err: errOther, want: false},
		{name: "deadline error after a stop", ctx: canceledCtx, err: context.DeadlineExceeded, want: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := listenCanceled(tc.ctx, tc.err); got != tc.want {
				t.Errorf("listenCanceled(%v) = %v, want %v", tc.err, got, tc.want)
			}
		})
	}
}

// TestListenTCPInterruptsHostnameResolution runs the production listenFunc
// against a resolver whose lookup never answers. A cancellation must end the
// bind promptly instead of waiting for the lookup.
//
// Not parallel: the test replaces the process-wide net.DefaultResolver, which
// net.ListenConfig.Listen reads. Go starts the parallel top-level tests only
// after every serial one has finished, so none of them observes the stub.
func TestListenTCPInterruptsHostnameResolution(t *testing.T) { //nolint:paralleltest // Not parallel: see above.
	previous := net.DefaultResolver
	var lookups atomic.Int32
	dialEntered := make(chan struct{}, 16)
	net.DefaultResolver = &net.Resolver{
		PreferGo: true,
		Dial: func(ctx context.Context, _, _ string) (net.Conn, error) {
			lookups.Add(1)
			select {
			case dialEntered <- struct{}{}:
			default:
			}
			<-ctx.Done()
			return nil, ctx.Err()
		},
	}
	t.Cleanup(func() { net.DefaultResolver = previous })

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	type result struct {
		listener net.Listener
		err      error
	}
	done := make(chan result, 1)
	go func() {
		listener, err := listenTCP(ctx, "tcp", "pending-lookup.invalid:0")
		done <- result{listener, err}
	}()
	select {
	case <-dialEntered:
	case r := <-done:
		if r.listener != nil {
			_ = r.listener.Close()
		}
		t.Fatalf("listenTCP returned %v before the lookup began", r.err)
	case <-time.After(resolveTestTimeout):
		t.Fatal("listenTCP did not start a hostname lookup")
	}
	cancel()
	select {
	case r := <-done:
		if r.listener != nil {
			_ = r.listener.Close()
			t.Fatal("listenTCP bound a listener for an unresolved hostname")
		}
		if !listenCanceled(ctx, r.err) {
			t.Errorf("listenTCP error = %v, want a cancellation that listenCanceled accepts", r.err)
		}
	case <-time.After(resolveTestTimeout):
		t.Fatal("listenTCP did not return after cancellation during hostname resolution")
	}
	if lookups.Load() == 0 {
		t.Error("the stub resolver was never used")
	}
}

// TestListenTCPBindsLoopback checks that normal startup is unchanged: the
// production listenFunc binds a literal address with a live context.
func TestListenTCPBindsLoopback(t *testing.T) {
	t.Parallel()
	listener, err := listenTCP(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	conn, err := net.DialTimeout("tcp", listener.Addr().String(), resolveTestTimeout)
	if err != nil {
		t.Fatal(err)
	}
	_ = conn.Close()
}
