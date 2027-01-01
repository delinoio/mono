// SPDX-License-Identifier: FSL-1.1-ALv2

package api

import (
	"context"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

// SetAfterOpenSession sets a callback that every OpenSession call runs with
// its session ID as its last step, after the abandon cleanup. It lets the
// external api_test package wait for the handler itself, not only for the
// client call, to finish. Nil removes the callback.
func (p *DataPlane) SetAfterOpenSession(fn func(sessionID string)) {
	if fn == nil {
		p.afterOpenSession.Store(nil)
		return
	}
	p.afterOpenSession.Store(&fn)
}

// SetDuringAbandon sets a callback that the abandon cleanup of OpenSession
// runs before its own revocation. The callback gets the cleanup context, the
// session ID and a function that queues one more revocation of the session on
// the originating channel, so a test can delay the cleanup and queue a
// duplicate late. Nil removes the callback.
func (p *DataPlane) SetDuringAbandon(fn func(ctx context.Context, sessionID string, queueDuplicate func())) {
	if fn == nil {
		p.duringAbandon.Store(nil)
		return
	}
	hook := func(ctx context.Context, s *session) {
		fn(ctx, s.id, func() {
			p.sendRevocation(ctx, s.deviceID, s.gen, revocationTargetSession, s.expireAt,
				&ownsandv1.SessionRevocation{Target: &ownsandv1.SessionRevocation_SessionId{SessionId: s.id}}, revocationWaitForQueue)
		})
	}
	p.duringAbandon.Store(&hook)
}
