// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build linux || darwin

package dataplane

import (
	"context"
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
	// gate opens the pause once; see release.
	gate sync.Once
	// resumeGate backs resume when pause is used.
	resumeGate chan struct{}
}

// pause makes the first armed Done call block until release.
func (c *waitProbeContext) pause() {
	c.resumeGate = make(chan struct{})
	c.resume = c.resumeGate
}

// hideCancellation stops Done from reporting cancellation until release.
func (c *waitProbeContext) hideCancellation() { c.hidden.Store(true) }

// release opens the pause and shows cancellation again. It is safe to call
// more than once.
func (c *waitProbeContext) release() {
	c.hidden.Store(false)
	if c.resumeGate != nil {
		c.gate.Do(func() { close(c.resumeGate) })
	}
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

// registerRelayTeardown registers a cleanup that leaves no sender or relay
// worker behind when a fixture fails. In order, it opens the probe gates,
// cancels the connection and the streams, frees outbound queue capacity until
// every blocked queue wait returned, then waits for each join channel and for
// each worker stream to end. A leak is reported with t.Errorf after a bound.
func registerRelayTeardown(t *testing.T, f *revokeFixture, probes []*waitProbeContext, workers []*rstream, joins ...<-chan struct{}) {
	t.Helper()
	t.Cleanup(func() {
		for _, p := range probes {
			p.release()
		}
		f.c.cancel()
		f.r.mu.Lock()
		for _, st := range workers {
			st.cancel()
		}
		f.r.mu.Unlock()
		deadline := time.Now().Add(5 * time.Second)
		for _, j := range joins {
			for waiting := true; waiting; {
				select {
				case <-j:
					waiting = false
				default:
					// A sender parked on the full queue wakes only on free space.
					for len(f.c.out) > 0 {
						<-f.c.out
					}
					f.r.outboundDequeued(f.c)
					if time.Now().After(deadline) {
						t.Errorf("teardown: a sender or dispatcher did not return")
						return
					}
					time.Sleep(time.Millisecond)
				}
			}
		}
		for _, st := range workers {
			for {
				f.r.mu.Lock()
				ended := st.ended
				f.r.mu.Unlock()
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
	})
}
