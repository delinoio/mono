// SPDX-License-Identifier: Apache-2.0

package agent

import (
	"context"
	"sync"
	"time"

	byoav1 "github.com/delinoio/mono/protos/delino/byoa/v1"
)

// IdleTimeout is the time after which an unused agent process stops.
const IdleTimeout = 5 * time.Minute

// Pooled is a connection that a Pool can share.
type Pooled interface {
	// Closed is closed when the connection cannot be used again.
	Closed() <-chan struct{}
	Stop(reason StopReason)
}

// Pool shares one agent process between all requests. It replaces only a
// process that nobody uses.
type Pool[C Pooled] struct {
	require func(context.Context) (Executable, error)
	start   func(ctx context.Context, executable Executable) (C, error)
	idle    time.Duration

	// turn is a lock that a waiting request can leave when its context ends.
	turn     chan struct{}
	current  *pooled[C]
	closed   bool
	stopping sync.WaitGroup
}

type pooled[C Pooled] struct {
	connection C
	executable Executable
	users      int
	retired    bool
	timer      *time.Timer
}

// NewPool returns a pool that starts its process on the first use.
// If start fails after spawning a process, it must stop it and wait for it to
// exit before returning. The pool holds its lock until start returns.
func NewPool[C Pooled](program *Program, start func(ctx context.Context, executable Executable) (C, error)) *Pool[C] {
	return &Pool[C]{require: program.Require, start: start, idle: IdleTimeout, turn: make(chan struct{}, 1)}
}

// NewPoolWithStartValidation lets start check the live version of a new
// process. A cached old version cannot block starting a newer one from the
// same launcher.
func NewPoolWithStartValidation[C Pooled](program *Program, start func(ctx context.Context, executable Executable) (C, error)) *Pool[C] {
	pool := NewPool(program, start)
	pool.require = func(context.Context) (Executable, error) { return program.requireExecutable() }
	return pool
}

// Acquire returns the shared connection. With fresh, an idle process is
// replaced, so that the new one reads the stored state again. The caller calls
// release once.
func (p *Pool[C]) Acquire(ctx context.Context, fresh bool) (connection C, release func(), err error) {
	var none C
	executable, err := p.require(ctx)
	if err != nil {
		return none, nil, err
	}
	select {
	case p.turn <- struct{}{}:
	case <-ctx.Done():
		return none, nil, ctx.Err()
	}
	defer p.unlock()
	if p.closed {
		return none, nil, context.Canceled
	}
	if entry := p.current; entry != nil {
		dead := isClosed(entry.connection.Closed())
		if dead || entry.users == 0 && (fresh || entry.retired || entry.executable != executable) {
			p.drop(StopReplaced)
		}
	}
	if p.current == nil {
		// Two processes of one agent must not run at the same time.
		p.stopping.Wait()
		started, err := p.start(ctx, executable)
		if err != nil {
			return none, nil, err
		}
		p.current = &pooled[C]{connection: started, executable: executable}
	}
	entry := p.current
	entry.users++
	if entry.timer != nil {
		entry.timer.Stop()
		entry.timer = nil
	}
	return entry.connection, sync.OnceFunc(func() { p.release(entry) }), nil
}

func (p *Pool[C]) release(entry *pooled[C]) {
	p.turn <- struct{}{}
	defer p.unlock()
	entry.users--
	if entry.users > 0 || p.current != entry {
		return
	}
	if entry.retired {
		p.drop(StopReplaced)
		return
	}
	var timer *time.Timer
	timer = time.AfterFunc(p.idle, func() {
		p.turn <- struct{}{}
		defer p.unlock()
		// A later request can have used the process while this function waited.
		if p.current == entry && entry.timer == timer {
			p.drop(StopIdle)
		}
	})
	entry.timer = timer
}

// Retire makes the next request use a new process, for example after the login
// changed. Active runs keep the old one.
func (p *Pool[C]) Retire() {
	p.turn <- struct{}{}
	defer p.unlock()
	if p.current == nil {
		return
	}
	p.current.retired = true
	if p.current.users == 0 {
		p.drop(StopReplaced)
	}
}

// Close stops the process and waits for its end.
func (p *Pool[C]) Close() {
	p.turn <- struct{}{}
	p.closed = true
	if p.current != nil {
		p.drop(StopShutdown)
	}
	p.unlock()
	p.stopping.Wait()
}

// drop stops the current process without a wait. The caller holds the lock.
func (p *Pool[C]) drop(reason StopReason) {
	entry := p.current
	p.current = nil
	if entry.timer != nil {
		entry.timer.Stop()
	}
	p.stopping.Go(func() { entry.connection.Stop(reason) })
}

func (p *Pool[C]) unlock() { <-p.turn }

func isClosed(channel <-chan struct{}) bool {
	select {
	case <-channel:
		return true
	default:
		return false
	}
}

// StartFailed is the error for a process that did not start.
func StartFailed(program *Program) error {
	return Errorf(byoav1.ErrorCode_ERROR_CODE_AGENT_FAILED, "%s did not start", program.Name)
}
