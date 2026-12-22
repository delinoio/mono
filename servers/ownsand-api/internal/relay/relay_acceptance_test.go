// SPDX-License-Identifier: FSL-1.1-ALv2

package relay

import (
	"context"
	"fmt"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/delinoio/mono/go/ownsand/datapath"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

const testAcceptanceWindow = 30 * time.Second

// takeSendResult reads the confirmation without blocking. sendMeasured
// publishes the result synchronously, so an empty channel after the send means
// the producer never confirmed it, and a blocking read would hang until the
// package watchdog (or deadlock a synctest bubble) instead of naming the cause.
// A closed channel that holds no buffered result is also a missing
// confirmation: the receive flag, not the zero value, tells them apart.
func takeSendResult(done <-chan writeResult) (writeResult, bool) {
	select {
	case r, ok := <-done:
		return r, ok
	default:
		return writeResult{}, false
	}
}

// mustTakeSendResult fails the test with a targeted message when the
// confirmation is missing right after the synchronous send.
func mustTakeSendResult(t *testing.T, done <-chan writeResult) writeResult {
	t.Helper()
	r, ok := takeSendResult(done)
	if !ok {
		t.Fatal("send returned without publishing a write confirmation")
	}
	return r
}

func TestTakeSendResult(t *testing.T) {
	t.Parallel()
	done := make(chan writeResult, 1)
	if _, ok := takeSendResult(done); ok {
		t.Fatal("missing confirmation reported as present")
	}
	want := writeResult{completedAt: time.Unix(1, 0)}
	done <- want
	got, ok := takeSendResult(done)
	if !ok || !got.completedAt.Equal(want.completedAt) {
		t.Fatalf("present confirmation = %v, %v; want %v, true", got, ok, want)
	}
	if _, ok := takeSendResult(done); ok {
		t.Fatal("confirmation was not consumed")
	}
	t.Run("closed without a result", func(t *testing.T) {
		t.Parallel()
		done := make(chan writeResult, 1)
		close(done)
		if got, ok := takeSendResult(done); ok {
			t.Fatalf("closed empty channel reported a confirmation: %v", got)
		}
	})
	t.Run("result buffered before close", func(t *testing.T) {
		t.Parallel()
		done := make(chan writeResult, 1)
		want := writeResult{completedAt: time.Unix(1, 0)}
		done <- want
		close(done)
		got, ok := takeSendResult(done)
		if !ok || !got.completedAt.Equal(want.completedAt) {
			t.Fatalf("buffered confirmation = %v, %v; want %v, true", got, ok, want)
		}
		if got, ok := takeSendResult(done); ok {
			t.Fatalf("consumed closed channel reported a confirmation: %v", got)
		}
	})
}

func writeAcceptanceRequest(t *testing.T, s *Stream, send func(*ownsandv1.DataFrame) error) <-chan writeResult {
	t.Helper()
	f := datapath.MustNewFrame(s.ID, s.SandboxID, &ownsandv1.ExecRequest{})
	w := &confirmedWrite{stream: s, acceptance: testAcceptanceWindow, done: make(chan writeResult, 1)}
	s.conn.writeWaiters.Store(f, w)
	defer s.conn.writeWaiters.Delete(f)
	if err := s.conn.sendMeasured(outFrame{frame: f}, send); err != nil {
		t.Fatal(err)
	}
	return w.done
}

func TestAcceptanceDeadlineStartsAtSendCompletion(t *testing.T) {
	clock := newStepClock()
	s := openStream(t, NewConnWithClock(context.Background(), "device", 1, testLimits, clock))
	written := writeAcceptanceRequest(t, s, func(*ownsandv1.DataFrame) error {
		clock.advance(time.Minute)
		if s.AcceptanceExpired() {
			t.Fatal("acceptance expired before the send completed")
		}
		return nil
	})
	clock.advance(testAcceptanceWindow - time.Nanosecond)
	if s.AcceptanceExpired() {
		t.Fatal("acceptance expired before the deadline")
	}
	clock.advance(time.Nanosecond)
	if err := mustTakeSendResult(t, written).requestError(time.Time{}); err != nil {
		t.Fatal(err)
	}
	if !s.AcceptanceExpired() {
		t.Fatal("reading the send result at the deadline kept the window open")
	}
}

// gatedReceiptClock holds the reader after it samples the receipt but before
// it can size the frame and update the stream.
type gatedReceiptClock struct {
	*stepClock
	armed       atomic.Bool
	observed    chan struct{}
	release     chan struct{}
	releaseOnce sync.Once
}

// receiptObservationWait bounds the wait for the fixture's wall read. It is
// local to the fixture, so a missing read fails with a diagnostic at once and
// not when the package watchdog fires. The gated tests run in a synctest
// bubble, where this wait is fake time.
const receiptObservationWait = 5 * time.Second

// open releases the reader held in Now. It is safe to call more than once, so
// a test body and its cleanup can both call it.
func (c *gatedReceiptClock) open() { c.releaseOnce.Do(func() { close(c.release) }) }

// awaitObserved waits for the reader to enter the gated wall read. If the
// read does not happen within within, it reports a diagnostic with Fatalf and
// returns false.
func (c *gatedReceiptClock) awaitObserved(t fatalfer, within time.Duration) bool {
	t.Helper()
	timer := time.NewTimer(within)
	defer timer.Stop()
	select {
	case <-c.observed:
		return true
	case <-timer.C:
		t.Fatalf("the reader did not read the wall clock within %v; the gated receipt was never observed", within)
		return false
	}
}

// stopGatedConn is the cleanup of a test that gates the reader. It opens the
// gate first: a reader that is still held in Now cannot finish otherwise, so
// closing the connection and joining Run would wait for it indefinitely.
func stopGatedConn(c *Conn, clock *gatedReceiptClock, done *runResult) {
	clock.open()
	c.Close(ErrConnClosed)
	<-done.result
}

func (c *gatedReceiptClock) Now() time.Time {
	wall := c.stepClock.Now()
	if c.armed.Swap(false) {
		close(c.observed)
		<-c.release
	}
	return wall
}

// outputFrameWithEncodedSize builds a stdout frame whose encoded size is
// exactly want bytes. The raw payload size differs from the encoded size by
// the frame and event overhead, so the helper adjusts the payload until
// datapath.EncodedSize matches and fails the test if it cannot.
func outputFrameWithEncodedSize(t *testing.T, s *Stream, want int) *ownsandv1.DataFrame {
	t.Helper()
	payload := want
	for range 4 {
		f := datapath.MustNewFrame(s.ID, s.SandboxID, &ownsandv1.ExecEvent{
			Event: &ownsandv1.ExecEvent_Stdout{Stdout: &ownsandv1.ExecOutput{Data: make([]byte, payload)}},
		})
		got := datapath.EncodedSize(f)
		if got == want {
			return f
		}
		payload += want - got
	}
	t.Fatalf("cannot build a frame with encoded size %d", want)
	return nil
}

// fatalfer is the part of testing.TB that requireQueuedNotice needs. A fake
// implementation lets a control test observe the failure without failing.
type fatalfer interface {
	Helper()
	Fatalf(format string, args ...any)
}

// requireQueuedNotice observes the frame that dispatch already queued on s.
// It reads with an already-canceled context: Stream.Next returns a queued frame
// before it consults the context, and returns the context error when the queue
// is empty. A missing notice therefore fails locally instead of blocking until
// the package timeout. It reads once and reports that read: the read error when
// Next fails, or the kind of the frame at the head of the queue when it is not
// the expected notice. A different head frame is consumed, but the frames
// behind it stay queued.
func requireQueuedNotice(t fatalfer, s *Stream, want *ownsandv1.DataFrame) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	got, err := s.Next(ctx, nil)
	if err != nil {
		t.Fatalf("Next returned error %v, want the queued acceptance notice (no frame was queued)", err)
		return
	}
	if got != want {
		t.Fatalf("Next returned a %v frame at the head of the queue, want the queued acceptance notice (a %v frame)",
			datapath.PayloadKind(got), datapath.PayloadKind(want))
	}
}

