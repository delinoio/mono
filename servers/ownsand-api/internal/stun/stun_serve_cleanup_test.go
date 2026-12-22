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

	pionstun "github.com/pion/stun/v3"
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

// statsGate holds the stats logger at its exit hook until the test releases
// it, so a test can observe whether Serve joins the helper.
type statsGate struct {
	entered     chan struct{}
	enteredOnce sync.Once
	release     chan struct{}
	releaseOnce sync.Once
	finished    chan struct{}
}

func newStatsGate() *statsGate {
	return &statsGate{
		entered:  make(chan struct{}),
		release:  make(chan struct{}),
		finished: make(chan struct{}),
	}
}

// hook is installed as Server.statsStopped. It reports that the stats logger
// reached its exit, blocks until open, and then reports that it finished.
func (g *statsGate) hook() {
	g.enteredOnce.Do(func() { close(g.entered) })
	<-g.release
	close(g.finished)
}

func (g *statsGate) open() { g.releaseOnce.Do(func() { close(g.release) }) }

// newCleanupServer returns a server without a stats exit hook.
func newCleanupServer() *Server {
	return New(slog.New(slog.NewJSONHandler(io.Discard, nil)), 2048, 8192)
}

// newGatedCleanupServer returns a server whose stats logger blocks at its exit
// until the returned gate opens. Teardown opens the gate, so a failed test does
// not leak the helper goroutine.
func newGatedCleanupServer(t *testing.T) (*Server, *statsGate) {
	t.Helper()
	s := newCleanupServer()
	gate := newStatsGate()
	s.statsStopped = gate.hook
	t.Cleanup(gate.open)
	return s, gate
}

// assertServeJoinsStatsHelper waits until the stats logger is held at its exit,
// checks that Serve stays pending while it is held, then opens the gate and
// returns Serve's result. A Serve that does not join the helper returns while
// the gate is closed and fails here.
func assertServeJoinsStatsHelper(t *testing.T, gate *statsGate, done <-chan error) error {
	t.Helper()
	const (
		waitTimeout = 5 * time.Second
		pendingWait = 100 * time.Millisecond
	)
	select {
	case <-gate.entered:
	case err := <-done:
		t.Fatalf("Serve returned (%v) before the stats logger reached its exit", err)
	case <-time.After(waitTimeout):
		t.Fatal("stats logger did not reach its exit hook")
	}
	// Bounded negative check: the helper cannot finish while it is held.
	select {
	case err := <-done:
		t.Fatalf("Serve returned (%v) while the stats logger was still running", err)
	case <-time.After(pendingWait):
	}
	gate.open()
	select {
	case err := <-done:
		select {
		case <-gate.finished:
		default:
			t.Fatal("stats logger did not finish before Serve returned")
		}
		return err
	case <-time.After(waitTimeout):
		t.Fatal("Serve did not return after the stats logger was released")
		return nil
	}
}

func TestServeReadErrorReleasesResources(t *testing.T) {
	sentinel := errors.New("socket fault")
	pc := newCleanupPacketConn(sentinel)
	s, gate := newGatedCleanupServer(t)
	// The parent context stays active: only the read error ends Serve.
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	// Run Serve in a goroutine so a regression that blocks it fails within the
	// fixture deadline instead of hanging until the package timeout. The deadline
	// path cancels the parent context so the fake resources are released.
	done := make(chan error, 1)
	go func() { done <- s.Serve(ctx, pc) }()
	t.Cleanup(func() {
		cancel()
		pc.releaseRead()
	})
	err := assertServeJoinsStatsHelper(t, gate, done)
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
	if ctx.Err() != nil {
		t.Fatal("Serve must not cancel the parent context")
	}
}

func TestServeCancelReleasesBlockedRead(t *testing.T) {
	const waitTimeout = 5 * time.Second
	pc := newCleanupPacketConn(nil)
	// Release the read during teardown if Serve failed to close the connection.
	t.Cleanup(pc.releaseRead)
	s, gate := newGatedCleanupServer(t)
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
	if err := assertServeJoinsStatsHelper(t, gate, done); err != nil {
		t.Fatalf("Serve after cancellation returned an error: %v", err)
	}
	if got := pc.closes.Load(); got != 1 {
		t.Fatalf("PacketConn closed %d times, want 1", got)
	}
}

