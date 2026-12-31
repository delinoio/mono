// SPDX-License-Identifier: FSL-1.1-ALv2

package relay

import (
	"context"
	"errors"
	"slices"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/delinoio/mono/go/ownsand/datapath"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

const confirmTimeout = 2 * time.Second

type confirmedSendFixture struct {
	stream         *Stream
	conn           *Conn
	entered        chan struct{}
	writeCompleted chan struct{}
	returned       chan struct{}
	releaseWriter  func()
	result         error // Read only after returned is closed.
}

func startConfirmedSend(t *testing.T, ctx context.Context, writeErr error) *confirmedSendFixture {
	t.Helper()
	limits := testLimits
	// Keep the idle timer and keepalives outside the fixture's deadlines.
	limits.Keepalive = time.Minute
	limits.IdleTimeout = time.Minute
	c := NewConn(context.Background(), "device", 1, limits)
	gate := make(chan struct{})
	fixture := &confirmedSendFixture{
		conn:           c,
		entered:        make(chan struct{}),
		writeCompleted: make(chan struct{}),
		returned:       make(chan struct{}),
		releaseWriter:  sync.OnceFunc(func() { close(gate) }),
	}

	var runDone *runResult
	t.Cleanup(func() {
		c.Close(ErrConnClosed)
		fixture.releaseWriter()
		if runDone == nil {
			return
		}
		select {
		case <-fixture.returned:
		case <-time.After(confirmTimeout):
			t.Error("SendConfirmed did not stop during teardown")
		}
		waitRun(t, runDone, confirmTimeout)
	})

	openCtx, cancelOpen := context.WithTimeout(t.Context(), confirmTimeout)
	defer cancelOpen()
	s, err := c.Open(openCtx, "grant", "sandbox")
	if err != nil {
		t.Fatalf("open stream for SendConfirmed: %v", err)
	}
	frame := datapath.MustNewFrame(0, "", &ownsandv1.RelayKeepalive{})
	runDone = runConn(c, blockingRecv(c), func(f *ownsandv1.DataFrame) error {
		if f != frame {
			return nil
		}
		close(fixture.entered)
		<-gate
		close(fixture.writeCompleted)
		return writeErr
	})
	fixture.stream = s
	go func() {
		defer close(fixture.returned)
		fixture.result = s.SendConfirmed(ctx, frame, nil, 0)
	}()
	return fixture
}

func awaitConfirmSignal(t *testing.T, signal <-chan struct{}, stage string) {
	t.Helper()
	select {
	case <-signal:
	case <-time.After(confirmTimeout):
		t.Fatalf("timed out waiting for %s", stage)
	}
}

func (f *confirmedSendFixture) requirePending(t *testing.T) {
	t.Helper()
	awaitConfirmSignal(t, f.entered, "matching transport write entry")
	// Let the sender reach its wait or return while the writer is still gated.
	synctest.Wait()
	select {
	case <-f.returned:
		t.Fatalf("SendConfirmed returned %v while the matching transport write was blocked", f.result)
	default:
	}
}

func (f *confirmedSendFixture) requireResult(t *testing.T, want error) {
	t.Helper()
	awaitConfirmSignal(t, f.returned, "SendConfirmed result")
	if !errors.Is(f.result, want) {
		t.Fatalf("SendConfirmed = %v, want %v", f.result, want)
	}
}

func TestSendConfirmedReturnsAfterTheSend(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		f := startConfirmedSend(t, t.Context(), nil)
		f.requirePending(t)
		f.releaseWriter()
		awaitConfirmSignal(t, f.writeCompleted, "matching transport write completion")
		f.requireResult(t, nil)

		n := 0
		f.conn.writeWaiters.Range(func(_, _ any) bool {
			n++
			return true
		})
		if n != 0 {
			t.Fatalf("%d write waiters left after SendConfirmed returned", n)
		}
	})
}

