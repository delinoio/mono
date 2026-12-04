// SPDX-License-Identifier: FSL-1.1-ALv2

package relay

import (
	"time"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

// streamAcceptance tracks admission on the connection's monotonic clock.
// The writer starts the window, and the reader updates it in receive order
// so a later large frame cannot change the decision for an earlier notice.
type streamAcceptance struct {
	window time.Duration
	// start is the connection time at which the writer opened the window.
	start    time.Duration
	deadline time.Duration
	resolved bool
}

func (a streamAcceptance) expired(now time.Duration) bool {
	return a.window > 0 && !a.resolved && now >= a.deadline
}

// begin opens the window at now. The caller holds Conn.mu.
func (a *streamAcceptance) begin(window, now time.Duration) {
	a.window = window
	a.start = now
	a.deadline = now + window
}

// extend moves the deadline to receivedAt plus the window. The reader samples
// receivedAt before it takes Conn.mu, so the writer can open a newer window
// in between. A receipt from before the window started says nothing about
// activity inside it and must not shorten it, and an extension never lowers
// the deadline.
func (a *streamAcceptance) extend(receivedAt time.Duration) {
	if a.window <= 0 || a.resolved || receivedAt < a.start || receivedAt >= a.deadline {
		return
	}
	a.deadline = max(a.deadline, receivedAt+a.window)
}

// recordStreamReceipt applies the receipt of a frame. openAtReceipt reports
// whether the source stream was open when the reader sampled receivedAt. A
// large frame of such a stream extends the other windows even if the stream
// closed before this bookkeeping; the frame itself is then dropped. A frame of
// a stream that was closed or unknown at receipt changes nothing.
func (c *Conn) recordStreamReceipt(f *ownsandv1.DataFrame, size int, receivedAt time.Duration, receivedWall int64, openAtReceipt bool) *Stream {
	c.mu.Lock()
	defer c.mu.Unlock()
	if openAtReceipt && size >= LargeFrameBytes {
		c.lastLarge.Store(receivedWall)
		for _, stream := range c.streams {
			stream.acceptance.extend(receivedAt)
		}
	}
	s := c.streams[f.GetStreamId()]
	if s == nil || s.isClosed() {
		return nil
	}
	if !s.acceptance.expired(receivedAt) {
		switch f.GetKind() {
		case ownsandv1.DataFrameKind_DATA_FRAME_KIND_REQUEST_ACCEPTED,
			ownsandv1.DataFrameKind_DATA_FRAME_KIND_SESSION_END,
			ownsandv1.DataFrameKind_DATA_FRAME_KIND_ERROR:
			// An agent can end the stream as soon as it sees the open
			// frame, or reply before the writer returns from the send.
			s.acceptance.resolved = true
		}
	}
	return s
}

// AcceptanceExpired reports whether a forwarded request ran out of time
// before the connection received an acceptance or terminal frame. Once a
// timely reply arrives, caller response backpressure cannot change the result.
func (s *Stream) AcceptanceExpired() bool {
	c := s.conn
	c.mu.Lock()
	defer c.mu.Unlock()
	c.receiptMu.Lock()
	defer c.receiptMu.Unlock()
	// An earlier stream receipt may resolve this stream or extend its
	// window. Let the reader finish processing it before reporting expiry.
	return s.acceptance.expired(c.clk.Elapsed()) &&
		!(c.pendingReceipt && c.receiptElapsed < s.acceptance.deadline)
}
