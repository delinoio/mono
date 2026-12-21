// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build linux || darwin

package dataplane

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"google.golang.org/protobuf/types/known/durationpb"

	"github.com/delinoio/mono/go/ownsand/datapath"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

// fakeClock is a controlled relayClock: time moves only when a test advances
// it, and a timer fires, on the advancing goroutine, when the clock reaches it.
type fakeClock struct {
	mu     sync.Mutex
	now    time.Time
	timers []*fakeTimer
}

type fakeTimer struct {
	c       *fakeClock
	when    time.Time
	fn      func()
	stopped bool
	fired   bool
}

func newFakeClock() *fakeClock {
	// time.Now carries a monotonic reading, as the production clock does.
	return &fakeClock{now: time.Now()}
}

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *fakeClock) AfterFunc(d time.Duration, fn func()) stopper {
	c.mu.Lock()
	defer c.mu.Unlock()
	t := &fakeTimer{c: c, when: c.now.Add(d), fn: fn}
	c.timers = append(c.timers, t)
	return t
}

func (t *fakeTimer) Stop() bool {
	t.c.mu.Lock()
	defer t.c.mu.Unlock()
	active := !t.stopped && !t.fired
	t.stopped = true
	return active
}

// activeTimers counts the timers that can still fire.
func (c *fakeClock) activeTimers() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	n := 0
	for _, t := range c.timers {
		if !t.stopped && !t.fired {
			n++
		}
	}
	return n
}

// advanceTo moves the clock to at and fires every timer that is due.
func (c *fakeClock) advanceTo(at time.Time) {
	c.mu.Lock()
	c.now = at
	var due []*fakeTimer
	for _, t := range c.timers {
		if !t.stopped && !t.fired && !t.when.After(at) {
			t.fired = true
			due = append(due, t)
		}
	}
	c.mu.Unlock()
	for _, t := range due {
		t.fn()
	}
}

// deadlineFixture is a revokeFixture whose relay runs on a controlled clock.
// Its grants carry a deadline timer like an installed grant.
type deadlineFixture struct {
	*revokeFixture
	clock *fakeClock
	start time.Time
}

func newDeadlineFixture(t *testing.T, queue int) *deadlineFixture {
	t.Helper()
	f := &deadlineFixture{revokeFixture: newRevokeFixture(t, queue), clock: newFakeClock()}
	f.start = f.clock.Now()
	f.r.clock = f.clock
	return f
}

// armedGrant installs a grant that received its message at the start of the
// test and arms its timer.
func (f *deadlineFixture) armedGrant(deadlineIn time.Duration, ids ...uint64) (*grant, []*rstream) {
	g, streams := f.grant(deadlineIn, f.start, ids...)
	f.r.mu.Lock()
	f.r.armDeadlineTimerLocked(g)
	f.r.mu.Unlock()
	return g, streams
}

func (f *deadlineFixture) installed(g *grant) bool {
	f.r.mu.Lock()
	defer f.r.mu.Unlock()
	return f.r.grants[g.id] == g
}

// drain returns the frames that are queued on the connection.
func (f *deadlineFixture) drain() []*ownsandv1.DataFrame {
	var frames []*ownsandv1.DataFrame
	for {
		select {
		case fr := <-f.c.out:
			frames = append(frames, fr)
		default:
			return frames
		}
	}
}

func wantSingleExpired(t *testing.T, frames []*ownsandv1.DataFrame, streamID uint64) {
	t.Helper()
	if len(frames) != 1 {
		t.Fatalf("got %d frames %v, want one EXPIRED session end", len(frames), frames)
	}
	if frames[0].GetStreamId() != streamID || frames[0].GetSessionEnd().GetReason() != ownsandv1.SessionEndReason_SESSION_END_REASON_EXPIRED {
		t.Fatalf("frame %v, want EXPIRED on stream %d", frames[0], streamID)
	}
}

func dataFrame(f *deadlineFixture, id uint64) *ownsandv1.DataFrame {
	return datapath.MustNewFrame(id, "sandbox", &ownsandv1.RequestAccepted{})
}

