// SPDX-License-Identifier: FSL-1.1-ALv2

package relay

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/delinoio/mono/go/ownsand/datapath"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

// raceKeepalive is an ordinary frame that consumes no credit.
func raceKeepalive() *ownsandv1.DataFrame {
	return datapath.MustNewFrame(0, "", &ownsandv1.RelayKeepalive{})
}

// raceCreditFrame is a credit-consuming frame, as the agent sends it.
func raceCreditFrame(s *Stream) *ownsandv1.DataFrame {
	return datapath.MustNewFrame(s.ID, s.SandboxID, &ownsandv1.ExecEvent{
		Event: &ownsandv1.ExecEvent_Stdout{Stdout: &ownsandv1.ExecOutput{Data: []byte("x")}}})
}

// raceFreeOneToken plays the writer for one frame: it takes the oldest queued
// frame and returns its ordinary token, so that one blocked ordinary enqueue
// can proceed.
func raceFreeOneToken(t *testing.T, c *Conn) {
	t.Helper()
	select {
	case of := <-c.out:
		c.dequeued(of)
	default:
		t.Fatal("the outbound queue is empty")
	}
}

// raceWaitForToken waits for enqueueFrame to evaluate the caller's Done
// channel in the token select, after its first check for stream closure.
func raceWaitForToken(t *testing.T, reached <-chan struct{}) {
	t.Helper()
	select {
	case <-reached:
	case <-time.After(2 * time.Second):
		t.Fatal("enqueueFrame did not reach the outbound token wait")
	}
}

func startQueueTestWorker(t *testing.T, name string, work func(context.Context)) (reached, done <-chan struct{}) {
	t.Helper()
	reached, done, _, _ = startQueueTestWorkerGated(t, name, work, nil)
	return reached, done
}

// startQueueTestWorkerGated is startQueueTestWorker with a completion gate: the
// worker does not finish after its queue operation returns until the join step
// of the fixture cleanup releases the gate. The cleanup cancels the worker,
// calls afterCancel while the gate still holds, and then joins the worker. Only
// the join releases the gate, so a cleanup that skips the join leaves the
// worker running and done open, and the caller can detect that after the test
// that owns the cleanup returned. A nil afterCancel means an ungated worker
// that finishes on its own.
//
// joined becomes true only after the join observed that the worker finished. A
// caller that checks it after the owning test returned can tell a cleanup that
// joined from one that did not. reap opens the gate without the join; a caller
// runs it from an outer cleanup, so that a worker whose join was skipped does
// not outlive the test. It is safe to call repeatedly.
func startQueueTestWorkerGated(t *testing.T, name string, work func(context.Context), afterCancel func(done <-chan struct{})) (reached, done <-chan struct{}, joined *atomic.Bool, reap func()) {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	probe := &doneProbeContext{Context: ctx, reached: make(chan struct{})}
	finished := make(chan struct{})
	gated := afterCancel != nil
	gate := make(chan struct{})
	reap = sync.OnceFunc(func() { close(gate) })
	joined = new(atomic.Bool)
	t.Cleanup(func() {
		cancel()
		var releaseGate func()
		if gated {
			afterCancel(finished)
			releaseGate = reap
		}
		if !joinQueueTestWorker(releaseGate, finished, joined) {
			t.Errorf("%s worker was still running at the cleanup deadline", name)
		}
	})
	go func() {
		defer close(finished)
		work(probe)
		if gated {
			<-gate
		}
	}()
	return probe.reached, finished, joined, reap
}

// joinQueueTestWorker is the join step of the queue worker cleanup: it opens
// the completion gate of a gated worker (releaseGate is nil for an ungated
// worker), waits for the worker within relayWorkerCleanupTimeout and records
// the join in joined only after it observed the worker finish.
func joinQueueTestWorker(releaseGate func(), finished <-chan struct{}, joined *atomic.Bool) bool {
	if releaseGate != nil {
		releaseGate()
	}
	if !waitForRelayTestWorker(finished, relayWorkerCleanupTimeout) {
		return false
	}
	joined.Store(true)
	return true
}

