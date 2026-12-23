// SPDX-License-Identifier: FSL-1.1-ALv2

package netstack

import (
	"context"
	"errors"
	"net"
	"os"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

// hvsockWriteError returns the error that the Hyper-V socket connection of the
// Windows runtime (hcsrt) returns for a WSASend that failed with code.
func hvsockWriteError(code error) error {
	return &net.OpError{Op: "write", Net: "hvsock", Err: os.NewSyscallError("wsaio", code)}
}

// A Windows full socket buffer (WSAENOBUFS) is retried within the limit of
// the frame, as ENOBUFS is on other systems. Other write errors stay fatal.
func TestLinkWriterRetriesWindowsFullBuffer(t *testing.T) {
	t.Parallel()
	full := hvsockWriteError(windows.WSAENOBUFS)
	newLink := func(failures int64, err error) *inertLink {
		link := newInertLink()
		link.full = err
		link.enobufs.Store(failures)
		return link
	}

	t.Run("frees up", func(t *testing.T) {
		t.Parallel()
		link := newLink(3, full)
		w := newLinkWriter(link, FramingLengthPrefixed, time.Minute, discardLogger())
		if n, err := sendFrame(w, []byte("frame")); n != 5 || err != nil || link.sent.Load() != 1 {
			t.Fatalf("sendFrame = %d, %v with %d frames sent; want 5, nil, 1", n, err, link.sent.Load())
		}
		if link.attempts.Load() != 4 || link.isClosed() {
			t.Fatalf("write attempts = %d, closed %v; want 4, false", link.attempts.Load(), link.isClosed())
		}
	})
	t.Run("always full, stream", func(t *testing.T) {
		t.Parallel()
		link := newLink(-1, full)
		w := newLinkWriter(link, FramingLengthPrefixed, testLinkTimeout, discardLogger())
		start := time.Now()
		if _, err := sendFrame(w, []byte("frame")); !errors.Is(err, os.ErrDeadlineExceeded) {
			t.Fatalf("sendFrame error = %v, want a timeout", err)
		}
		if elapsed := time.Since(start); elapsed < testLinkTimeout/2 || elapsed > 5*time.Second {
			t.Fatalf("retries took %v, want about %v", elapsed, testLinkTimeout)
		}
		if !link.isClosed() {
			t.Fatal("a stream timeout after retries left the connection open")
		}
	})
	t.Run("always full, datagram", func(t *testing.T) {
		t.Parallel()
		link := newLink(-1, full)
		w := newLinkWriter(link, FramingDatagram, testLinkTimeout, discardLogger())
		if n, err := sendFrame(w, []byte("one")); n != 3 || err != nil {
			t.Fatalf("sendFrame = %d, %v; want the frame dropped without an error", n, err)
		}
		link.enobufs.Store(0)
		if n, err := w.Write([]byte("two")); n != 3 || err != nil || link.sent.Load() != 1 || link.isClosed() {
			t.Fatalf("next frame Write = %d, %v with %d sent, closed %v; want it sent", n, err, link.sent.Load(), link.isClosed())
		}
	})
	t.Run("another socket error", func(t *testing.T) {
		t.Parallel()
		reset := hvsockWriteError(windows.WSAECONNRESET)
		link := newLink(-1, reset)
		w := newLinkWriter(link, FramingLengthPrefixed, time.Minute, discardLogger())
		if _, err := sendFrame(w, []byte("frame")); !errors.Is(err, windows.WSAECONNRESET) {
			t.Fatalf("sendFrame error = %v, want WSAECONNRESET", err)
		}
		if got := link.attempts.Load(); got != 1 {
			t.Fatalf("write attempts = %d, want 1", got)
		}
	})
	// The switch would send the whole frame again, after the part that is
	// already on the stream.
	t.Run("part of a frame sent", func(t *testing.T) {
		t.Parallel()
		link := newLink(-1, full)
		link.partial = 2
		w := newLinkWriter(link, FramingLengthPrefixed, time.Minute, discardLogger())
		if n, err := sendFrame(w, []byte("frame")); n != 2 || !errors.Is(err, windows.WSAENOBUFS) {
			t.Fatalf("sendFrame = %d, %v; want 2 and WSAENOBUFS", n, err)
		}
		if got := link.attempts.Load(); got != 1 {
			t.Fatalf("write attempts = %d, want 1", got)
		}
	})
}

// hvsockFullLink fails writes with the Windows full-buffer error. failures
// counts the writes that fail; a negative value means every write.
type hvsockFullLink struct {
	net.Conn
	failures atomic.Int64
	failed   atomic.Int64
}

func (c *hvsockFullLink) Write(p []byte) (int, error) {
	if left := c.failures.Load(); left != 0 {
		if left > 0 {
			c.failures.Add(-1)
		}
		c.failed.Add(1)
		return 0, hvsockWriteError(windows.WSAENOBUFS)
	}
	return c.Conn.Write(p)
}

// The switch of gvisor-tap-vsock repeats a frame only for ENOBUFS, so the
// attachment of Serve must survive a Windows full buffer through the switch,
// and still end when the buffer stays full for the whole limit.
func TestServeRetriesWindowsFullBuffer(t *testing.T) {
	t.Parallel()
	sink := udpEchoSink(t)
	rd := &routeDial{udpAddr: sink.LocalAddr().String()}
	n := newTestNetwork(t, flowLimits{linkWrite: time.Second}, nil, rd.dial)

	agentSide, guestSide := net.Pipe()
	link := &hvsockFullLink{Conn: agentSide}
	serveDone := make(chan error, 1)
	go func() { serveDone <- n.Serve(context.Background(), link, FramingLengthPrefixed) }()
	g := newGuest(t, n.opts.Link, n.opts.GuestMAC, guestSide)
	warmUp(t, g)
	c := g.dialUDP(t, "203.0.113.10:9000")

	link.failures.Store(3)
	if !echoed(t, c, 5*time.Second) {
		t.Fatal("the reply was not delivered after the full buffer cleared")
	}
	if got := link.failed.Load(); got != 3 {
		t.Fatalf("failed writes = %d, want 3", got)
	}
	if len(serveDone) != 0 {
		t.Fatalf("the tunnel connection ended after a transient full buffer: %v", <-serveDone)
	}

	link.failures.Store(-1)
	start := time.Now()
	if _, err := c.Write([]byte("ping")); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the full link to end the tunnel connection", func() bool { return len(serveDone) == 1 })
	if err := <-serveDone; err == nil {
		t.Fatal("Serve returned nil after a full buffer for the whole limit")
	}
	if elapsed := time.Since(start); elapsed < 500*time.Millisecond {
		t.Fatalf("the tunnel connection ended after %v, want about the 1s limit", elapsed)
	}
}
