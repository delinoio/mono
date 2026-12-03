// SPDX-License-Identifier: FSL-1.1-ALv2

package stun

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

// cleanupPacketConn is a net.PacketConn whose ReadFrom either fails at once with
// readErr or blocks until Close, like a real UDP socket.
type cleanupPacketConn struct {
	readErr     error
	readOnce    sync.Once
	readEntered chan struct{}

	closeOnce sync.Once
	closed    chan struct{}
	closes    atomic.Int32
}

func newCleanupPacketConn(readErr error) *cleanupPacketConn {
	return &cleanupPacketConn{
		readErr:     readErr,
		readEntered: make(chan struct{}),
		closed:      make(chan struct{}),
	}
}

func (c *cleanupPacketConn) ReadFrom([]byte) (int, net.Addr, error) {
	if c.readErr != nil {
		return 0, nil, c.readErr
	}
	c.readOnce.Do(func() { close(c.readEntered) })
	<-c.closed
	return 0, nil, net.ErrClosed
}

func (c *cleanupPacketConn) WriteTo(p []byte, _ net.Addr) (int, error) { return len(p), nil }

func (c *cleanupPacketConn) Close() error {
	c.closes.Add(1)
	c.releaseRead()
	return nil
}

func (c *cleanupPacketConn) releaseRead() {
	c.closeOnce.Do(func() { close(c.closed) })
}

func (c *cleanupPacketConn) LocalAddr() net.Addr { return &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)} }

func (c *cleanupPacketConn) SetDeadline(time.Time) error      { return nil }
func (c *cleanupPacketConn) SetReadDeadline(time.Time) error  { return nil }
func (c *cleanupPacketConn) SetWriteDeadline(time.Time) error { return nil }

var _ net.PacketConn = (*cleanupPacketConn)(nil)

// newCleanupServer returns a server whose stats logger reports its exit on the
// returned channel.
func newCleanupServer() (*Server, <-chan struct{}) {
	s := New(slog.New(slog.NewJSONHandler(io.Discard, nil)), 2048, 8192)
	stopped := make(chan struct{})
	s.statsStopped = func() { close(stopped) }
	return s, stopped
}

// assertHelpersStopped checks, right after Serve returned, that the stats
// logger already exited. Serve must wait for it, so no waiting is allowed here.
func assertHelpersStopped(t *testing.T, stopped <-chan struct{}) {
	t.Helper()
	select {
	case <-stopped:
	default:
		t.Fatal("stats logger still running after Serve returned")
	}
}

func TestServeReadErrorReleasesResources(t *testing.T) {
	const waitTimeout = 5 * time.Second
	sentinel := errors.New("socket fault")
	pc := newCleanupPacketConn(sentinel)
	s, stopped := newCleanupServer()
	// The parent context stays active: only the read error ends Serve.
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	// Run Serve in a goroutine so a regression that blocks it fails within the
	// fixture deadline instead of hanging until the package timeout. The deadline
	// path cancels the parent context so the fake resources are released.
	done := make(chan error, 1)
	go func() { done <- s.Serve(ctx, pc) }()
	var err error
	select {
	case err = <-done:
	case <-time.After(waitTimeout):
		cancel()
		pc.releaseRead()
		t.Fatal("Serve did not return after the read error")
	}
	if !errors.Is(err, sentinel) {
		t.Fatalf("Serve returned %v, want read error %v", err, sentinel)
	}
	if got := pc.closes.Load(); got != 1 {
		t.Fatalf("PacketConn closed %d times, want 1", got)
	}
	select {
	case <-pc.closed:
	default:
		t.Fatal("PacketConn not closed after Serve returned")
	}
	assertHelpersStopped(t, stopped)
	if ctx.Err() != nil {
		t.Fatal("Serve must not cancel the parent context")
	}
}

func TestServeCancelReleasesBlockedRead(t *testing.T) {
	const waitTimeout = 5 * time.Second
	pc := newCleanupPacketConn(nil)
	// Release the read during teardown if Serve failed to close the connection.
	t.Cleanup(pc.releaseRead)
	s, stopped := newCleanupServer()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	done := make(chan error, 1)
	go func() { done <- s.Serve(ctx, pc) }()
	select {
	case <-pc.readEntered:
	case <-time.After(waitTimeout):
		t.Fatal("ReadFrom did not enter the blocking path before cancellation")
	}

	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("Serve after cancellation returned an error: %v", err)
		}
	case <-time.After(waitTimeout):
		t.Fatal("Serve did not return after cancellation with a pending ReadFrom")
	}
	if got := pc.closes.Load(); got != 1 {
		t.Fatalf("PacketConn closed %d times, want 1", got)
	}
	assertHelpersStopped(t, stopped)
}

func TestWaitForServeShutdownReportsServeError(t *testing.T) {
	socketErr := errors.New("socket fault")
	pc := newCleanupPacketConn(socketErr)
	s, _ := newCleanupServer()
	done := make(chan error, 1)
	go func() { done <- s.Serve(t.Context(), pc) }()

	if err := waitForServeShutdown(pc, done, 5*time.Second); !errors.Is(err, socketErr) {
		t.Fatalf("shutdown error = %v, want %v", err, socketErr)
	}
}

func TestWaitForServeShutdownClosesBlockedReadOnTimeout(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const timeout = time.Second
		pc := newCleanupPacketConn(nil)
		defer pc.releaseRead()
		s, _ := newCleanupServer()
		done := make(chan error, 1)
		// Simulate a server that keeps reading after the test is canceled.
		go func() { done <- s.Serve(context.Background(), pc) }()
		<-pc.readEntered

		start := time.Now()
		if err := waitForServeShutdown(pc, done, timeout); err == nil ||
			err.Error() != "STUN server did not stop within 1s of cancellation" {
			t.Fatalf("shutdown error = %v, want the 1s timeout", err)
		}
		if elapsed := time.Since(start); elapsed != timeout {
			t.Errorf("shutdown waited %s, want %s", elapsed, timeout)
		}
		synctest.Wait()
		select {
		case err := <-done:
			if !errors.Is(err, net.ErrClosed) {
				t.Fatalf("Serve after forced close returned %v, want %v", err, net.ErrClosed)
			}
		default:
			t.Fatal("Serve still blocked after the shutdown timeout")
		}
	})
}