// raceDrain starts the writer, waits until it sent n frames and returns the
// recorder. The caller closes the connection with the returned function.
func raceDrain(t *testing.T, c *Conn, n int) (*sentFrames, func()) {
	t.Helper()
	rec := newSentFrames()
	done := runConn(c, blockingRecv(c), rec.send)
	stop := func() {
		c.Close(ErrConnClosed)
		waitRun(t, done, 2*time.Second)
	}
	for i := 0; i < n; i++ {
		select {
		case <-rec.notify:
		case <-time.After(5 * time.Second):
			stop()
			t.Fatalf("writer sent %d of %d frames", i, n)
		}
	}
	return rec, stop
}

func raceStreamFrames(frames []*ownsandv1.DataFrame, id uint64) []*ownsandv1.DataFrame {
	var out []*ownsandv1.DataFrame
	for _, f := range frames {
		if f.GetStreamId() == id {
			out = append(out, f)
		}
	}
	return out
}

// TestLateSendAfterCloseIsRejected holds a sender that waits for an outbound
// token, closes its stream, and then frees a token. The sender must not queue
// its frame behind the final frame: it fails with ErrStreamClosed, returns its
// token, and its write callback never runs.
func TestLateSendAfterCloseIsRejected(t *testing.T) {
	c := NewConn(context.Background(), "device", 1, closeTestLimits)
	s, err := c.Open(context.Background(), "grant-a", "sandbox")
	if err != nil {
		t.Fatal(err)
	}
	filler := fillOutbound(c)

	var written atomic.Int64
	errCh := make(chan error, 1)
	reached, _ := startQueueTestWorker(t, "SendMetered", func(ctx context.Context) {
		errCh <- s.SendMetered(ctx, raceKeepalive(), func([]WireWrite) { written.Add(1) })
	})
	raceWaitForToken(t, reached)

	closeReturnsPromptly(t, s, true)
	raceFreeOneToken(t, c)
	select {
	case err := <-errCh:
		if !errors.Is(err, ErrStreamClosed) {
			t.Fatalf("late send = %v, want ErrStreamClosed", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("the late send did not return after a token was freed")
	}
	if got := len(c.slots); got != outboundQueue-1 {
		t.Fatalf("tokens in use = %d, want %d (the rejected frame returned its token)", got, outboundQueue-1)
	}
	if got := len(c.out); got != filler+1 {
		t.Fatalf("queued frames = %d, want %d (the fillers and the final frame only)", got, filler+1)
	}

	// The writer sends the fillers, the final frame and its own supported
	// kinds frame; the stream open frame was taken by raceFreeOneToken.
	rec, stop := raceDrain(t, c, filler+2)
	defer stop()
	got := raceStreamFrames(rec.snapshot(), s.ID)
	if len(got) != 1 || got[0].GetRelayStreamClose() == nil {
		t.Fatalf("frames of the closed stream = %d, want only its close frame", len(got))
	}
	if n := written.Load(); n != 0 {
		t.Fatalf("write callback ran %d times for a rejected frame", n)
	}
}

// TestSendOnClosedStreamFailsWithoutWaiting checks that a stream that already
// closed rejects ordinary frames at once, even when the queue has no free
// token, and takes no token.
func TestSendOnClosedStreamFailsWithoutWaiting(t *testing.T) {
	c := NewConn(context.Background(), "device", 1, closeTestLimits)
	s, err := c.Open(context.Background(), "grant-a", "sandbox")
	if err != nil {
		t.Fatal(err)
	}
	fillOutbound(c)
	closeReturnsPromptly(t, s, true)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	start := time.Now()
	var written atomic.Int64
	if err := s.SendMetered(ctx, raceKeepalive(), func([]WireWrite) { written.Add(1) }); !errors.Is(err, ErrStreamClosed) {
		t.Fatalf("send on a closed stream = %v, want ErrStreamClosed", err)
	}
	if err := s.Send(ctx, raceKeepalive()); !errors.Is(err, ErrStreamClosed) {
		t.Fatalf("Send on a closed stream = %v, want ErrStreamClosed", err)
	}
	if time.Since(start) > time.Second {
		t.Fatal("a send on a closed stream waited for the queue")
	}
	if got := len(c.slots); got != outboundQueue {
		t.Fatalf("tokens in use = %d, want %d (unchanged)", got, outboundQueue)
	}
	if written.Load() != 0 {
		t.Fatal("write callback ran for a rejected frame")
	}
}

// TestLateWindowUpdateAfterCloseIsRejected is the Consumed variant: a credit
// return that waits for a token when its stream closes is dropped.
func TestLateWindowUpdateAfterCloseIsRejected(t *testing.T) {
	c := NewConn(context.Background(), "device", 1, closeTestLimits)
	s, err := c.Open(context.Background(), "grant-a", "sandbox")
	if err != nil {
		t.Fatal(err)
	}
	fc := raceCreditFrame(s)
	if err := s.recv.Receive(datapath.FrameCost(fc)); err != nil {
		t.Fatal(err)
	}
	filler := fillOutbound(c)

	reached, done := startQueueTestWorker(t, "Consumed", func(ctx context.Context) {
		s.Consumed(ctx, fc)
	})
	raceWaitForToken(t, reached)

	closeReturnsPromptly(t, s, true)
	raceFreeOneToken(t, c)
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("Consumed did not return after a token was freed")
	}
	if got := len(c.slots); got != outboundQueue-1 {
		t.Fatalf("tokens in use = %d, want %d", got, outboundQueue-1)
	}

	rec, stop := raceDrain(t, c, filler+2)
	defer stop()
	got := raceStreamFrames(rec.snapshot(), s.ID)
	if len(got) != 1 || got[0].GetRelayStreamClose() == nil {
		t.Fatalf("frames of the closed stream = %d, want only its close frame", len(got))
	}
}

// TestWindowUpdateWaitEndsWhenStreamCloses checks that a credit return that
// waits for an outbound token on a saturated queue returns ErrStreamClosed
// as soon as its stream closes. No token is freed: only the close ends the
// wait. The closed stream queues no window update and keeps no token.
func TestWindowUpdateWaitEndsWhenStreamCloses(t *testing.T) {
	t.Parallel()
	c := NewConn(t.Context(), "device", 1, closeTestLimits)
	s, err := c.Open(t.Context(), "grant-a", "sandbox")
	if err != nil {
		t.Fatal(err)
	}
	fc := raceCreditFrame(s)
	if err := s.recv.Receive(datapath.FrameCost(fc)); err != nil {
		t.Fatal(err)
	}
	fillOutbound(c)

	reached, done := startQueueTestWorker(t, "Consumed", func(ctx context.Context) {
		s.Consumed(ctx, fc)
	})
	raceWaitForToken(t, reached)
	select {
	case <-done:
		t.Fatal("Consumed returned while the stream was open and the queue was full")
	default:
	}

	closeReturnsPromptly(t, s, true)
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("Consumed kept waiting for a token after its stream closed")
	}
	if got := len(c.slots); got != outboundQueue {
		t.Fatalf("tokens in use = %d, want %d (the closed stream took none)", got, outboundQueue)
	}
	// Collect the queue without a writer: the fillers, the open frame and
	// the final frame are the only frames, and none is a window update.
	close(c.out)
	var updates, closes int
	for of := range c.out {
		if of.frame.GetStreamId() != s.ID {
			continue
		}
		if of.frame.GetRelayWindowUpdate() != nil {
			updates++
		}
		if of.frame.GetRelayStreamClose() != nil {
			closes++
		}
	}
	if updates != 0 || closes != 1 {
		t.Fatalf("frames of the closed stream: %d window updates and %d close frames, want 0 and 1", updates, closes)
	}
}