type recordingFatalfer struct {
	messages []string
}

func (*recordingFatalfer) Helper() {}

func (r *recordingFatalfer) Fatalf(format string, args ...any) {
	r.messages = append(r.messages, fmt.Sprintf(format, args...))
}

func TestAcceptanceDeadlineMissingNoticeFailsLocally(t *testing.T) {
	t.Parallel()
	c := NewConnWithClock(context.Background(), "device", 1, testLimits, newStepClock())
	s := openStream(t, c)
	rec := &recordingFatalfer{}
	requireQueuedNotice(rec, s, acceptedFrame(s))
	if len(rec.messages) != 1 || !strings.Contains(rec.messages[0], "context canceled") {
		t.Fatalf("diagnostics = %q, want one missing-notice diagnostic naming the read error", rec.messages)
	}
}

func TestRequireQueuedNoticeReportsHeadFrame(t *testing.T) {
	t.Parallel()
	c := NewConnWithClock(context.Background(), "device", 1, testLimits, newStepClock())
	s := openStream(t, c)
	notice := acceptedFrame(s)
	output := datapath.MustNewFrame(s.ID, s.SandboxID, &ownsandv1.ExecEvent{
		Event: &ownsandv1.ExecEvent_Stdout{Stdout: &ownsandv1.ExecOutput{Data: []byte("out")}},
	})
	if err := c.dispatch(output); err != nil {
		t.Fatal(err)
	}
	if err := c.dispatch(notice); err != nil {
		t.Fatal(err)
	}
	rec := &recordingFatalfer{}
	requireQueuedNotice(rec, s, notice)
	want := datapath.PayloadKind(output).String()
	if len(rec.messages) != 1 || !strings.Contains(rec.messages[0], want) {
		t.Fatalf("diagnostics = %q, want one diagnostic naming the %s head frame", rec.messages, want)
	}
	// The helper read once, so the notice behind the unexpected frame is
	// still queued.
	requireQueuedNotice(t, s, notice)
}

