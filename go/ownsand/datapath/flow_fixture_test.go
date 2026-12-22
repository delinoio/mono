// SPDX-License-Identifier: Apache-2.0

package datapath

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

// flowFixtureFrames is the number of frames that the flow-control fixture
// sends. Frames alternate between a small stdout frame and a maximum-size
// file chunk, so the credit accounting sees both extremes.
const flowFixtureFrames = 200

// flowFixtureDeadline bounds a run that must succeed. It only guards against
// a hang under heavy CI load: a healthy run takes milliseconds.
const flowFixtureDeadline = 30 * time.Second

// flowFixtureStallDeadline bounds a run that must stall. The run ends at this
// deadline by design; the tests assert the diagnostic, never how long it took.
// It is long enough that the sender and the receiver get scheduled and use the
// initial credit before it expires, even on a loaded CI host.
const flowFixtureStallDeadline = time.Second

var (
	// errFlowFixtureStalled marks a run that hit its deadline before the
	// receiver got every frame.
	errFlowFixtureStalled = errors.New("flow-control fixture stalled")
	// errFlowFixtureLateDeadline marks a run whose context ended after the
	// receiver already got every frame. It is not a stall: nothing was missing
	// when the deadline hit, so it never matches errFlowFixtureStalled.
	errFlowFixtureLateDeadline = errors.New("flow-control fixture deadline hit after every frame arrived")
	// errFlowFixtureReceiverStopped marks a run in which the receiver
	// deliberately left before the sender finished.
	errFlowFixtureReceiverStopped = errors.New("flow-control fixture receiver stopped early")
)

// flowFixtureOptions selects a fault for the fixture. The zero value is a
// healthy run.
type flowFixtureOptions struct {
	// withholdCredit makes the credit worker drop every window update, so
	// the sender runs out of credit.
	withholdCredit bool
	// stopAfter makes the receiver return after that many frames; zero
	// means it receives all of them.
	stopAfter int
	// senderFrameLimit makes the sender finish after that many frames. Zero
	// leaves the usual frame count in place.
	senderFrameLimit int
	// senderErr is the error the sender returns after sending its frames.
	senderErr error
	// holdFinalUpdate makes the credit worker keep the update of the last frame
	// pending until the fixture closes the update channel to drain it. It
	// stages the moment in which the receiver reaches the end of the transfer
	// while the final window update is still not applied to the sender.
	holdFinalUpdate bool
	// finalUpdateErr is the error the credit worker returns for the update of
	// the last frame instead of applying it. It implies holdFinalUpdate.
	finalUpdateErr error
	// holdFrames makes the receiver keep the credit of the first frames that
	// many frames: it receives them without releasing them, waits until the
	// sender is blocked on credit, and only then releases all of them. It
	// stages a slow consumer that frees its buffer late. Zero releases every
	// frame at once.
	holdFrames int
	// afterReceive runs on the receiver after it released each frame. It gets
	// the number of frames received so far. A test uses it to end the context
	// at an exact point of the transfer.
	afterReceive func(received int)
	// endFault runs on a worker that exits only because the run context ended.
	// It gets the worker name and the error that reports the end of the run. A
	// non-nil result replaces that error, and so stages a worker that fails on
	// its own while the run ends. A result that merely wraps ctxErr is not an
	// independent failure, so the run still counts as a context end.
	endFault func(worker string, ctxErr error) error
	// beforeJoin runs on the receiver after the context ended and before it
	// joins the workers. A test uses it to stage a worker failure that is
	// published while the fixture joins.
	beforeJoin func()
	// afterCreditDrain runs on the receiver after the credit worker exited in
	// the final drain and before the fixture decides that the run succeeded.
	// A test uses it to end the context at that exact point.
	afterCreditDrain func()
}