// TestWindowUpdateWaitStillQueuesOnLiveStream is the control for
// TestWindowUpdateWaitEndsWhenStreamCloses: a credit return that waits for a
// token on a live stream stays blocked until a slot opens, and then queues
// exactly one window update.
func TestWindowUpdateWaitStillQueuesOnLiveStream(t *testing.T) {
	t.Parallel()
	c := NewConn(t.Context(), "device", 1, closeTestLimits)
	s, err := c.Open(t.Context(), "grant-a", "sandbox")
	if err != nil {
		t.Fatal(err)
	}
	fc := raceCreditFrame(s)
	if err := s.recv.Receive(datapath.FrameCost(fc)); err != nil {
		t.Fatal(err)
	}
	fillOutbound(c)

	reached, done := startQueueTestWorker(t, "Consumed", func(ctx context.Context) {
		s.Consumed(ctx, fc)
	})
	raceWaitForToken(t, reached)
	select {
	case <-done:
		t.Fatal("Consumed returned while the queue was full")
	case <-time.After(50 * time.Millisecond):
	}

	raceFreeOneToken(t, c)
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("Consumed did not return after a token was freed")
	}
	if got := len(c.slots); got != outboundQueue {
		t.Fatalf("tokens in use = %d, want %d (the window update holds the freed token)", got, outboundQueue)
	}
	close(c.out)
	var updates int
	for of := range c.out {
		if of.frame.GetStreamId() == s.ID && of.frame.GetRelayWindowUpdate() != nil {
			updates++
		}
	}
	if updates != 1 {
		t.Fatalf("window updates of the live stream = %d, want 1", updates)
	}
}

