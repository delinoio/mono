// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build linux || darwin

package dataplane

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/ops"
)

// waitProbeContext is a stream context that reports the first Done call after
// arm. The relay code that waits for an outbound slot (enqueueStream) evaluates
// ctx.Done() when it enters its select, after ctx.Err() returned nil. A test
// therefore learns, without timing assumptions or goroutine stack parsing,
// that the wait on the stream context has begun. A close that follows cancels
// the wrapped context, which the select observes whether it is already parked
// or has not parked yet.
type waitProbeContext struct {
	context.Context
	armed  atomic.Bool
	waited chan struct{}
	resume <-chan struct{}
	// hidden makes Done report a channel that never closes, while Err still
	// reports the cancellation. A select on Done then cannot take its
	// cancellation case, so a test can force the other cases.
	hidden atomic.Bool
	// gate opens the pause once; see openGate.
	gate sync.Once
	// resumeGate backs resume when pause is used.
	resumeGate chan struct{}
}

// pause makes the first armed Done call block until release.
func (c *waitProbeContext) pause() {
	c.resumeGate = make(chan struct{})
	c.resume = c.resumeGate
}

// hideCancellation stops Done from reporting cancellation until
// showCancellation or release.
func (c *waitProbeContext) hideCancellation() { c.hidden.Store(true) }

// showCancellation makes Done report the cancellation of the wrapped context
// again. It leaves the pause as it is and is safe to call more than once.
func (c *waitProbeContext) showCancellation() { c.hidden.Store(false) }

// openGate lets the paused Done call continue and leaves the cancellation
// mask as it is. A test that forces a queue wake keeps Done masked while it
// opens the gate: the waiting sender then sees only the queue-space case ready
// and must find the stream end with its admission recheck. The method is safe
// to call more than once.
func (c *waitProbeContext) openGate() {
	if c.resumeGate != nil {
		c.gate.Do(func() { close(c.resumeGate) })
	}
}

// release shows cancellation again and then opens the pause. It restores the
// probe for cleanup and is safe to call more than once.
func (c *waitProbeContext) release() {
	c.showCancellation()
	c.openGate()
}

func newWaitProbeContext(parent context.Context) *waitProbeContext {
	return &waitProbeContext{Context: parent, waited: make(chan struct{})}
}

// arm makes the next Done call close the waited channel.
func (c *waitProbeContext) arm() { c.armed.Store(true) }

func (c *waitProbeContext) Done() <-chan struct{} {
	if c.armed.CompareAndSwap(true, false) {
		close(c.waited)
		if c.resume != nil {
			<-c.resume
		}
	}
	if c.hidden.Load() {
		return nil
	}
	return c.Context.Done()
}

// acceptNoticeDispatcher is a dataplane Dispatcher that accepts every request
// at once and then waits for the stream context, like an operation that
// continues until its stream closes. It arms the probe context right before
// it calls OnAccepted, so the first Done call belongs to the notice's wait.
type acceptNoticeDispatcher struct {
	probe *waitProbeContext
	// accepted closes when OnAccepted returned. It shows that the callback
	// returned, not that the operation or its relay worker ended.
	accepted chan struct{}
	// finished closes when Handle returns, after the stream ended.
	finished chan struct{}
}

func newAcceptNoticeDispatcher(probe *waitProbeContext) *acceptNoticeDispatcher {
	return &acceptNoticeDispatcher{probe: probe, accepted: make(chan struct{}), finished: make(chan struct{})}
}

func (d *acceptNoticeDispatcher) Handle(_ context.Context, req ops.Request, _ ops.Sink) ops.Outcome {
	defer close(d.finished)
	d.probe.arm()
	req.OnAccepted()
	close(d.accepted)
	// Wait on the unwrapped context: the probe can hide cancellation from Done.
	<-d.probe.Context.Done()
	return ops.Outcome{}
}

func (d *acceptNoticeDispatcher) ExecEnded(string) bool { return false }

// watchRelayRequestWorker sets the relay's request completion hook and returns
// a channel that closes when a request worker finished its whole tail, after
// the dispatcher returned and the stream ended. Neither of those two signals
// shows that the worker returned. Call it before the request frame reaches the
// relay, and register the join with registerRelayTeardown before that too.
//
// A non-nil hold keeps the worker running after its tail until hold closes,
// so a test controls the end of the worker without a timing assumption.
func watchRelayRequestWorker(r *relay, hold <-chan struct{}) <-chan struct{} {
	done := make(chan struct{})
	r.requestDone = func() {
		if hold != nil {
			<-hold
		}
		close(done)
	}
	return done
}

// relayTeardownBound limits how long a fixture cleanup waits for its senders,
// actions and relay workers to return.
const relayTeardownBound = 5 * time.Second

// registerRelayTeardown registers a cleanup that leaves no sender, terminal
// action or relay worker behind when a fixture fails. Register the join of an
// action before it starts, so a timeout of the action cannot leave it behind.
// See runRelayTeardown for the steps and the bound.
func registerRelayTeardown(t *testing.T, f *revokeFixture, probes []*waitProbeContext, workers []*rstream, joins ...<-chan struct{}) {
	t.Helper()
	t.Cleanup(func() { runRelayTeardown(t, f, probes, workers, relayTeardownBound, joins...) })
}

