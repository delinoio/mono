// SPDX-License-Identifier: FSL-1.1-ALv2

package relay

import (
	"context"
	"errors"
	"fmt"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/delinoio/mono/go/ownsand/datapath"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

var testLimits = Limits{
	StreamBuffer:       datapath.MinWindowSize,
	MaxStreamsPerConn:  4,
	MaxStreamsPerGrant: 4,
	Keepalive:          30 * time.Millisecond,
	IdleTimeout:        100 * time.Millisecond,
}

// runResult carries the result of one Run call. Run's result is published
// once to result, which holds a single buffered value, and finished closes
// after that. A check that only needs to know whether Run returned waits on
// finished and so leaves the result for the test that reads it later.
type runResult struct {
	result   chan error
	finished chan struct{}
}

func newRunResult() *runResult {
	return &runResult{result: make(chan error, 1), finished: make(chan struct{})}
}

// publish stores the Run result and then closes finished, so a reader that
// sees finished closed finds the result on the channel.
func (r *runResult) publish(err error) {
	r.result <- err
	close(r.finished)
}

// runConn starts c.Run and returns its result handle.
func runConn(c *Conn, recv func() (*ownsandv1.DataFrame, error), send func(*ownsandv1.DataFrame) error) *runResult {
	r := newRunResult()
	go func() { r.publish(c.Run(recv, send)) }()
	return r
}

// blockedSend returns a send that blocks until test cleanup, like a
// stream.Send stalled on flow control.
func blockedSend(t *testing.T) (send func(*ownsandv1.DataFrame) error, entered <-chan struct{}) {
	t.Helper()
	release := make(chan struct{})
	enteredCh := make(chan struct{})
	var once sync.Once
	t.Cleanup(func() { close(release) })
	return func(*ownsandv1.DataFrame) error {
		once.Do(func() { close(enteredCh) })
		<-release
		return nil
	}, enteredCh
}

// blockingRecv returns a recv that blocks until the connection closes.
func blockingRecv(c *Conn) func() (*ownsandv1.DataFrame, error) {
	return func() (*ownsandv1.DataFrame, error) {
		<-c.Done()
		return nil, c.Err()
	}
}

// waitRun returns the Run result, which it consumes. It fails the test if Run
// does not return within the bound.
func waitRun(t *testing.T, run *runResult, within time.Duration) error {
	t.Helper()
	select {
	case err := <-run.result:
		return err
	case <-time.After(within):
		t.Fatal("Run did not return in time")
		return nil
	}
}

func TestRunClosesIdleConnectionWhileSendBlocks(t *testing.T) {
	// The clock stands still until the send is blocked and the stream is open,
	// so the idle interval starts only then.
	c, clk := newIdleTestConn(t)
	send, entered := blockedSend(t)
	done := runConn(c, blockingRecv(c), send)
	awaitSendEntry(t, entered, done)
	s := openStream(t, c)
	clk.advance(testLimits.IdleTimeout + time.Millisecond)
	if err := waitRun(t, done, time.Second); !errors.Is(err, ErrIdle) {
		t.Fatalf("Run = %v, want ErrIdle", err)
	}
	nextCtx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if _, err := s.Next(nextCtx, nil); !errors.Is(err, ErrIdle) {
		t.Fatalf("stream error = %v, want ErrIdle", err)
	}
	if c.StreamCount() != 0 {
		t.Fatalf("open streams = %d, want 0", c.StreamCount())
	}
}

func TestRunClosesSilentConnectionWithHealthySend(t *testing.T) {
	c := NewConn(context.Background(), "device", 1, testLimits)
	done := runConn(c, blockingRecv(c), func(*ownsandv1.DataFrame) error { return nil })
	if err := waitRun(t, done, time.Second); !errors.Is(err, ErrIdle) {
		t.Fatalf("Run = %v, want ErrIdle", err)
	}
}

func TestCloseKeepsFirstStreamCount(t *testing.T) {
	t.Parallel()
	c := NewConn(t.Context(), "device", 1, testLimits)
	openStream(t, c)
	openStream(t, c)
	if got := c.StreamCount(); got != 2 {
		t.Fatalf("open streams before close = %d, want 2", got)
	}

	var closers sync.WaitGroup
	start := make(chan struct{})
	for range 2 {
		closers.Go(func() {
			<-start
			c.Close(ErrIdle)
		})
	}
	close(start)
	closers.Wait()
	if got := c.CloseStreamCount(); got != 2 {
		t.Fatalf("streams detached by concurrent closes = %d, want 2", got)
	}
	if got := c.StreamCount(); got != 0 {
		t.Fatalf("open streams after close = %d, want 0", got)
	}

	c.Close(ErrIdle)
	if got := c.CloseStreamCount(); got != 2 {
		t.Fatalf("streams detached after repeated close = %d, want 2", got)
	}
}

func TestRunKeepsConnectionThatReceivesFrames(t *testing.T) {
	// The connection runs on a stepClock, which moves only when the test
	// advances it. On the system clock, a reader goroutine that a busy
	// machine did not schedule for IdleTimeout let the idle check close the
	// connection although the peer sent frames in time.
	c, clk := newIdleTestConn(t)
	if 2*testLimits.Keepalive >= testLimits.IdleTimeout {
		t.Fatal("the test needs 2*Keepalive < IdleTimeout")
	}
	firstSend := make(chan struct{})
	keepalive := make(chan struct{})
	var firstOnce, keepaliveOnce sync.Once
	send := func(f *ownsandv1.DataFrame) error {
		firstOnce.Do(func() { close(firstSend) })
		if f.GetRelayKeepalive() != nil {
			keepaliveOnce.Do(func() { close(keepalive) })
		}
		return nil
	}
	frames := make(chan *ownsandv1.DataFrame)
	recv := func() (*ownsandv1.DataFrame, error) {
		select {
		case f := <-frames:
			return f, nil
		case <-c.Done():
			return nil, c.Err()
		}
	}
	done := runConn(c, recv, send)
	// The deadline only guards against a hang: on the stepClock, nothing
	// below depends on how fast the goroutines run.
	hang := time.After(30 * time.Second)
	await := func(ch <-chan struct{}, what string) {
		t.Helper()
		select {
		case <-ch:
		case err := <-done.result:
			t.Fatalf("Run returned early: %v", err)
		case <-hang:
			t.Fatal(what)
		}
	}
	deliver := func() {
		t.Helper()
		select {
		case frames <- datapath.MustNewFrame(0, "", &ownsandv1.RelayKeepalive{}):
		case err := <-done.result:
			t.Fatalf("Run returned early: %v", err)
		case <-hang:
			t.Fatal("the reader did not take a frame")
		}
	}
	// The writer sends the supported frame kinds first, before the clock
	// moves, so a keepalive is due once the clock has moved by Keepalive.
	await(firstSend, "the writer sent nothing")
	// The reader takes the next frame only after it recorded the receipt of
	// the frame before. Each step moves the clock by Keepalive, so the time
	// since the last recorded receipt stays at most 2*Keepalive, below
	// IdleTimeout, while the clock passes IdleTimeout several times.
	deliver()
	for range 4 * int(testLimits.IdleTimeout/testLimits.Keepalive) {
		clk.advance(testLimits.Keepalive)
		deliver()
	}
	// The writer stores lastSend only after the send callback returned. A
	// writer that a busy machine did not schedule between closing firstSend
	// and that store records a later clock reading, so no keepalive is due
	// yet. Keep stepping the clock, with a received frame after each step,
	// until the keepalive comes.
	for sent := false; !sent; {
		select {
		case <-keepalive:
			sent = true
		case err := <-done.result:
			t.Fatalf("Run returned early: %v", err)
		case <-hang:
			t.Fatal("no keepalive was sent without outbound frames")
		case <-time.After(stepSettle):
			clk.advance(testLimits.Keepalive)
			deliver()
		}
	}
	// Give the idle check several ticks at the final clock reading. A
	// connection that did not record the receipts would close now.
	select {
	case err := <-done.result:
		t.Fatalf("Run returned early: %v", err)
	case <-time.After(stepSettle):
	}
	c.Close(ErrConnClosed)
	waitRun(t, done, time.Second)
}

func TestRunReturnsOnCloseWhileSendBlocks(t *testing.T) {
	for name, cause := range map[string]error{
		"replacement":    ErrReplaced,
		"channel closed": errors.New("the agent channel closed"),
		"shutdown":       context.Canceled,
	} {
		t.Run(name, func(t *testing.T) {
			// A long idle timeout keeps the idle check out of the way.
			limits := testLimits
			limits.IdleTimeout = time.Minute
			c := NewConn(context.Background(), "device", 1, limits)
			send, entered := blockedSend(t)
			t.Cleanup(func() { c.Close(ErrConnClosed) })
			done := runConn(c, blockingRecv(c), send)
			awaitSendEntry(t, entered, done)
			c.Close(cause)
			if err := waitRun(t, done, time.Second); !errors.Is(err, cause) {
				t.Fatalf("Run = %v, want %v", err, cause)
			}
		})
	}
}

func TestRunDoesNotSendAfterClose(t *testing.T) {
	c := NewConn(context.Background(), "device", 1, testLimits)
	var mu sync.Mutex
	closed := false
	late := 0
	send := func(*ownsandv1.DataFrame) error {
		mu.Lock()
		defer mu.Unlock()
		if closed {
			late++
		}
		return nil
	}
	done := runConn(c, blockingRecv(c), send)
	waitRun(t, done, time.Second)
	mu.Lock()
	closed = true
	mu.Unlock()
	time.Sleep(3 * testLimits.Keepalive)
	mu.Lock()
	defer mu.Unlock()
	if late != 0 {
		t.Fatalf("%d sends started after Run returned", late)
	}
}

func acceptedFrame(s *Stream) *ownsandv1.DataFrame {
	return datapath.MustNewFrame(s.ID, s.SandboxID, &ownsandv1.RequestAccepted{})
}

func openStream(t *testing.T, c *Conn) *Stream {
	t.Helper()
	s, err := c.Open(context.Background(), "grant", "sandbox")
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestStreamQueueBoundsFramesWithCredit(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	limits := testLimits
	limits.MaxQueuedFrames = 3
	c := NewConn(ctx, "device", 1, limits)
	slow, healthy := openStream(t, c), openStream(t, c)
	drainOut(c)
	send := func(s *Stream) *ownsandv1.DataFrame {
		t.Helper()
		f := datapath.MustNewFrame(s.ID, s.SandboxID, &ownsandv1.ExecEvent{
			Event: &ownsandv1.ExecEvent_Keepalive{Keepalive: &ownsandv1.Keepalive{}},
		})
		if err := c.dispatch(f); err != nil {
			t.Fatalf("dispatch on stream %d: %v", s.ID, err)
		}
		return f
	}
	if err := c.dispatch(acceptedFrame(slow)); err != nil {
		t.Fatal(err)
	}
	for range limits.MaxQueuedFrames {
		send(slow)
	}
	if slow.queuedFrames != 3 || len(slow.queue) != 4 {
		t.Fatalf("queue held %d credit frames and %d total frames, want 3 and 4", slow.queuedFrames, len(slow.queue))
	}
	send(slow)
	if frame, err := slow.Next(ctx, nil); frame != nil || !errors.Is(err, ErrQueueLimit) {
		t.Fatalf("Next = %v, %v, want only ErrQueueLimit", frame, err)
	}
	if slow.queuedFrames != 0 || slow.controlFrames != 0 || slow.controlBytes != 0 || len(slow.queue) != 0 {
		t.Fatal("the closed stream retained queued frames or counts")
	}
	send(slow) // A late frame must leave the closed stream unchanged.
	slow.Close(true)
	out := drainOut(c)
	if len(out) != 1 || out[0].GetStreamId() != slow.ID || out[0].GetRelayStreamClose() == nil {
		t.Fatalf("outbound frames = %v, want one close for stream %d", out, slow.ID)
	}
	want := send(healthy)
	if frame, err := healthy.Next(ctx, nil); frame != want || err != nil {
		t.Fatalf("healthy stream Next = %v, %v, want %v", frame, err, want)
	}
	if c.Err() != nil || c.StreamCount() != 1 {
		t.Fatalf("connection: error = %v, open streams = %d", c.Err(), c.StreamCount())
	}
}

func TestStreamQueueCountFollowsNext(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	limits := testLimits
	limits.MaxQueuedFrames = 2
	c := NewConn(ctx, "device", 1, limits)
	s := openStream(t, c)
	enqueue := func() {
		t.Helper()
		f := datapath.MustNewFrame(s.ID, s.SandboxID, &ownsandv1.ExecEvent{
			Event: &ownsandv1.ExecEvent_Keepalive{Keepalive: &ownsandv1.Keepalive{}},
		})
		if err := c.dispatch(f); err != nil {
			t.Fatal(err)
		}
	}
	enqueue()
	enqueue()
	for range 5 {
		f, err := s.Next(ctx, nil)
		if err != nil || f.GetExecEvent().GetKeepalive() == nil || s.queuedFrames != 1 {
			t.Fatalf("Next = %v, %v with %d frames left, want one remaining frame", f, err, s.queuedFrames)
		}
		s.Consumed(ctx, f)
		enqueue()
	}
	if s.queuedFrames != 2 || s.isClosed() {
		t.Fatalf("queue count = %d, closed = %v, want two queued frames on the open stream", s.queuedFrames, s.isClosed())
	}
}

func TestStreamQueueBoundsFramesWithoutCredit(t *testing.T) {
	limits := testLimits
	limits.MaxQueuedControlFrames = 3
	c := NewConn(context.Background(), "device", 1, limits)
	s := openStream(t, c)
	for i := 0; i < limits.MaxQueuedControlFrames; i++ {
		if err := c.dispatch(acceptedFrame(s)); err != nil {
			t.Fatalf("frame %d: %v", i, err)
		}
	}
	if err := c.dispatch(acceptedFrame(s)); !errors.Is(err, ErrControlFlood) {
		t.Fatalf("frame beyond the limit = %v, want ErrControlFlood", err)
	}
	// Dequeuing a frame frees a slot.
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	if f, err := s.Next(ctx, nil); err != nil || f.GetRequestAccepted() == nil {
		t.Fatalf("Next on stream %d = %v, %v, want a queued request-accepted frame", s.ID, f, err)
	}
	if err := c.dispatch(acceptedFrame(s)); err != nil {
		t.Fatalf("frame after a dequeue: %v", err)
	}
	// The count belongs to the stream: another stream has its own budget.
	other := openStream(t, c)
	if err := c.dispatch(acceptedFrame(other)); err != nil {
		t.Fatalf("frame on another stream: %v", err)
	}
}

func TestStreamQueueBoundsBytesWithoutCredit(t *testing.T) {
	limits := testLimits
	limits.MaxQueuedControlFrames = 100
	limits.MaxQueuedControlBytes = 1 << 10
	c := NewConn(context.Background(), "device", 1, limits)
	s := openStream(t, c)
	big := datapath.MustNewFrame(s.ID, s.SandboxID, &ownsandv1.ErrorDetail{Message: string(make([]byte, 2<<10))})
	if err := c.dispatch(big); !errors.Is(err, ErrControlFlood) {
		t.Fatalf("frame beyond the byte limit = %v, want ErrControlFlood", err)
	}
	small := datapath.MustNewFrame(s.ID, s.SandboxID, &ownsandv1.ErrorDetail{Message: string(make([]byte, 600))})
	if err := c.dispatch(small); err != nil {
		t.Fatalf("first frame within the limit: %v", err)
	}
	if err := c.dispatch(small); !errors.Is(err, ErrControlFlood) {
		t.Fatalf("second frame beyond the byte limit = %v, want ErrControlFlood", err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	if f, err := s.Next(ctx, nil); err != nil || f != small {
		t.Fatalf("Next on stream %d = %v, %v, want the queued error frame", s.ID, f, err)
	}
	if err := c.dispatch(small); err != nil {
		t.Fatalf("frame after a dequeue: %v", err)
	}
}

func TestCompliantExchangeStaysWithinDefaultLimits(t *testing.T) {
	c := NewConn(context.Background(), "device", 1, DefaultLimits())
	s := openStream(t, c)
	// Nobody dequeues: a slow handler holds the whole exchange in the queue.
	if err := c.dispatch(acceptedFrame(s)); err != nil {
		t.Fatal(err)
	}
	// Credit-bearing frames are bounded by the receive window, not by the
	// control limits.
	for i := 0; i < 1000; i++ {
		f := datapath.MustNewFrame(s.ID, s.SandboxID, &ownsandv1.ExecEvent{Event: &ownsandv1.ExecEvent_Stdout{Stdout: &ownsandv1.ExecOutput{Data: []byte("x")}}})
		if err := c.dispatch(f); err != nil {
			t.Fatalf("credit frame %d: %v", i, err)
		}
	}
	end := datapath.MustNewFrame(s.ID, s.SandboxID, &ownsandv1.SessionEnd{})
	if err := c.dispatch(end); err != nil {
		t.Fatalf("terminal frame: %v", err)
	}
	// An overflow closes only this stream and still returns nil from dispatch,
	// so reading the exchange back is the only way to see a dropped frame.
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	next := func(what string) *ownsandv1.DataFrame {
		t.Helper()
		f, err := s.Next(ctx, nil)
		if err != nil || f == nil {
			t.Fatalf("Next for %s = %v, %v, want the queued frame (the stream closed or a frame was dropped)", what, f, err)
		}
		return f
	}
	if f := next("the acceptance frame"); f.GetRequestAccepted() == nil {
		t.Fatalf("first frame = %v, want the request-accepted frame", f)
	}
	for i := 0; i < 1000; i++ {
		f := next(fmt.Sprintf("stdout frame %d", i))
		if f.GetExecEvent().GetStdout() == nil {
			t.Fatalf("frame %d = %v, want a stdout frame", i, f)
		}
	}
	if f := next("the terminal frame"); f.GetSessionEnd() == nil {
		t.Fatalf("last frame = %v, want the session end", f)
	}
	if c.Err() != nil || c.StreamCount() != 1 {
		t.Fatalf("connection: error = %v, open streams = %d, want the stream still open", c.Err(), c.StreamCount())
	}
}

// TestCompliantExchangeReadControl proves that the read-back above detects an
// overflow: the same exchange with a queue limit below its frame count loses
// the exchange to ErrQueueLimit while an unrelated stream stays open.
func TestCompliantExchangeReadControl(t *testing.T) {
	limits := DefaultLimits()
	limits.MaxQueuedFrames = 999
	c := NewConn(context.Background(), "device", 1, limits)
	s, unrelated := openStream(t, c), openStream(t, c)
	drainOut(c)
	if err := c.dispatch(acceptedFrame(s)); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 1000; i++ {
		f := datapath.MustNewFrame(s.ID, s.SandboxID, &ownsandv1.ExecEvent{Event: &ownsandv1.ExecEvent_Stdout{Stdout: &ownsandv1.ExecOutput{Data: []byte("x")}}})
		if err := c.dispatch(f); err != nil {
			t.Fatalf("credit frame %d: %v", i, err)
		}
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	if f, err := s.Next(ctx, nil); f != nil || !errors.Is(err, ErrQueueLimit) {
		t.Fatalf("Next = %v, %v, want only ErrQueueLimit", f, err)
	}
	if unrelated.isClosed() || c.Err() != nil {
		t.Fatalf("unrelated stream closed = %v, connection error = %v, want both open", unrelated.isClosed(), c.Err())
	}
}

func TestDefaultLimitsApplyToZeroValues(t *testing.T) {
	c := NewConn(context.Background(), "device", 1, Limits{StreamBuffer: datapath.MinWindowSize, MaxStreamsPerConn: 1, MaxStreamsPerGrant: 1})
	if c.limits.MaxQueuedFrames != 4096 || c.limits.MaxQueuedFrames != DefaultLimits().MaxQueuedFrames ||
		c.limits.MaxQueuedControlFrames != DefaultLimits().MaxQueuedControlFrames || c.limits.MaxQueuedControlBytes != DefaultLimits().MaxQueuedControlBytes {
		t.Fatalf("limits = %+v, want the defaults", c.limits)
	}
}

func TestRunClosesConnectionOnControlFlood(t *testing.T) {
	limits := testLimits
	limits.IdleTimeout = time.Minute
	limits.MaxQueuedControlFrames = 3
	c := NewConn(context.Background(), "device", 1, limits)
	s := openStream(t, c)
	frames := make(chan *ownsandv1.DataFrame, limits.MaxQueuedControlFrames+1)
	for i := 0; i <= limits.MaxQueuedControlFrames; i++ {
		frames <- acceptedFrame(s)
	}
	recv := func() (*ownsandv1.DataFrame, error) {
		select {
		case f := <-frames:
			return f, nil
		case <-c.Done():
			return nil, c.Err()
		}
	}
	done := runConn(c, recv, func(*ownsandv1.DataFrame) error { return nil })
	if err := waitRun(t, done, time.Second); !errors.Is(err, ErrControlFlood) {
		t.Fatalf("Run = %v, want ErrControlFlood", err)
	}
	// Queued frames drain first; the stream error follows. The queue holds at
	// most MaxQueuedControlFrames frames, so a bounded loop reaches the error.
	// The deadline only guards against a hang: Next never blocks while frames
	// are queued or the stream has failed.
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	var streamErr error
	for i := 0; i <= limits.MaxQueuedControlFrames; i++ {
		if _, streamErr = s.Next(ctx, nil); streamErr != nil {
			break
		}
	}
	if !errors.Is(streamErr, ErrControlFlood) {
		t.Fatalf("stream error is not ErrControlFlood (nil = no terminal error after the queue drained)")
	}
}

// fillOutbound fills the outbound queue so that an enqueue waits for room. It
// returns the number of filler frames.
func fillOutbound(c *Conn) int {
	n := 0
	for {
		select {
		case c.slots <- struct{}{}:
			c.out <- outFrame{frame: datapath.MustNewFrame(0, "", &ownsandv1.RelayKeepalive{})}
			n++
		default:
			return n
		}
	}
}

// takeOut dequeues the next frame like the writer does (without a send).
func takeOut(c *Conn) *ownsandv1.DataFrame {
	of := <-c.out
	c.dequeued(of)
	c.sent(of)
	return of.frame
}

// tryTakeOut is takeOut without waiting; ok is false when the queue is empty.
func tryTakeOut(c *Conn) (f *ownsandv1.DataFrame, ok bool) {
	select {
	case of := <-c.out:
		c.dequeued(of)
		c.sent(of)
		return of.frame, true
	default:
		return nil, false
	}
}

// openResult is the outcome of an Open that runs in its own goroutine.
type openResult struct {
	s   *Stream
	err error
}

func openAsync(ctx context.Context, c *Conn, grant string) <-chan openResult {
	return (*openWorkers)(nil).openAsync(ctx, c, grant)
}

// openWorkers joins the Open goroutines that one fixture starts, so cleanup
// can wait for every worker that started. The zero value is ready to use. A
// nil *openWorkers starts workers that nothing joins.
type openWorkers struct {
	wg sync.WaitGroup
}

func (w *openWorkers) openAsync(ctx context.Context, c *Conn, grant string) <-chan openResult {
	ch := make(chan openResult, 1)
	if w != nil {
		w.wg.Add(1)
	}
	go func() {
		if w != nil {
			defer w.wg.Done()
		}
		s, err := c.Open(ctx, grant, "sandbox")
		ch <- openResult{s, err}
	}()
	return ch
}

// openAsyncObserved is the joined form of the package-level openAsyncObserved.
func (w *openWorkers) openAsyncObserved(ctx context.Context, c *Conn, grant string) (<-chan openResult, <-chan struct{}) {
	probe := &doneProbeContext{Context: ctx, reached: make(chan struct{})}
	return w.openAsync(probe, c, grant), probe.reached
}

// release ends every Open that a fixture started and waits for the workers.
// It cancels the Open context, closes the connection (which also drains the
// outbound queue, so no Open waits for room) and waits up to bound for every
// worker. It returns an error when a worker does not exit within bound.
func (w *openWorkers) release(c *Conn, cancel context.CancelFunc, bound time.Duration) error {
	cancel()
	c.Close(ErrConnClosed)
	exited := make(chan struct{})
	go func() {
		w.wg.Wait()
		close(exited)
	}()
	select {
	case <-exited:
		return nil
	case <-time.After(bound):
		return fmt.Errorf("Open workers did not exit within %v after the context was canceled and the connection closed", bound)
	}
}

// cleanupOpenWorkers registers the release of w with t.Cleanup. Call it
// before the first worker starts, so every exit path (success, t.Fatal or
// timeout) cancels the Opens and joins the workers.
func cleanupOpenWorkers(t *testing.T, w *openWorkers, c *Conn, cancel context.CancelFunc) {
	t.Helper()
	t.Cleanup(func() {
		if err := w.release(c, cancel, time.Second); err != nil {
			t.Error(err)
		}
	})
}

// doneProbeContext reports the first Done call. Conn.Open evaluates ctx.Done()
// when it builds the select that waits for the open gate and calls it nowhere
// earlier, so the first call shows that the Open is about to wait at the gate.
type doneProbeContext struct {
	context.Context
	once    sync.Once
	reached chan struct{}
}

func (p *doneProbeContext) Done() <-chan struct{} {
	p.once.Do(func() { close(p.reached) })
	return p.Context.Done()
}

// openAsyncObserved is openAsync for an Open that the caller expects to wait
// at the open gate. The second result closes when the Open reaches the gate
// wait; the probe runs one step before the park, so the Open is not yet
// proven blocked, but the gate is held and it cannot pass.
func openAsyncObserved(ctx context.Context, c *Conn, grant string) (<-chan openResult, <-chan struct{}) {
	probe := &doneProbeContext{Context: ctx, reached: make(chan struct{})}
	return openAsync(probe, c, grant), probe.reached
}

// waitGateReached fails the test when the Open does not reach the open gate
// within the bound.
func waitGateReached(t *testing.T, reached <-chan struct{}) {
	t.Helper()
	select {
	case <-reached:
	case <-time.After(2 * time.Second):
		t.Fatal("the second Open did not reach the open gate in time")
	}
}

func waitOpen(t *testing.T, ch <-chan openResult, within time.Duration) openResult {
	t.Helper()
	select {
	case r := <-ch:
		return r
	case <-time.After(within):
		t.Fatal("Open did not return in time")
		return openResult{}
	}
}

func waitStreams(t *testing.T, c *Conn, want int) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for c.StreamCount() != want {
		if time.Now().After(deadline) {
			t.Fatalf("StreamCount = %d, want %d", c.StreamCount(), want)
		}
		time.Sleep(time.Millisecond)
	}
}

func perGrantCount(c *Conn, grant string) int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.perGrant[grant]
}

// TestOpenEnqueuesInStreamIDOrderWhileQueueIsFull holds the first Open in the
// outbound queue wait, starts a second Open, and then drains the queue: the
// stream open frames must leave in stream_id order. Without the open gate the
// second Open allocates stream_id 2 at once and both race for the first free
// slot.
func TestOpenEnqueuesInStreamIDOrderWhileQueueIsFull(t *testing.T) {
	c := NewConn(context.Background(), "device", 1, testLimits)
	filler := fillOutbound(c)
	// The Opens share one cancelable context. The cleanup is registered before
	// the first worker starts, so a failed staging assertion cannot leave an
	// Open blocked on the full queue or the open gate.
	ctx, cancel := context.WithCancel(context.Background())
	var workers openWorkers
	cleanupOpenWorkers(t, &workers, c, cancel)
	first := workers.openAsync(ctx, c, "grant-a")
	waitStreams(t, c, 1)
	second, reached := workers.openAsyncObserved(ctx, c, "grant-b")
	// The second Open waits for the gate and holds no stream slot or ID.
	waitGateReached(t, reached)
	if got := c.StreamCount(); got != 1 {
		t.Fatalf("StreamCount while the first Open waits = %d, want 1", got)
	}
	for i := 0; i < filler; i++ {
		takeOut(c)
	}
	a, b := waitOpen(t, first, time.Second), waitOpen(t, second, time.Second)
	if a.err != nil || b.err != nil {
		t.Fatalf("Open errors: %v, %v", a.err, b.err)
	}
	if a.s.ID != 1 || b.s.ID != 2 {
		t.Fatalf("stream IDs = %d, %d, want 1, 2", a.s.ID, b.s.ID)
	}
	for _, want := range []uint64{1, 2} {
		f, ok := tryTakeOut(c)
		if !ok {
			t.Fatalf("stream open %d is not queued", want)
		}
		if f.GetStreamId() != want || f.GetRelayStreamOpen() == nil {
			t.Fatalf("queued frame = stream %d kind %v, want stream open %d", f.GetStreamId(), datapath.PayloadKind(f), want)
		}
	}
}

// TestOpenWorkersReleaseAfterEarlyFixtureFailure checks the fixture cleanup:
// when a test stops right after the first worker starts, with the outbound
// queue full and no writer, the release ends the blocked Open and the second
// Open that waits for the gate, and joins both workers.
func TestOpenWorkersReleaseAfterEarlyFixtureFailure(t *testing.T) {
	c := NewConn(context.Background(), "device", 1, testLimits)
	fillOutbound(c)
	ctx, cancel := context.WithCancel(context.Background())
	var workers openWorkers
	// The fallback release covers a staging failure before the explicit
	// release below.
	cleanupOpenWorkers(t, &workers, c, cancel)
	first := workers.openAsync(ctx, c, "grant-a")
	waitStreams(t, c, 1)
	second, reached := workers.openAsyncObserved(ctx, c, "grant-b")
	waitGateReached(t, reached)
	// Both workers are blocked: nothing drains the queue and nothing cancels.
	select {
	case <-first:
		t.Fatal("the first Open returned before the release")
	case <-second:
		t.Fatal("the second Open returned before the release")
	default:
	}
	if err := workers.release(c, cancel, 2*time.Second); err != nil {
		t.Fatalf("release = %v, want every worker joined", err)
	}
	for name, ch := range map[string]<-chan openResult{"first": first, "second": second} {
		select {
		case r := <-ch:
			if r.err == nil {
				t.Fatalf("%s Open succeeded after the release", name)
			}
		default:
			t.Fatalf("%s Open worker exited without a result", name)
		}
	}
}

// TestOpenWorkersReleaseReportsStuckWorker checks that the release is bounded
// and reports a worker that does not exit.
func TestOpenWorkersReleaseReportsStuckWorker(t *testing.T) {
	c := NewConn(context.Background(), "device", 1, testLimits)
	_, cancel := context.WithCancel(context.Background())
	var workers openWorkers
	stuck := make(chan struct{})
	workers.wg.Add(1)
	go func() {
		defer workers.wg.Done()
		<-stuck
	}()
	t.Cleanup(func() { close(stuck) })
	start := time.Now()
	if err := workers.release(c, cancel, 50*time.Millisecond); err == nil {
		t.Fatal("release = nil, want an error for the worker that did not exit")
	}
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Fatalf("release took %v, want a bound near 50ms", elapsed)
	}
}

// TestConcurrentOpensReachTheAgentInIDOrder runs many concurrent opens
// through the writer and applies the agent's rule: it drops a stream open
// frame whose stream_id is not above the highest one it has seen. Every open
// must be accepted (the agent grants initial credit for it).
func TestConcurrentOpensReachTheAgentInIDOrder(t *testing.T) {
	const opens = 64
	limits := testLimits
	limits.MaxStreamsPerConn = opens
	limits.IdleTimeout = time.Minute
	limits.Keepalive = time.Minute
	// The connection and every Open share one cancelable context, so cleanup
	// can release a worker that is still waiting on a failed run.
	ctx, cancel := context.WithCancel(t.Context())
	c := NewConn(ctx, "device", 1, limits)
	var mu sync.Mutex
	var highest uint64
	var accepted, dropped int
	send := func(f *ownsandv1.DataFrame) error {
		if f.GetRelayStreamOpen() == nil {
			return nil
		}
		mu.Lock()
		defer mu.Unlock()
		if f.GetStreamId() <= highest {
			dropped++
			return nil
		}
		highest = f.GetStreamId()
		accepted++
		return nil
	}
	done := runConn(c, blockingRecv(c), send)
	var wg sync.WaitGroup
	workersDone := make(chan struct{})
	// Registered before the workers start, so that every exit path (success,
	// early failure or timeout) closes the connection and joins the run
	// goroutine and the workers within a local bound.
	t.Cleanup(func() {
		c.Close(ErrConnClosed)
		cancel()
		select {
		case <-done.result:
		case <-time.After(time.Second):
			t.Error("Run did not return after the connection closed")
		}
		select {
		case <-workersDone:
		case <-time.After(time.Second):
			t.Error("Open workers did not return after the connection closed")
		}
	})
	errs := make(chan error, opens)
	for i := 0; i < opens; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			_, err := c.Open(ctx, "grant-"+string(rune('a'+i%26))+string(rune('a'+i/26)), "sandbox")
			errs <- err
		}(i)
	}
	go func() {
		wg.Wait()
		close(workersDone)
	}()
	select {
	case <-workersDone:
	case <-time.After(5 * time.Second):
		t.Fatalf("%d Open calls did not return in time", opens)
	}
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	deadline := time.Now().Add(2 * time.Second)
	for {
		mu.Lock()
		n := accepted + dropped
		mu.Unlock()
		if n == opens {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("writer sent %d of %d stream open frames", n, opens)
		}
		time.Sleep(time.Millisecond)
	}
	mu.Lock()
	defer mu.Unlock()
	if dropped != 0 || accepted != opens {
		t.Fatalf("agent accepted %d and dropped %d stream open frames, want %d and 0", accepted, dropped, opens)
	}
}