func TestFullQueueCloseFixtureJoinsQueueWorkers(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"SendMetered", "Consumed"} {
		t.Run(name, func(t *testing.T) {
			c := NewConn(t.Context(), "device", 1, closeTestLimits)
			s, err := c.Open(t.Context(), "grant-a", "sandbox")
			if err != nil {
				t.Fatal(err)
			}
			fillOutbound(c)

			var (
				done   <-chan struct{}
				joined *atomic.Bool
				reap   func()
			)
			// Bounded fallback of the parent: when the cleanup of the child
			// test skips its join, the worker stays behind the closed gate.
			// Open the gate and reap the worker, so that the failure below
			// does not leave it running.
			t.Cleanup(func() {
				if reap == nil {
					return
				}
				reap()
				if !waitForRelayTestWorker(done, relayWorkerCleanupTimeout) {
					t.Errorf("%s worker was still running after the parent fallback", name)
				}
			})
			errCh := make(chan error, 1)
			// The worker returns from its queue operation after the
			// cancellation but stays gated until the cleanup joins it, so
			// done must still be open when the cleanup calls this check.
			var heldAtCancel atomic.Bool
			afterCancel := func(done <-chan struct{}) {
				// SendMetered reports its cancellation before the gate; waiting
				// for it proves the queue operation returned and only the gate
				// holds the worker.
				if name == "SendMetered" {
					select {
					case err := <-errCh:
						errCh <- err
					case <-time.After(5 * time.Second):
						t.Error("SendMetered did not return after cancellation")
					}
				}
				select {
				case <-done:
				default:
					heldAtCancel.Store(true)
				}
			}
			if !t.Run("exit with a full queue", func(t *testing.T) {
				var reached <-chan struct{}
				if name == "SendMetered" {
					reached, done, joined, reap = startQueueTestWorkerGated(t, name, func(ctx context.Context) {
						errCh <- s.SendMetered(ctx, raceKeepalive(), nil)
					}, afterCancel)
				} else {
					fc := raceCreditFrame(s)
					if err := s.recv.Receive(datapath.FrameCost(fc)); err != nil {
						t.Fatal(err)
					}
					reached, done, joined, reap = startQueueTestWorkerGated(t, name, func(ctx context.Context) {
						s.Consumed(ctx, fc)
					}, afterCancel)
				}
				raceWaitForToken(t, reached)
			}) {
				return
			}

			if !heldAtCancel.Load() {
				t.Fatal("the worker finished before the fixture cleanup released its gate")
			}

			// The child test returned, so its cleanup ran. Its join released the
			// gate and recorded the join after it observed the worker finish. A
			// cleanup without the join leaves the gate closed.
			if !joined.Load() {
				t.Fatal("fixture cleanup returned without joining the queue worker")
			}
			select {
			case <-done:
			default:
				t.Fatal("fixture cleanup returned before the queue worker finished")
			}
			if name == "SendMetered" {
				if err := <-errCh; !errors.Is(err, context.Canceled) {
					t.Errorf("SendMetered after fixture cleanup = %v, want context canceled", err)
				}
			}
			if got := len(c.slots); got != outboundQueue {
				t.Errorf("tokens in use after cleanup = %d, want %d", got, outboundQueue)
			}
		})
	}
}