func TestRequireQueuedNoticeAcceptsExactNotice(t *testing.T) {
	t.Parallel()
	c := NewConnWithClock(context.Background(), "device", 1, testLimits, newStepClock())
	s := openStream(t, c)
	notice := acceptedFrame(s)
	output := datapath.MustNewFrame(s.ID, s.SandboxID, &ownsandv1.ExecEvent{
		Event: &ownsandv1.ExecEvent_Stdout{Stdout: &ownsandv1.ExecOutput{Data: []byte("out")}},
	})
	for _, f := range []*ownsandv1.DataFrame{notice, output} {
		if err := c.dispatch(f); err != nil {
			t.Fatal(err)
		}
	}
	rec := &recordingFatalfer{}
	requireQueuedNotice(rec, s, notice)
	if len(rec.messages) != 0 {
		t.Fatalf("exact notice reported %q", rec.messages)
	}
	got, err := s.Next(context.Background(), nil)
	if err != nil || got != output {
		t.Fatalf("Next after the notice = %v, %v, want the stdout frame", got, err)
	}
}

func TestAcceptanceDeadlineUsesReceiptOrder(t *testing.T) {
	window := testAcceptanceWindow
	for _, tc := range []struct {
		name      string
		noticeAt  time.Duration
		firstSize int
		// firstEncoded, when set, sizes the first frame by its encoded size.
		firstEncoded int
		firstAt      time.Duration
		laterAt      time.Duration
		expired      bool
	}{
		{name: "immediately before deadline", noticeAt: window - time.Nanosecond},
		{name: "at deadline", noticeAt: window, expired: true},
		{name: "after deadline", noticeAt: window + time.Nanosecond, expired: true},
		{name: "extended by active stream", firstSize: LargeFrameBytes, firstAt: 20 * time.Second, noticeAt: 40 * time.Second, laterAt: 55 * time.Second},
		{name: "encoded size one byte below threshold does not extend", firstEncoded: LargeFrameBytes - 1, firstAt: 20 * time.Second, noticeAt: 40 * time.Second, expired: true},
		{name: "encoded size at threshold extends", firstEncoded: LargeFrameBytes, firstAt: 20 * time.Second, noticeAt: 40 * time.Second, laterAt: 55 * time.Second},
		{name: "small frame does not extend", firstSize: 1024, firstAt: 20 * time.Second, noticeAt: 40 * time.Second, expired: true},
		{name: "large frame cannot reopen expired admission", firstSize: LargeFrameBytes, firstAt: window, noticeAt: window + time.Nanosecond, expired: true},
		{name: "later large frame cannot rescue late notice", noticeAt: window, laterAt: window + time.Nanosecond, expired: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			clock := newStepClock()
			c := NewConnWithClock(ctx, "device", 1, testLimits, clock)
			s := openStream(t, c)
			filler := openStream(t, c)
			receive := func(at time.Duration, f *ownsandv1.DataFrame) {
				clock.advance(at - clock.Elapsed())
				if err := c.dispatch(f); err != nil {
					t.Fatal(err)
				}
			}
			output := func(size int) *ownsandv1.DataFrame {
				return datapath.MustNewFrame(filler.ID, filler.SandboxID, &ownsandv1.ExecEvent{
					Event: &ownsandv1.ExecEvent_Stdout{Stdout: &ownsandv1.ExecOutput{Data: make([]byte, size)}},
				})
			}
			writeAcceptanceRequest(t, s, func(*ownsandv1.DataFrame) error { return nil })
			if tc.firstSize > 0 {
				receive(tc.firstAt, output(tc.firstSize))
			}
			if tc.firstEncoded > 0 {
				f := outputFrameWithEncodedSize(t, filler, tc.firstEncoded)
				if got := datapath.EncodedSize(f); got != tc.firstEncoded {
					t.Fatalf("EncodedSize = %d, want %d", got, tc.firstEncoded)
				}
				receive(tc.firstAt, f)
			}
			notice := acceptedFrame(s)
			receive(tc.noticeAt, notice)
			if tc.laterAt > 0 {
				receive(tc.laterAt, output(LargeFrameBytes))
			}
			clock.advance(time.Minute)
			requireQueuedNotice(t, s, notice)
			if got := s.AcceptanceExpired(); got != tc.expired {
				t.Errorf("AcceptanceExpired = %v, want %v", got, tc.expired)
			}
		})
	}
}

