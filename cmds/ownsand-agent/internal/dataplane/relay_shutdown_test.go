// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build linux || darwin

package dataplane

import (
	"context"
	"fmt"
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

// queueRead is the outcome of one bounded read from an outbound queue.
type queueRead int

const (
	// queueReadFrame means the queue yielded a value; it may be nil.
	queueReadFrame queueRead = iota
	// queueReadClosed means the queue was closed before it yielded a value.
	queueReadClosed
	// queueReadExpired means the shared deadline fired first.
	queueReadExpired
)

// readQueued receives one value from out and gives up when expiry fires, so
// a missing frame cannot block the test before it reaches its cleanup.
func readQueued(out <-chan *ownsandv1.DataFrame, expiry <-chan time.Time) (*ownsandv1.DataFrame, queueRead) {
	select {
	case f, ok := <-out:
		if !ok {
			return nil, queueReadClosed
		}
		return f, queueReadFrame
	case <-expiry:
		return nil, queueReadExpired
	}
}

// expectTerminalThenMarker reads the terminal frame and then the nil flush
// marker from out under one shared deadline. Each failure names the stage
// that failed. Only a nil value from an open queue counts as the marker.
func expectTerminalThenMarker(out <-chan *ownsandv1.DataFrame, expiry <-chan time.Time, terminal *ownsandv1.DataFrame) error {
	f, status := readQueued(out, expiry)
	switch status {
	case queueReadExpired:
		return fmt.Errorf("terminal frame missing: the queue yielded nothing before the deadline")
	case queueReadClosed:
		return fmt.Errorf("outbound queue closed before the terminal frame")
	}
	if f != terminal {
		return fmt.Errorf("writer got %v, want the queued terminal frame", f)
	}
	f, status = readQueued(out, expiry)
	switch status {
	case queueReadExpired:
		return fmt.Errorf("flush marker missing: the queue yielded nothing before the deadline")
	case queueReadClosed:
		return fmt.Errorf("outbound queue closed where the flush marker was expected")
	}
	if f != nil {
		return fmt.Errorf("writer got %v, want the nil flush marker", f)
	}
	return nil
}

// TestExpectTerminalThenMarkerReportsEachStage checks that the bounded reads
// report a missing terminal frame, a missing marker, a closed queue and a
// non-nil value where the marker belongs as distinct failures.
func TestExpectTerminalThenMarkerReportsEachStage(t *testing.T) {
	t.Parallel()
	terminal := &ownsandv1.DataFrame{Kind: ownsandv1.DataFrameKind_DATA_FRAME_KIND_SESSION_END}
	other := &ownsandv1.DataFrame{Kind: ownsandv1.DataFrameKind_DATA_FRAME_KIND_SESSION_END}
	tests := []struct {
		name string
		feed func(out chan *ownsandv1.DataFrame)
		want string
	}{
		{"healthy", func(out chan *ownsandv1.DataFrame) { out <- terminal; out <- nil }, ""},
		{"missing_terminal", func(out chan *ownsandv1.DataFrame) {}, "terminal frame missing: the queue yielded nothing before the deadline"},
		{"missing_marker", func(out chan *ownsandv1.DataFrame) { out <- terminal }, "flush marker missing: the queue yielded nothing before the deadline"},
		{"closed_before_terminal", func(out chan *ownsandv1.DataFrame) { close(out) }, "outbound queue closed before the terminal frame"},
		{"closed_at_marker", func(out chan *ownsandv1.DataFrame) { out <- terminal; close(out) }, "outbound queue closed where the flush marker was expected"},
		{"frame_at_marker", func(out chan *ownsandv1.DataFrame) { out <- terminal; out <- other }, fmt.Sprintf("writer got %v, want the nil flush marker", other)},
		{"wrong_terminal", func(out chan *ownsandv1.DataFrame) { out <- other }, fmt.Sprintf("writer got %v, want the queued terminal frame", other)},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			out := make(chan *ownsandv1.DataFrame, 4)
			tt.feed(out)
			timer := time.NewTimer(100 * time.Millisecond)
			defer timer.Stop()
			err := expectTerminalThenMarker(out, timer.C, terminal)
			got := ""
			if err != nil {
				got = err.Error()
			}
			if got != tt.want {
				t.Fatalf("got %q, want %q", got, tt.want)
			}
		})
	}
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
		// One local deadline bounds both queue reads. A failure cancels the
		// connection and joins Close within a bounded cleanup window before it
		// reports, so a missing frame cannot hang the subtest.
		readDeadline := time.NewTimer(5 * time.Second)
		defer readDeadline.Stop()
		if err := expectTerminalThenMarker(c.out, readDeadline.C, terminal); err != nil {
			c.cancel()
			select {
			case <-closed:
			case <-time.After(5 * time.Second):
				t.Errorf("Close did not return within the cleanup window after the failure")
			}
			t.Fatal(err)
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