func TestOpenRejectsEndedContextBeforeAllocation(t *testing.T) {
	for _, tc := range []struct {
		name string
		end  func() (context.Context, context.CancelFunc)
		want error
	}{
		{"canceled", func() (context.Context, context.CancelFunc) {
			ctx, cancel := context.WithCancel(context.Background())
			cancel()
			return ctx, cancel
		}, context.Canceled},
		{"expired", func() (context.Context, context.CancelFunc) {
			return context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
		}, context.DeadlineExceeded},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := tc.end()
			defer cancel()
			c := NewConn(context.Background(), "device", 1, testLimits)
			if s, err := c.Open(ctx, "grant", "sandbox"); s != nil || !errors.Is(err, tc.want) {
				t.Fatalf("Open = %v, %v, want nil, %v", s, err, tc.want)
			}
			if c.next != 0 || c.StreamCount() != 0 || perGrantCount(c, "grant") != 0 ||
				len(c.openGate) != 0 || len(c.slots) != 0 || len(c.out) != 0 {
				t.Fatal("Open used admission state with an already ended context")
			}
		})
	}
}

type openCommitContext struct {
	context.Context
	beforeErr func()
}

func (c openCommitContext) Err() error {
	c.beforeErr()
	return c.Context.Err()
}

func TestOpenCancelAfterTakingOutboundSlot(t *testing.T) {
	limits := testLimits
	limits.MaxStreamsPerConn = 1
	limits.MaxStreamsPerGrant = 1
	c := NewConn(context.Background(), "device", 1, limits)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	request := openCommitContext{Context: ctx, beforeErr: func() {
		// The slot marks the checkpoint after provisional admission.
		if len(c.slots) == 1 {
			if c.StreamCount() != 1 || perGrantCount(c, "grant") != 1 {
				t.Fatal("expected a provisional stream when checking the outbound slot")
			}
			cancel()
		}
	}}
	if s, err := c.Open(request, "grant", "sandbox"); s != nil || !errors.Is(err, context.Canceled) {
		t.Fatalf("Open = %v, %v, want nil, context.Canceled", s, err)
	}
	if c.StreamCount() != 0 || perGrantCount(c, "grant") != 0 || c.pendingFinals != 0 ||
		len(c.openGate) != 0 || len(c.slots) != 0 || len(c.out) != 0 {
		t.Fatal("canceled Open retained admission state or queued a frame")
	}

	s, err := c.Open(context.Background(), "grant", "sandbox")
	if err != nil {
		t.Fatal(err)
	}
	if s.ID != 2 {
		t.Fatalf("stream ID = %d, want 2 after discarding provisional stream 1", s.ID)
	}
	s.Close(true)
	if got := len(c.out); got != 2 {
		t.Fatalf("queued frames = %d, want one open and one final close", got)
	}
	open, final := <-c.out, <-c.out
	if open.frame.GetRelayStreamOpen() == nil || open.frame.GetStreamId() != s.ID ||
		final.frame.GetRelayStreamClose() == nil || final.frame.GetStreamId() != s.ID || !final.final {
		t.Fatalf("queued frames = %v, %v, want stream %d open and final close", open.frame, final.frame, s.ID)
	}
	c.dequeued(open)
	if len(c.slots) != 0 || c.pendingFinals != 1 || perGrantCount(c, "grant") != 1 {
		t.Fatal("admission must keep the final reservation until the writer finishes")
	}
	c.sent(final)
	if c.pendingFinals != 0 || perGrantCount(c, "grant") != 0 {
		t.Fatal("the final frame retained its admission slots after being sent")
	}
}