func TestSendConfirmedEndsWithTheContext(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		f := startConfirmedSend(t, ctx, nil)
		f.requirePending(t)
		cancel()
		f.requireResult(t, context.Canceled)
	})
}

func TestSendConfirmedFailsWhenTheConnectionCloses(t *testing.T) {
	t.Parallel()
	t.Run("close while blocked", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			f := startConfirmedSend(t, t.Context(), nil)
			f.requirePending(t)
			f.conn.Close(errors.New("closed by the test"))
			f.requireResult(t, ErrConnClosed)
		})
	})
	t.Run("send fails", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			f := startConfirmedSend(t, t.Context(), errors.New("write failed"))
			f.requirePending(t)
			f.releaseWriter()
			awaitConfirmSignal(t, f.writeCompleted, "matching transport write completion")
			f.requireResult(t, ErrConnClosed)
		})
	})
}

func TestSendConfirmedReturnsWhileAccountingIsBlocked(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		deadline := time.Now().Add(time.Second)
		ctx, cancel := context.WithDeadline(t.Context(), deadline)
		defer cancel()
		c := NewConn(t.Context(), "device", 1, testLimits)
		s := openStream(t, c)
		frame := datapath.MustNewFrame(s.ID, s.SandboxID, &ownsandv1.ExecRequest{})
		w := &confirmedWrite{stream: s, deadline: deadline, acceptance: testAcceptanceWindow, done: make(chan writeResult, 1)}
		c.writeWaiters.Store(frame, w)
		waitResult := make(chan error, 1)
		go func() { waitResult <- w.wait(ctx) }()
		synctest.Wait()

		gate := make(chan struct{})
		release := sync.OnceFunc(func() { close(gate) })
		defer release()
		accountingStarted := make(chan struct{})
		accounted := make(chan []WireWrite, 1)
		wireWrites := []WireWrite{{Bytes: 5, At: time.Now()}, {Bytes: 23, At: time.Now()}}
		c.SetWireWriteMeter(func(send func() error, onWritten func([]WireWrite)) error {
			err := send()
			onWritten(wireWrites)
			return err
		})
		writerDone := make(chan error, 1)
		go func() {
			writerDone <- c.sendMeasured(outFrame{frame: frame, onWritten: func(writes []WireWrite) {
				close(accountingStarted)
				<-gate
				accounted <- writes
			}}, func(*ownsandv1.DataFrame) error { return nil })
		}()

		awaitConfirmSignal(t, accountingStarted, "accounting")
		// The waiter must return because the transport write completed, not
		// because the deadline passed: check it before the context expires. The
		// fake clock only advances when every goroutine of the bubble is blocked,
		// and the blocked accounting callback keeps the writer from finishing.
		synctest.Wait()
		if err := ctx.Err(); err != nil {
			t.Fatalf("context ended with %v before the waiter result was checked", err)
		}
		select {
		case err := <-waitResult:
			if err != nil {
				t.Fatalf("SendConfirmed wait = %v, want success while accounting is blocked", err)
			}
		default:
			t.Fatal("SendConfirmed wait did not return after the transport write while accounting is blocked")
		}
		if s.AcceptanceExpired() || s.acceptance.window != testAcceptanceWindow {
			t.Fatal("the acceptance window did not start when the transport completed")
		}
		release()
		if got := <-accounted; !slices.Equal(got, wireWrites) {
			t.Errorf("accounted writes = %v, want %v", got, wireWrites)
		}
		if err := <-writerDone; err != nil {
			t.Errorf("transport send = %v, want success", err)
		}
	})
}

