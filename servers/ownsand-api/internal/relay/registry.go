// SPDX-License-Identifier: FSL-1.1-ALv2

package relay

import (
	"context"
	"errors"
	"sync"
	"time"
)

// Registry maps devices to their current relay connection.
type Registry struct {
	mu      sync.Mutex
	conns   map[string]*Conn
	changed chan struct{}
}

// NewRegistry returns an empty registry.
func NewRegistry() *Registry {
	return &Registry{conns: map[string]*Conn{}, changed: make(chan struct{})}
}

// Register makes c the device's connection and closes an older one, whose
// RPCs end with unavailable. current reports whether the agent channel that c
// is bound to is still the device's current channel; it runs under the
// registry lock, so a stale channel cannot replace a newer connection between
// the caller's channel lookup and the swap. When it returns false, Register
// changes nothing and returns ErrStaleChannel. When c's context is already
// canceled, Register also changes nothing and returns the context error, so a
// dead replacement never evicts a live connection that can still serve (Get
// ignores connections with a canceled context). current must not call back
// into the registry. A nil current accepts every connection.
func (r *Registry) Register(c *Conn, current func() bool) error {
	r.mu.Lock()
	if err := c.ctx.Err(); err != nil {
		r.mu.Unlock()
		return err
	}
	if current != nil && !current() {
		r.mu.Unlock()
		return ErrStaleChannel
	}
	// current() may run caller code that cancels the replacement; check again
	// so a canceled replacement never marks or closes the live connection.
	if err := c.ctx.Err(); err != nil {
		r.mu.Unlock()
		return err
	}
	old := r.conns[c.DeviceID]
	if old != nil {
		// Mark the old connection before new RPCs can use the replacement.
		old.replaced.Store(true)
	}
	r.conns[c.DeviceID] = c
	ch := r.changed
	r.changed = make(chan struct{})
	r.mu.Unlock()
	close(ch)
	if old != nil {
		old.Close(ErrReplaced)
	}
	return nil
}

// Unregister removes c when it is still current.
func (r *Registry) Unregister(c *Conn) {
	r.mu.Lock()
	if r.conns[c.DeviceID] == c {
		delete(r.conns, c.DeviceID)
	}
	r.mu.Unlock()
}

// Get returns the device's open connection bound to gen, or nil.
func (r *Registry) Get(deviceID string, gen uint64) *Conn {
	r.mu.Lock()
	defer r.mu.Unlock()
	c := r.conns[deviceID]
	if c == nil || c.Generation != gen || c.ctx.Err() != nil {
		return nil
	}
	return c
}

// Wait returns the device's connection, waiting up to timeout for one to
// register.
func (r *Registry) Wait(ctx context.Context, deviceID string, gen uint64, timeout time.Duration) *Conn {
	deadline := time.NewTimer(timeout)
	defer deadline.Stop()
	for {
		r.mu.Lock()
		ch := r.changed
		r.mu.Unlock()
		if c := r.Get(deviceID, gen); c != nil {
			return c
		}
		select {
		case <-ch:
		case <-deadline.C:
			return nil
		case <-ctx.Done():
			return nil
		}
	}
}

// CloseChannel closes the device's connections bound to an agent channel
// generation that closed.
func (r *Registry) CloseChannel(deviceID string, gen uint64) {
	r.mu.Lock()
	c := r.conns[deviceID]
	r.mu.Unlock()
	if c != nil && c.Generation == gen {
		c.Close(errors.New("the agent channel closed"))
	}
}