// TestQueuedFramesStayAheadOfTheFinalFrame queues an ordinary frame and a
// window update, closes the stream, and checks the writer sends them in that
// order before the close frame, which is the only frame after the close.
func TestQueuedFramesStayAheadOfTheFinalFrame(t *testing.T) {
	c := NewConn(context.Background(), "device", 1, closeTestLimits)
	s, err := c.Open(context.Background(), "grant-a", "sandbox")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Send(context.Background(), raceKeepalive()); err != nil {
		t.Fatal(err)
	}
	fc := raceCreditFrame(s)
	if err := s.recv.Receive(datapath.FrameCost(fc)); err != nil {
		t.Fatal(err)
	}
	s.Consumed(context.Background(), fc)
	closeReturnsPromptly(t, s, true)
	if err := s.Send(context.Background(), raceKeepalive()); !errors.Is(err, ErrStreamClosed) {
		t.Fatalf("send after close = %v, want ErrStreamClosed", err)
	}

	// open, keepalive, window update, close, and the supported kinds frame.
	rec, stop := raceDrain(t, c, 5)
	defer stop()
	got := raceStreamFrames(rec.snapshot(), s.ID)
	if len(got) != 4 {
		t.Fatalf("frames of the stream = %d, want 4", len(got))
	}
	if got[0].GetRelayStreamOpen() == nil || got[1].GetRelayKeepalive() == nil ||
		got[2].GetRelayWindowUpdate() == nil || got[3].GetRelayStreamClose() == nil {
		t.Fatalf("frame order = %v %v %v %v, want open, keepalive, window update, close",
			datapath.PayloadKind(got[0]), datapath.PayloadKind(got[1]), datapath.PayloadKind(got[2]), datapath.PayloadKind(got[3]))
	}
}

// TestFullQueueCloseNeverBlocksAndOtherStreamsEnqueue closes a stream while
// the ordinary queue is full: the close returns at once, a rejected late frame
// of that stream takes no place, and another stream still enqueues once a
// token is free.
func TestFullQueueCloseNeverBlocksAndOtherStreamsEnqueue(t *testing.T) {
	c := NewConn(context.Background(), "device", 1, closeTestLimits)
	a, err := c.Open(context.Background(), "grant-a", "sandbox")
	if err != nil {
		t.Fatal(err)
	}
	b, err := c.Open(context.Background(), "grant-b", "sandbox")
	if err != nil {
		t.Fatal(err)
	}
	fillOutbound(c)
	closeReturnsPromptly(t, a, true)
	if got := len(c.out); got != outboundQueue+1 {
		t.Fatalf("queued frames = %d, want %d (the ordinary queue plus the final frame)", got, outboundQueue+1)
	}
	lateCtx, cancelLate := context.WithTimeout(context.Background(), time.Second)
	defer cancelLate()
	if err := a.Send(lateCtx, raceKeepalive()); !errors.Is(err, ErrStreamClosed) {
		t.Fatalf("late send = %v, want ErrStreamClosed", err)
	}
	if got := len(c.out); got != outboundQueue+1 {
		t.Fatalf("queued frames after the late send = %d, want %d", got, outboundQueue+1)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	if err := b.Send(ctx, raceKeepalive()); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("send of the other stream with a full queue = %v, want deadline exceeded", err)
	}
	raceFreeOneToken(t, c)
	if err := b.Send(context.Background(), raceKeepalive()); err != nil {
		t.Fatalf("send of the other stream with a free token = %v", err)
	}
	if got := len(c.slots); got != outboundQueue {
		t.Fatalf("tokens in use = %d, want %d", got, outboundQueue)
	}
}