func TestAcceptanceDeadlineWhileReceiptBookkeepingWaits(t *testing.T) {
	t.Parallel()
	window := testAcceptanceWindow
	for _, tc := range []struct {
		name      string
		receiveAt time.Duration
		large     bool
		terminal  bool
		expired   bool
	}{
		{name: "notice before deadline", receiveAt: window - time.Nanosecond},
		{name: "terminal before deadline", receiveAt: window - time.Nanosecond, terminal: true},
		{name: "notice at deadline", receiveAt: window, expired: true},
		{name: "notice after deadline", receiveAt: window + time.Nanosecond, expired: true},
		{name: "large frame extends from receipt", receiveAt: 20 * time.Second, large: true},
		{name: "late large frame cannot extend", receiveAt: window + time.Nanosecond, large: true, expired: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				clock := &gatedReceiptClock{
					stepClock: newStepClock(),
					observed:  make(chan struct{}),
					release:   make(chan struct{}),
				}
				limits := testLimits
				limits.Keepalive = time.Minute
				limits.IdleTimeout = 2 * time.Minute
				c := NewConnWithClock(t.Context(), "device", 1, limits, clock)
				s := openStream(t, c)
				f := acceptedFrame(s)
				if tc.terminal {
					f = datapath.MustNewFrame(s.ID, s.SandboxID, &ownsandv1.SessionEnd{})
				}
				if tc.large {
					other := openStream(t, c)
					f = datapath.MustNewFrame(other.ID, other.SandboxID, &ownsandv1.ExecEvent{
						Event: &ownsandv1.ExecEvent_Stdout{Stdout: &ownsandv1.ExecOutput{Data: make([]byte, LargeFrameBytes)}},
					})
				}
				writeAcceptanceRequest(t, s, func(*ownsandv1.DataFrame) error { return nil })
				in := make(chan *ownsandv1.DataFrame, 1)
				done := runConn(c, func() (*ownsandv1.DataFrame, error) {
					select {
					case f := <-in:
						return f, nil
					case <-c.Done():
						return nil, c.Err()
					}
				}, func(*ownsandv1.DataFrame) error { return nil })
				defer stopGatedConn(c, clock, done)
				clock.advance(tc.receiveAt)
				wantWall := clock.stepClock.Now()
				clock.armed.Store(true)
				in <- f
				if !clock.awaitObserved(t, receiptObservationWait) {
					return
				}
				clock.advance(31*time.Second - clock.Elapsed())
				if got := s.AcceptanceExpired(); got != tc.expired {
					t.Errorf("pending receipt: AcceptanceExpired = %t, want %t", got, tc.expired)
				}
				clock.open()
				synctest.Wait()
				if got := s.AcceptanceExpired(); got != tc.expired {
					t.Errorf("processed receipt: AcceptanceExpired = %t, want %t", got, tc.expired)
				}
				if tc.large {
					if got := c.LastLargeReceive(); !got.Equal(wantWall) {
						t.Errorf("LastLargeReceive = %v, want receipt wall time %v", got, wantWall)
					}
					if !tc.expired {
						clock.advance(tc.receiveAt + window - clock.Elapsed())
						if !s.AcceptanceExpired() {
							t.Error("the extended window remained open at receipt plus window")
						}
					}
				}
			})
		})
	}
}