func TestSendConfirmedUsesTransportCompletionForTheDeadline(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name   string
		offset time.Duration
		want   error
	}{
		{name: "before", offset: -time.Nanosecond},
		{name: "at", want: context.DeadlineExceeded},
		{name: "after", offset: time.Nanosecond, want: context.DeadlineExceeded},
	} {
		t.Run(tt.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				deadline := time.Now().Add(time.Second)
				ctx, cancel := context.WithDeadline(t.Context(), deadline)
				defer cancel()
				c := NewConn(t.Context(), "device", 1, testLimits)
				s := openStream(t, c)
				frame := datapath.MustNewFrame(s.ID, s.SandboxID, &ownsandv1.ExecRequest{})
				w := &confirmedWrite{
					stream: s, deadline: deadline, acceptance: testAcceptanceWindow,
					done: make(chan writeResult, 1),
				}
				c.writeWaiters.Store(frame, w)
				// Read the confirmation after both the send and expiry.
				of := outFrame{frame: frame, onWritten: func([]WireWrite) {
					time.Sleep(time.Until(deadline.Add(2 * time.Nanosecond)))
				}}
				if err := c.sendMeasured(of, func(*ownsandv1.DataFrame) error {
					time.Sleep(time.Until(deadline.Add(tt.offset)))
					return nil
				}); err != nil {
					t.Fatalf("transport send = %v, want success", err)
				}
				if !errors.Is(ctx.Err(), context.DeadlineExceeded) {
					t.Fatalf("context error = %v, want expiry before reading the confirmation", ctx.Err())
				}
				result := mustTakeSendResult(t, w.done)
				if want := deadline.Add(tt.offset); !result.completedAt.Equal(want) {
					t.Fatalf("transport completion = %v, want %v", result.completedAt, want)
				}
				if (s.acceptance.window > 0) != (tt.want == nil) {
					t.Errorf("acceptance window = %v, forwarding result should be %v", s.acceptance.window, tt.want)
				}
				// First check a ready result on its own, then with expiry also
				// ready. Either select path must give the same result.
				w.done <- result
				if err := w.wait(t.Context()); !errors.Is(err, tt.want) {
					t.Errorf("wait with a ready confirmation = %v, want %v", err, tt.want)
				}
				for range 32 {
					w.done <- result
					if err := w.wait(ctx); !errors.Is(err, tt.want) {
						t.Fatalf("wait with confirmation and expiry ready = %v, want %v", err, tt.want)
					}
				}
			})
		})
	}
}

// A stream that closes while the frame waits for the writer ends the wait with
// ErrStreamClosed, without the context deadline and without closing the
// connection.
func TestSendConfirmedEndsWhenTheStreamCloses(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithTimeout(t.Context(), time.Hour)
		defer cancel()
		f := startConfirmedSend(t, ctx, nil)
		f.requirePending(t)
		f.stream.Close(false)
		f.requireResult(t, ErrStreamClosed)
		if err := ctx.Err(); err != nil {
			t.Fatalf("context ended with %v, want it live", err)
		}
		if err := f.conn.ctx.Err(); err != nil {
			t.Fatalf("connection closed with %v, want it live", err)
		}
	})
}

// The caller's context takes precedence over a stream close that is ready at
// the same time.
func TestSendConfirmedContextTakesPrecedenceOverStreamClose(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		f := startConfirmedSend(t, ctx, nil)
		f.requirePending(t)
		cancel()
		f.stream.Close(false)
		f.requireResult(t, context.Canceled)
	})
}

// The stream close is the only ready case when the wait wakes: the caller
// context cancels from inside its Err method, which the wait calls only after
// the select. The cancellation observed by that later check takes precedence
// over ErrStreamClosed.
func TestConfirmedWriteContextCanceledAfterStreamCloseWake(t *testing.T) {
	t.Parallel()
	conn := NewConn(t.Context(), "device", 1, testLimits)
	s := openStream(t, conn)
	w := &confirmedWrite{stream: s, deadline: time.Now().Add(time.Hour), acceptance: testAcceptanceWindow, done: make(chan writeResult, 1)}
	s.Close(false)
	select {
	case <-s.closedCh:
	default:
		t.Fatal("stream close did not wake closedCh")
	}

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	var errChecks int
	request := openCommitContext{Context: ctx, beforeErr: func() {
		errChecks++
		cancel()
	}}
	if err := w.wait(request); !errors.Is(err, context.Canceled) {
		t.Fatalf("wait after a stream close wake and caller cancellation = %v, want context.Canceled", err)
	}
	if errChecks == 0 {
		t.Fatal("wait never checked the caller context after the stream close wake")
	}
	if err := conn.ctx.Err(); err != nil {
		t.Fatalf("connection closed with %v, want it live", err)
	}
}

