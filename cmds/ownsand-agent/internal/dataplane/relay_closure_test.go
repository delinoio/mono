// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build linux || darwin

package dataplane

import (
	"testing"
	"testing/synctest"
	"time"
)

// closeAt closes the channel and records at as its closure time, as an agent
// channel whose receive loop reaches ChannelLost only after a delay does.
func (c *fakeChannel) closeAt(at time.Time) {
	c.mu.Lock()
	c.closedAt = at
	c.mu.Unlock()
	c.Close()
}

// installManualConn returns a data plane whose relay serves c for channel ch.
func installManualConn(t *testing.T, flush time.Duration, ch *fakeChannel) (*DataPlane, *rconn) {
	t.Helper()
	r, c := newManualConn(t, Timing{}, 4)
	c.gen = ch.Generation()
	c.flushDeadline = flush
	d := r.d
	d.sessions = map[string]*session{}
	d.pendingSessions = map[string]*pendingSession{}
	r.grants = map[string]*grant{}
	r.conn = c
	d.relay = r
	return d, c
}

// TestRelayChannelLostCountsFlushBudgetFromChannelClosure checks that a
// ChannelLost call that arrives late (the receive loop was inside a
// synchronous step) cancels a stalled relay connection at the flush deadline
// measured from the closure time, not from the call. A connection whose
// queue drains before the cutoff still closes through the flush marker.
func TestRelayChannelLostCountsFlushBudgetFromChannelClosure(t *testing.T) {
	t.Parallel()
	t.Run("stalled_writer_is_canceled_from_closure", func(t *testing.T) {
		t.Parallel()
		// The fake clock removes the dependence on wall-clock samples: the
		// pause between the recorded closure and the ChannelLost call is
		// modeled with a sleep, and the expected cutoff comes from the
		// recorded closure time. The channel and the connection are created
		// inside the bubble so that their timers use the fake clock.
		synctest.Test(t, func(t *testing.T) {
			const (
				flush = 2 * time.Second
				pause = 150 * time.Millisecond
				// margin separates "just before" from "at" the cutoff.
				margin = time.Millisecond
			)
			ch := newChannel(1)
			d, c := installManualConn(t, flush, ch)
			closedAt := time.Now()
			ch.closeAt(closedAt)
			// The receive loop reaches ChannelLost only after a delay.
			time.Sleep(pause)
			d.ChannelLost(ch)
			// A relay that starts a full flush interval at the call would
			// cancel at closedAt+pause+flush, after this deadline.
			deadline := closedAt.Add(flush)
			time.Sleep(time.Until(deadline) - margin)
			synctest.Wait()
			if c.ctx.Err() != nil {
				t.Fatalf("the stalled connection was canceled %v before the deadline counted from closure", margin)
			}
			time.Sleep(margin)
			synctest.Wait()
			if c.ctx.Err() == nil {
				t.Fatalf("the stalled connection was not canceled at the deadline counted from closure (%v after the call)", time.Since(closedAt.Add(pause)))
			}
		})
	})
	t.Run("draining_queue_closes_through_marker", func(t *testing.T) {
		t.Parallel()
		ch := newChannel(1)
		d, c := installManualConn(t, 30*time.Second, ch)
		got := make(chan bool, 1)
		go func() {
			// The writer drains the queue and reaches the nil flush marker.
			select {
			case f := <-c.out:
				got <- f == nil
				c.cancel()
			case <-c.ctx.Done():
				got <- false
			}
		}()
		ch.closeAt(time.Now().Add(-100 * time.Millisecond))
		start := time.Now()
		d.ChannelLost(ch)
		select {
		case ok := <-got:
			if !ok {
				t.Fatal("the writer did not receive the nil flush marker")
			}
		case <-time.After(5 * time.Second):
			t.Fatal("the flush marker never reached the writer")
		}
		if time.Since(start) > 5*time.Second {
			t.Fatal("a draining connection waited for the flush deadline")
		}
	})
}

// TestRelayEstablishedConnectionIsCanceledFromClosureWithoutChannelLost
// checks that the closure watcher arms the flush deadline when the channel
// closes while ChannelLost is still pending.
func TestRelayEstablishedConnectionIsCanceledFromClosureWithoutChannelLost(t *testing.T) {
	t.Parallel()
	const flush = time.Second
	e := newRelayEnv(t, Timing{FlushDeadline: flush, ReceiveTimeout: time.Hour, KeepaliveInterval: time.Hour, ProbeIdle: time.Hour}, RelayLimits{})
	e.execGrant(e.execReq("/bin/sh", "-c", ":"))
	select {
	case <-e.conns:
	case <-time.After(10 * time.Second):
		t.Fatal("no relay connection")
	}
	e.dp.relay.mu.Lock()
	old := e.dp.relay.conn
	e.dp.relay.mu.Unlock()
	if old == nil {
		t.Fatal("no installed relay connection")
	}
	closed := time.Now()
	e.ch.closeAt(closed)
	select {
	case <-old.ctx.Done():
	case <-time.After(flush + 3*time.Second):
		t.Fatal("the connection kept serving after the channel closed")
	}
	if d := time.Since(closed); d < flush*8/10 {
		t.Fatalf("the connection was canceled after %v, want about %v from closure", d, flush)
	}
}
