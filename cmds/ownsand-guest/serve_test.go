// SPDX-License-Identifier: FSL-1.1-ALv2

package main

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"net"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/delinoio/mono/cmds/ownsand-guest/guest"
)

func serveLogger() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

func TestServeExitsWithFailureOnTerminalTunnelError(t *testing.T) {
	fatal := make(chan error, 1)
	started := make(chan struct{})
	// release is an independent barrier: the fake service stays blocked on it,
	// not on ctx, so a serve that waited for the service to drain would not
	// return while the test asserts the exit code.
	release := make(chan struct{})
	var releaseOnce sync.Once
	releaseService := func() { releaseOnce.Do(func() { close(release) }) }
	// Unblock the service when the test fails before the release below.
	t.Cleanup(releaseService)
	// ctxErr receives the context error of the service after its release.
	ctxErr := make(chan error, 1)
	result := make(chan int, 1)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go func() {
		result <- serve(ctx, serveLogger(), fatal, func(ctx context.Context) error {
			close(started)
			<-release
			ctxErr <- ctx.Err()
			return nil
		})
	}()
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for the guest service to start")
	}
	fatal <- errors.New("tunnel: TAP read: gone")
	select {
	case code := <-result:
		if code != 1 {
			t.Fatalf("exit code %d, want 1", code)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("serve did not return after a terminal tunnel error while the guest service was still running")
	}
	// serve returned with the service blocked; now let the service finish
	// and check that it was asked to stop.
	releaseService()
	select {
	case err := <-ctxErr:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("service context error %v, want %v", err, context.Canceled)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the guest service did not finish after its release")
	}
}

func TestServeWithoutTunnelFollowsTheService(t *testing.T) {
	// A nil tunnel channel never fires.
	if code := serve(context.Background(), serveLogger(), nil, func(context.Context) error { return nil }); code != 0 {
		t.Errorf("clean stop: exit code %d, want 0", code)
	}
	if code := serve(context.Background(), serveLogger(), nil, func(context.Context) error { return errors.New("boom") }); code != 1 {
		t.Errorf("service error: exit code %d, want 1", code)
	}
}

func TestServeIgnoresAQuietTunnel(t *testing.T) {
	fatal := make(chan error, 1)
	if code := serve(context.Background(), serveLogger(), fatal, func(context.Context) error { return nil }); code != 0 {
		t.Errorf("exit code %d, want 0", code)
	}
}

// failingAcceptListener fails Accept with err and reports a unix address.
type failingAcceptListener struct {
	addr net.Addr
	err  error
}

func (l failingAcceptListener) Accept() (net.Conn, error) { return nil, l.err }
func (l failingAcceptListener) Close() error              { return nil }
func (l failingAcceptListener) Addr() net.Addr            { return l.addr }

// TestServeLogsAcceptFailureWithoutSocketPath checks the diagnostic and the
// exit status of a helper whose listener fails to accept.
func TestServeLogsAcceptFailureWithoutSocketPath(t *testing.T) {
	const socketPath = "/fixture/guest-secret.sock"
	addr := &net.UnixAddr{Name: socketPath, Net: "unix"}
	var logs bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&logs, nil))
	srv, err := guest.New(guest.Config{StateDir: t.TempDir(), Version: "test", Clock: guest.ClockModeIgnore, Logger: logger})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { srv.Close() })
	l := failingAcceptListener{addr: addr, err: &net.OpError{Op: "accept", Net: "unix", Addr: addr, Err: errors.New("accept4: synthetic failure")}}
	code := serve(context.Background(), logger, nil, func(ctx context.Context) error { return srv.Run(ctx, l) })
	if code != 1 {
		t.Fatalf("exit code %d, want 1", code)
	}
	out := logs.String()
	if !strings.Contains(out, `"msg":"serve failed"`) || !strings.Contains(out, "accept") || !strings.Contains(out, "synthetic failure") {
		t.Fatalf("log %q does not report the accept failure", out)
	}
	if strings.Contains(out, "/fixture") || strings.Contains(out, "guest-secret") {
		t.Fatalf("log leaks the socket path: %q", out)
	}
}