// expiryContext is a test-controlled context. Deadline reports a fixture
// deadline, and the context ends with context.DeadlineExceeded only when the
// test calls expire. No real timer decides when the forwarding deadline passes.
type expiryContext struct {
	context.Context
	deadline time.Time
	done     chan struct{}
	mu       sync.Mutex
	err      error
}

func newExpiryContext(parent context.Context, deadline time.Time) *expiryContext {
	return &expiryContext{Context: parent, deadline: deadline, done: make(chan struct{})}
}

func (c *expiryContext) Deadline() (time.Time, bool) { return c.deadline, true }

func (c *expiryContext) Done() <-chan struct{} { return c.done }

func (c *expiryContext) Err() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.err
}

func (c *expiryContext) expire() {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.err == nil {
		c.err = context.DeadlineExceeded
		close(c.done)
	}
}

// A confirmed send that completes before the forwarding deadline stays
// successful when the connection lock delays the acceptance bookkeeping past
// that deadline: the writer publishes the result before it takes the lock.
//
// The forwarding deadline is a fixture. The test decides when it passes, so
// scheduling delays during the setup cannot change the order of the transport
// completion and the expiry. Real time only bounds the waits of the test.
func TestSendConfirmedSucceedsWhenBookkeepingWaitsPastTheDeadline(t *testing.T) {
	t.Parallel()
	// The deadline is far in the future, so a result that the writer
	// completes during the test is always on time for the waiter.
	deadline := time.Now().Add(time.Hour)
	ctx := newExpiryContext(t.Context(), deadline)
	c := NewConn(t.Context(), "device", 1, testLimits)
	s := openStream(t, c)
	frame := datapath.MustNewFrame(s.ID, s.SandboxID, &ownsandv1.ExecRequest{})
	w := &confirmedWrite{stream: s, deadline: deadline, acceptance: testAcceptanceWindow, done: make(chan writeResult, 1)}
	c.writeWaiters.Store(frame, w)
	defer c.writeWaiters.Delete(frame)

	c.mu.Lock()
	release := sync.OnceFunc(c.mu.Unlock)
	defer release()
	gate := make(chan struct{})
	openGate := sync.OnceFunc(func() { close(gate) })
	writerDone := make(chan error, 1)
	sentAtCh := make(chan time.Time, 1)
	go func() {
		<-gate
		writerDone <- c.sendMeasured(outFrame{frame: frame}, func(*ownsandv1.DataFrame) error {
			sentAtCh <- time.Now()
			return nil
		})
	}()
	// fail ends the test as failed. It first releases the lock so that the
	// writer, which waits for c.mu after the publication, can finish before
	// the test joins it. Real time bounds every wait of the fixture.
	fail := func(format string, args ...any) {
		t.Helper()
		release()
		openGate()
		select {
		case <-writerDone:
		case <-time.After(confirmTimeout):
			t.Errorf("the writer did not return after the lock release")
		}
		t.Fatalf(format, args...)
	}
	// The writer starts late: the forwarding context stays live until the
	// test signals expiry.
	if err := ctx.Err(); err != nil {
		fail("forwarding context ended with %v before the writer started, want it live", err)
	}
	openGate()
	// The transport finished before the deadline, while the lock is held.
	publishDeadline := time.Now().Add(confirmTimeout)
	for len(w.done) == 0 {
		if !time.Now().Before(publishDeadline) {
			fail("the writer did not publish the send result while the connection lock was held")
		}
		time.Sleep(time.Millisecond)
	}
	sentAt := <-sentAtCh // The stub ran before the writer published the result.
	if !sentAt.Before(deadline) {
		fail("transport send completed at %v, want it before the forwarding deadline %v", sentAt, deadline)
	}
	if err := ctx.Err(); err != nil {
		fail("forwarding context ended with %v before the test signaled expiry, want it live", err)
	}
	// Expiry and the buffered on-time result are both observable now, and the
	// lock is still held.
	ctx.expire()
	if err := w.wait(ctx); err != nil {
		fail("SendConfirmed wait = %v, want success after an on-time send", err)
	}
	release()
	select {
	case err := <-writerDone:
		if err != nil {
			t.Fatalf("transport send = %v, want success", err)
		}
	case <-time.After(confirmTimeout):
		t.Fatal("the writer did not return after the lock release")
	}
	c.mu.Lock()
	window := s.acceptance.window
	c.mu.Unlock()
	if window != testAcceptanceWindow {
		t.Fatalf("acceptance window = %v, want %v after the bookkeeping finished", window, testAcceptanceWindow)
	}
}

