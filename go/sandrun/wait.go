// SPDX-License-Identifier: Apache-2.0

package sandrun

import (
	"context"
	"time"

	"connectrpc.com/connect"

	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
)

// IsTerminalState reports whether a request or dev session state is
// terminal: ENDED, CANCELED, EXPIRED or FAILED.
func IsTerminalState(s sandrunv1.RequestState) bool {
	switch s {
	case sandrunv1.RequestState_REQUEST_STATE_ENDED, sandrunv1.RequestState_REQUEST_STATE_CANCELED,
		sandrunv1.RequestState_REQUEST_STATE_EXPIRED, sandrunv1.RequestState_REQUEST_STATE_FAILED:
		return true
	}
	return false
}

// WaitDevSessionParams describes a wait for a dev session.
type WaitDevSessionParams struct {
	OrganizationID string
	DevSessionID   string
	// Interval is the pause between GetDevSession calls. Zero means 2
	// seconds.
	Interval time.Duration
	// RoundUpTimeout advertises the time that remains until the ctx deadline
	// to the server in whole milliseconds rounded up instead of down, so the
	// server does not end a lookup before that deadline. The local deadline
	// does not change.
	RoundUpTimeout bool
}

// WaitDevSession calls GetDevSession repeatedly until the dev session is
// RUNNING or terminal, and returns it. If a successful reply omits the dev
// session, the wait keeps polling and retains the last accepted session.
// If ctx has ended or its deadline has passed before a poll, the wait returns
// the last accepted dev session (or nil) and the context error without calling
// the token source or sending a request. The pause between polls ends no later
// than the ctx deadline. The context error is context.DeadlineExceeded when the
// deadline has passed but ctx.Err() is still nil. If ctx ends, or a poll result arrives at or after the ctx deadline, before
// the wait accepts that result, it returns the last
// accepted dev session (or nil) and ctx.Err(). The same applies if ctx ends
// while the wait decides whether to retry a poll error. An organization ID or
// dev session ID that is not valid UTF-8 returns an invalid_argument error at
// once, before any poll. The wait logs transient failures at debug level and
// retries them at the next poll. Other errors end the wait.
func (c *Client) WaitDevSession(ctx context.Context, p WaitDevSessionParams) (*sandrunv1.DevSession, error) {
	if err := requireValidUTF8("organization ID", p.OrganizationID); err != nil {
		return nil, err
	}
	if err := requireValidUTF8("dev session ID", p.DevSessionID); err != nil {
		return nil, err
	}
	interval := p.Interval
	if interval <= 0 {
		interval = c.timing.waitInterval
	}
	if p.RoundUpTimeout {
		ctx = context.WithValue(ctx, roundUpTimeoutKey{}, true)
	}
	var last *sandrunv1.DevSession
	for {
		// Check before each poll so an already-ended context neither calls the
		// token source nor sends a request. The check includes the absolute
		// deadline, which can pass before ctx.Err() reports it.
		if err := contextEnded(ctx); err != nil {
			return last, err
		}
		res, err := c.devSessions.GetDevSession(ctx, connect.NewRequest(&sandrunv1.GetDevSessionRequest{
			OrganizationId: p.OrganizationID,
			DevSessionId:   p.DevSessionID,
		}))
		if ctxErr := ctx.Err(); ctxErr != nil {
			return last, ctxErr
		}
		// The context's timer can fire after a reply that completed at or past
		// the absolute deadline, so ctx.Err() is still nil here. Treat such a
		// late reply as expired so it cannot replace the last on-time state.
		if dl, ok := ctx.Deadline(); ok && !time.Now().Before(dl) {
			return last, context.DeadlineExceeded
		}
		switch {
		case err == nil:
			session := res.Msg.GetDevSession()
			if session == nil {
				break
			}
			last = session
			if s := last.GetState(); s == sandrunv1.RequestState_REQUEST_STATE_RUNNING || IsTerminalState(s) {
				return last, nil
			}
		case transient(ctx, err):
			c.logger.DebugContext(ctx, "sandrun wait dev session retries", "dev_session_id", p.DevSessionID, "code", codeText(err))
		default:
			// transient also returns false when ctx ended after the check
			// above. Report the caller's context error then, not the poll
			// error.
			if ctxErr := contextEnded(ctx); ctxErr != nil {
				return last, ctxErr
			}
			return last, err
		}
		// End the pause at the deadline so the wait returns on time.
		pause := interval
		if dl, ok := ctx.Deadline(); ok {
			pause = min(pause, time.Until(dl))
		}
		if err := sleep(ctx, pause); err != nil {
			return last, err
		}
	}
}