// TestAcceptanceReceiptSampledBeforeBookkeepingLock holds Conn.mu, the lock
// of the receipt bookkeeping and of stream and writer state, while the reader
// decodes a frame. The reader must sample the receipt time and publish the
// receipt before it waits for the lock, so time that passes during the wait
// does not change which side of the deadline the receipt is on. The existing
// gated fixture pauses the reader after the sample and so cannot see a wait
// before it.
func TestAcceptanceReceiptSampledBeforeBookkeepingLock(t *testing.T) {
	t.Parallel()
	window := testAcceptanceWindow
	for _, tc := range []struct {
		name      string
		receiveAt time.Duration
		terminal  bool
		// large sends a large frame of another stream instead of a reply.
		// The stream closes while the reader waits, and a reply at
		// replyAt follows after the bookkeeping.
		large   bool
		replyAt time.Duration
		expired bool
	}{
		{name: "notice before deadline", receiveAt: window - time.Nanosecond},
		{name: "terminal before deadline", receiveAt: window - time.Nanosecond, terminal: true},
		{name: "notice at deadline", receiveAt: window, expired: true},
		{name: "notice after deadline", receiveAt: window + time.Nanosecond, expired: true},
		{name: "large frame before deadline extends after source close", receiveAt: 20 * time.Second, large: true, replyAt: 45 * time.Second},
		{name: "large frame at deadline cannot extend", receiveAt: window, large: true, replyAt: 45 * time.Second, expired: true},
		{name: "large frame after deadline cannot extend", receiveAt: window + time.Nanosecond, large: true, replyAt: 45 * time.Second, expired: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// A reader that waits for Conn.mu is blocked outside fake time,
			// which then stops, so the wait for the sample needs a real timer
			// that lives outside the bubble.
			giveUp := time.After(5 * time.Second)
			synctest.Test(t, func(t *testing.T) {
				clock := &gatedReceiptClock{
					stepClock: newStepClock(),
					observed:  make(chan struct{}),
					release:   make(chan struct{}),
				}
				limits := testLimits
				limits.Keepalive = time.Minute
				limits.IdleTimeout = 2 * time.Minute
				c := NewConnWithClock(t.Context(), "device", 1, limits, clock)
				s := openStream(t, c)
				source := s
				f := acceptedFrame(s)
				if tc.terminal {
					f = datapath.MustNewFrame(s.ID, s.SandboxID, &ownsandv1.SessionEnd{})
				}
				if tc.large {
					source = openStream(t, c)
					f = datapath.MustNewFrame(source.ID, source.SandboxID, &ownsandv1.ExecEvent{
						Event: &ownsandv1.ExecEvent_Stdout{Stdout: &ownsandv1.ExecOutput{Data: make([]byte, LargeFrameBytes)}},
					})
				}
				writeAcceptanceRequest(t, s, func(*ownsandv1.DataFrame) error { return nil })
				// A failed assertion must not leave the held reader behind.
				defer clock.open()

				clock.advance(tc.receiveAt)
				wantWall := clock.stepClock.Now()
				// Stage the contention: another goroutine holds Conn.mu while
				// the frame is decoded.
				c.mu.Lock()
				unlocked := false
				unlock := func() {
					if !unlocked {
						unlocked = true
						c.mu.Unlock()
					}
				}
				defer unlock()
				clock.armed.Store(true)
				dispatched := make(chan error, 1)
				go func() { dispatched <- c.dispatch(f) }()
				// The fixture signals at the wall read, which follows the
				// receipt sample. A reader that waits for Conn.mu before the
				// sample never gets there.
				select {
				case <-clock.observed:
				case <-giveUp:
					t.Fatal("the reader did not sample the receipt while Conn.mu was held; it waited for the lock first")
				}
				c.receiptMu.Lock()
				pending, receiptAt, idleAt := c.pendingReceipt, c.receiptElapsed, time.Duration(c.lastRecv.Load())
				c.receiptMu.Unlock()
				if wantPending := f.GetStreamId() != 0; pending != wantPending || receiptAt != tc.receiveAt || idleAt != tc.receiveAt {
					t.Errorf("published receipt = pending %t at %v, lastRecv %v; want pending %t at %v with the same lastRecv",
						pending, receiptAt, idleAt, wantPending, tc.receiveAt)
				}
				if tc.large {
					// The source stream closes while the reader waits. Its
					// frame arrived while the stream was open.
					go source.Close(false)
					// Close marks the stream closed, then waits for Conn.mu.
					// A goroutine that waits for a mutex does not let fake
					// time advance, so yield instead of sleeping.
					for !source.isClosed() {
						runtime.Gosched()
					}
				}
				clock.open()
				// The wait for Conn.mu crosses the deadline.
				clock.advance(window + time.Second - clock.Elapsed())
				unlock()
				if err := <-dispatched; err != nil {
					t.Fatal(err)
				}
				synctest.Wait()
				if tc.large {
					if got := c.LastLargeReceive(); !got.Equal(wantWall) {
						t.Errorf("LastLargeReceive = %v, want receipt wall time %v", got, wantWall)
					}
					clock.advance(tc.replyAt - clock.Elapsed())
					notice := acceptedFrame(s)
					if err := c.dispatch(notice); err != nil {
						t.Fatal(err)
					}
					clock.advance(time.Minute)
					requireQueuedNotice(t, s, notice)
				} else {
					clock.advance(time.Minute)
				}
				if got := s.AcceptanceExpired(); got != tc.expired {
					t.Errorf("AcceptanceExpired = %t, want %t", got, tc.expired)
				}
			})
		})
	}
}