// startCreditSender sends a credit-consuming frame on s in its own goroutine
// and returns the channel that receives the result. It returns after the
// sender found too little credit and started to wait for it. The cleanup
// cancels the sender and joins it.
func startCreditSender(t *testing.T, s *Stream, ctx context.Context) <-chan error {
	t.Helper()
	ctx, cancel := context.WithCancel(ctx)
	reached := s.conn.WatchCreditWaitForTest(s.ID)
	errCh := make(chan error, 1)
	finished := make(chan struct{})
	t.Cleanup(func() {
		cancel()
		if !waitForRelayTestWorker(finished, relayWorkerCleanupTimeout) {
			t.Error("credit sender was still running at the cleanup deadline")
		}
	})
	go func() {
		defer close(finished)
		errCh <- s.Send(ctx, raceCreditFrame(s))
	}()
	select {
	case <-reached:
	case <-time.After(2 * time.Second):
		t.Fatal("the sender did not reach the credit wait")
	}
	return errCh
}

// queuedFramesOf returns the frames of the stream in the outbound queue
// without removing them from the connection's accounting.
func queuedFramesOf(c *Conn, id uint64) []*ownsandv1.DataFrame {
	var got []*ownsandv1.DataFrame
	for n := len(c.out); n > 0; n-- {
		of := <-c.out
		if of.frame.GetStreamId() == id {
			got = append(got, of.frame)
		}
		c.out <- of
	}
	return got
}

func waitCreditSender(t *testing.T, errCh <-chan error, what string) error {
	t.Helper()
	select {
	case err := <-errCh:
		return err
	case <-time.After(2 * time.Second):
		t.Fatalf("the credit sender did not return %s", what)
		return nil
	}
}

// TestCreditWaitEndsWhenStreamCloses checks that a send that waits for the
// agent's credit returns ErrStreamClosed as soon as only its stream closes.
// The stream gets no credit: only the close ends the wait. The frame is not
// queued, and the connection and a sibling stream stay open.
func TestCreditWaitEndsWhenStreamCloses(t *testing.T) {
	t.Parallel()
	c := NewConn(t.Context(), "device", 1, closeTestLimits)
	s, err := c.Open(t.Context(), "grant-a", "sandbox")
	if err != nil {
		t.Fatal(err)
	}
	sibling, err := c.Open(t.Context(), "grant-b", "sandbox")
	if err != nil {
		t.Fatal(err)
	}
	errCh := startCreditSender(t, s, t.Context())
	select {
	case err := <-errCh:
		t.Fatalf("send returned %v while the stream was open and had no credit", err)
	case <-time.After(50 * time.Millisecond):
	}

	closeReturnsPromptly(t, s, true)
	if err := waitCreditSender(t, errCh, "after its stream closed"); !errors.Is(err, ErrStreamClosed) {
		t.Fatalf("send after its stream closed = %v, want ErrStreamClosed", err)
	}
	for _, f := range queuedFramesOf(c, s.ID) {
		if f.GetKind() != ownsandv1.DataFrameKind_DATA_FRAME_KIND_RELAY_STREAM_OPEN &&
			f.GetRelayStreamClose() == nil {
			t.Fatalf("the closed stream queued a %v frame", f.GetKind())
		}
	}
	if sibling.isClosed() {
		t.Fatal("closing one stream closed its sibling")
	}
	if err := c.ctx.Err(); err != nil {
		t.Fatalf("connection ended: %v", err)
	}
}

