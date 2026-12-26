// SPDX-License-Identifier: FSL-1.1-ALv2

package lease

import (
	"context"
	"log/slog"
	"sync"
	"time"

	"github.com/delinoio/mono/internal/backoff"
)

// Component is a background component that runs only on the lease holder,
// for example the dispatcher, a vendor watcher, a Claude Code orchestrator,
// a reconciler or the daily jobs. Later layers register components with
// app.Registry.AddLeaseComponent.
//
// Run starts when this instance acquires the lease and must return soon
// after ctx ends, which happens when the instance loses or releases the
// lease or starts to drain. During a healthy shutdown the lease stays
// renewed while the components stop, up to ComponentDrainTimeout.
// A Run that returns while ctx is still active (with or without an error) is restarted with
// exponential backoff from 1 second to 1 minute. Run must not assume that it
// is the only run in the life of the process: the instance can lose and
// acquire the lease again, and Run then starts again.
type Component interface {
	// Name is the stable component name in log records.
	Name() string
	Run(ctx context.Context) error
}

// ComponentFunc adapts a function to Component.
type ComponentFunc struct {
	ComponentName string
	RunFunc       func(ctx context.Context) error
}

// Name returns the component name.
func (c ComponentFunc) Name() string { return c.ComponentName }

// Run runs the function.
func (c ComponentFunc) Run(ctx context.Context) error { return c.RunFunc(ctx) }

// Restart backoff of a component that returned while the lease is held.
const (
	restartMin = time.Second
	restartMax = time.Minute
)

// Supervisor runs the registered components while the lease is held.
type Supervisor struct {
	Logger *slog.Logger
	// ShuttingDown reports that the lease worker is shutting down, normally
	// Lease.ShuttingDown. No Run starts once it returns true. A Run that
	// already started continues until BeginStop cancels it. Nil never reports
	// a shutdown.
	ShuttingDown func() bool

	mu         sync.Mutex
	components []Component
	cancel     context.CancelFunc
	stopped    <-chan struct{}
	// restartMin overrides the first restart delay (tests).
	restartMin time.Duration
	// sleep overrides the restart wait (tests).
	sleep func(context.Context, time.Duration) error
}

// Add registers a component. Components added while the lease is held start
// at the next acquisition.
func (s *Supervisor) Add(c Component) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.components = append(s.components, c)
}

// Start starts every component with a context that BeginStop cancels.
// A second Start during the same run does nothing.
func (s *Supervisor) Start() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.cancel != nil {
		return
	}
	if s.stopped != nil {
		select {
		case <-s.stopped:
		default:
			return
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	stopped := make(chan struct{})
	s.cancel = cancel
	s.stopped = stopped
	var wg sync.WaitGroup
	for _, c := range s.components {
		wg.Add(1)
		go func() {
			defer wg.Done()
			s.supervise(ctx, c)
		}()
	}
	go func() {
		wg.Wait()
		close(stopped)
	}()
}

// BeginStop cancels the components and returns a channel that closes after
// every Run has returned. It returns nil if no run has started.
func (s *Supervisor) BeginStop() <-chan struct{} {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.cancel != nil {
		s.cancel()
		s.cancel = nil
	}
	return s.stopped
}

// Stop cancels the components and waits until every Run has returned.
func (s *Supervisor) Stop() {
	if stopped := s.BeginStop(); stopped != nil {
		<-stopped
	}
}

// admits reports whether a new Run can start. The worker shutdown is checked
// beside ctx, because it starts before the drain cancels ctx.
func (s *Supervisor) admits(ctx context.Context) bool {
	return ctx.Err() == nil && (s.ShuttingDown == nil || !s.ShuttingDown())
}

func (s *Supervisor) supervise(ctx context.Context, c Component) {
	min := restartMin
	if s.restartMin > 0 {
		min = s.restartMin
	}
	b := backoff.Backoff{Min: min, Max: restartMax}
	sleep := s.sleep
	if sleep == nil {
		sleep = backoff.Sleep
	}
	for s.admits(ctx) {
		s.Logger.Info("lease_component_started", slog.String("component", c.Name()))
		// The synchronous log can block across lease loss, drain or the start
		// of the worker shutdown. Check again so that no Run starts after them.
		if !s.admits(ctx) {
			break
		}
		err := c.Run(ctx)
		if ctx.Err() != nil {
			break
		}
		delay := b.Next()
		s.Logger.Warn("lease_component_restarting", slog.String("component", c.Name()),
			slog.Any("error", err), slog.Int64("delay_ms", delay.Milliseconds()))
		if sleep(ctx, delay) != nil {
			break
		}
	}
	s.Logger.Info("lease_component_stopped", slog.String("component", c.Name()))
}
