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

var (
	// errFlowFixtureStalled marks a run that hit its deadline before the
	// receiver got every frame.
	errFlowFixtureStalled = errors.New("flow-control fixture stalled")
	// errFlowFixtureLateDeadline marks a run whose context ended after the
	// receiver already got every frame. It is not a stall: nothing was missing
	// when the deadline hit, so it never matches errFlowFixtureStalled.
	errFlowFixtureLateDeadline = errors.New("flow-control fixture deadline hit after every frame arrived")
)

// flowFixtureOptions selects a scenario for the fixture. The zero value is a
// run that releases every frame at once.
type flowFixtureOptions struct {
	// holdFrames makes the receiver keep the credit of the first frames that
	// many frames: it receives them without releasing them, waits until the
	// sender is blocked on credit, and only then releases all of them. It
	// stages a slow consumer that frees its buffer late. Zero releases every
	// frame at once.
	holdFrames int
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

	workers.start(ctx, "credit worker", func() error {
		for {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case inc, ok := <-updates:
				if !ok {
					return nil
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
		for i := 0; i < flowFixtureFrames; i++ {
			f := maxChunkFrame()
			if i%2 == 0 {
				f = MustNewFrame(7, sandboxID, &ownsandv1.ExecEvent{Event: &ownsandv1.ExecEvent_Stdout{Stdout: &ownsandv1.ExecOutput{Data: make([]byte, 1000)}}})
			}
			cost := FrameCost(f)
			// Record the wait before Consume blocks. Only the credit worker
			// adds credit.
			if send.Available() < cost {
				senderWaited.Store(true)
				senderBlockedOnce.Do(func() { close(senderBlocked) })
			}
			if err := send.Consume(ctx, cost); err != nil {
				return err
			}
			select {
			case frames <- cost:
			case <-ctx.Done():
				return ctx.Err()
			}
		}
		return nil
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
	t.Parallel()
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
	t.Parallel()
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