// TestAcceptanceReceiptBeforeWindowStartKeepsDeadline stages the reader
// sampling a large receipt, the writer then opening the window of a later
// request, and the reader applying the old receipt under Conn.mu.
func TestAcceptanceReceiptBeforeWindowStartKeepsDeadline(t *testing.T) {
	t.Parallel()
	window := testAcceptanceWindow
	for _, tc := range []struct {
		name      string
		receiptAt time.Duration
		// wantDeadline is the expected deadline after the receipt is applied.
		wantDeadline time.Duration
	}{
		{name: "receipt before window start does not shorten it", receiptAt: 10 * time.Second, wantDeadline: 40*time.Second + window},
		{name: "receipt during active window extends it", receiptAt: 50 * time.Second, wantDeadline: 50*time.Second + window},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			clock := newStepClock()
			c := NewConnWithClock(context.Background(), "device", 1, testLimits, clock)
			s := openStream(t, c)
			filler := openStream(t, c)
			clock.advance(40 * time.Second)
			// The window of the later request starts at 40s.
			writeAcceptanceRequest(t, s, func(*ownsandv1.DataFrame) error { return nil })
			large := datapath.MustNewFrame(filler.ID, filler.SandboxID, &ownsandv1.ExecEvent{
				Event: &ownsandv1.ExecEvent_Stdout{Stdout: &ownsandv1.ExecOutput{Data: make([]byte, LargeFrameBytes)}},
			})
			if tc.receiptAt > 40*time.Second {
				clock.advance(tc.receiptAt - clock.Elapsed())
			}
			c.recordStreamReceipt(large, datapath.EncodedSize(large), tc.receiptAt, 0, true)
			c.mu.Lock()
			got := s.acceptance.deadline
			c.mu.Unlock()
			if got != tc.wantDeadline {
				t.Fatalf("deadline = %v, want %v", got, tc.wantDeadline)
			}
			// An acceptance inside the original window is on time.
			notice := acceptedFrame(s)
			c.recordStreamReceipt(notice, datapath.EncodedSize(notice), 40*time.Second+window-time.Nanosecond, 0, true)
			clock.advance(time.Minute)
			if s.AcceptanceExpired() {
				t.Fatal("an acceptance inside the window was judged expired")
			}
		})
	}
}

// TestAcceptanceLargeFrameExtensionSurvivesSourceClose covers a source stream
// that closes between the receipt timestamp and the receipt bookkeeping. The
// frame arrived while the stream was open, so it still extends the windows of
// the other streams. A frame that arrives after the close changes nothing.
func TestAcceptanceLargeFrameExtensionSurvivesSourceClose(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name          string
		closeBeforeRx bool
		expired       bool
	}{
		{name: "closed after receipt", expired: false},
		{name: "closed before receipt", closeBeforeRx: true, expired: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				clock := &gatedReceiptClock{
					stepClock: newStepClock(),
					observed:  make(chan struct{}),
					release:   make(chan struct{}),
				}
				limits := testLimits
				limits.Keepalive = time.Minute
				limits.IdleTimeout = 2 * time.Minute
				c := NewConnWithClock(t.Context(), "device", 1, limits, clock)
				waiting := openStream(t, c)
				source := openStream(t, c)
				large := datapath.MustNewFrame(source.ID, source.SandboxID, &ownsandv1.ExecEvent{
					Event: &ownsandv1.ExecEvent_Stdout{Stdout: &ownsandv1.ExecOutput{Data: make([]byte, LargeFrameBytes)}},
				})
				writeAcceptanceRequest(t, waiting, func(*ownsandv1.DataFrame) error { return nil })
				// A failed assertion must not leave the held reader behind.
				defer clock.open()
				clock.advance(20 * time.Second)
				wantWall := clock.stepClock.Now()
				if tc.closeBeforeRx {
					source.Close(false)
				} else {
					clock.armed.Store(true)
				}
				dispatched := make(chan error, 1)
				go func() { dispatched <- c.dispatch(large) }()
				if !tc.closeBeforeRx {
					if !clock.awaitObserved(t, receiptObservationWait) {
						return
					}
					// The reader sampled the receipt; close the stream before
					// it runs the stream bookkeeping.
					source.Close(false)
					clock.open()
				}
				if err := <-dispatched; err != nil {
					t.Fatal(err)
				}
				// 45s is after the original 30s deadline and before the
				// extended 50s deadline.
				clock.advance(45*time.Second - clock.Elapsed())
				notice := acceptedFrame(waiting)
				if err := c.dispatch(notice); err != nil {
					t.Fatal(err)
				}
				clock.advance(time.Minute)
				requireQueuedNotice(t, waiting, notice)
				if got := waiting.AcceptanceExpired(); got != tc.expired {
					t.Errorf("AcceptanceExpired = %t, want %t", got, tc.expired)
				}
				gotWall := c.LastLargeReceive()
				if tc.closeBeforeRx == !gotWall.IsZero() || (!tc.closeBeforeRx && !gotWall.Equal(wantWall)) {
					t.Errorf("LastLargeReceive = %v (closeBeforeRx=%t, want receipt wall time %v when open)", gotWall, tc.closeBeforeRx, wantWall)
				}
			})
		})
	}
}

