// SPDX-License-Identifier: FSL-1.1-ALv2

package netpolicy

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/netip"
	"os"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// udpShutdownBound is a failure guard, not an expectation: Close must return
// far sooner. It is below the 5-second upstream timeout, so a Close that only
// ends with that timeout fails.
const udpShutdownBound = 4 * time.Second

// startSilentUDPUpstream starts a loopback UDP resolver that reads queries and
// never replies. The returned channel is closed when the first query arrived.
func startSilentUDPUpstream(t *testing.T) (string, <-chan struct{}) {
	t.Helper()
	conn, err := net.ListenUDP("udp", net.UDPAddrFromAddrPort(netip.MustParseAddrPort("127.0.0.1:0")))
	if err != nil {
		t.Fatalf("listen udp upstream: %v", err)
	}
	received := make(chan struct{})
	done := make(chan struct{})
	go func() {
		defer close(done)
		var once sync.Once
		buf := make([]byte, 512)
		for {
			if _, _, err := conn.ReadFromUDPAddrPort(buf); err != nil {
				return
			}
			once.Do(func() { close(received) })
		}
	}()
	t.Cleanup(func() {
		conn.Close()
		<-done
	})
	return conn.LocalAddr().String(), received
}

// closeTrackedConn is a net.Conn whose reads block until it is closed.
type closeTrackedConn struct {
	closeOnce sync.Once
	closed    chan struct{}
}

func newCloseTrackedConn() *closeTrackedConn {
	return &closeTrackedConn{closed: make(chan struct{})}
}

func (c *closeTrackedConn) Read([]byte) (int, error) {
	<-c.closed
	return 0, net.ErrClosed
}

func (c *closeTrackedConn) Write(b []byte) (int, error) { return len(b), nil }

func (c *closeTrackedConn) Close() error {
	c.closeOnce.Do(func() { close(c.closed) })
	return nil
}

func (c *closeTrackedConn) LocalAddr() net.Addr              { return &net.UDPAddr{} }
func (c *closeTrackedConn) RemoteAddr() net.Addr             { return &net.UDPAddr{} }
func (c *closeTrackedConn) SetDeadline(time.Time) error      { return nil }
func (c *closeTrackedConn) SetReadDeadline(time.Time) error  { return nil }
func (c *closeTrackedConn) SetWriteDeadline(time.Time) error { return nil }

// lateCloseDelay holds the test's Close call past the 5-second upstream
// timeout of the worker. A fixture whose goroutine resumes this late sees the
// slot freed by the timeout instead of by Close.
const lateCloseDelay = dnsUDPUpstreamTimeout + 500*time.Millisecond

// recordingConn records the first read error of the upstream socket, so a test
// can tell a read that Close ended from a read that timed out.
type recordingConn struct {
	net.Conn
	mu      sync.Mutex
	readErr error
	read    bool
}

func (c *recordingConn) Read(b []byte) (int, error) {
	n, err := c.Conn.Read(b)
	c.mu.Lock()
	if !c.read {
		c.read, c.readErr = true, err
	}
	c.mu.Unlock()
	return n, err
}

func (c *recordingConn) firstReadErr() (error, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.readErr, c.read
}

// requireReadEndedByClose returns an error unless the read ended because Close
// closed the socket, and not because the read deadline passed.
func requireReadEndedByClose(err error, read bool) error {
	switch {
	case !read:
		return errors.New("upstream read never returned")
	case errors.Is(err, os.ErrDeadlineExceeded):
		return fmt.Errorf("upstream read ended by its deadline, not by Close: %w", err)
	case !errors.Is(err, net.ErrClosed):
		return fmt.Errorf("upstream read ended with %v, want net.ErrClosed from Close", err)
	}
	return nil
}

// runSilentUDPShutdown closes a forwarder whose upstream never replies, after
// closeDelay from the first upstream query. It checks that Close returns and
// frees the slot, and returns the first upstream read result.
func runSilentUDPShutdown(t *testing.T, closeDelay time.Duration) (error, bool) {
	t.Helper()
	up, received := startSilentUDPUpstream(t)
	var recorded atomic.Pointer[recordingConn]
	dial := func(ctx context.Context, network, address string) (net.Conn, error) {
		var d net.Dialer
		c, err := d.DialContext(ctx, network, address)
		if err != nil {
			return nil, err
		}
		rc := &recordingConn{Conn: c}
		recorded.Store(rc)
		return rc, nil
	}
	f := startTestDNS(t, up, slog.New(slog.NewJSONHandler(io.Discard, nil)), dnsLimits{maxUDPQueries: 1, maxTCPConns: 1, dialUDP: dial})
	startClose := registerDNSShutdown(t, f.Close, udpShutdownBound, nil)

	dnsUDPQuery(t, f, "silent")
	// The query reached the upstream, so the worker waits for a reply that
	// never comes.
	requireClosedWithin(t, "upstream query", received, 5*time.Second)
	time.Sleep(closeDelay)
	start := time.Now()
	requireClosedWithin(t, "Close", startClose(), udpShutdownBound)
	t.Logf("Close returned after %v", time.Since(start))
	if n := len(f.udpSlots); n != 0 {
		t.Fatalf("udp slots in use after Close: %d", n)
	}
	rc := recorded.Load()
	if rc == nil {
		t.Fatal("forwarder never dialed the upstream")
	}
	return rc.firstReadErr()
}

// blockedDialEnd is how a blocked dial ended.
type blockedDialEnd struct {
	err error
	// forwarderDone reports whether the forwarder context was already
	// cancelled when the dial returned.
	forwarderDone bool
}

