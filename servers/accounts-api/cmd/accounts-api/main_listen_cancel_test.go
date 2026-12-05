// SPDX-License-Identifier: FSL-1.1-ALv2

package main

import (
	"context"
	"errors"
	"log"
	"log/slog"
	"net"
	"os"
	"runtime"
	"syscall"
	"testing"
	"time"
)

// heldListenHost is a host name that the hold resolver never answers. The
// ".test" top-level domain is reserved (RFC 2606), so it never resolves in a
// real DNS either.
const heldListenHost = "held-listener.accounts-api.test"

// listenCancelTimeout bounds how long run may take after the signal. It only
// has to exceed scheduling delay on a loaded runner: a regression keeps run
// blocked until the hold resolver is released, which the test never does.
const listenCancelTimeout = 30 * time.Second

// holdResolver replaces net.DefaultResolver with a pure Go resolver whose DNS
// connection never answers. It sends one value on started when the first
// lookup reaches the resolver and releases every held lookup at cleanup.
//
// Not parallel: it replaces the process-wide net.DefaultResolver, which
// net.ListenConfig reads. Restoring it in cleanup keeps other tests intact.
func holdResolver(t *testing.T) <-chan struct{} {
	t.Helper()
	started := make(chan struct{}, 1)
	release := make(chan struct{})
	original := net.DefaultResolver
	net.DefaultResolver = &net.Resolver{
		PreferGo: true,
		Dial: func(ctx context.Context, _, _ string) (net.Conn, error) {
			select {
			case started <- struct{}{}:
			default:
			}
			select {
			case <-ctx.Done():
			case <-release:
			}
			return nil, errors.New("hold resolver released")
		},
	}
	t.Cleanup(func() {
		close(release)
		net.DefaultResolver = original
	})
	return started
}

// freeLoopbackAddr returns a loopback address with a free port.
func freeLoopbackAddr(t *testing.T) string {
	t.Helper()
	listener := newTestListener(t)
	addr := listener.Addr().String()
	if err := listener.Close(); err != nil {
		t.Fatalf("close listener at %s: %v", addr, err)
	}
	return addr
}

// TestRunStopsOnSignalWhileResolvingListenAddress verifies that a shutdown
// signal during a pending address resolution of either listener ends run with
// no error and leaves no bound listener.
func TestRunStopsOnSignalWhileResolvingListenAddress(t *testing.T) { //nolint:paralleltest // Not parallel: it replaces net.DefaultResolver and signals the test process.
	if runtime.GOOS == "windows" {
		t.Skip("sending SIGTERM to the test process requires POSIX signals")
	}
	for _, tc := range []struct {
		name string
		// held selects the listener whose address resolution is held.
		held string
	}{
		{name: "public listener", held: "public"},
		{name: "metrics listener", held: "metrics"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			originalLogger := slog.Default()
			originalLogWriter, originalLogFlags := log.Writer(), log.Flags()
			t.Cleanup(func() {
				slog.SetDefault(originalLogger)
				log.SetOutput(originalLogWriter)
				log.SetFlags(originalLogFlags)
			})

			started := holdResolver(t)
			publicAddr := freeLoopbackAddr(t)
			metricsAddr := freeLoopbackAddr(t)
			setRunEnv(t, metricsAddr)
			t.Setenv("ADDR", publicAddr)
			switch tc.held {
			case "public":
				t.Setenv("ADDR", net.JoinHostPort(heldListenHost, "0"))
			case "metrics":
				t.Setenv("METRICS_ADDR", net.JoinHostPort(heldListenHost, "0"))
			}

			var dispatches int
			dispatchWorker := func(func() error) <-chan error {
				dispatches++
				result := make(chan error, 1)
				result <- nil
				return result
			}
			runDone := make(chan error, 1)
			go func() { runDone <- run(dispatchWorker) }()

			select {
			case <-started:
			case err := <-runDone:
				t.Fatalf("run returned before the resolution started: %v", err)
			case <-time.After(listenCancelTimeout):
				t.Fatal("run did not start resolving the listen address")
			}
			// os.FindProcess and Process.Signal compile on every platform;
			// syscall.Kill does not exist on Windows, where the test skips
			// above because only Kill is deliverable there.
			self, err := os.FindProcess(os.Getpid())
			if err != nil {
				t.Fatalf("find the test process: %v", err)
			}
			if err := self.Signal(syscall.SIGTERM); err != nil {
				t.Fatalf("send SIGTERM: %v", err)
			}
			select {
			case err := <-runDone:
				if err != nil {
					t.Errorf("run error = %v, want nil after a shutdown signal", err)
				}
			case <-time.After(listenCancelTimeout):
				t.Fatalf("run did not return within %s after the signal; the resolution was not cancelled", listenCancelTimeout)
			}
			if dispatches != 0 {
				t.Errorf("billing worker dispatches = %d, want 0", dispatches)
			}

			// A leaked listener keeps its port. The held listener never bound.
			for _, addr := range []string{publicAddr, metricsAddr} {
				if tc.held == "public" && addr == publicAddr || tc.held == "metrics" && addr == metricsAddr {
					continue
				}
				listener, err := net.Listen("tcp", addr)
				if err != nil {
					t.Errorf("listener at %s is still bound after run returned: %v", addr, err)
					continue
				}
				_ = listener.Close()
			}
		})
	}
}

