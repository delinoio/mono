// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build linux || darwin

package dataplane

import (
	"context"
	"testing"
	"time"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

// installShutdownConn returns a data plane whose relay serves a manual
// connection for ch and whose relay context Close cancels.
func installShutdownConn(t *testing.T, flush time.Duration, ch *fakeChannel) (*DataPlane, *rconn) {
	t.Helper()
	d, c := installManualConn(t, flush, ch)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	d.relay.ctx, d.relay.cancel = ctx, cancel
	return d, c
}

// TestRelayCloseFinishesBoundedFlushOnOrderlyShutdown checks that Close after
// ChannelLost lets an in-flight flush finish, bounds a stalled flush by the
// flush deadline from the channel loss, and still cancels at once when no
// flush runs.
func TestRelayCloseFinishesBoundedFlushOnOrderlyShutdown(t *testing.T) {
	t.Parallel()
	terminal := &ownsandv1.DataFrame{Kind: ownsandv1.DataFrameKind_DATA_FRAME_KIND_SESSION_END}
	t.Run("released_writer_delivers_frames_and_closes_request_first", func(t *testing.T) {
		t.Parallel()
		ch := newChannel(1)
		d, c := installShutdownConn(t, 30*time.Second, ch)
		if err := c.enqueue(terminal); err != nil {
			t.Fatal(err)
		}
		ch.Close()
		d.ChannelLost(ch)
		closed := make(chan struct{})
		go func() {
			defer close(closed)
			d.Close()
		}()
		// The writer is paused: Close must wait inside the flush window and
		// must not cancel the relay.
		select {
		case <-closed:
			t.Fatal("Close returned while the flush was in flight")
		case <-d.relay.ctx.Done():
			t.Fatal("Close canceled the relay while the flush was in flight")
		case <-time.After(300 * time.Millisecond):
		}
		// Release the writer: it sends the queued frame, reaches the marker
		// and closes the request side, and the control plane ends the call.
		if f := <-c.out; f != terminal {
			t.Fatalf("writer got %v, want the queued terminal frame", f)
		}
		if f := <-c.out; f != nil {
			t.Fatalf("writer got %v, want the nil flush marker", f)
		}
		select {
		case <-d.relay.ctx.Done():
			t.Fatal("Close canceled the relay before the request side closed")
		default:
		}
		c.cancel()
		select {
		case <-closed:
		case <-time.After(5 * time.Second):
			t.Fatal("Close did not return after the flush finished")
		}
		if d.relay.ctx.Err() == nil {
			t.Fatal("Close returned without canceling the relay")
		}
	})
	t.Run("stalled_writer_stops_at_the_flush_deadline", func(t *testing.T) {
		t.Parallel()
		const flush = 600 * time.Millisecond
		ch := newChannel(1)
		d, c := installShutdownConn(t, flush, ch)
		ch.Close()
		lost := time.Now()
		d.ChannelLost(ch)
		d.Close()
		if got := time.Since(lost); got < flush*8/10 || got > flush+2*time.Second {
			t.Fatalf("Close returned after %v, want about %v from the channel loss", got, flush)
		}
		if c.ctx.Err() == nil || d.relay.ctx.Err() == nil {
			t.Fatal("the stalled connection or the relay was not canceled")
		}
	})
	t.Run("no_flush_in_flight_cancels_at_once", func(t *testing.T) {
		t.Parallel()
		ch := newChannel(1)
		d, c := installShutdownConn(t, 30*time.Second, ch)
		start := time.Now()
		d.Close()
		if got := time.Since(start); got > 2*time.Second {
			t.Fatalf("Close without a flush took %v", got)
		}
		if d.relay.ctx.Err() == nil {
			t.Fatal("Close did not cancel the relay")
		}
		if c.ctx.Err() != nil {
			t.Fatal("the connection ended by itself")
		}
	})
}