// TestRelayEnqueueRefusesAtStreamDeadlineBoundary checks the exact boundary
// of admission: one nanosecond before the stream deadline a frame is queued;
// at the deadline itself the sender is refused, before any timer or sweep ran,
// and the stream ends once with EXPIRED.
func TestRelayEnqueueRefusesAtStreamDeadlineBoundary(t *testing.T) {
	t.Parallel()
	f := newDeadlineFixture(t, 4)
	const deadline = 10 * time.Second
	g, streams := f.armedGrant(deadline, 1)
	st := streams[0]

	// The clock moves without firing the timer, as if the timer goroutine
	// had not run yet.
	f.clock.mu.Lock()
	f.clock.now = f.start.Add(deadline - time.Nanosecond)
	f.clock.mu.Unlock()
	if err := f.r.enqueueStream(st.ctx, st, dataFrame(f, 1)); err != nil {
		t.Fatalf("a frame one nanosecond before the deadline was refused: %v", err)
	}
	if st.ended || !f.installed(g) {
		t.Fatal("the stream ended before its deadline")
	}
	if got := f.drain(); len(got) != 1 {
		t.Fatalf("queued %d frames before the deadline, want 1", len(got))
	}

	f.clock.mu.Lock()
	f.clock.now = f.start.Add(deadline)
	f.clock.mu.Unlock()
	var err error
	within(t, "enqueue at the deadline", func() { err = f.r.enqueueStream(st.ctx, st, dataFrame(f, 1)) })
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("enqueue at the deadline returned %v, want context.DeadlineExceeded", err)
	}
	if !st.ended || st.ctx.Err() == nil {
		t.Fatal("the refused stream was not ended")
	}
	if f.installed(g) {
		t.Fatal("the expired grant stays installed")
	}
	wantSingleExpired(t, f.drain(), 1)
	if f.c.ctx.Err() != nil {
		t.Fatal("expiry with queue space closed the connection")
	}
	if n := f.clock.activeTimers(); n != 0 {
		t.Fatalf("%d deadline timers remain after the grant expired", n)
	}
}

// TestRelayDeadlineReportsOneTerminalOutcome checks that the timer, the
// sweep and a late sender together end a stream once: exactly one EXPIRED
// frame reaches the queue, whichever of them runs first.
func TestRelayDeadlineReportsOneTerminalOutcome(t *testing.T) {
	t.Parallel()
	const deadline = 10 * time.Second
	for _, tc := range []struct {
		name string
		run  func(f *deadlineFixture, g *grant, st *rstream)
	}{
		{"timer then sweep and sender", func(f *deadlineFixture, g *grant, st *rstream) {
			f.clock.advanceTo(f.start.Add(deadline))
			f.r.sweep(f.start.Add(deadline))
			f.r.sweep(f.start.Add(deadline + time.Second))
			_ = f.r.enqueueStream(st.ctx, st, dataFrame(f, 1))
			f.r.expireGrant(g, false)
		}},
		{"sweep then timer", func(f *deadlineFixture, g *grant, st *rstream) {
			f.r.sweep(f.start.Add(deadline))
			f.clock.advanceTo(f.start.Add(deadline))
			f.r.expireGrant(g, true)
		}},
		{"sender then timer and sweep", func(f *deadlineFixture, g *grant, st *rstream) {
			f.clock.mu.Lock()
			f.clock.now = f.start.Add(deadline)
			f.clock.mu.Unlock()
			_ = f.r.enqueueStream(st.ctx, st, dataFrame(f, 1))
			f.clock.advanceTo(f.start.Add(deadline))
			f.r.sweep(f.start.Add(deadline))
		}},
		{"concurrent timer, sweep and sender", func(f *deadlineFixture, g *grant, st *rstream) {
			f.clock.mu.Lock()
			f.clock.now = f.start.Add(deadline)
			f.clock.mu.Unlock()
			var wg sync.WaitGroup
			for _, fn := range []func(){
				func() { f.clock.advanceTo(f.start.Add(deadline)) },
				func() { f.r.sweep(f.start.Add(deadline)) },
				func() { _ = f.r.enqueueStream(st.ctx, st, dataFrame(f, 1)) },
			} {
				wg.Add(1)
				go func() { defer wg.Done(); fn() }()
			}
			wg.Wait()
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newDeadlineFixture(t, 8)
			g, streams := f.armedGrant(deadline, 1)
			within(t, tc.name, func() { tc.run(f, g, streams[0]) })
			wantSingleExpired(t, f.drain(), 1)
			if !streams[0].ended || streams[0].ctx.Err() == nil || f.installed(g) {
				t.Fatal("the stream or its grant was not ended")
			}
			if n := f.clock.activeTimers(); n != 0 {
				t.Fatalf("%d deadline timers remain", n)
			}
		})
	}
}