// queuedConfirmFixture queues a confirmed frame behind a frame whose transport
// write is blocked, so the confirmed frame waits in the outbound queue.
type queuedConfirmFixture struct {
	conn     *Conn
	frame    *ownsandv1.DataFrame
	marker   *ownsandv1.DataFrame
	release  func()
	sentMu   sync.Mutex
	sent     []*ownsandv1.DataFrame
	markerAt chan struct{}
	written  chan []WireWrite
	returned chan struct{}
	result   error // Read only after returned is closed.
}

func startQueuedConfirmedSend(t *testing.T, ctx context.Context) *queuedConfirmFixture {
	t.Helper()
	limits := testLimits
	limits.Keepalive = time.Hour
	limits.IdleTimeout = time.Hour
	c := NewConn(context.Background(), "device", 1, limits)
	gate := make(chan struct{})
	blocker := datapath.MustNewFrame(0, "", &ownsandv1.RelayKeepalive{})
	f := &queuedConfirmFixture{
		conn:     c,
		frame:    datapath.MustNewFrame(0, "", &ownsandv1.RelayKeepalive{}),
		marker:   datapath.MustNewFrame(0, "", &ownsandv1.RelayKeepalive{}),
		release:  sync.OnceFunc(func() { close(gate) }),
		markerAt: make(chan struct{}),
		written:  make(chan []WireWrite, 1),
		returned: make(chan struct{}),
	}
	entered := make(chan struct{})
	runDone := runConn(c, blockingRecv(c), func(sent *ownsandv1.DataFrame) error {
		switch sent {
		case blocker:
			close(entered)
			<-gate
		case f.marker:
			close(f.markerAt)
		}
		f.sentMu.Lock()
		f.sent = append(f.sent, sent)
		f.sentMu.Unlock()
		return nil
	})
	t.Cleanup(func() {
		c.Close(ErrConnClosed)
		f.release()
		waitRun(t, runDone, confirmTimeout)
	})
	s, err := c.Open(t.Context(), "grant", "sandbox")
	if err != nil {
		t.Fatalf("open stream: %v", err)
	}
	if err := c.enqueue(t.Context(), blocker); err != nil {
		t.Fatalf("queue blocker: %v", err)
	}
	awaitConfirmSignal(t, entered, "blocked transport write")
	go func() {
		defer close(f.returned)
		f.result = s.SendConfirmed(ctx, f.frame, func(w []WireWrite) { f.written <- w }, testAcceptanceWindow)
	}()
	synctest.Wait()
	return f
}

// finish releases the blocked writer and waits until it has passed the frame
// that was queued behind the blocker, using a marker queued after it.
func (f *queuedConfirmFixture) finish(t *testing.T) {
	t.Helper()
	f.release()
	if err := f.conn.enqueue(t.Context(), f.marker); err != nil {
		t.Fatalf("queue marker: %v", err)
	}
	awaitConfirmSignal(t, f.markerAt, "marker transport write")
	awaitConfirmSignal(t, f.returned, "SendConfirmed result")
}

