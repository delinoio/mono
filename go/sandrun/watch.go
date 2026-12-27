// SPDX-License-Identifier: Apache-2.0

package sandrun

import (
	"context"
	"errors"
	"fmt"
	"time"

	"connectrpc.com/connect"

	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
)

// QueueEventKind is the kind of a WatchQueue event. Keepalive messages never
// reach the caller.
type QueueEventKind int

const (
	// QueueEventRequest carries a request of the snapshot or a changed
	// request.
	QueueEventRequest QueueEventKind = iota + 1
	// QueueEventRunner carries a runner of the snapshot or a changed
	// runner.
	QueueEventRunner
	// QueueEventSnapshotComplete follows the last request and runner of the
	// snapshot that each stream sends first.
	QueueEventSnapshotComplete
	// QueueEventGap reports that the stream ended and WatchQueue
	// reconnects. Changes between the two streams are not reported one by
	// one: the caller reloads its state from the snapshot of the new
	// stream, which follows this event.
	QueueEventGap
)

// String returns the stable identifier of k.
func (k QueueEventKind) String() string {
	switch k {
	case QueueEventRequest:
		return "request"
	case QueueEventRunner:
		return "runner"
	case QueueEventSnapshotComplete:
		return "snapshot_complete"
	case QueueEventGap:
		return "gap"
	}
	return fmt.Sprintf("QueueEventKind(%d)", int(k))
}

// QueueEvent is one event of WatchQueue.
type QueueEvent struct {
	Kind    QueueEventKind
	Request *sandrunv1.Request
	Runner  *sandrunv1.Runner
	// Err is the reason of the reconnect of a QueueEventGap event: nil
	// when the server ended the stream normally (it ends every stream
	// before 14 minutes).
	Err error
	// RetryIn is the delay before the reconnect of a QueueEventGap event.
	RetryIn time.Duration
}

// WatchQueue streams the request and runner changes of an organization to
// handle until ctx ends, handle returns an error, or the watch gets a
// terminal error such as a [CredentialError] or permission_denied. If ctx has
// ended, or its absolute deadline has passed before the context reports it,
// before a stream opens (the first one or a reconnect), it returns ctx.Err() or
// [context.DeadlineExceeded] without calling the token source, sending a
// request or invoking handle. It reconnects after transient errors and normal
// stream ends. It reports a
// QueueEventGap before each reconnect and uses exponential backoff from
// 1 second to 30 seconds. The backoff resets after a stream delivers its
// snapshot. After each successful receive, WatchQueue checks ctx before
// it calls handle. If ctx has ended, or its absolute deadline has passed before the
// context reports it, it closes the stream and returns ctx.Err() or
// [context.DeadlineExceeded]. If ctx ends while WatchQueue decides whether to
// reconnect after a stream error, it returns the context error, not the stream
// error. It checks ctx again after logging a reconnect.
// If ctx has ended or its deadline has passed, it returns that error and skips
// the gap callback and reconnect.
// A callback that has started can finish, and WatchQueue returns its error
// unchanged. An organization ID that is not valid UTF-8 returns an
// invalid_argument error at once, before any request or gap callback.
func (c *Client) WatchQueue(ctx context.Context, organizationID string, handle func(QueueEvent) error) error {
	if err := requireValidUTF8("organization ID", organizationID); err != nil {
		return err
	}
	bo := backoff{min: c.timing.backoffMin, max: c.timing.backoffMax}
	for attempt := 0; ; attempt++ {
		healthy, err := c.watchOnce(ctx, organizationID, handle)
		var he *handlerError
		if errors.As(err, &he) {
			return he.err
		}
		if cerr := contextEnded(ctx); cerr != nil {
			return cerr
		}
		if err != nil && !transient(ctx, err) {
			// transient also returns false when ctx ended after the check
			// above. Report the caller's context error then, not the stream
			// error.
			if cerr := contextEnded(ctx); cerr != nil {
				return cerr
			}
			return err
		}
		if healthy {
			bo.reset()
		}
		delay := bo.next()
		c.logger.DebugContext(ctx, "sandrun watch queue reconnects", "attempt", attempt+1, "delay", delay, "code", codeText(err))
		if err := contextEnded(ctx); err != nil {
			return err
		}
		if herr := handle(QueueEvent{Kind: QueueEventGap, Err: err, RetryIn: delay}); herr != nil {
			return herr
		}
		if err := sleep(ctx, delay); err != nil {
			return err
		}
	}
}

// handlerError marks an error of the caller's handler.
type handlerError struct{ err error }

func (e *handlerError) Error() string { return e.err.Error() }
func (e *handlerError) Unwrap() error { return e.err }

// watchOnce runs one WatchQueue stream. healthy reports that the stream
// delivered its snapshot.
func (c *Client) watchOnce(ctx context.Context, organizationID string, handle func(QueueEvent) error) (healthy bool, _ error) {
	// Check before opening the stream so an already-ended context or an elapsed
	// deadline neither calls the token source nor sends a request.
	if err := contextEnded(ctx); err != nil {
		return false, err
	}
	streamCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	stream, err := c.work.WatchQueue(streamCtx, connect.NewRequest(&sandrunv1.WatchQueueRequest{OrganizationId: organizationID}))
	if err != nil {
		return false, err
	}
	defer stream.Close()
	for stream.Receive() {
		if err := contextEnded(ctx); err != nil {
			return healthy, err
		}
		msg := stream.Msg()
		var ev QueueEvent
		switch {
		case msg.GetRequest() != nil:
			ev = QueueEvent{Kind: QueueEventRequest, Request: msg.GetRequest()}
		case msg.GetRunner() != nil:
			ev = QueueEvent{Kind: QueueEventRunner, Runner: msg.GetRunner()}
		case msg.GetSnapshotComplete() != nil:
			healthy = true
			ev = QueueEvent{Kind: QueueEventSnapshotComplete}
		default:
			continue
		}
		if err := handle(ev); err != nil {
			return healthy, &handlerError{err: err}
		}
	}
	return healthy, stream.Err()
}

// codeText returns the Connect code of err for logs, or "ok".
func codeText(err error) string {
	if err == nil {
		return "ok"
	}
	return connect.CodeOf(err).String()
}

// logGuestCleanupFailure logs a failed guest clean-up command at debug level
// and does nothing when the command ran and exited with 0. An RPC failure logs
// its Connect code as "code" and no exit code, because the command may not have
// run. A command that ran and exited nonzero logs "exit_code" and no "code",
// so it never reads as code=ok.
func (c *Client) logGuestCleanupFailure(ctx context.Context, msg string, s *sandrunv1.DevSession, r *guestResult, err error) {
	switch {
	case err != nil:
		c.logger.DebugContext(ctx, msg, "dev_session_id", s.GetDevSessionId(), "code", codeText(err))
	case r != nil && r.exitCode != 0:
		c.logger.DebugContext(ctx, msg, "dev_session_id", s.GetDevSessionId(), "exit_code", r.exitCode)
	}
}