// TestSendOnClosedStreamFailsWithoutWaitingForCredit checks that a
// credit-consuming send on an already closed stream returns ErrStreamClosed
// at once instead of waiting for credit, and queues nothing.
func TestSendOnClosedStreamFailsWithoutWaitingForCredit(t *testing.T) {
	t.Parallel()
	c := NewConn(t.Context(), "device", 1, closeTestLimits)
	s, err := c.Open(t.Context(), "grant-a", "sandbox")
	if err != nil {
		t.Fatal(err)
	}
	closeReturnsPromptly(t, s, true)
	before := len(queuedFramesOf(c, s.ID))

	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	start := time.Now()
	if err := s.Send(ctx, raceCreditFrame(s)); !errors.Is(err, ErrStreamClosed) {
		t.Fatalf("send on a closed stream = %v, want ErrStreamClosed", err)
	}
	if time.Since(start) > time.Second {
		t.Fatal("a send on a closed stream waited for credit")
	}
	if got := len(queuedFramesOf(c, s.ID)); got != before {
		t.Fatalf("queued frames of the closed stream = %d, want %d", got, before)
	}
}

// TestCreditWaitKeepsOtherEnds is the control for
// TestCreditWaitEndsWhenStreamCloses: caller cancellation and connection
// close end the wait as before, and credit lets a send on an open stream
// succeed and queue its frame.
func TestCreditWaitKeepsOtherEnds(t *testing.T) {
	t.Parallel()
	t.Run("caller cancel", func(t *testing.T) {
		t.Parallel()
		c := NewConn(t.Context(), "device", 1, closeTestLimits)
		s, err := c.Open(t.Context(), "grant-a", "sandbox")
		if err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithCancel(t.Context())
		errCh := startCreditSender(t, s, ctx)
		cancel()
		if err := waitCreditSender(t, errCh, "after the caller canceled"); !errors.Is(err, context.Canceled) {
			t.Fatalf("send after cancel = %v, want context canceled", err)
		}
		if s.isClosed() {
			t.Fatal("a canceled send closed the stream")
		}
	})
	t.Run("connection close", func(t *testing.T) {
		t.Parallel()
		c := NewConn(t.Context(), "device", 1, closeTestLimits)
		s, err := c.Open(t.Context(), "grant-a", "sandbox")
		if err != nil {
			t.Fatal(err)
		}
		errCh := startCreditSender(t, s, t.Context())
		c.Close(ErrConnClosed)
		if err := waitCreditSender(t, errCh, "after the connection closed"); !errors.Is(err, ErrConnClosed) {
			t.Fatalf("send after connection close = %v, want ErrConnClosed", err)
		}
	})
	t.Run("credit granted", func(t *testing.T) {
		t.Parallel()
		c := NewConn(t.Context(), "device", 1, closeTestLimits)
		s, err := c.Open(t.Context(), "grant-a", "sandbox")
		if err != nil {
			t.Fatal(err)
		}
		errCh := startCreditSender(t, s, t.Context())
		select {
		case err := <-errCh:
			t.Fatalf("send returned %v before credit arrived", err)
		case <-time.After(50 * time.Millisecond):
		}
		if err := s.send.Add(datapath.FrameCost(raceCreditFrame(s))); err != nil {
			t.Fatal(err)
		}
		if err := waitCreditSender(t, errCh, "after credit arrived"); err != nil {
			t.Fatalf("send with credit = %v", err)
		}
		var data int
		for _, f := range queuedFramesOf(c, s.ID) {
			if f.GetExecEvent() != nil {
				data++
			}
		}
		if data != 1 || s.isClosed() {
			t.Fatalf("queued data frames = %d, closed = %v, want 1 and false", data, s.isClosed())
		}
	})
}