// flowFixtureResult reports one fixture run.
type flowFixtureResult struct {
	received int
	// initialCredit is the window that the receiver granted to the sender.
	initialCredit int64
	// senderCredit is the credit that the sender holds after the fixture joined
	// its workers. After a healthy run every consumed byte came back, so it
	// equals initialCredit.
	senderCredit int64
	// senderWaitedForCredit reports that the sender found less credit than its
	// next frame costs and so waited for a window update.
	senderWaitedForCredit bool
	// peakBuffered is the most bytes that the receiver buffered at one time.
	peakBuffered int64
	// heldBuffered is the receiver buffer while it held the credit of the first
	// holdFrames frames. It is zero when the run holds nothing.
	heldBuffered int64
	// buffered is the receiver buffer after the fixture joined its workers.
	// After a healthy run the consumer freed every frame, so it is zero.
	buffered int64
	// running counts the workers that have not exited yet. The fixture joins
	// both workers before it returns, so the count is zero by then.
	running int32
}

type flowFixtureWorkers struct {
	errs    chan error
	running atomic.Int32
	wait    sync.WaitGroup
}

func (w *flowFixtureWorkers) start(ctx context.Context, name string, run func() error, complete func()) {
	w.running.Add(1)
	w.wait.Add(1)
	go func() {
		defer w.wait.Done()
		defer w.running.Add(-1)
		if complete != nil {
			// Publish the worker error before signaling completion.
			defer complete()
		}
		// The fixture reports its own outcome when it cancels a worker, so an
		// error that only reports the end of the context is dropped. Any other
		// error is an independent failure, even when it comes after the context
		// ended, and the receiver must still see it.
		if err := run(); err != nil && (ctx.Err() == nil || !errors.Is(err, ctx.Err())) {
			w.errs <- fmt.Errorf("%s: %w", name, err)
		}
	}()
}

// flowFixtureCtxEndError classifies a run whose context ended. Every return
// that follows the end of the context goes through it, so the diagnostic only
// depends on the frame count: fewer frames than the transfer needs is a stall,
// and a complete transfer is a late deadline.
func flowFixtureCtxEndError(received int, window string, ctxErr error) error {
	if received < flowFixtureFrames {
		return fmt.Errorf("%w: received %d of %d frames; %s: %w",
			errFlowFixtureStalled, received, flowFixtureFrames, window, ctxErr)
	}
	return fmt.Errorf("%w: received all %d frames; %s: %w",
		errFlowFixtureLateDeadline, received, window, ctxErr)
}

