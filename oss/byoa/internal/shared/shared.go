// SPDX-License-Identifier: Apache-2.0

// Package shared keeps at most one process for an agent whose program serves
// many sessions. The rules are in docs/protos-byoa-contract.md under "Agent
// processes".
package shared

import (
	"context"
	"log/slog"
	"sync"
	"time"

	"github.com/delinoio/mono/oss/byoa/agent"
	"github.com/delinoio/mono/oss/byoa/internal/install"
	"github.com/delinoio/mono/oss/byoa/internal/process"
	byoav1 "github.com/delinoio/mono/protos/delino/byoa/v1"
)

// IdleTimeout is the time after which an unused process stops.
const IdleTimeout = 5 * time.Minute

// startTimeout limits the start of a process and its handshake.
const startTimeout = 60 * time.Second

// failedExitDelay is the time between the end of the connection and the exit
// of a program that ended by itself.
const failedExitDelay = time.Second

// Client is the connection of a driver to the process.
type Client interface {
	// Done is closed when the connection ended.
	Done() <-chan struct{}
}

// Config describes the process of one agent. C is the client of the driver.
type Config[C Client] struct {
	Finder *install.Finder
	Args   []string
	// Env is added to the environment of byoa.
	Env []string
	// Connect does the handshake.
	Connect func(ctx context.Context, p *process.Process) (C, error)
	Logger  *slog.Logger
	// IdleTimeout is a test value. Zero uses the constant.
	IdleTimeout time.Duration
}

// Pool holds the process.
type Pool[C Client] struct {
	config Config[C]
	// lock serializes starts and stops. It is a channel, so that a waiter can
	// stop waiting at the end of its context.
	lock chan struct{}

	mu      sync.Mutex
	current *instance[C]
	closed  bool
}

type instance[C Client] struct {
	process      *process.Process
	client       C
	installation install.Installation
	users        int
	idle         *time.Timer
}

// Lease is one use of the process, for example a run.
type Lease[C Client] struct {
	Client       C
	Installation install.Installation
	Process      *process.Process

	pool     *Pool[C]
	instance *instance[C]
	once     sync.Once
}

// New returns a pool without a process.
func New[C Client](config Config[C]) *Pool[C] {
	if config.IdleTimeout == 0 {
		config.IdleTimeout = IdleTimeout
	}
	return &Pool[C]{config: config, lock: make(chan struct{}, 1)}
}

// Acquire returns the process and starts it when it is necessary. With fresh,
// an idle process is replaced, so that the agent reads its stored login again.
// An idle process is also replaced when the program changed.
func (p *Pool[C]) Acquire(ctx context.Context, fresh bool) (*Lease[C], error) {
	select {
	case p.lock <- struct{}{}:
		defer func() { <-p.lock }()
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	found, err := p.config.Finder.FindSupported(ctx)
	if err != nil {
		return nil, err
	}

	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return nil, shutdownError()
	}
	if current := p.current; current != nil {
		alive := !current.ended()
		if alive && (current.users > 0 || !fresh && current.installation == found) {
			lease := p.leaseLocked(current)
			p.mu.Unlock()
			return lease, nil
		}
		p.current = nil
		stopTimer(current)
		p.mu.Unlock()
		if alive {
			current.process.Stop(process.StopReplaced)
		} else {
			current.process.Stop(process.StopFailed)
		}
	} else {
		p.mu.Unlock()
	}

	logger := p.config.Logger.With("version", found.Version)
	started, err := process.Start(process.Options{
		Path: found.Path, Args: p.config.Args, Env: install.Env(found.Path, p.config.Env...), Logger: logger,
	})
	if err != nil {
		return nil, agent.Errorf(byoav1.ErrorCode_ERROR_CODE_AGENT_FAILED, "%s did not start", p.config.Finder.Command)
	}
	// Close must also stop a process during its handshake.
	created := &instance[C]{process: started, installation: found}
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		started.Stop(process.StopShutdown)
		return nil, shutdownError()
	}
	created.users = 1
	p.current = created
	p.mu.Unlock()

	connectCtx, cancel := context.WithTimeout(ctx, startTimeout)
	defer cancel()
	client, err := p.config.Connect(connectCtx, started)
	if err != nil {
		p.mu.Lock()
		if p.current == created {
			p.current = nil
		}
		p.mu.Unlock()
		started.Stop(process.StopFailed)
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, agent.Errorf(byoav1.ErrorCode_ERROR_CODE_AGENT_FAILED, "%s did not complete its handshake", p.config.Finder.Command)
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	created.client = client
	created.users = 0
	go created.watch()
	return p.leaseLocked(created), nil
}

func (p *Pool[C]) leaseLocked(i *instance[C]) *Lease[C] {
	i.users++
	stopTimer(i)
	return &Lease[C]{Client: i.client, Installation: i.installation, Process: i.process, pool: p, instance: i}
}

func stopTimer[C Client](i *instance[C]) {
	if i.idle != nil {
		i.idle.Stop()
		i.idle = nil
	}
}

// ended reports whether the process or its connection ended.
func (i *instance[C]) ended() bool {
	select {
	case <-i.process.Exited():
		return true
	case <-i.client.Done():
		return true
	default:
		return false
	}
}

// watch stops a process that still runs after its connection ended, for
// example after a message that is too large.
func (i *instance[C]) watch() {
	<-i.client.Done()
	select {
	case <-i.process.Exited():
	case <-time.After(failedExitDelay):
		i.process.Stop(process.StopFailed)
	}
}

// Release ends the use. The process stops after the idle time.
func (l *Lease[C]) Release() {
	l.once.Do(func() {
		l.pool.mu.Lock()
		defer l.pool.mu.Unlock()
		i := l.instance
		i.users--
		if i.users == 0 && l.pool.current == i {
			i.idle = time.AfterFunc(l.pool.config.IdleTimeout, func() { l.pool.stopIdle(i) })
		}
	})
}

func (p *Pool[C]) stopIdle(i *instance[C]) {
	p.mu.Lock()
	if p.current != i || i.users > 0 {
		p.mu.Unlock()
		return
	}
	p.current = nil
	p.mu.Unlock()
	i.process.Stop(process.StopIdle)
}

// Abandon stops the process after the agent did not end a cancelled turn. The
// other users of the process get an error from the closed connection.
func (l *Lease[C]) Abandon(reason process.StopReason) {
	l.pool.mu.Lock()
	if l.pool.current == l.instance {
		l.pool.current = nil
	}
	l.pool.mu.Unlock()
	l.Process.Stop(reason)
}

// Close stops the process and rejects later uses.
func (p *Pool[C]) Close() {
	p.mu.Lock()
	p.closed = true
	current := p.current
	p.current = nil
	if current != nil {
		stopTimer(current)
	}
	p.mu.Unlock()
	if current != nil {
		current.process.Stop(process.StopShutdown)
	}
}

func shutdownError() error {
	return agent.Errorf(byoav1.ErrorCode_ERROR_CODE_CANCELLED, "byoa is shutting down")
}
