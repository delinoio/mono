// SPDX-License-Identifier: FSL-1.1-ALv2

package netstack

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net"
	"os"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
)

// inertLink is a guest link connection for the tests of linkWriter. Its Write
// behaves by mode: it sends, reports ENOBUFS, or stalls until its write
// deadline passes or the connection closes, like a socket whose peer does not
// read. It does not read.
type inertLink struct {
	mu       sync.Mutex
	deadline time.Time
	closed   chan struct{}
	once     sync.Once

	// stall makes Write wait for the deadline; enobufs counts the writes
	// that fail with ENOBUFS first, and a negative value means every write.
	stall   atomic.Bool
	enobufs atomic.Int64
	// full replaces syscall.ENOBUFS in those failed writes, for the error
	// that another system or connection reports.
	full error
	// partial is the byte count that a timed-out or full-buffer write
	// reports.
	partial int

	sent     atomic.Int64
	attempts atomic.Int64
	// noDeadlines makes SetWriteDeadline fail.
	noDeadlines bool
}

func newInertLink() *inertLink { return &inertLink{closed: make(chan struct{})} }

func (c *inertLink) Write(p []byte) (int, error) {
	c.attempts.Add(1)
	select {
	case <-c.closed:
		return 0, net.ErrClosed
	default:
	}
	c.mu.Lock()
	deadline := c.deadline
	c.mu.Unlock()
	if left := c.enobufs.Load(); left != 0 {
		if left > 0 {
			c.enobufs.Add(-1)
		}
		if !deadline.IsZero() && !time.Now().Before(deadline) {
			return 0, os.ErrDeadlineExceeded
		}
		if c.full != nil {
			return c.partial, c.full
		}
		return c.partial, syscall.ENOBUFS
	}
	if c.stall.Load() {
		var expired <-chan time.Time
		if !deadline.IsZero() {
			timer := time.NewTimer(time.Until(deadline))
			defer timer.Stop()
			expired = timer.C
		}
		select {
		case <-expired:
			return c.partial, os.ErrDeadlineExceeded
		case <-c.closed:
			return c.partial, net.ErrClosed
		}
	}
	c.sent.Add(1)
	return len(p), nil
}

func (c *inertLink) SetWriteDeadline(t time.Time) error {
	if c.noDeadlines {
		return errors.New("no deadlines")
	}
	c.mu.Lock()
	c.deadline = t
	c.mu.Unlock()
	return nil
}

func (c *inertLink) Close() error {
	c.once.Do(func() { close(c.closed) })
	return nil
}

func (c *inertLink) isClosed() bool {
	select {
	case <-c.closed:
		return true
	default:
		return false
	}
}

func (*inertLink) Read([]byte) (int, error)        { return 0, io.EOF }
func (*inertLink) LocalAddr() net.Addr             { return &net.UnixAddr{} }
func (*inertLink) RemoteAddr() net.Addr            { return &net.UnixAddr{} }
func (*inertLink) SetDeadline(time.Time) error     { return nil }
func (*inertLink) SetReadDeadline(time.Time) error { return nil }

func discardLogger() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

// sendFrame writes a frame as the switch does: it repeats the write after ENOBUFS.
func sendFrame(w net.Conn, frame []byte) (int, error) {
	for {
		n, err := w.Write(frame)
		if errors.Is(err, syscall.ENOBUFS) {
			continue
		}
		return n, err
	}
}

const testLinkTimeout = 100 * time.Millisecond

func TestLinkWriterPassesOrdinaryFrames(t *testing.T) {
	t.Parallel()
	for _, framing := range []Framing{FramingDatagram, FramingLengthPrefixed} {
		link := newInertLink()
		w := newLinkWriter(link, framing, testLinkTimeout, discardLogger())
		for range 3 {
			if n, err := w.Write([]byte("frame")); n != 5 || err != nil {
				t.Fatalf("framing %d: Write = %d, %v; want 5, nil", framing, n, err)
			}
		}
		if link.sent.Load() != 3 || link.isClosed() {
			t.Errorf("framing %d: sent %d frames, closed %v; want 3, false", framing, link.sent.Load(), link.isClosed())
		}
	}
}