// runRelayTeardown restores the probes, cancels the connection and the
// streams, frees outbound queue capacity until every blocked queue wait
// returned, then waits for each join channel and for each worker stream to end.
// A leak is reported with t.Errorf after bound.
//
// Freeing queue capacity takes no relay lock, because a sender or action that
// waits for queue space may hold the lock and only free space lets it release
// it. Every later step that needs the relay lock only tries to take it, so a
// holder that never returns cannot hold the teardown past bound.
func runRelayTeardown(t testing.TB, f *revokeFixture, probes []*waitProbeContext, workers []*rstream, bound time.Duration, joins ...<-chan struct{}) {
	t.Helper()
	deadline := time.Now().Add(bound)
	for _, p := range probes {
		p.release()
	}
	f.c.cancel()
	canceled := false
	// step frees queue capacity first, without the relay lock, and then
	// cancels the workers once and publishes the free space under the lock
	// when the lock is available.
	step := func() {
		for drained := false; !drained; {
			select {
			case <-f.c.out:
			default:
				drained = true
			}
		}
		if !f.r.mu.TryLock() {
			return
		}
		defer f.r.mu.Unlock()
		if !canceled {
			for _, st := range workers {
				st.cancel()
			}
			canceled = true
		}
		// This mirrors relay.outboundDequeued, which cannot be called while
		// this goroutine holds the lock. A sender parked on the full queue
		// wakes only on free space.
		if f.c.outSpace != nil {
			close(f.c.outSpace)
			f.c.outSpace = nil
		}
	}
	step()
	for _, j := range joins {
		for waiting := true; waiting; {
			select {
			case <-j:
				waiting = false
			default:
				step()
				if time.Now().After(deadline) {
					t.Errorf("teardown: a sender, dispatcher or terminal action did not return")
					return
				}
				time.Sleep(time.Millisecond)
			}
		}
	}
	for _, st := range workers {
		for {
			step()
			ended := false
			if f.r.mu.TryLock() {
				ended = st.ended
				f.r.mu.Unlock()
			}
			if ended {
				break
			}
			if time.Now().After(deadline) {
				t.Errorf("teardown: relay worker for stream %d did not end the stream", st.id)
				return
			}
			time.Sleep(time.Millisecond)
		}
	}
}

// runRelayAction runs fn on its own goroutine, like within, and fails the test
// when fn does not return in time. The goroutine's completion is registered
// with the fixture teardown before fn starts, so a timeout frees the queue
// capacity that fn may wait for and joins fn instead of leaving it running.
func runRelayAction(t *testing.T, f *revokeFixture, what string, fn func()) {
	t.Helper()
	done := make(chan struct{})
	registerRelayTeardown(t, f, nil, nil, done)
	go func() {
		defer close(done)
		fn()
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatalf("%s waited on the full outbound queue", what)
	}
}

// TestWaitProbeContextOpenGateKeepsCancellationHidden checks the fixture that
// forces the admission recheck: with a canceled parent and a published
// queue-space signal, opening the pause leaves both Done results nil, so the
// queue space is the only case that can be ready, while Err keeps reporting
// the cancellation. Showing cancellation restores the parent's Done channel.
func TestWaitProbeContextOpenGateKeepsCancellationHidden(t *testing.T) {
	t.Parallel()
	parent, cancel := context.WithCancel(context.Background())
	defer cancel()
	probe := newWaitProbeContext(parent)
	probe.pause()
	probe.arm()
	probe.hideCancellation()
	first := make(chan (<-chan struct{}), 1)
	go func() { first <- probe.Done() }()
	select {
	case <-probe.waited:
	case <-time.After(5 * time.Second):
		t.Fatal("the probe did not observe the wait")
	}
	select {
	case <-first:
		t.Fatal("the paused Done call returned before the gate opened")
	default:
	}
	space := make(chan struct{})
	close(space)
	cancel()

	probe.openGate()
	select {
	case done := <-first:
		if done != nil {
			t.Fatal("the resumed Done call returned a channel while cancellation was hidden")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("opening the gate did not resume the paused Done call")
	}
	// Both Done operands of a select are masked: only the queue space is ready.
	select {
	case <-space:
	case <-probe.Done():
		t.Fatal("the select took a cancellation case while cancellation was hidden")
	case <-probe.Done():
		t.Fatal("the select took a cancellation case while cancellation was hidden")
	}
	if err := probe.Err(); !errors.Is(err, context.Canceled) {
		t.Fatalf("Err returned %v while cancellation was hidden, want context.Canceled", err)
	}

	probe.showCancellation()
	select {
	case <-probe.Done():
	default:
		t.Fatal("Done did not report the cancellation after showCancellation")
	}
	if err := probe.Err(); !errors.Is(err, context.Canceled) {
		t.Fatalf("Err returned %v after showCancellation, want context.Canceled", err)
	}
	// release stays safe after the gate and cancellation were restored.
	probe.release()
	probe.release()
}