func TestOpenCancelBeforeQueueInsertion(t *testing.T) {
	limits := testLimits
	limits.MaxStreamsPerConn = 1
	limits.MaxStreamsPerGrant = 1
	c := NewConn(t.Context(), "device", 1, limits)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	locked := make(chan struct{})
	held := false
	request := openCommitContext{Context: ctx, beforeErr: func() {
		if !held && len(c.slots) == 1 {
			held = true
			// Give the test control of the enqueue mutex before the first
			// queue context check returns.
			c.mu.Lock()
			select {
			case locked <- struct{}{}:
			case <-ctx.Done():
				c.mu.Unlock()
			}
		}
	}}
	result := make(chan openResult, 1)
	go func() {
		s, err := c.Open(request, "grant", "sandbox")
		result <- openResult{s, err}
	}()
	select {
	case <-locked:
	case <-time.After(2 * time.Second):
		t.Fatal("Open did not reach the first enqueue context check")
	}
	unlock := sync.OnceFunc(c.mu.Unlock)
	defer unlock()
	waitRelayGoroutine(t, 2*time.Second, "Open blocked on the enqueue mutex", func(stack string) bool {
		header, _, _ := strings.Cut(stack, "\n")
		return strings.Contains(header, "[sync.Mutex.Lock") &&
			strings.Contains(stack, "(*Conn).enqueueFrame(") &&
			strings.Contains(stack, "TestOpenCancelBeforeQueueInsertion")
	})
	cancel()
	unlock()
	if r := waitOpen(t, result, time.Second); r.s != nil || !errors.Is(r.err, context.Canceled) {
		t.Fatalf("Open = %v, %v, want nil, context.Canceled", r.s, r.err)
	}
	if c.StreamCount() != 0 || perGrantCount(c, "grant") != 0 || c.pendingFinals != 0 ||
		len(c.openGate) != 0 || len(c.slots) != 0 || len(c.out) != 0 {
		t.Fatal("canceled Open retained admission state or queued a frame")
	}

	nextCtx, stop := context.WithTimeout(t.Context(), time.Second)
	defer stop()
	s, err := c.Open(nextCtx, "grant", "sandbox")
	if err != nil {
		t.Fatal(err)
	}
	if s.ID != 2 {
		t.Fatalf("stream ID = %d, want 2 after discarding provisional stream 1", s.ID)
	}
	if f, ok := tryTakeOut(c); !ok || f.GetRelayStreamOpen() == nil || f.GetStreamId() != s.ID {
		t.Fatalf("queued frame = %v, want stream %d open", f, s.ID)
	}
}