func TestWaitForServeShutdownReportsServeError(t *testing.T) {
	socketErr := errors.New("socket fault")
	pc := newCleanupPacketConn(socketErr)
	s := newCleanupServer()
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
		s := newCleanupServer()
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

// failingReadConn fails its blocked ReadFrom with readErr once fail closes.
type failingReadConn struct {
	*cleanupPacketConn
	readErr error
	fail    chan struct{}
}

func (c *failingReadConn) ReadFrom(b []byte) (int, net.Addr, error) {
	select {
	case <-c.fail:
		return 0, nil, c.readErr
	case <-c.closed:
		return 0, nil, net.ErrClosed
	}
}

// blockingHandler blocks every record until release closes and remembers the
// messages that it has finished handling.
type blockingHandler struct {
	entered chan struct{}
	release chan struct{}
	once    sync.Once

	mu      sync.Mutex
	handled []string
}

func (h *blockingHandler) Enabled(context.Context, slog.Level) bool { return true }
func (h *blockingHandler) Handle(_ context.Context, r slog.Record) error {
	h.once.Do(func() { close(h.entered) })
	<-h.release
	h.mu.Lock()
	h.handled = append(h.handled, r.Message)
	h.mu.Unlock()
	return nil
}

func (h *blockingHandler) handledMessages() []string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]string(nil), h.handled...)
}
func (h *blockingHandler) WithAttrs([]slog.Attr) slog.Handler { return h }
func (h *blockingHandler) WithGroup(string) slog.Handler      { return h }

func TestServeReadErrorReturnsWhileStatsSinkBlocks(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		sentinel := errors.New("socket fault")
		pc := &failingReadConn{
			cleanupPacketConn: newCleanupPacketConn(nil),
			readErr:           sentinel,
			fail:              make(chan struct{}),
		}
		h := newBlockingHandler()
		release := sync.OnceFunc(func() { close(h.release) })
		defer release()
		s := New(slog.New(h), 2048, 8192)
		s.statsJoinTimeout = time.Second
		s.requests.Add(1)
		done := make(chan error, 1)
		go func() { done <- s.Serve(context.Background(), pc) }()

		// A stats sample begins and the log sink stalls inside it.
		<-h.entered
		start := time.Now()
		close(pc.fail)
		err := <-done
		if !errors.Is(err, sentinel) {
			t.Fatalf("Serve returned %v, want read error %v", err, sentinel)
		}
		if elapsed := time.Since(start); elapsed != time.Second {
			t.Errorf("Serve waited %s for the stalled stats logger, want the 1s bound", elapsed)
		}
		if got := pc.closes.Load(); got != 1 {
			t.Fatalf("PacketConn closed %d times, want 1", got)
		}
		// Releasing the sink lets the abandoned stats logger exit; synctest
		// fails the bubble if it leaks.
		release()
		synctest.Wait()
	})
}

func newBlockingHandler() *blockingHandler {
	return &blockingHandler{entered: make(chan struct{}), release: make(chan struct{})}
}

func enqueueBindingRequests(pc *fakePacketConn, count int) {
	for i := range count {
		src := &net.UDPAddr{IP: net.IPv4(192, 0, 2, byte(i+1)), Port: 4000}
		pc.enqueue(pionstun.MustBuild(pionstun.TransactionID, pionstun.BindingRequest).Raw, src)
	}
}