// TestRelayDeadlineKeepsQueuedFinalResponse checks the terminal guard: a
// stream whose final response is already queued gets no second terminal
// frame at the deadline.
func TestRelayDeadlineKeepsQueuedFinalResponse(t *testing.T) {
	t.Parallel()
	f := newDeadlineFixture(t, 4)
	g, streams := f.armedGrant(10*time.Second, 1)
	st := streams[0]
	final := datapath.MustNewFrame(1, "sandbox", &ownsandv1.ErrorDetail{Code: ownsandv1.ErrorCode_ERROR_CODE_INTERNAL, Message: "done"})
	if err := f.r.enqueueStream(st.ctx, st, final); err != nil {
		t.Fatal(err)
	}
	f.clock.advanceTo(f.start.Add(10 * time.Second))
	got := f.drain()
	if len(got) != 1 || got[0] != final {
		t.Fatalf("queued frames %v, want only the final response", got)
	}
	if !st.ended || f.installed(g) {
		t.Fatal("the stream was not ended at the deadline")
	}
}

// TestRelayDeadlineWakesPendingEnqueue checks that a sender that waits for
// queue space is woken at the deadline by the timer alone, without a sweep:
// the full queue cannot take the terminal frame, so the connection closes, as
// for any other termination on a full queue.
func TestRelayDeadlineWakesPendingEnqueue(t *testing.T) {
	t.Parallel()
	f := newDeadlineFixture(t, 2)
	const deadline = 10 * time.Second
	g, streams := f.armedGrant(deadline, 1)
	st := streams[0]
	f.fillQueue()

	result := make(chan error, 1)
	go func() { result <- f.r.enqueueStream(st.ctx, st, dataFrame(f, 1)) }()
	waitFor(t, "the sender to wait for queue space", func() bool {
		f.r.mu.Lock()
		defer f.r.mu.Unlock()
		return f.c.outSpace != nil
	})
	select {
	case err := <-result:
		t.Fatalf("the sender returned before the deadline: %v", err)
	default:
	}

	// Only the timer runs; nothing sweeps.
	f.clock.advanceTo(f.start.Add(deadline))
	select {
	case err := <-result:
		if err == nil {
			t.Fatal("the woken sender reports success")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the deadline timer did not wake the sender that waits for queue space")
	}
	if !st.ended || f.installed(g) {
		t.Fatal("the stream was not ended at the deadline")
	}
	if f.c.ctx.Err() == nil {
		t.Fatal("the full queue could not take the terminal frame, but the connection stays open")
	}
	if len(f.c.out) != cap(f.c.out) {
		t.Fatalf("the full queue changed: %d queued", len(f.c.out))
	}
}

// TestRelayDeadlineTimerStopsWhenGrantLeaves checks that every way a grant
// leaves the relay disarms its deadline timer, and that an installed grant
// arms one that ends its streams without a sweep.
func TestRelayDeadlineTimerStopsWhenGrantLeaves(t *testing.T) {
	t.Parallel()
	const deadline = 10 * time.Second
	t.Run("revoke", func(t *testing.T) {
		t.Parallel()
		f := newDeadlineFixture(t, 4)
		g, _ := f.armedGrant(deadline, 1)
		f.r.revoke(g.id)
		if n := f.clock.activeTimers(); n != 0 {
			t.Fatalf("%d timers remain after the revocation", n)
		}
		f.clock.advanceTo(f.start.Add(deadline))
		if got := f.drain(); len(got) != 1 || got[0].GetSessionEnd().GetReason() != ownsandv1.SessionEndReason_SESSION_END_REASON_REVOKED {
			t.Fatalf("frames %v, want only the REVOKED session end", got)
		}
	})
	t.Run("channel lost", func(t *testing.T) {
		t.Parallel()
		f := newDeadlineFixture(t, 4)
		f.armedGrant(deadline, 1)
		f.r.channelLost(newChannel(7), f.start)
		if n := f.clock.activeTimers(); n != 0 {
			t.Fatalf("%d timers remain after the channel was lost", n)
		}
	})
	t.Run("sweep release", func(t *testing.T) {
		t.Parallel()
		f := newDeadlineFixture(t, 4)
		idle := f.r.d.timing.GrantIdle
		// The stream deadline is far behind the idle time, so the sweep takes
		// the idle release branch and not the deadline branch, which
		// disarms the timer on its own.
		streamDeadline := idle + 10*time.Minute
		g, _ := f.armedGrant(streamDeadline) // No stream: the idle time releases the grant.
		f.r.mu.Lock()
		g.opened = false // The sweep asks no dispatcher about an unused exec grant.
		g.idleSince = f.start
		f.r.mu.Unlock()
		f.r.sweep(f.start.Add(idle - time.Nanosecond))
		if !f.installed(g) {
			t.Fatal("the sweep released the grant before its idle time")
		}
		if n := f.clock.activeTimers(); n != 1 {
			t.Fatalf("%d timers just before the idle release, want 1", n)
		}
		f.r.sweep(f.start.Add(idle))
		if f.installed(g) {
			t.Fatal("the sweep kept the grant at its idle time")
		}
		if n := f.clock.activeTimers(); n != 0 {
			t.Fatalf("%d timers remain after the idle release", n)
		}
		if !f.start.Add(idle).Before(f.start.Add(streamDeadline)) {
			t.Fatal("the stream deadline is not in the future of the idle release")
		}
		if frames := f.drain(); len(frames) != 0 {
			t.Fatalf("frames %v, want none: the idle release ends no stream", frames)
		}
	})
	t.Run("sweep expiry", func(t *testing.T) {
		t.Parallel()
		f := newDeadlineFixture(t, 4)
		// Control: the stream deadline ends a grant that is not idle yet, and
		// the sweep disarms its timer.
		g, _ := f.armedGrant(deadline)
		f.r.mu.Lock()
		g.opened = false
		g.idleSince = f.start
		f.r.mu.Unlock()
		f.r.sweep(f.start.Add(deadline - time.Nanosecond))
		if !f.installed(g) {
			t.Fatal("the sweep ended the grant before its deadline")
		}
		if n := f.clock.activeTimers(); n != 1 {
			t.Fatalf("%d timers just before the deadline, want 1", n)
		}
		f.r.sweep(f.start.Add(deadline))
		if f.installed(g) {
			t.Fatal("the sweep kept the grant at its deadline")
		}
		if n := f.clock.activeTimers(); n != 0 {
			t.Fatalf("%d timers remain after the deadline", n)
		}
	})
	t.Run("installed grant", func(t *testing.T) {
		t.Parallel()
		f := newDeadlineFixture(t, 4)
		f.r.running = true // No dial loop in this test.
		f.r.conn = nil
		ch := newChannel(7)
		ack := f.r.grant(ch, &ownsandv1.RelayGrant{GrantId: newID(t), SandboxId: "sandbox",
			OperationKind: ownsandv1.RelayOperationKind_RELAY_OPERATION_KIND_EXEC, OperationId: newID(t),
			ExpiresIn: durationpb.New(time.Hour), StreamDeadlineIn: durationpb.New(deadline)})
		if ack.GetResult() != ownsandv1.RelayGrantResult_RELAY_GRANT_RESULT_ACCEPTED {
			t.Fatalf("grant ack %v", ack)
		}
		if n := f.clock.activeTimers(); n != 1 {
			t.Fatalf("%d timers after the grant, want 1", n)
		}
		f.r.mu.Lock()
		g := f.r.grants[ack.GetGrantId()]
		st := &rstream{id: 1, g: g, conn: f.c, ctx: f.c.ctx, cancel: func() {}}
		g.streams[st] = true
		f.c.streams[1] = st
		f.r.mu.Unlock()
		f.clock.advanceTo(f.start.Add(deadline - time.Nanosecond))
		if !f.installed(g) {
			t.Fatal("the grant ended before its deadline")
		}
		f.clock.advanceTo(f.start.Add(deadline))
		if f.installed(g) || !st.ended {
			t.Fatal("the timer did not end the grant and its stream at the deadline")
		}
		wantSingleExpired(t, f.drain(), 1)
	})
}