// TestOpenCancelWhileQueueIsFull cancels an Open that waits for room in a full
// outbound queue and an Open that waits for the gate: both return at once and
// release their grant and connection slots, and a later Open gets a fresh,
// larger stream_id.
func TestOpenCancelWhileQueueIsFull(t *testing.T) {
	c := NewConn(context.Background(), "device", 1, testLimits)
	filler := fillOutbound(c)
	firstCtx, cancelFirst := context.WithCancel(context.Background())
	defer cancelFirst()
	first := openAsync(firstCtx, c, "grant-a")
	waitStreams(t, c, 1)
	secondCtx, cancelSecond := context.WithCancel(context.Background())
	defer cancelSecond()
	second, reached := openAsyncObserved(secondCtx, c, "grant-b")
	waitGateReached(t, reached)

	cancelSecond()
	if r := waitOpen(t, second, time.Second); !errors.Is(r.err, context.Canceled) {
		t.Fatalf("canceled gate waiter = %v, want context.Canceled", r.err)
	}
	if got := c.StreamCount(); got != 1 {
		t.Fatalf("StreamCount after the gate waiter canceled = %d, want 1", got)
	}
	if got := perGrantCount(c, "grant-b"); got != 0 {
		t.Fatalf("grant-b streams = %d, want 0", got)
	}

	cancelFirst()
	if r := waitOpen(t, first, time.Second); !errors.Is(r.err, context.Canceled) {
		t.Fatalf("canceled enqueue waiter = %v, want context.Canceled", r.err)
	}
	if got := c.StreamCount(); got != 0 {
		t.Fatalf("StreamCount after both canceled = %d, want 0", got)
	}
	if got := perGrantCount(c, "grant-a"); got != 0 {
		t.Fatalf("grant-a streams = %d, want 0", got)
	}

	for i := 0; i < filler; i++ {
		takeOut(c)
	}
	s, err := c.Open(context.Background(), "grant-a", "sandbox")
	if err != nil {
		t.Fatal(err)
	}
	if s.ID <= 1 {
		t.Fatalf("stream_id after a canceled Open = %d, want above the canceled stream_id 1", s.ID)
	}
	// The canceled stream's open frame never reached the queue.
	f := takeOut(c)
	if f.GetStreamId() != s.ID {
		t.Fatalf("first queued frame has stream_id %d, want %d", f.GetStreamId(), s.ID)
	}
}