// A debug sink that blocks inside the send-failure record must not stop the
// receive loop from answering the next request, must keep the failed-send
// count, and must not keep Serve from closing the socket and returning within
// the join bound once its context ends.
func TestServeAnswersNextRequestWhileSendErrorSinkBlocks(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		pc := newFakePacketConn()
		pc.failWrites = 1
		h := newBlockingHandler()
		release := sync.OnceFunc(func() { close(h.release) })
		defer release()
		s := New(slog.New(h), 2048, 8192)
		s.statsJoinTimeout = time.Second
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		done := make(chan error, 1)
		go func() { done <- s.Serve(ctx, pc) }()

		// The first response fails to send and its debug record stalls.
		enqueueBindingRequests(pc, 2)
		<-h.entered
		synctest.Wait()
		if got := pc.writtenTo(); len(got) != 1 || got[0].String() != "192.0.2.2:4000" {
			t.Fatalf("responses written to %v while the sink blocks, want only 192.0.2.2:4000", got)
		}
		if req, resp, _ := s.Stats(); req != 2 || resp != 1 || s.sendFailed.Load() != 1 {
			t.Fatalf("requests %d, responses %d, send failed %d; want 2, 1, 1", req, resp, s.sendFailed.Load())
		}

		start := time.Now()
		cancel()
		if err := <-done; err != nil {
			t.Fatalf("Serve returned %v, want nil after cancellation", err)
		}
		if elapsed := time.Since(start); elapsed != time.Second {
			t.Errorf("Serve waited %s for the stalled sink, want the 1s bound", elapsed)
		}
		select {
		case <-pc.closed:
		default:
			t.Error("Serve returned without closing the PacketConn")
		}
		// The abandoned logger exits without a record once the sink resumes.
		release()
		synctest.Wait()
		if got := h.handledMessages(); len(got) != 1 {
			t.Errorf("sink handled %v after release, want only the record that was in flight", got)
		}
	})
}

// While the sink is stalled, only the in-flight record and a bounded queue of
// records wait for it; further send-failure records are dropped, and every
// failure still counts.
func TestServeBoundsSendFailureLoggingWhileSinkBlocks(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const failures = 10
		pc := newFakePacketConn()
		pc.failWrites = failures
		h := newBlockingHandler()
		release := sync.OnceFunc(func() { close(h.release) })
		defer release()
		s := New(slog.New(h), 1<<20, 1<<20)
		s.sendFailQueueSize = 2
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		done := make(chan error, 1)
		go func() { done <- s.Serve(ctx, pc) }()

		// The first failure's record stalls inside the sink, then the
		// remaining failures and one request that is answered follow.
		enqueueBindingRequests(pc, 1)
		<-h.entered
		for i := 1; i <= failures; i++ {
			src := &net.UDPAddr{IP: net.IPv4(192, 0, 2, byte(i+1)), Port: 4000}
			pc.enqueue(pionstun.MustBuild(pionstun.TransactionID, pionstun.BindingRequest).Raw, src)
		}
		synctest.Wait()
		if got := pc.writtenTo(); len(got) != 1 {
			t.Fatalf("%d responses written while the sink blocks, want 1", len(got))
		}
		if got := s.sendFailed.Load(); got != failures {
			t.Fatalf("send failed count %d, want %d", got, failures)
		}

		release()
		synctest.Wait()
		// One record in flight plus a queue of two.
		got := h.handledMessages()
		if len(got) != 3 {
			t.Fatalf("sink handled %d records, want 3 (1 in flight + queue of 2): %v", len(got), got)
		}
		for _, msg := range got {
			if msg != "stun_send_failed" {
				t.Errorf("sink handled %q, want stun_send_failed", msg)
			}
		}
		cancel()
		if err := <-done; err != nil {
			t.Fatalf("Serve returned %v, want nil after cancellation", err)
		}
	})
}

// With a working sink, a failed send still logs its debug record.
func TestServeLogsSendFailureDebugRecord(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		pc := newFakePacketConn()
		pc.failWrites = 1
		h := newBlockingHandler()
		close(h.release)
		s := New(slog.New(h), 2048, 8192)
		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan error, 1)
		go func() { done <- s.Serve(ctx, pc) }()

		enqueueBindingRequests(pc, 1)
		synctest.Wait()
		if got := h.handledMessages(); len(got) != 1 || got[0] != "stun_send_failed" {
			t.Fatalf("logged %v, want one stun_send_failed record", got)
		}
		cancel()
		if err := <-done; err != nil {
			t.Fatalf("Serve returned %v, want nil after cancellation", err)
		}
	})
}