// runFlowFixture runs a sender, a credit worker and a slow receiver through a
// pair of windows. The receiver runs on the calling goroutine. Both workers
// always exit and are joined before it returns, whichever way the run ends.
// Worker failures are returned as errors, never raised as panics on the
// worker goroutines. A frame or credit stall ends at the deadline of ctx with
// an error that wraps errFlowFixtureStalled and names the window state. A
// deadline that hits after the receiver got every frame wraps
// errFlowFixtureLateDeadline instead. A run that receives every frame also
// waits for the credit worker to apply the last window update and checks that
// the sender got all of its credit back.
func runFlowFixture(ctx context.Context, opts flowFixtureOptions) (result flowFixtureResult, _ error) {
	recv, err := NewReceiveWindow(MinWindowSize)
	if err != nil {
		return result, err
	}
	send, err := NewSendWindow(recv.InitialWindow())
	if err != nil {
		return result, err
	}

	ctx, cancel := context.WithCancel(ctx)
	frames := make(chan int64, flowFixtureFrames)
	updates := make(chan int64, flowFixtureFrames)
	workerErrs := make(chan error, 2)
	workers := flowFixtureWorkers{errs: workerErrs}
	// creditDone closes after the credit worker exited and published its error.
	creditDone := make(chan struct{})
	var senderWaited atomic.Bool
	// senderBlocked closes when the sender finds less credit than its next
	// frame costs. The receiver only releases held credit after that, so the
	// wait is observed and not guessed with a sleep.
	senderBlocked := make(chan struct{})
	var senderBlockedOnce sync.Once
	// Cancel first and join afterwards, so that a worker blocked on credit or
	// on a channel send always wakes up. The results are named so that this
	// deferred function can set the fields that depend on the joined workers
	// after the return statement has copied the other fields: with an unnamed
	// result the caller would never see them.
	defer func() {
		cancel()
		workers.wait.Wait()
		result.running = workers.running.Load()
		result.initialCredit = recv.InitialWindow()
		result.buffered = recv.Buffered()
		result.senderCredit = send.Available()
		result.senderWaitedForCredit = senderWaited.Load()
	}()

	// endFault stages an independent failure of a worker that exits because the
	// run ended.
	endFault := func(worker string, err error) error {
		if opts.endFault == nil || ctx.Err() == nil || !errors.Is(err, ctx.Err()) {
			return err
		}
		if fault := opts.endFault(worker, err); fault != nil {
			return fault
		}
		return err
	}
	holdFinalUpdate := opts.holdFinalUpdate || opts.finalUpdateErr != nil
	workers.start(ctx, "credit worker", func() error {
		applied := 0
		for {
			select {
			case <-ctx.Done():
				return endFault("credit worker", ctx.Err())
			case inc, ok := <-updates:
				if !ok {
					return nil
				}
				applied++
				if opts.withholdCredit {
					continue
				}
				if holdFinalUpdate && applied == flowFixtureFrames {
					// Keep the final update pending until the fixture closes
					// updates, which only happens when it drains the worker.
					// A fixture that decides the outcome and cancels the worker
					// instead leaves the update unapplied. Nothing is sent after
					// the final update, so anything but a close is a bug.
					select {
					case <-ctx.Done():
						return ctx.Err()
					case _, open := <-updates:
						if open {
							return errors.New("window update after the final one")
						}
					}
					if opts.finalUpdateErr != nil {
						return opts.finalUpdateErr
					}
				}
				if err := send.Add(inc); err != nil {
					return err
				}
			}
		}
	}, func() {
		close(creditDone)
	})
	workers.start(ctx, "sender", func() error {
		frameCount := flowFixtureFrames
		if opts.senderFrameLimit > 0 {
			frameCount = opts.senderFrameLimit
		}
		for i := 0; i < frameCount; i++ {
			f := maxChunkFrame()
			if i%2 == 0 {
				f = MustNewFrame(7, sandboxID, &ownsandv1.ExecEvent{Event: &ownsandv1.ExecEvent_Stdout{Stdout: &ownsandv1.ExecOutput{Data: make([]byte, 1000)}}})
			}
			cost := FrameCost(f)
			// Record the wait before Consume blocks. The check cannot miss a
			// wait: only the credit worker adds credit, and a run that
			// withholds credit never does.
			if send.Available() < cost {
				senderWaited.Store(true)
				senderBlockedOnce.Do(func() { close(senderBlocked) })
			}
			if err := send.Consume(ctx, cost); err != nil {
				return endFault("sender", err)
			}
			select {
			case frames <- cost:
			case <-ctx.Done():
				return endFault("sender", ctx.Err())
			}
		}
		return opts.senderErr
	}, func() {
		close(frames)
	})

	// ctxEnded is the only way out of the receiver loop after the context
	// ended. A worker can fail on its own while the run ends, and it may publish
	// that failure after the receiver saw the end of the context. So it joins
	// the workers first and returns what they published; only a run without an
	// independent failure gets the stall or late-deadline diagnostic. The window
	// state is read before the join, so the diagnostic describes the stall.
	ctxEnded := func() error {
		window := fmt.Sprintf("sender credit available %d, receiver outstanding %d, buffered %d",
			send.Available(), recv.Outstanding(), recv.Buffered())
		ended := flowFixtureCtxEndError(result.received, window, ctx.Err())
		if opts.beforeJoin != nil {
			opts.beforeJoin()
		}
		cancel()
		workers.wait.Wait()
		var failures []error
		for {
			select {
			case err := <-workerErrs:
				failures = append(failures, err)
				continue
			default:
			}
			break
		}
		if len(failures) > 0 {
			return errors.Join(failures...)
		}
		return ended
	}
	// drainCreditWorker ends a healthy run. The receiver is the only producer of
	// updates, so closing the channel lets the credit worker apply every queued
	// update and exit on its own. Joining it without a cancel keeps the last
	// update from being dropped, and a failure of the worker still reaches the
	// outcome. Failed runs keep the cancel-then-join path in the deferred
	// function.
	drainCreditWorker := func() error {
		close(updates)
		select {
		case <-creditDone:
		case <-ctx.Done():
			return ctxEnded()
		}
		if opts.afterCreditDrain != nil {
			opts.afterCreditDrain()
		}
		select {
		case err := <-workerErrs:
			return err
		default:
		}
		// The select above can take creditDone when the context has also
		// ended, so check the context again before reporting success.
		if ctx.Err() != nil {
			return ctxEnded()
		}
		if got, want := send.Available(), recv.InitialWindow(); got != want {
			return fmt.Errorf("sender credit not restored after the transfer: available %d, want %d", got, want)
		}
		return nil
	}
	// waitSenderBlocked runs while the receiver holds credit. It waits until the
	// sender reports that it lacks credit for its next frame. Nothing can free
	// credit before the receiver releases the held frames, so the sender then
	// stays blocked, and no frame may reach the receiver in the meantime.
	waitSenderBlocked := func() error {
		select {
		case <-senderBlocked:
		case err := <-workerErrs:
			return err
		case <-ctx.Done():
			return ctxEnded()
		}
		select {
		case <-frames:
			return errors.New("a frame arrived while the receiver held the credit of earlier frames")
		default:
		}
		return nil
	}
	// held lists the costs of the frames that the receiver has not released.
	var held []int64
	// released counts the frames that the receiver freed.
	released := 0
	for {
		select {
		case err := <-workerErrs:
			return result, err
		case <-ctx.Done():
			return result, ctxEnded()
		case cost, ok := <-frames:
			if !ok {
				// The sender finished. Report its failure, if any, before
				// the frame count.
				select {
				case err := <-workerErrs:
					return result, err
				default:
				}
				// A sender that ended because the run ended did not fail.
				if ctx.Err() != nil {
					return result, ctxEnded()
				}
				if result.received != flowFixtureFrames {
					return result, fmt.Errorf("received %d of %d frames", result.received, flowFixtureFrames)
				}
				return result, drainCreditWorker()
			}
			if err := recv.Receive(cost); err != nil {
				return result, err
			}
			if buffered := recv.Buffered(); buffered > recv.InitialWindow() {
				return result, fmt.Errorf("buffer exceeded: buffered %d, capacity %d", buffered, recv.InitialWindow())
			}
			result.peakBuffered = max(result.peakBuffered, recv.Buffered())
			result.received++
			if result.received <= opts.holdFrames {
				// Keep the credit of this frame. When the last frame to hold
				// arrives, wait for the sender to block on credit and free all
				// of them together.
				held = append(held, cost)
				if len(held) < opts.holdFrames {
					continue
				}
				result.heldBuffered = recv.Buffered()
				if err := waitSenderBlocked(); err != nil {
					return result, err
				}
			} else {
				held = append(held[:0], cost)
			}
			// Free the held frames, or only this frame when nothing is held.
			for _, freed := range held {
				inc, err := recv.Release(freed)
				if err != nil {
					return result, err
				}
				released++
				if opts.stopAfter > 0 && released >= opts.stopAfter {
					return result, errFlowFixtureReceiverStopped
				}
				if opts.afterReceive != nil {
					opts.afterReceive(released)
				}
				select {
				case updates <- inc:
				case <-ctx.Done():
					return result, ctxEnded()
				}
			}
			held = held[:0]
		}
	}
}

