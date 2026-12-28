// SPDX-License-Identifier: FSL-1.1-ALv2

package notify

import (
	"context"
	"sync"
	"time"
)

const (
	maxDeliveries      = 32
	maxOwnerDeliveries = 2
)

type deliveryKey struct {
	session string
	reason  Reason
}

type ownerQueue struct {
	id      string
	waiting []deliveryKey
	pending map[deliveryKey]struct{}
	// A running key's value records whether it needs one follow-up.
	running map[deliveryKey]bool
	ready   bool
}

func (o *ownerQueue) enqueue(key deliveryKey) {
	o.waiting = append(o.waiting, key)
	o.pending[key] = struct{}{}
}

// Dispatcher sends notifications in the background, because a retry can take
// longer than the work that caused the notification.
type Dispatcher struct {
	ctx  context.Context
	send func(context.Context, string, Reason) error

	mu     sync.Mutex
	idle   *sync.Cond
	owners map[string]*ownerQueue
	ready  []*ownerQueue
	active int
}

// NewDispatcher returns a dispatcher whose deliveries end with ctx.
func NewDispatcher(ctx context.Context, s *Sender) *Dispatcher {
	if s.vapid == nil {
		return newDispatcher(ctx, nil)
	}
	return newDispatcher(ctx, s.Send)
}

func newDispatcher(ctx context.Context, send func(context.Context, string, Reason) error) *Dispatcher {
	d := &Dispatcher{ctx: ctx, send: send, owners: make(map[string]*ownerQueue)}
	d.idle = sync.NewCond(&d.mu)
	return d
}

// Notify queues a notification for the owner of the session.
func (d *Dispatcher) Notify(ownerID, sessionID string, reason Reason) {
	if d.send == nil {
		return
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.ctx.Err() != nil {
		return
	}

	owner := d.owners[ownerID]
	if owner == nil {
		owner = &ownerQueue{id: ownerID, pending: make(map[deliveryKey]struct{}), running: make(map[deliveryKey]bool)}
		d.owners[ownerID] = owner
	}
	key := deliveryKey{session: sessionID, reason: reason}
	if _, ok := owner.running[key]; ok {
		owner.running[key] = true
		return
	}
	if _, ok := owner.pending[key]; ok {
		return
	}
	owner.enqueue(key)
	d.markReady(owner)
	d.dispatch()
}

// markReady adds an eligible owner once to the tail of the ready queue.
func (d *Dispatcher) markReady(owner *ownerQueue) {
	if !owner.ready && len(owner.waiting) > 0 && len(owner.running) < maxOwnerDeliveries {
		d.ready = append(d.ready, owner)
		owner.ready = true
	}
}

// dispatch starts eligible work with mu held. Owners at their limit never
// reserve a global slot, and eligible owners rotate through the ready queue.
func (d *Dispatcher) dispatch() {
	if d.ctx.Err() != nil {
		d.owners = nil
		d.ready = nil
		return
	}
	for d.active < maxDeliveries && len(d.ready) > 0 {
		owner := d.ready[0]
		d.ready[0] = nil
		d.ready = d.ready[1:]
		owner.ready = false

		key := owner.waiting[0]
		owner.waiting[0] = deliveryKey{}
		owner.waiting = owner.waiting[1:]
		delete(owner.pending, key)
		owner.running[key] = false
		d.active++
		d.markReady(owner)
		go d.deliver(owner, key)
	}
}

func (d *Dispatcher) deliver(owner *ownerQueue, key deliveryKey) {
	if d.ctx.Err() == nil {
		ctx, cancel := context.WithTimeout(d.ctx, 2*time.Minute)
		// Send records delivery failures.
		_ = d.send(ctx, key.session, key.reason)
		cancel()
	}

	d.mu.Lock()
	defer d.mu.Unlock()
	followUp := owner.running[key]
	delete(owner.running, key)
	if followUp {
		owner.enqueue(key)
	}
	if len(owner.waiting) == 0 && len(owner.running) == 0 {
		delete(d.owners, owner.id)
	}
	d.active--
	d.markReady(owner)
	d.dispatch()
	if d.active == 0 {
		d.idle.Broadcast()
	}
}

// Wait returns when all queued and active deliveries have finished or been canceled.
func (d *Dispatcher) Wait() {
	d.mu.Lock()
	defer d.mu.Unlock()
	for d.active > 0 {
		d.idle.Wait()
	}
}
