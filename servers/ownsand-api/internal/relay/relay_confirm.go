// SPDX-License-Identifier: FSL-1.1-ALv2

package relay

import (
	"context"
	"errors"
	"time"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

// SendConfirmed is SendMetered that returns only after the connection writer
// finished the send of f: the frame is on the wire (or in the transport's
// send path), not only in the outbound queue. A caller uses it when a later
// deadline must start at the moment the peer can first see the frame, for
// example the acceptance timeout of a relay request, because a frame that
// waits in the queue behind a blocked writer is not yet visible to the agent.
//
// If acceptance is positive, the writer also starts the stream's acceptance
// window when the transport send succeeds before the context deadline.
//
// The wait for credit, for a place in the queue and for the writer all end
// when ctx ends or the connection closes. The wait for the writer also ends
// with ErrStreamClosed when the stream closes; ctx and connection failures
// take precedence. A ready result records whether the
// transport finished before the deadline, even if the waiter resumed later.
// The writer publishes the result before it runs onWritten.
// A frame that is queued when ctx ends or its deadline passes is not sent: the
// writer checks both right before it starts the transport send and discards an
// expired frame without a transport write and without accounting (onWritten
// does not run, and the frame's usage registration is released as for any
// discard). A send that already started is not interrupted and keeps its
// outcome. The caller then closes the stream.
func (s *Stream) SendConfirmed(ctx context.Context, f *ownsandv1.DataFrame, onWritten func([]WireWrite), acceptance time.Duration) error {
	deadline, _ := ctx.Deadline()
	w := &confirmedWrite{stream: s, deadline: deadline, acceptance: acceptance, done: make(chan writeResult, 1)}
	// The caller can return and unregister the waiter while the frame is still
	// queued, so the frame itself carries the expiry check for the writer.
	expired := func() error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if !deadline.IsZero() && !time.Now().Before(deadline) {
			return context.DeadlineExceeded
		}
		return nil
	}
	// Register before the frame can reach the writer. The pointer identifies
	// the frame, and a caller never queues the same frame twice.
	s.conn.writeWaiters.Store(f, w)
	defer s.conn.writeWaiters.Delete(f)
	if err := s.sendFrame(ctx, outFrame{frame: f, onWritten: onWritten, expired: expired}); err != nil {
		return err
	}
	return w.wait(ctx)
}

type confirmedWrite struct {
	stream     *Stream
	deadline   time.Time
	acceptance time.Duration
	done       chan writeResult
}

func (w *confirmedWrite) wait(ctx context.Context) error {
	conn := w.stream.conn
	select {
	case result := <-w.done:
		return result.requestError(w.deadline)
	case <-ctx.Done():
	case <-conn.Done():
	case <-w.stream.closedCh:
		// The stream closed (for example by the receive queue limit) while
		// the frame waits for the writer. The request cannot be forwarded
		// any more, so end the wait without the forwarding deadline.
	}
	// Prefer a ready result. Its completion time determines whether the send
	// met the deadline when the result and context expiry are both ready.
	select {
	case result := <-w.done:
		return result.requestError(w.deadline)
	default:
	}
	if conn.ctx.Err() != nil {
		return ErrConnClosed
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return ErrStreamClosed
}

type writeResult struct {
	transportErr error
	completedAt  time.Time
	// skipped is the context error of a frame that expired in the queue. The
	// writer did not send it.
	skipped error
}

// errSendSkipped is returned by sendMeasured for an expired frame that the
// writer discarded without a transport send. It is not a connection failure.
var errSendSkipped = errors.New("relay frame expired before the transport send")

func (r writeResult) requestError(deadline time.Time) error {
	if r.skipped != nil {
		return r.skipped
	}
	if r.transportErr != nil {
		return ErrConnClosed
	}
	if !deadline.IsZero() && !r.completedAt.Before(deadline) {
		return context.DeadlineExceeded
	}
	return nil
}

type execSendProbe struct {
	streamID uint64
	execID   string
	enqueued chan time.Time
	sent     chan time.Time
}

// WatchExecSendForTest observes the queue insertion and successful transport
// send of one Exec frame. Install the probe before releasing the request body.
func (c *Conn) WatchExecSendForTest(streamID uint64, execID string) (enqueued, sent <-chan time.Time) {
	probe := &execSendProbe{
		streamID: streamID,
		execID:   execID,
		enqueued: make(chan time.Time, 1),
		sent:     make(chan time.Time, 1),
	}
	c.execSend.Store(probe)
	return probe.enqueued, probe.sent
}

func (p *execSendProbe) matches(f *ownsandv1.DataFrame) bool {
	return p != nil && f.GetStreamId() == p.streamID &&
		f.GetExecRequest() != nil && f.GetExecRequest().GetExecId() == p.execID
}

func recordExecSendTime(ch chan<- time.Time, at time.Time) {
	select {
	case ch <- at:
	default:
	}
}

// sendMeasured publishes the result of a confirmed send before accounting.
// Only an on-time send starts the acceptance window.
//
// The writer reads the wall completion time and the connection's monotonic
// reading once, right after the transport send and before it takes any lock.
// It records the acceptance start on the stream without a lock, publishes the
// result, and only then takes c.mu to open the window. Waiting for c.mu can
// therefore neither delay the result nor move the start of the window. A
// receipt that dispatch judges between the publication and the lock applies
// the recorded start first (see applyPendingAcceptance), so it is never
// evaluated against an unset window.
//
// A frame whose sender expired while the frame waited in the queue is not
// sent. sendMeasured publishes the context error to the waiter, skips the
// transport send and the byte accounting, and returns errSendSkipped. The
// caller still runs the frame's onDone as for any discard.
func (c *Conn) sendMeasured(of outFrame, send func(*ownsandv1.DataFrame) error) error {
	if of.expired != nil {
		if err := of.expired(); err != nil {
			if v, ok := c.writeWaiters.Load(of.frame); ok {
				if w, _ := v.(*confirmedWrite); w != nil {
					w.done <- writeResult{skipped: err}
				}
			}
			return errSendSkipped
		}
	}
	probe := c.execSend.Load()
	matchesProbe := probe.matches(of.frame)
	v, _ := c.writeWaiters.Load(of.frame)
	if v == nil && !matchesProbe {
		return c.sendCounted(of, send)
	}
	w, _ := v.(*confirmedWrite)
	return c.sendCounted(of, func(f *ownsandv1.DataFrame) error {
		result := writeResult{transportErr: send(f)}
		beginAcceptance := false
		if result.transportErr == nil {
			// Use the same monotonic time domain as context deadlines.
			result.completedAt = time.Now()
			if matchesProbe {
				recordExecSendTime(probe.sent, result.completedAt)
			}
			if w != nil && w.acceptance > 0 && result.requestError(w.deadline) == nil {
				// Read the acceptance clock at completion, not after the
				// lock wait below.
				w.stream.pendingAcceptance.Store(&acceptanceStart{window: w.acceptance, start: c.clk.Elapsed()})
				beginAcceptance = true
			}
		}
		if w != nil {
			w.done <- result
		}
		if beginAcceptance {
			if c.beforeAcceptanceBegin != nil {
				c.beforeAcceptanceBegin()
			}
			c.mu.Lock()
			w.stream.applyPendingAcceptance()
			c.mu.Unlock()
		}
		return result.transportErr
	})
}