// TestFlowControlEndToEnd runs a sender and a slow receiver through a pair
// of windows and checks that the receiver never buffers more than its
// capacity.
func TestFlowControlEndToEnd(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), flowFixtureDeadline)
	defer cancel()
	result, err := runFlowFixture(ctx, flowFixtureOptions{})
	if err != nil {
		t.Fatalf("flow-control fixture: %v", err)
	}
	if result.received != flowFixtureFrames {
		t.Fatalf("received %d frames, want %d", result.received, flowFixtureFrames)
	}
	if result.running != 0 {
		t.Fatalf("%d workers still running after the fixture returned", result.running)
	}
	if largest := FrameCost(maxChunkFrame()); result.peakBuffered != largest {
		t.Fatalf("peak buffered = %d, want one frame (%d) when every frame is released at once", result.peakBuffered, largest)
	}
	if result.initialCredit != MinWindowSize || result.senderCredit != result.initialCredit {
		t.Fatalf("sender credit after the transfer = %d, want the initial window %d", result.senderCredit, MinWindowSize)
	}
}

// TestFlowControlDelayedCreditRelease holds the credit of the first small,
// large and small frames, so the receiver buffers more than one frame. The
// next large frame no longer fits in the window, so the sender must wait until
// the receiver releases the held credit, and then the transfer finishes.
func TestFlowControlDelayedCreditRelease(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), flowFixtureDeadline)
	defer cancel()
	const held = 3
	result, err := runFlowFixture(ctx, flowFixtureOptions{holdFrames: held})
	if err != nil {
		t.Fatalf("flow-control fixture: %v", err)
	}
	largest := FrameCost(maxChunkFrame())
	if result.heldBuffered <= largest || result.heldBuffered > result.initialCredit {
		t.Fatalf("buffered while holding = %d, want more than the largest frame %d and at most the window %d",
			result.heldBuffered, largest, result.initialCredit)
	}
	if result.peakBuffered != result.heldBuffered {
		t.Fatalf("peak buffered = %d, want the held buffer %d", result.peakBuffered, result.heldBuffered)
	}
	if !result.senderWaitedForCredit {
		t.Fatal("the sender never waited for the held credit")
	}
	if result.received != flowFixtureFrames {
		t.Fatalf("received %d frames, want %d", result.received, flowFixtureFrames)
	}
	if result.buffered != 0 {
		t.Fatalf("buffered %d bytes after the transfer, want 0", result.buffered)
	}
	if result.running != 0 {
		t.Fatalf("%d workers still running after the fixture returned", result.running)
	}
	if result.senderCredit != result.initialCredit {
		t.Fatalf("sender credit after the transfer = %d, want the initial window %d", result.senderCredit, result.initialCredit)
	}
}