// TestRunReportsPublicBindErrorWithoutSignal is the control for the signal
// tests: a bind failure that completes on its own keeps its listen error and
// does not count as a shutdown.
func TestRunReportsPublicBindErrorWithoutSignal(t *testing.T) { //nolint:paralleltest // Not parallel: run replaces the process-wide default logger.
	originalLogger := slog.Default()
	originalLogWriter, originalLogFlags := log.Writer(), log.Flags()
	t.Cleanup(func() {
		slog.SetDefault(originalLogger)
		log.SetOutput(originalLogWriter)
		log.SetFlags(originalLogFlags)
	})

	held := newTestListener(t)
	setRunEnv(t, "")
	t.Setenv("ADDR", held.Addr().String())
	runDone := make(chan error, 1)
	go func() {
		runDone <- run(func(func() error) <-chan error {
			t.Error("billing worker dispatched after a public listen error")
			result := make(chan error, 1)
			result <- nil
			return result
		})
	}()
	var err error
	select {
	case err = <-runDone:
	case <-time.After(runBindErrorTimeout):
		t.Fatalf("run did not return within %s", runBindErrorTimeout)
	}
	var opErr *net.OpError
	if !errors.As(err, &opErr) || opErr.Op != "listen" || !errors.Is(err, syscall.EADDRINUSE) {
		t.Errorf("run error = %v, want a listen address-in-use error", err)
	}
}

func TestListenStopped(t *testing.T) {
	t.Parallel()
	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	bindErr := &net.OpError{Op: "listen", Net: "tcp", Err: syscall.EADDRINUSE}
	resolveErr := &net.OpError{Op: "listen", Net: "tcp", Err: &net.DNSError{Err: "operation was canceled", Name: heldListenHost}}
	canceledLookup := &net.OpError{Op: "listen", Net: "tcp", Err: context.Canceled}
	for _, tc := range []struct {
		name string
		ctx  context.Context
		err  error
		want bool
	}{
		{name: "cancelled lookup", ctx: cancelled, err: canceledLookup, want: true},
		{name: "bind failure before the signal", ctx: context.Background(), err: bindErr},
		{name: "bind failure after the signal", ctx: cancelled, err: bindErr},
		{name: "unrelated lookup failure after the signal", ctx: cancelled, err: resolveErr},
		{name: "cancelled error without a signal", ctx: context.Background(), err: canceledLookup},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := listenStopped(tc.ctx, tc.err); got != tc.want {
				t.Errorf("listenStopped = %t, want %t", got, tc.want)
			}
		})
	}
}
