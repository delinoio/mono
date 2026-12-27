// SPDX-License-Identifier: FSL-1.1-ALv2

package notify

import (
	"context"
	"sync"
	"time"
)

// Dispatcher sends notifications in the background, because a retry can take
// longer than the work that caused the notification.
type Dispatcher struct {
	sender *Sender
	ctx    context.Context
	slots  chan struct{}
	group  sync.WaitGroup
}

// NewDispatcher returns a dispatcher whose deliveries end with ctx.
func NewDispatcher(ctx context.Context, s *Sender) *Dispatcher {
	return &Dispatcher{sender: s, ctx: ctx, slots: make(chan struct{}, 32)}
}

// Notify sends one notification to the owner of the session. Send writes the
// records of the failures, so Notify does not log the returned error again.
func (d *Dispatcher) Notify(session string, reason Reason) {
	if d.sender.vapid == nil {
		return
	}
	d.group.Go(func() {
		select {
		case d.slots <- struct{}{}:
			defer func() { <-d.slots }()
		case <-d.ctx.Done():
			return
		}
		ctx, cancel := context.WithTimeout(d.ctx, 2*time.Minute)
		defer cancel()
		_ = d.sender.Send(ctx, session, reason)
	})
}

// Wait returns when no delivery is in progress.
func (d *Dispatcher) Wait() { d.group.Wait() }