func TestFlowControlFixtureSenderErrorBeforeClose(t *testing.T) {
	frames := make(chan int64)
	workerErrs := make(chan error, 2)
	workers := flowFixtureWorkers{errs: workerErrs}
	cause := errors.New("injected sender failure")
	var queuedErr error
	workers.start(t.Context(), "sender", func() error {
		return cause
	}, func() {
		select {
		case queuedErr = <-workerErrs:
		default:
		}
		close(frames)
	})
	workers.wait.Wait()

	select {
	case <-frames:
	default:
		t.Fatal("sender did not close frames")
	}
	if !errors.Is(queuedErr, cause) || queuedErr.Error() != "sender: "+cause.Error() {
		t.Fatalf("error queued before closing frames = %v, want wrapped sender error", queuedErr)
	}
	if running := workers.running.Load(); running != 0 {
		t.Fatalf("%d workers still running after the join", running)
	}
}

// flowFixtureCreditStallProblem returns why a run is not the stall of a sender
// that used its initial credit and then waited for a window update that never
// came, or an empty string when it is one.
func flowFixtureCreditStallProblem(result flowFixtureResult, err error) string {
	switch {
	case !errors.Is(err, errFlowFixtureStalled) || !errors.Is(err, context.DeadlineExceeded):
		return "not a stall at the deadline"
	case !result.senderWaitedForCredit:
		return "the sender never waited for credit"
	case result.received == 0:
		return "the sender did not use its initial credit first"
	case result.received >= flowFixtureFrames:
		return "the receiver got every frame"
	}
	return ""
}