// TestGatedReceiptClockMissingObservationFailsLocally is the missing-signal
// control: when the reader never reads the wall clock, awaitObserved reports a
// diagnostic after the fixture-local deadline, in fake time, and not after the
// package timeout.
func TestGatedReceiptClockMissingObservationFailsLocally(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		clock := &gatedReceiptClock{
			stepClock: newStepClock(),
			observed:  make(chan struct{}),
			release:   make(chan struct{}),
		}
		rec := &recordingFatalfer{}
		start := time.Now()
		if clock.awaitObserved(rec, receiptObservationWait) {
			t.Fatal("awaitObserved reported an observation that never happened")
		}
		if got := time.Since(start); got != receiptObservationWait {
			t.Errorf("the missing observation was reported after %v, want %v", got, receiptObservationWait)
		}
		if len(rec.messages) != 1 || !strings.Contains(rec.messages[0], "never observed") {
			t.Errorf("diagnostics = %q, want one missing-observation diagnostic", rec.messages)
		}

		// A present observation is reported at once.
		clock.armed.Store(true)
		go clock.Now()
		if !clock.awaitObserved(rec, receiptObservationWait) {
			t.Error("awaitObserved missed an observation")
		}
		clock.open()
		clock.open() // The gate opens at most once.
	})
}

// TestGatedReceiptCleanupReleasesHeldReader covers a test that fails while
// the reader is held in the gated wall read. The cleanup opens the gate and
// joins Run, so no worker outlives the test; without the release the join
// never completes and the bubble ends in a deadlock.
func TestGatedReceiptCleanupReleasesHeldReader(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		clock := &gatedReceiptClock{
			stepClock: newStepClock(),
			observed:  make(chan struct{}),
			release:   make(chan struct{}),
		}
		limits := testLimits
		limits.Keepalive = time.Minute
		limits.IdleTimeout = 2 * time.Minute
		c := NewConnWithClock(t.Context(), "device", 1, limits, clock)
		s := openStream(t, c)
		in := make(chan *ownsandv1.DataFrame, 1)
		done := runConn(c, func() (*ownsandv1.DataFrame, error) {
			select {
			case f := <-in:
				return f, nil
			case <-c.Done():
				return nil, c.Err()
			}
		}, func(*ownsandv1.DataFrame) error { return nil })
		clock.armed.Store(true)
		in <- acceptedFrame(s)
		if !clock.awaitObserved(t, receiptObservationWait) {
			return
		}
		// The assertion of a real test would fail here. The cleanup must
		// release the held reader and join the worker.
		stopGatedConn(c, clock, done)
	})
}

// lockedCompletionFixture runs one confirmed send whose bookkeeping waits for
// Conn.mu, which the test holds. The send itself completes on the controlled
// clock at completedAt, and the fixture returns once the writer published the
// result. The test must call release to let the bookkeeping continue.
type lockedCompletionFixture struct {
	clock       *stepClock
	conn        *Conn
	stream      *Stream
	waiter      *confirmedWrite
	completedAt time.Duration
	writerDone  chan error
	release     func()
}

func startLockedCompletion(t *testing.T, completedAt time.Duration) *lockedCompletionFixture {
	t.Helper()
	clock := newStepClock()
	c := NewConnWithClock(context.Background(), "device", 1, testLimits, clock)
	s := openStream(t, c)
	clock.advance(completedAt)
	f := datapath.MustNewFrame(s.ID, s.SandboxID, &ownsandv1.ExecRequest{})
	w := &confirmedWrite{stream: s, acceptance: testAcceptanceWindow, done: make(chan writeResult, 1)}
	c.writeWaiters.Store(f, w)
	t.Cleanup(func() { c.writeWaiters.Delete(f) })

	c.mu.Lock()
	release := sync.OnceFunc(c.mu.Unlock)
	t.Cleanup(release)
	fixture := &lockedCompletionFixture{
		clock: clock, conn: c, stream: s, waiter: w, completedAt: completedAt,
		writerDone: make(chan error, 1), release: release,
	}
	go func() {
		fixture.writerDone <- c.sendMeasured(outFrame{frame: f}, func(*ownsandv1.DataFrame) error { return nil })
	}()
	// The result must be visible while the writer still waits for Conn.mu.
	deadline := time.Now().Add(confirmTimeout)
	for len(w.done) == 0 {
		if time.Now().After(deadline) {
			t.Fatal("the writer did not publish the send result while Conn.mu was held")
		}
		time.Sleep(time.Millisecond)
	}
	return fixture
}

func (f *lockedCompletionFixture) awaitWriter(t *testing.T) {
	t.Helper()
	select {
	case err := <-f.writerDone:
		if err != nil {
			t.Fatalf("transport send = %v, want success", err)
		}
	case <-time.After(confirmTimeout):
		t.Fatal("the writer did not finish after Conn.mu was released")
	}
}