func TestOpenReturnsWhenConnectionClosesWhileWaitingForGate(t *testing.T) {
	c := NewConn(context.Background(), "device", 1, testLimits)
	fillOutbound(c)
	// The cleanup is registered before the first worker starts, so a failed
	// staging assertion cannot leave an Open blocked on the full queue or the
	// open gate of a connection that stays open. The passing path closes the
	// connection explicitly below; the cleanup then closes it again, which
	// Close allows.
	ctx, cancel := context.WithCancel(context.Background())
	var workers openWorkers
	cleanupOpenWorkers(t, &workers, c, cancel)
	first := workers.openAsync(ctx, c, "grant-a")
	waitStreams(t, c, 1)
	second, reached := workers.openAsyncObserved(ctx, c, "grant-b")
	waitGateReached(t, reached)
	c.Close(ErrConnClosed)
	for _, ch := range []<-chan openResult{first, second} {
		if r := waitOpen(t, ch, time.Second); !errors.Is(r.err, ErrConnClosed) {
			t.Fatalf("Open after Close = %v, want ErrConnClosed", r.err)
		}
	}
}

// waitCreditWait waits until a goroutine that the test named by creator
// started is blocked in a send credit wait (SendMetered calling
// datapath.SendWindow.Consume). A sleep cannot show that: the goroutine may
// not have reached the wait yet, or it may never get there.
func waitCreditWait(t *testing.T, creator string, within time.Duration) {
	t.Helper()
	waitRelayGoroutine(t, within, "send of "+creator+" blocked on credit", func(stack string) bool {
		return strings.Contains(stack, "(*SendWindow).Consume") &&
			strings.Contains(stack, "(*Stream).SendMetered") && strings.Contains(stack, creator)
	})
}