// TestFlowControlFixtureFaults checks the diagnostic and worker cleanup for
// each failed transfer.
func TestFlowControlFixtureFaults(t *testing.T) {
	t.Run("sender failure retains its cause", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(context.Background(), flowFixtureDeadline)
		defer cancel()
		cause := errors.New("injected sender failure")
		result, err := runFlowFixture(ctx, flowFixtureOptions{senderFrameLimit: 1, senderErr: cause})
		if !errors.Is(err, cause) || err.Error() != "sender: "+cause.Error() {
			t.Fatalf("sender failure: want wrapped sender error, got %v", err)
		}
		if result.running != 0 {
			t.Fatalf("%d workers still running after the fixture returned", result.running)
		}
	})
	t.Run("short transfer without a sender error reports the count", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(context.Background(), flowFixtureDeadline)
		defer cancel()
		result, err := runFlowFixture(ctx, flowFixtureOptions{senderFrameLimit: 1})
		if want := fmt.Sprintf("received 1 of %d frames", flowFixtureFrames); err == nil || err.Error() != want {
			t.Fatalf("short transfer: want %q, got %v", want, err)
		}
		if result.received != 1 || result.running != 0 {
			t.Fatalf("result = %+v, want one received frame and zero running workers", result)
		}
	})
	t.Run("withheld credit stalls the sender", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(context.Background(), flowFixtureStallDeadline)
		defer cancel()
		result, err := runFlowFixture(ctx, flowFixtureOptions{withholdCredit: true})
		if problem := flowFixtureCreditStallProblem(result, err); problem != "" {
			t.Fatalf("withheld credit: %s (error %v, result %+v)", problem, err, result)
		}
		if result.running != 0 {
			t.Fatalf("%d workers still running after the fixture returned", result.running)
		}
	})
	t.Run("a deadline before the sender starts is not a credit stall", func(t *testing.T) {
		// The sender never uses its credit, so this run ends in a stall
		// diagnostic without any credit wait. The withheld-credit check must
		// reject it instead of accepting it as the stall that it looks for.
		ctx, cancel := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
		defer cancel()
		result, err := runFlowFixture(ctx, flowFixtureOptions{withholdCredit: true})
		if !errors.Is(err, errFlowFixtureStalled) || !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("expired context: want a stall at the deadline, got %v", err)
		}
		if result.received != 0 || result.senderWaitedForCredit {
			t.Fatalf("result = %+v, want no frame and no credit wait", result)
		}
		if flowFixtureCreditStallProblem(result, err) == "" {
			t.Fatalf("an expired context satisfied the withheld-credit check: %+v", result)
		}
		if result.running != 0 {
			t.Fatalf("%d workers still running after the fixture returned", result.running)
		}
	})
	t.Run("early receiver exit joins the workers", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(context.Background(), flowFixtureDeadline)
		defer cancel()
		result, err := runFlowFixture(ctx, flowFixtureOptions{stopAfter: 3})
		if !errors.Is(err, errFlowFixtureReceiverStopped) {
			t.Fatalf("early exit: want the receiver-stopped error, got %v", err)
		}
		if result.received != 3 {
			t.Fatalf("received %d frames, want 3", result.received)
		}
		if result.running != 0 {
			t.Fatalf("%d workers still running after the fixture returned", result.running)
		}
	})
	t.Run("an ended context reports a stall", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		result, err := runFlowFixture(ctx, flowFixtureOptions{})
		if !errors.Is(err, errFlowFixtureStalled) || !errors.Is(err, context.Canceled) {
			t.Fatalf("ended context: want a stall, got %v", err)
		}
		if result.running != 0 {
			t.Fatalf("%d workers still running after the fixture returned", result.running)
		}
	})
}