func TestAcceptanceStartsAtCompletionNotAtLockAcquisition(t *testing.T) {
	t.Parallel()
	const completedAt = 5 * time.Second
	const lockDelay = 20 * time.Second
	f := startLockedCompletion(t, completedAt)
	if p := f.stream.pendingAcceptance.Load(); p == nil || p.start != completedAt || p.window != testAcceptanceWindow {
		t.Fatalf("recorded acceptance start = %+v, want window %v at %v", p, testAcceptanceWindow, completedAt)
	}
	// The writer waits for the lock while time passes.
	f.clock.advance(lockDelay)
	f.release()
	f.awaitWriter(t)

	f.conn.mu.Lock()
	acc := f.stream.acceptance
	f.conn.mu.Unlock()
	if acc.start != completedAt || acc.deadline != completedAt+testAcceptanceWindow {
		t.Fatalf("acceptance start/deadline = %v/%v, want %v/%v (the later lock acquisition was %v)",
			acc.start, acc.deadline, completedAt, completedAt+testAcceptanceWindow, completedAt+lockDelay)
	}
	f.clock.advance(testAcceptanceWindow - lockDelay - time.Nanosecond)
	if f.stream.AcceptanceExpired() {
		t.Fatal("acceptance expired before the deadline that follows the completion")
	}
	f.clock.advance(time.Nanosecond)
	if !f.stream.AcceptanceExpired() {
		t.Fatal("acceptance stayed open past the deadline that follows the completion")
	}
}

// A receipt that the reader judges after the writer published the result but
// before the writer opened the window sees the window that starts at the
// completion. A reply at the deadline is late; it must not resolve admission
// against an unset window.
//
// The writer stops at the Conn checkpoint between those two steps, so the order
// does not depend on the scheduler. The test observes the order from the stream
// state before it judges the receipt: while the writer is held, the recorded
// window start is still pending and no window is open. The control releases the
// writer first, and the same observation then reports the opposite order.
func TestReceiptBetweenPublicationAndBeginSeesTheWindow(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name        string
		writerFirst bool
	}{
		{name: "receipt before the writer opens the window"},
		{name: "control: writer opens the window first", writerFirst: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			const completedAt = 5 * time.Second
			const deadline = completedAt + testAcceptanceWindow
			clock := newStepClock()
			c := NewConnWithClock(context.Background(), "device", 1, testLimits, clock)
			s := openStream(t, c)
			clock.advance(completedAt)
			f := datapath.MustNewFrame(s.ID, s.SandboxID, &ownsandv1.ExecRequest{})
			w := &confirmedWrite{stream: s, acceptance: testAcceptanceWindow, done: make(chan writeResult, 1)}
			c.writeWaiters.Store(f, w)
			defer c.writeWaiters.Delete(f)

			held := make(chan struct{})
			resume := make(chan struct{})
			release := sync.OnceFunc(func() { close(resume) })
			c.beforeAcceptanceBegin = func() {
				close(held)
				<-resume
			}
			var sendErr error
			writerDone := make(chan struct{})
			go func() {
				defer close(writerDone)
				sendErr = c.sendMeasured(outFrame{frame: f}, func(*ownsandv1.DataFrame) error { return nil })
			}()
			awaitWriter := func() {
				t.Helper()
				select {
				case <-writerDone:
				case <-time.After(confirmTimeout):
					t.Fatal("the writer did not finish after the checkpoint was released")
				}
			}
			// A failed assertion must not leave the held writer behind.
			defer func() {
				release()
				awaitWriter()
			}()
			select {
			case <-held:
			case <-time.After(confirmTimeout):
				t.Fatal("the writer did not reach the checkpoint before it opened the window")
			}
			// The writer published the result before it reached the checkpoint.
			if err := mustTakeSendResult(t, w.done).requestError(time.Time{}); err != nil {
				t.Fatal(err)
			}
			if tc.writerFirst {
				release()
				awaitWriter()
			}

			// observe reads the window state without applying a pending start.
			observe := func() (pending *acceptanceStart, window streamAcceptance) {
				c.mu.Lock()
				defer c.mu.Unlock()
				return s.pendingAcceptance.Load(), s.acceptance
			}
			opened := streamAcceptance{window: testAcceptanceWindow, start: completedAt, deadline: deadline}
			pending, window := observe()
			if tc.writerFirst {
				if pending != nil || window != opened {
					t.Fatalf("after the writer: pending = %+v, window = %+v, want no pending start and window %+v", pending, window, opened)
				}
			} else if pending == nil || pending.start != completedAt || window != (streamAcceptance{}) {
				t.Fatalf("before the receipt: pending = %+v, window = %+v, want a pending start at %v and no open window", pending, window, completedAt)
			}

			clock.advance(testAcceptanceWindow)
			c.recordStreamReceipt(acceptedFrame(s), 1, deadline, 0, true)
			// The receipt judged the recorded window, and it is late.
			if pending, window = observe(); pending != nil || window != opened {
				t.Fatalf("after the receipt: pending = %+v, window = %+v, want no pending start and unresolved window %+v", pending, window, opened)
			}

			release()
			awaitWriter()
			if sendErr != nil {
				t.Fatalf("transport send = %v, want success", sendErr)
			}
			if _, window = observe(); window != opened {
				t.Fatalf("after the writer finished: window = %+v, want %+v", window, opened)
			}
			if !s.AcceptanceExpired() {
				t.Fatal("acceptance did not expire for the missing timely notice")
			}
		})
	}
}