func waitRelayGoroutine(t *testing.T, within time.Duration, description string, matches func(string) bool) {
	t.Helper()
	deadline := time.Now().Add(within)
	for {
		buf := make([]byte, 1<<16)
		for {
			n := runtime.Stack(buf, true)
			if n < len(buf) {
				buf = buf[:n]
				break
			}
			buf = make([]byte, 2*len(buf))
		}
		for _, g := range strings.Split(string(buf), "\n\n") {
			if matches(g) {
				return
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("did not observe %s within %v", description, within)
		}
		time.Sleep(time.Millisecond)
	}
}

// TestCreditWaitDoesNotDelayAnotherStream shows that a sender that waits for
// the agent's credit does not hold the open gate or the queue. Every wait is
// bounded, so a stall fails the test and cancels the waiting send at once.
func TestCreditWaitDoesNotDelayAnotherStream(t *testing.T) {
	const within = 2 * time.Second
	c := NewConn(context.Background(), "device", 1, testLimits)
	waiting := openStream(t, c)
	ctx, cancel := context.WithCancel(context.Background())
	// Cancel on every exit, also when a step below fails, so that the
	// waiting send never outlives the test.
	t.Cleanup(cancel)
	sent := make(chan error, 1)
	go func() {
		sent <- waiting.Send(ctx, datapath.MustNewFrame(0, "", &ownsandv1.ExecRequest{}))
	}()
	// The agent granted no credit: the send must reach its credit wait
	// before the other stream is tested.
	waitCreditWait(t, "TestCreditWaitDoesNotDelayAnotherStream", within)

	other := waitOpen(t, openAsync(context.Background(), c, "grant-b"), within)
	if other.err != nil {
		t.Fatal(other.err)
	}
	otherSent := make(chan error, 1)
	go func() {
		otherSent <- other.s.Send(context.Background(), datapath.MustNewFrame(0, "", &ownsandv1.RelayKeepalive{}))
	}()
	select {
	case err := <-otherSent:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(within):
		t.Fatalf("Send on another stream did not return within %v while a send waits for credit", within)
	}
	select {
	case err := <-sent:
		t.Fatalf("Send returned %v before the agent granted credit", err)
	default:
	}
	cancel()
	select {
	case err := <-sent:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("canceled credit wait = %v, want context.Canceled", err)
		}
	case <-time.After(within):
		t.Fatalf("canceled credit wait did not return within %v", within)
	}
}