// A stalled datagram send ends within the limit, drops the frame without an
// error, and leaves the connection usable for the next frame.
func TestLinkWriterDatagramTimeoutKeepsAttachment(t *testing.T) {
	t.Parallel()
	link := newInertLink()
	w := newLinkWriter(link, FramingDatagram, testLinkTimeout, discardLogger())
	link.stall.Store(true)
	start := time.Now()
	n, err := w.Write([]byte("frame"))
	if n != 5 || err != nil {
		t.Fatalf("stalled datagram Write = %d, %v; want the frame dropped without an error", n, err)
	}
	if elapsed := time.Since(start); elapsed < testLinkTimeout/2 || elapsed > 5*time.Second {
		t.Fatalf("stalled datagram Write took %v, want about %v", elapsed, testLinkTimeout)
	}
	if link.isClosed() {
		t.Fatal("a datagram timeout closed the attachment")
	}
	link.stall.Store(false)
	if n, err := w.Write([]byte("next")); n != 4 || err != nil || link.sent.Load() != 1 {
		t.Fatalf("Write after the timeout = %d, %v with %d frames sent; want 4, nil, 1", n, err, link.sent.Load())
	}
}

// A stalled stream send may leave a part of the frame on the stream, so it
// closes the connection and reports the timeout, which makes the switch
// disconnect and the runtime attach a new connection.
func TestLinkWriterStreamTimeoutClosesConnection(t *testing.T) {
	t.Parallel()
	for _, partial := range []int{0, 3} {
		link := newInertLink()
		link.partial = partial
		w := newLinkWriter(link, FramingLengthPrefixed, testLinkTimeout, discardLogger())
		link.stall.Store(true)
		start := time.Now()
		n, err := w.Write([]byte("frame"))
		var ne net.Error
		if !errors.As(err, &ne) || !ne.Timeout() || n != partial {
			t.Fatalf("partial %d: stalled stream Write = %d, %v; want %d and a timeout error", partial, n, err, partial)
		}
		if elapsed := time.Since(start); elapsed < testLinkTimeout/2 || elapsed > 5*time.Second {
			t.Fatalf("partial %d: stalled stream Write took %v, want about %v", partial, elapsed, testLinkTimeout)
		}
		if !link.isClosed() {
			t.Fatalf("partial %d: a stream timeout left the connection open", partial)
		}
	}
}

// ENOBUFS retries of one frame share one limit: a link that keeps reporting
// a full buffer cannot hold the writer past the limit, and a buffer that
// frees up in time sends the frame.
func TestLinkWriterBoundsENOBUFSRetries(t *testing.T) {
	t.Parallel()
	t.Run("always full, datagram", func(t *testing.T) {
		t.Parallel()
		link := newInertLink()
		link.enobufs.Store(-1)
		w := newLinkWriter(link, FramingDatagram, testLinkTimeout, discardLogger())
		start := time.Now()
		if n, err := sendFrame(w, []byte("frame")); n != 5 || err != nil {
			t.Fatalf("sendFrame = %d, %v; want the frame dropped without an error", n, err)
		}
		if elapsed := time.Since(start); elapsed < testLinkTimeout/2 || elapsed > 5*time.Second {
			t.Fatalf("retries took %v, want about %v", elapsed, testLinkTimeout)
		}
		if link.isClosed() || link.sent.Load() != 0 {
			t.Fatalf("closed %v, sent %d; want an open attachment and no frame sent", link.isClosed(), link.sent.Load())
		}
	})
	t.Run("always full, stream", func(t *testing.T) {
		t.Parallel()
		link := newInertLink()
		link.enobufs.Store(-1)
		w := newLinkWriter(link, FramingLengthPrefixed, testLinkTimeout, discardLogger())
		if _, err := sendFrame(w, []byte("frame")); !errors.Is(err, os.ErrDeadlineExceeded) {
			t.Fatalf("sendFrame error = %v, want a timeout", err)
		}
		if !link.isClosed() {
			t.Fatal("a stream timeout after retries left the connection open")
		}
	})
	t.Run("frees up", func(t *testing.T) {
		t.Parallel()
		link := newInertLink()
		link.enobufs.Store(3)
		// The frame has to be sent within its limit, so the limit is far
		// longer than a stall of a loaded runner between two retries.
		w := newLinkWriter(link, FramingLengthPrefixed, time.Minute, discardLogger())
		if n, err := sendFrame(w, []byte("frame")); n != 5 || err != nil || link.sent.Load() != 1 {
			t.Fatalf("sendFrame = %d, %v with %d frames sent; want 5, nil, 1", n, err, link.sent.Load())
		}
		if link.attempts.Load() != 4 {
			t.Fatalf("write attempts = %d, want 4", link.attempts.Load())
		}
	})
	t.Run("a new frame gets its own limit", func(t *testing.T) {
		t.Parallel()
		link := newInertLink()
		link.enobufs.Store(-1)
		w := newLinkWriter(link, FramingDatagram, testLinkTimeout, discardLogger())
		if _, err := sendFrame(w, []byte("one")); err != nil {
			t.Fatal(err)
		}
		link.enobufs.Store(0)
		if n, err := w.Write([]byte("two")); n != 3 || err != nil || link.sent.Load() != 1 {
			t.Fatalf("next frame Write = %d, %v with %d sent; want it sent on a fresh limit", n, err, link.sent.Load())
		}
	})
}

