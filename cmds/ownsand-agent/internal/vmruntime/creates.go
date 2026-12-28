// SPDX-License-Identifier: FSL-1.1-ALv2

package vmruntime

import (
	"context"
	"sync"
)

// Creates tracks the admitted creates of a runtime that have not returned, so
// that its delete and close can cancel and join them. The zero value is ready
// to use.
//
// A runtime publishes the native child or handle of a VM only while the create
// of that VM runs, so until the create returned, a teardown that looks at the
// registered VMs can miss one that is about to go live. A delete and a close
// therefore cancel and join the admitted creates before they stop and confirm
// anything.
type Creates struct {
	mu       sync.Mutex
	closed   bool
	admitted map[*admittedCreate]struct{}
}

// admittedCreate is an admitted create that has not returned.
type admittedCreate struct {
	sandboxID string
	cancel    context.CancelFunc
	// done is closed when the create returned, after its cleanup.
	done chan struct{}
}

// Admit registers a create of sandboxID. It returns closedErr after Close
// started. The returned context ends when the create is canceled by Close or
// Cancel, and release must run when the create returned.
func (c *Creates) Admit(ctx context.Context, sandboxID string, closedErr error) (context.Context, func(), error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return nil, nil, closedErr
	}
	cctx, cancel := context.WithCancel(ctx)
	a := &admittedCreate{sandboxID: sandboxID, cancel: cancel, done: make(chan struct{})}
	if c.admitted == nil {
		c.admitted = map[*admittedCreate]struct{}{}
	}
	c.admitted[a] = struct{}{}
	return cctx, func() {
		cancel()
		c.mu.Lock()
		delete(c.admitted, a)
		c.mu.Unlock()
		close(a.done)
	}, nil
}

// Cancel cancels the admitted creates of sandboxID and waits until they
// returned through their cleanup. Later creates are still admitted.
//
// The caller must not hold a lock that a create takes to publish or to clean
// up.
func (c *Creates) Cancel(sandboxID string) {
	c.mu.Lock()
	var waiting []*admittedCreate
	for a := range c.admitted {
		if a.sandboxID == sandboxID {
			a.cancel()
			waiting = append(waiting, a)
		}
	}
	c.mu.Unlock()
	wait(waiting)
}

// Close admits no further create, then cancels every admitted create and waits
// until each returned through its cleanup. The caller must not hold a lock that
// a create takes to publish or to clean up.
func (c *Creates) Close() {
	c.mu.Lock()
	c.closed = true
	waiting := make([]*admittedCreate, 0, len(c.admitted))
	for a := range c.admitted {
		a.cancel()
		waiting = append(waiting, a)
	}
	c.mu.Unlock()
	wait(waiting)
}

// Closed reports whether Close started.
func (c *Creates) Closed() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.closed
}

func wait(creates []*admittedCreate) {
	for _, a := range creates {
		<-a.done
	}
}