// TestFlowControlFixtureWorkerFailureAfterContextEnd checks that a worker
// failure that has nothing to do with the end of the run survives the end of
// the run, for each worker and for both ways the receiver can meet it: queued
// before the receiver joins the workers, and published while it joins them.
func TestFlowControlFixtureWorkerFailureAfterContextEnd(t *testing.T) {
	for _, worker := range []string{"sender", "credit worker"} {
		t.Run(worker+" failure queued before the join", func(t *testing.T) {
			// Not a deterministic ordering: the worker queues its failure while the
			// receiver sees the ended context, so the receiver may meet it first
			// in the loop, or only after the join. Every ordering must return it.
			for i := 0; i < 100; i++ {
				cause := errors.New("injected independent failure")
				ctx, cancel := context.WithCancel(context.Background())
				cancel()
				result, err := runFlowFixture(ctx, flowFixtureOptions{
					endFault: func(name string, _ error) error {
						if name == worker {
							return cause
						}
						return nil
					},
				})
				if !errors.Is(err, cause) || err.Error() != worker+": "+cause.Error() {
					t.Fatalf("run %d: want the wrapped %s failure, got %v", i, worker, err)
				}
				if errors.Is(err, errFlowFixtureStalled) {
					t.Fatalf("run %d: an independent failure was reported as a stall: %v", i, err)
				}
				if result.running != 0 {
					t.Fatalf("run %d: %d workers still running after the fixture returned", i, result.running)
				}
			}
		})
		t.Run(worker+" failure published while the receiver joins", func(t *testing.T) {
			cause := errors.New("injected independent failure")
			// The worker holds its failure back until the receiver is about to join
			// the workers, so the receiver cannot find it before the join.
			gate := make(chan struct{})
			var gateOnce sync.Once
			ctx, cancel := context.WithCancel(context.Background())
			cancel()
			result, err := runFlowFixture(ctx, flowFixtureOptions{
				endFault: func(name string, _ error) error {
					if name != worker {
						return nil
					}
					select {
					case <-gate:
						return cause
					case <-time.After(flowFixtureDeadline):
						return errors.New("the receiver never reached the join")
					}
				},
				beforeJoin: func() { gateOnce.Do(func() { close(gate) }) },
			})
			if !errors.Is(err, cause) || err.Error() != worker+": "+cause.Error() {
				t.Fatalf("want the wrapped %s failure, got %v", worker, err)
			}
			if result.running != 0 {
				t.Fatalf("%d workers still running after the fixture returned", result.running)
			}
		})
	}
	t.Run("a failure that only wraps the context error is still a stall", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		result, err := runFlowFixture(ctx, flowFixtureOptions{
			endFault: func(name string, ctxErr error) error {
				return fmt.Errorf("%s cleanup: %w", name, ctxErr)
			},
		})
		if !errors.Is(err, errFlowFixtureStalled) || !errors.Is(err, context.Canceled) {
			t.Fatalf("want a stall at the cancel, got %v", err)
		}
		if result.received != 0 || result.running != 0 {
			t.Fatalf("result = %+v, want no frame and zero running workers", result)
		}
	})
}

func TestFlowControlFixtureCtxEndError(t *testing.T) {
	for _, tc := range []struct {
		name         string
		received     int
		wantStalled  bool
		wantLateOnly bool
	}{
		{name: "no frame", received: 0, wantStalled: true},
		{name: "one frame short", received: flowFixtureFrames - 1, wantStalled: true},
		{name: "every frame", received: flowFixtureFrames, wantLateOnly: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := flowFixtureCtxEndError(tc.received, "window state", context.DeadlineExceeded)
			if !errors.Is(err, context.DeadlineExceeded) {
				t.Fatalf("error %v does not wrap the context error", err)
			}
			if got := errors.Is(err, errFlowFixtureStalled); got != tc.wantStalled {
				t.Fatalf("errors.Is(stalled) = %t, want %t for %v", got, tc.wantStalled, err)
			}
			if got := errors.Is(err, errFlowFixtureLateDeadline); got != tc.wantLateOnly {
				t.Fatalf("errors.Is(late deadline) = %t, want %t for %v", got, tc.wantLateOnly, err)
			}
		})
	}
}