// A connection that cannot take a write deadline keeps the unbounded send.
func TestLinkWriterWithoutDeadlineSupportWritesThrough(t *testing.T) {
	t.Parallel()
	link := newInertLink()
	link.noDeadlines = true
	w := newLinkWriter(link, FramingLengthPrefixed, testLinkTimeout, discardLogger())
	if n, err := w.Write([]byte("frame")); n != 5 || err != nil || link.sent.Load() != 1 {
		t.Fatalf("Write = %d, %v with %d sent; want 5, nil, 1", n, err, link.sent.Load())
	}
}

// guestGate lets a test stop the guest end of a link from reading, as a guest
// that does not drain its tunnel. Close releases a blocked read.
type guestGate struct {
	net.Conn
	stalled atomic.Bool
	release chan struct{}
	once    sync.Once
}

func newGuestGate(conn net.Conn) *guestGate {
	return &guestGate{Conn: conn, release: make(chan struct{})}
}

func (g *guestGate) Read(p []byte) (int, error) {
	if g.stalled.Load() {
		<-g.release
		return 0, io.EOF
	}
	return g.Conn.Read(p)
}

func (g *guestGate) Close() error {
	g.once.Do(func() { close(g.release) })
	return g.Conn.Close()
}

// While the guest reads nothing, the reply of a UDP flow cannot be sent to
// the link. The send ends after the link limit, the tunnel connection ends
// for a new attachment, the flow ends at idle time plus that limit, and its
// admission slot returns. A new attachment forwards again.
func TestStalledGuestLinkReleasesUDPFlowSlot(t *testing.T) {
	t.Parallel()
	sink := udpEchoSink(t)
	rd := &routeDial{udpAddr: sink.LocalAddr().String()}
	limits := flowLimits{maxUDPFlows: 2, udpIdle: 300 * time.Millisecond, linkWrite: 300 * time.Millisecond}
	n := newTestNetwork(t, limits, nil, rd.dial)

	agentSide, guestSide := net.Pipe()
	gate := newGuestGate(guestSide)
	serveDone := make(chan error, 1)
	go func() { serveDone <- n.Serve(context.Background(), agentSide, FramingLengthPrefixed) }()
	g := newGuest(t, n.opts.Link, n.opts.GuestMAC, gate)
	warmUp(t, g)

	c := g.dialUDP(t, "203.0.113.10:9000")
	if !echoed(t, c, 2*time.Second) {
		t.Fatal("ordinary forwarding failed before the link stalled")
	}
	if got := n.limiter.inUse(TransportUDP); got != 1 {
		t.Fatalf("UDP slots in use = %d, want 1", got)
	}

	// The guest stops reading: every frame to the guest now stalls.
	gate.stalled.Store(true)
	start := time.Now()
	if _, err := c.Write([]byte("ping")); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the stalled link to end the tunnel connection", func() bool { return len(serveDone) == 1 })
	if err := <-serveDone; err == nil {
		t.Fatal("Serve returned nil after a stalled stream send, want the error that makes the runtime attach again")
	}
	waitFor(t, "the UDP slot to return", func() bool { return n.limiter.inUse(TransportUDP) == 0 })
	if elapsed := time.Since(start); elapsed > 4*time.Second {
		t.Fatalf("the stalled flow held its slot for %v, want about the idle time plus the link limit", elapsed)
	}

	// A new attachment forwards again.
	agentSide2, guestSide2 := net.Pipe()
	go n.Serve(context.Background(), agentSide2, FramingLengthPrefixed)
	g2 := newGuest(t, n.opts.Link, n.opts.GuestMAC, guestSide2)
	warmUp(t, g2)
	c2 := g2.dialUDP(t, "203.0.113.10:9000")
	if !echoed(t, c2, 2*time.Second) {
		t.Fatal("forwarding failed on the new attachment")
	}
}