func (f *queuedConfirmFixture) wasSent() bool {
	f.sentMu.Lock()
	defer f.sentMu.Unlock()
	return slices.Contains(f.sent, f.frame)
}

// A confirmed frame whose deadline passed or whose context ended while it was
// queued is never handed to the transport, is not accounted, and leaves the
// connection healthy for the frames behind it.
func TestSendConfirmedSkipsAFrameThatExpiredInTheQueue(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name   string
		expire func(cancel context.CancelFunc)
		want   error
	}{
		{name: "deadline", expire: func(context.CancelFunc) { time.Sleep(2 * time.Second) }, want: context.DeadlineExceeded},
		{name: "cancel", expire: func(cancel context.CancelFunc) { cancel() }, want: context.Canceled},
	} {
		t.Run(tt.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				ctx, cancel := context.WithTimeout(t.Context(), time.Second)
				defer cancel()
				f := startQueuedConfirmedSend(t, ctx)
				tt.expire(cancel)
				// The caller returns with the context error while the frame is queued.
				awaitConfirmSignal(t, f.returned, "SendConfirmed result")
				f.finish(t)
				if !errors.Is(f.result, tt.want) {
					t.Fatalf("SendConfirmed = %v, want %v", f.result, tt.want)
				}
				if f.wasSent() {
					t.Error("the expired frame reached the transport")
				}
				select {
				case w := <-f.written:
					t.Errorf("onWritten ran with %v for a frame that was not sent", w)
				default:
				}
				if err := f.conn.ctx.Err(); err != nil {
					t.Errorf("connection closed with %v after skipping an expired frame", err)
				}
			})
		})
	}
}

// A frame that the writer reaches before expiry is sent and accounted as before.
func TestSendConfirmedSendsAQueuedFrameThatIsStillTimely(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
		defer cancel()
		f := startQueuedConfirmedSend(t, ctx)
		f.finish(t)
		if f.result != nil {
			t.Fatalf("SendConfirmed = %v, want success", f.result)
		}
		if !f.wasSent() {
			t.Error("the timely frame did not reach the transport")
		}
		select {
		case <-f.written:
		default:
			t.Error("onWritten did not run for the sent frame")
		}
	})
}

// sendMeasured discards an expired frame before the transport send, publishes
// the context error to the waiter and skips accounting.
func TestSendMeasuredSkipsAnExpiredFrame(t *testing.T) {
	t.Parallel()
	c := NewConn(t.Context(), "device", 1, testLimits)
	s := openStream(t, c)
	frame := datapath.MustNewFrame(s.ID, s.SandboxID, &ownsandv1.ExecRequest{})
	deadline := time.Now().Add(time.Hour)
	w := &confirmedWrite{stream: s, deadline: deadline, acceptance: testAcceptanceWindow, done: make(chan writeResult, 1)}
	c.writeWaiters.Store(frame, w)
	defer c.writeWaiters.Delete(frame)
	c.SetWireWriteMeter(func(send func() error, _ func([]WireWrite)) error {
		t.Error("the wire write meter ran for an expired frame")
		return send()
	})
	expiry := errors.New("expired")
	err := c.sendMeasured(outFrame{
		frame:     frame,
		onWritten: func([]WireWrite) { t.Error("onWritten ran for an expired frame") },
		expired:   func() error { return expiry },
	}, func(*ownsandv1.DataFrame) error {
		t.Error("the transport send ran for an expired frame")
		return nil
	})
	if !errors.Is(err, errSendSkipped) {
		t.Fatalf("sendMeasured = %v, want errSendSkipped", err)
	}
	result := mustTakeSendResult(t, w.done)
	if err := result.requestError(deadline); !errors.Is(err, expiry) {
		t.Errorf("published result = %v, want %v", err, expiry)
	}
	if s.acceptance.window != 0 {
		t.Error("an expired frame started the acceptance window")
	}
}