// requireDialEndedByClose returns an error unless Close cancelling the
// forwarder context ended the dial, and not the dial's own deadline.
func requireDialEndedByClose(end blockedDialEnd) error {
	switch {
	case errors.Is(end.err, context.DeadlineExceeded):
		return fmt.Errorf("dial ended by its own deadline, not by Close: %w", end.err)
	case !errors.Is(end.err, context.Canceled):
		return fmt.Errorf("dial ended with %v, want context.Canceled from Close", end.err)
	case !end.forwarderDone:
		return errors.New("dial ended before Close cancelled the forwarder context")
	}
	return nil
}

// runBlockedUDPDial closes a forwarder whose upstream dial blocks until its
// context ends, after closeDelay from the dial start. It checks that Close
// returns and frees the slot, and returns how the dial ended.
func runBlockedUDPDial(t *testing.T, closeDelay time.Duration) blockedDialEnd {
	t.Helper()
	dialing := make(chan struct{})
	var once sync.Once
	var fwd atomic.Pointer[DNSForwarder]
	var mu sync.Mutex
	var end blockedDialEnd
	// The dial blocks until its context ends.
	dial := func(ctx context.Context, network, address string) (net.Conn, error) {
		once.Do(func() { close(dialing) })
		<-ctx.Done()
		mu.Lock()
		end = blockedDialEnd{err: ctx.Err(), forwarderDone: fwd.Load().ctx.Err() != nil}
		mu.Unlock()
		return nil, ctx.Err()
	}
	f := startTestDNS(t, "127.0.0.1:1", slog.New(slog.NewJSONHandler(io.Discard, nil)), dnsLimits{maxUDPQueries: 1, maxTCPConns: 1, dialUDP: dial})
	fwd.Store(f)
	startClose := registerDNSShutdown(t, f.Close, udpShutdownBound, nil)

	dnsUDPQuery(t, f, "blocked")
	requireClosedWithin(t, "dial start", dialing, 5*time.Second)
	time.Sleep(closeDelay)
	requireClosedWithin(t, "Close", startClose(), udpShutdownBound)
	if n := len(f.udpSlots); n != 0 {
		t.Fatalf("udp slots in use after Close: %d", n)
	}
	mu.Lock()
	defer mu.Unlock()
	return end
}

func TestDNSForwarderCloseEndsSilentUDPUpstream(t *testing.T) {
	if err := requireReadEndedByClose(runSilentUDPShutdown(t, 0)); err != nil {
		t.Fatal(err)
	}
}

func TestDNSForwarderCloseEndsBlockedUDPDial(t *testing.T) {
	if err := requireDialEndedByClose(runBlockedUDPDial(t, 0)); err != nil {
		t.Fatal(err)
	}
}

// TestDNSForwarderCloseLateResumeControl holds Close past the upstream timeout.
// The shutdown assertions of the runs (Close returns, the slot is free) still
// pass, because the timeout ended the work. The cause checks must reject it,
// which proves that they, and not those assertions, tell Close from a timeout.
func TestDNSForwarderCloseLateResumeControl(t *testing.T) {
	t.Run("silent upstream", func(t *testing.T) {
		t.Parallel()
		if err := requireReadEndedByClose(runSilentUDPShutdown(t, lateCloseDelay)); err == nil {
			t.Fatal("cause check accepted a read that its deadline ended")
		}
	})
	t.Run("blocked dial", func(t *testing.T) {
		t.Parallel()
		if err := requireDialEndedByClose(runBlockedUDPDial(t, lateCloseDelay)); err == nil {
			t.Fatal("cause check accepted a dial that its deadline ended")
		}
	})
}

func TestDNSForwarderCloseDuringUDPDialClosesSocket(t *testing.T) {
	type exitPoint int
	const (
		beforeClose exitPoint = iota
		duringClose
		afterSocketClose
	)
	for _, tc := range []struct {
		name string
		exit exitPoint
	}{
		{"cleanup before Close", beforeClose},
		{"cleanup during Close", duringClose},
		{"live socket returned after cancellation", afterSocketClose},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sock := newCloseTrackedConn()
			dialing := make(chan struct{})
			finish := make(chan struct{})
			releaseDial := sync.OnceFunc(func() { close(finish) })
			dial := func(context.Context, string, string) (net.Conn, error) {
				close(dialing)
				<-finish
				// A dial can succeed just as Close cancels its context.
				return sock, nil
			}
			f := startTestDNS(t, "127.0.0.1:1", slog.New(slog.NewJSONHandler(io.Discard, nil)), dnsLimits{maxUDPQueries: 1, maxTCPConns: 1, dialUDP: dial})
			t.Cleanup(func() {
				if n := len(f.udpSlots); n != 0 {
					t.Errorf("udp slots in use after cleanup: %d", n)
				}
			})
			startClose := registerDNSShutdown(t, f.Close, udpShutdownBound, func() {
				// Close waits for the dial. Release it even if it has yet to start.
				releaseDial()
				// Unblock the fixture read if the forwarder leaves it open.
				sock.Close()
			})

			dnsUDPQuery(t, f, "late")
			requireClosedWithin(t, "dial start", dialing, 5*time.Second)
			if tc.exit == beforeClose {
				return
			}
			done := startClose()
			// The dial returns a live socket only after Close cancels the forwarder.
			requireClosedWithin(t, "forwarder cancellation", f.ctx.Done(), 5*time.Second)
			if tc.exit == duringClose {
				return
			}
			releaseDial()
			requireClosedWithin(t, "Close", done, udpShutdownBound)
			requireClosedWithin(t, "socket close", sock.closed, 2*time.Second)
			if n := len(f.udpSlots); n != 0 {
				t.Fatalf("udp slots in use after Close: %d", n)
			}
		})
	}
}