// TestFlowControlFixtureDeadlineAfterEveryFrame ends the context right after
// the receiver got the last frame. Nothing is missing then, so the run reports
// a late deadline and not a stall.
func TestFlowControlFixtureDeadlineAfterEveryFrame(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), flowFixtureStallDeadline)
	defer cancel()
	result, err := runFlowFixture(ctx, flowFixtureOptions{afterReceive: func(received int) {
		if received == flowFixtureFrames {
			// The run context is a child of ctx, so waiting for ctx is waiting
			// for the real deadline to hit at this exact point.
			<-ctx.Done()
		}
	}})
	if !errors.Is(err, errFlowFixtureLateDeadline) || !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("deadline after every frame: want the late-deadline error, got %v", err)
	}
	if errors.Is(err, errFlowFixtureStalled) {
		t.Fatalf("deadline after every frame was reported as a stall: %v", err)
	}
	if result.received != flowFixtureFrames || result.running != 0 {
		t.Fatalf("result = %+v, want every frame received and zero running workers", result)
	}
}

// TestFlowControlFixtureFinalUpdate stages the end of the transfer with the
// window update of the last frame still pending in the credit worker.
func TestFlowControlFixtureFinalUpdate(t *testing.T) {
	t.Run("a pending final update is applied before success", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(context.Background(), flowFixtureDeadline)
		defer cancel()
		result, err := runFlowFixture(ctx, flowFixtureOptions{holdFinalUpdate: true})
		if err != nil {
			t.Fatalf("pending final update: %v", err)
		}
		if result.received != flowFixtureFrames {
			t.Fatalf("received %d frames, want %d", result.received, flowFixtureFrames)
		}
		if result.senderCredit != result.initialCredit {
			t.Fatalf("sender credit = %d, want the initial window %d", result.senderCredit, result.initialCredit)
		}
		if result.running != 0 {
			t.Fatalf("%d workers still running after the fixture returned", result.running)
		}
	})
	t.Run("a context that ends during the final drain is a late deadline", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		result, err := runFlowFixture(ctx, flowFixtureOptions{holdFinalUpdate: true, afterCreditDrain: cancel})
		if !errors.Is(err, errFlowFixtureLateDeadline) || !errors.Is(err, context.Canceled) {
			t.Fatalf("context end during the drain: want the late-deadline error, got %v", err)
		}
		if errors.Is(err, errFlowFixtureStalled) {
			t.Fatalf("context end during the drain was reported as a stall: %v", err)
		}
		if result.received != flowFixtureFrames || result.running != 0 {
			t.Fatalf("result = %+v, want every frame received and zero running workers", result)
		}
	})
	t.Run("a failing final update wins over a context end during the drain", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		cause := errors.New("injected final update failure")
		result, err := runFlowFixture(ctx, flowFixtureOptions{finalUpdateErr: cause, afterCreditDrain: cancel})
		if !errors.Is(err, cause) || errors.Is(err, errFlowFixtureLateDeadline) {
			t.Fatalf("want the credit worker error, got %v", err)
		}
		if result.running != 0 {
			t.Fatalf("%d workers still running after the fixture returned", result.running)
		}
	})
	t.Run("a failing final update fails the run", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(context.Background(), flowFixtureDeadline)
		defer cancel()
		cause := errors.New("injected final update failure")
		result, err := runFlowFixture(ctx, flowFixtureOptions{finalUpdateErr: cause})
		if !errors.Is(err, cause) || err.Error() != "credit worker: "+cause.Error() {
			t.Fatalf("failing final update: want the wrapped credit worker error, got %v", err)
		}
		if result.received != flowFixtureFrames || result.running != 0 {
			t.Fatalf("result = %+v, want every frame received and zero running workers", result)
		}
	})
}