// TestLastLargeReceiveCountsOnlyLargeStreamFrames checks which frames extend
// the wait for a request accepted notice: only a large frame of an open
// stream does.
func TestLastLargeReceiveCountsOnlyLargeStreamFrames(t *testing.T) {
	c := NewConn(context.Background(), "device", 1, testLimits)
	s := openStream(t, c)
	if !c.LastLargeReceive().IsZero() {
		t.Fatal("a new connection has a large receive time")
	}
	stdout := func(streamID uint64, size int) *ownsandv1.DataFrame {
		return datapath.MustNewFrame(streamID, "sandbox", &ownsandv1.ExecEvent{
			Event: &ownsandv1.ExecEvent_Stdout{Stdout: &ownsandv1.ExecOutput{Data: make([]byte, size)}}})
	}
	for name, f := range map[string]*ownsandv1.DataFrame{
		"keepalive":          datapath.MustNewFrame(0, "", &ownsandv1.RelayKeepalive{}),
		"small stream frame": stdout(s.ID, 1024),
		"closed stream":      stdout(s.ID+100, 2*LargeFrameBytes),
	} {
		if err := c.dispatch(f); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if !c.LastLargeReceive().IsZero() {
			t.Fatalf("%s counted as a large frame", name)
		}
	}
	if err := c.dispatch(stdout(s.ID, 2*LargeFrameBytes)); err != nil {
		t.Fatal(err)
	}
	if c.LastLargeReceive().IsZero() {
		t.Fatal("a large stream frame was not counted")
	}
}

// drainOut returns the frames waiting in the outbound queue.
func drainOut(c *Conn) []*ownsandv1.DataFrame {
	var frames []*ownsandv1.DataFrame
	for {
		f, ok := tryTakeOut(c)
		if !ok {
			return frames
		}
		frames = append(frames, f)
	}
}

func TestUnknownKindOnAStreamSendsOneErrorFrameAndClosesOnlyThatStream(t *testing.T) {
	c := NewConn(context.Background(), "device", 1, testLimits)
	a, b := openStream(t, c), openStream(t, c)
	if got := len(drainOut(c)); got != 2 {
		t.Fatalf("queued stream open frames = %d, want 2", got)
	}

	if err := c.dispatch(&ownsandv1.DataFrame{StreamId: a.ID, SandboxId: "sandbox", Kind: ownsandv1.DataFrameKind(99)}); err != nil {
		t.Fatalf("dispatch of an unknown kind closed the connection: %v", err)
	}
	rejectedCtx, cancelRejected := context.WithTimeout(t.Context(), time.Second)
	defer cancelRejected()
	if _, err := a.Next(rejectedCtx, nil); !errors.Is(err, ErrUnknownKind) {
		t.Fatalf("Next on stream %d returned %v, want ErrUnknownKind", a.ID, err)
	}
	// The RPC ends and closes the stream; that adds no stream close frame
	// behind the error frame.
	a.Close(true)
	frames := drainOut(c)
	if len(frames) != 1 {
		t.Fatalf("frames after the unknown kind = %d, want one error frame", len(frames))
	}
	e := frames[0]
	if e.GetStreamId() != a.ID || e.GetSandboxId() != "sandbox" || e.GetKind() != ownsandv1.DataFrameKind_DATA_FRAME_KIND_ERROR ||
		e.GetError().GetCode() != ownsandv1.ErrorCode_ERROR_CODE_UNIMPLEMENTED {
		t.Fatalf("frame = %v, want an UNIMPLEMENTED error frame on stream %d", e, a.ID)
	}
	if msg := e.GetError().GetMessage(); !strings.Contains(msg, "kind 99") || !strings.Contains(msg, "stream "+strconv.FormatUint(a.ID, 10)) {
		t.Fatalf("message %q does not name the kind and the stream", msg)
	}
	if got := c.StreamCount(); got != 1 {
		t.Fatalf("StreamCount = %d, want 1", got)
	}

	// The other stream keeps working.
	out := datapath.MustNewFrame(b.ID, "sandbox", &ownsandv1.ExecEvent{Event: &ownsandv1.ExecEvent_Stdout{Stdout: &ownsandv1.ExecOutput{Data: []byte("x")}}})
	if err := c.dispatch(out); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if f, err := b.Next(ctx, nil); err != nil || f.GetExecEvent().GetStdout() == nil {
		t.Fatalf("other stream: %v, %v", f, err)
	}
	// A late frame of the closed stream is dropped without a reply.
	if err := c.dispatch(&ownsandv1.DataFrame{StreamId: a.ID, Kind: ownsandv1.DataFrameKind(99)}); err != nil {
		t.Fatal(err)
	}
	if frames := drainOut(c); len(frames) != 0 {
		t.Fatalf("a frame of a closed stream got %d replies", len(frames))
	}
}

func TestUnknownKindOnStreamZeroIsIgnored(t *testing.T) {
	sc := runStepConn(t, stepLimits)
	sc.awaitFrame(t) // Supported frame kinds.
	s := openStream(t, sc.c)
	sc.awaitFrame(t) // Stream open.
	sc.deliver(t, &ownsandv1.DataFrame{Kind: ownsandv1.DataFrameKind(99)})
	sc.deliver(t, echoRequest())
	requireEchoReply(t, sc.awaitFrame(t))
	if sc.c.StreamCount() != 1 {
		t.Fatalf("StreamCount = %d, want 1", sc.c.StreamCount())
	}
	s.Close(true)
	if f := sc.awaitFrame(t); f.GetRelayStreamClose() == nil || f.GetStreamId() != s.ID {
		t.Fatalf("sent %v, want one stream close frame", f)
	}
}

