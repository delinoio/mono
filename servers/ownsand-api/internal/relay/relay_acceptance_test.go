// SPDX-License-Identifier: FSL-1.1-ALv2

package relay

import (
	"context"
	"fmt"
	"strings"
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
func takeSendResult(done <-chan writeResult) (writeResult, bool) {
	select {
	case r := <-done:
		return r, true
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
	armed    atomic.Bool
	observed chan struct{}
	release  chan struct{}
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
// the package timeout.
func requireQueuedNotice(t fatalfer, s *Stream, want *ownsandv1.DataFrame) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	got, err := s.Next(ctx, nil)
	if err != nil || got != want {
		t.Fatalf("Next = %v, %v, want the queued acceptance notice (the notice was never queued)", got, err)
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
	if len(rec.messages) != 1 || !strings.Contains(rec.messages[0], "never queued") {
		t.Fatalf("diagnostics = %q, want one missing-notice diagnostic", rec.messages)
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
				defer func() {
					c.Close(ErrConnClosed)
					<-done
				}()
				clock.advance(tc.receiveAt)
				wantWall := clock.stepClock.Now()
				clock.armed.Store(true)
				in <- f
				<-clock.observed
				clock.advance(31*time.Second - clock.Elapsed())
				if got := s.AcceptanceExpired(); got != tc.expired {
					t.Errorf("pending receipt: AcceptanceExpired = %t, want %t", got, tc.expired)
				}
				close(clock.release)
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
					<-clock.observed
					// The reader sampled the receipt; close the stream before
					// it runs the stream bookkeeping.
					source.Close(false)
					close(clock.release)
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