func TestRejectedControlFramesOnStreamZeroChangeNothing(t *testing.T) {
	t.Parallel()
	pending := func(c *Conn) int { return len(c.pendingEcho) }
	// Each rejected frame would queue an echo or replace the peer kinds if
	// dispatch acted on its payload before validating it.
	rejected := map[string]*ownsandv1.DataFrame{
		"keepalive with an unset kind": {
			Payload: &ownsandv1.DataFrame_RelayKeepalive{RelayKeepalive: &ownsandv1.RelayKeepalive{EchoRequested: true}},
		},
		"keepalive with a mismatched kind": {
			Kind:    ownsandv1.DataFrameKind_DATA_FRAME_KIND_SUPPORTED_FRAME_KINDS,
			Payload: &ownsandv1.DataFrame_RelayKeepalive{RelayKeepalive: &ownsandv1.RelayKeepalive{EchoRequested: true}},
		},
		"keepalive with a sandbox_id": {
			SandboxId: "sandbox",
			Kind:      ownsandv1.DataFrameKind_DATA_FRAME_KIND_RELAY_KEEPALIVE,
			Payload:   &ownsandv1.DataFrame_RelayKeepalive{RelayKeepalive: &ownsandv1.RelayKeepalive{EchoRequested: true}},
		},
		"keepalive with an unknown kind": {
			Kind:    ownsandv1.DataFrameKind(99),
			Payload: &ownsandv1.DataFrame_RelayKeepalive{RelayKeepalive: &ownsandv1.RelayKeepalive{EchoRequested: true}},
		},
		"capability update with an unset kind": {
			Payload: &ownsandv1.DataFrame_SupportedFrameKinds{SupportedFrameKinds: &ownsandv1.SupportedFrameKinds{
				Kinds: []ownsandv1.DataFrameKind{ownsandv1.DataFrameKind_DATA_FRAME_KIND_RELAY_KEEPALIVE},
			}},
		},
		"capability update with a mismatched kind": {
			Kind: ownsandv1.DataFrameKind_DATA_FRAME_KIND_RELAY_KEEPALIVE,
			Payload: &ownsandv1.DataFrame_SupportedFrameKinds{SupportedFrameKinds: &ownsandv1.SupportedFrameKinds{
				Kinds: []ownsandv1.DataFrameKind{ownsandv1.DataFrameKind_DATA_FRAME_KIND_RELAY_KEEPALIVE},
			}},
		},
		"capability update with a sandbox_id": {
			SandboxId: "sandbox",
			Kind:      ownsandv1.DataFrameKind_DATA_FRAME_KIND_SUPPORTED_FRAME_KINDS,
			Payload: &ownsandv1.DataFrame_SupportedFrameKinds{SupportedFrameKinds: &ownsandv1.SupportedFrameKinds{
				Kinds: []ownsandv1.DataFrameKind{ownsandv1.DataFrameKind_DATA_FRAME_KIND_RELAY_KEEPALIVE},
			}},
		},
	}
	for name, f := range rejected {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			c := NewConn(context.Background(), "device", 1, testLimits)
			if err := c.dispatch(f); err != nil {
				t.Fatalf("dispatch closed the connection: %v", err)
			}
			if got := pending(c); got != 0 {
				t.Fatalf("pending echoes = %d, want 0", got)
			}
			c.mu.Lock()
			kinds := c.peerKinds
			c.mu.Unlock()
			if kinds != nil {
				t.Fatalf("peerKinds = %v, want unchanged (nil)", kinds)
			}
			select {
			case <-c.Done():
				t.Fatal("the connection closed")
			default:
			}
		})
	}

	t.Run("peer kinds stay negotiated", func(t *testing.T) {
		t.Parallel()
		c := NewConn(context.Background(), "device", 1, testLimits)
		valid := datapath.MustNewFrame(0, "", &ownsandv1.SupportedFrameKinds{
			Kinds: []ownsandv1.DataFrameKind{ownsandv1.DataFrameKind_DATA_FRAME_KIND_RELAY_KEEPALIVE},
		})
		if err := c.dispatch(valid); err != nil {
			t.Fatal(err)
		}
		bad := &ownsandv1.DataFrame{
			Kind: ownsandv1.DataFrameKind_DATA_FRAME_KIND_RELAY_KEEPALIVE,
			Payload: &ownsandv1.DataFrame_SupportedFrameKinds{SupportedFrameKinds: &ownsandv1.SupportedFrameKinds{
				Kinds: []ownsandv1.DataFrameKind{ownsandv1.DataFrameKind_DATA_FRAME_KIND_EXEC_EVENT},
			}},
		}
		if err := c.dispatch(bad); err != nil {
			t.Fatal(err)
		}
		if !c.Supports(ownsandv1.DataFrameKind_DATA_FRAME_KIND_RELAY_KEEPALIVE) || c.Supports(ownsandv1.DataFrameKind_DATA_FRAME_KIND_EXEC_EVENT) {
			t.Fatal("a rejected capability update changed the negotiated kinds")
		}
	})

	t.Run("valid controls keep working", func(t *testing.T) {
		t.Parallel()
		c := NewConn(context.Background(), "device", 1, testLimits)
		if err := c.dispatch(echoRequest()); err != nil {
			t.Fatal(err)
		}
		if got := pending(c); got != 1 {
			t.Fatalf("pending echoes = %d, want 1", got)
		}
		update := datapath.MustNewFrame(0, "", &ownsandv1.SupportedFrameKinds{
			Kinds: []ownsandv1.DataFrameKind{ownsandv1.DataFrameKind_DATA_FRAME_KIND_RELAY_KEEPALIVE},
		})
		if err := c.dispatch(update); err != nil {
			t.Fatal(err)
		}
		if c.Supports(ownsandv1.DataFrameKind_DATA_FRAME_KIND_EXEC_EVENT) {
			t.Fatal("a valid capability update was not applied")
		}
	})
}

func TestRegistryRejectsStaleChannelWithoutClosingCurrent(t *testing.T) {
	r := NewRegistry()
	current := NewConn(context.Background(), "device", 2, testLimits)
	if err := r.Register(current, func() bool { return true }); err != nil {
		t.Fatal(err)
	}
	stale := NewConn(context.Background(), "device", 1, testLimits)
	if err := r.Register(stale, func() bool { return false }); !errors.Is(err, ErrStaleChannel) {
		t.Fatalf("stale Register = %v, want ErrStaleChannel", err)
	}
	select {
	case <-current.Done():
		t.Fatal("a stale registration closed the current connection")
	default:
	}
	if got := r.Get("device", 2); got != current {
		t.Fatal("the current connection is no longer registered")
	}
	if got := r.Get("device", 1); got != nil {
		t.Fatal("the stale connection was registered")
	}
}

func TestRegistryReplacesSameGenerationConnection(t *testing.T) {
	r := NewRegistry()
	first := NewConn(context.Background(), "device", 3, testLimits)
	second := NewConn(context.Background(), "device", 3, testLimits)
	ok := func() bool { return true }
	if err := r.Register(first, ok); err != nil {
		t.Fatal(err)
	}
	if err := r.Register(second, ok); err != nil {
		t.Fatal(err)
	}
	select {
	case <-first.Done():
	case <-time.After(time.Second):
		t.Fatal("the replaced connection stayed open")
	}
	if got := r.Get("device", 3); got != second {
		t.Fatal("the newer connection is not current")
	}
}

func TestStreamNextReplacementPreemptsQueuedFrames(t *testing.T) {
	t.Parallel()
	registry := NewRegistry()
	conn := NewConn(t.Context(), "device", 1, testLimits)
	if err := registry.Register(conn, nil); err != nil {
		t.Fatal(err)
	}
	s := openStream(t, conn)
	if err := conn.dispatch(acceptedFrame(s)); err != nil {
		t.Fatal(err)
	}
	replacement := NewConn(t.Context(), conn.DeviceID, conn.Generation, testLimits)
	if err := registry.Register(replacement, nil); err != nil {
		t.Fatal(err)
	}
	if frame, err := s.Next(t.Context(), nil); frame != nil || !errors.Is(err, ErrReplaced) {
		t.Errorf("Next = %v, %v, want only ErrReplaced", frame, err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if frame, err := s.Next(ctx, nil); frame != nil || !errors.Is(err, context.Canceled) {
		t.Errorf("Next after cancel = %v, %v, want only context.Canceled", frame, err)
	}
}
