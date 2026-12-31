// SPDX-License-Identifier: FSL-1.1-ALv2

package lease

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/delinoio/mono/servers/sandrun-api/internal/db/dbtest"
)

func TestSupervisorStartStop(t *testing.T) {
	t.Parallel()
	s := &Supervisor{Logger: slog.New(slog.NewJSONHandler(io.Discard, nil)), restartMin: time.Millisecond}
	// Stop is idempotent. Registering it first makes a startup assertion
	// failure cancel and join every started worker.
	t.Cleanup(s.Stop)
	var running, runs atomic.Int32
	s.Add(ComponentFunc{ComponentName: "blocking", RunFunc: func(ctx context.Context) error {
		runs.Add(1)
		running.Add(1)
		defer running.Add(-1)
		<-ctx.Done()
		return nil
	}})
	var flaky atomic.Int32
	s.Add(ComponentFunc{ComponentName: "flaky", RunFunc: func(ctx context.Context) error {
		if flaky.Add(1) < 3 {
			return errors.New("boom")
		}
		<-ctx.Done()
		return nil
	}})
	s.Stop() // Stop before Start does nothing.
	s.Start()
	s.Start() // A second Start does nothing.
	deadline := time.Now().Add(5 * time.Second)
	for flaky.Load() < 3 || running.Load() != 1 {
		if time.Now().After(deadline) {
			t.Fatalf("flaky runs %d, running %d", flaky.Load(), running.Load())
		}
		time.Sleep(time.Millisecond)
	}
	s.Stop()
	if running.Load() != 0 {
		t.Fatal("Stop returned before the component")
	}
	// A new ownership period starts the components again.
	s.Start()
	for runs.Load() != 2 {
		if time.Now().After(deadline) {
			t.Fatalf("runs = %d", runs.Load())
		}
		time.Sleep(time.Millisecond)
	}
	s.Stop()
}

func TestSupervisorSkipsRetryAfterCancellation(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	waits := 0
	s := &Supervisor{
		Logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
		sleep: func(context.Context, time.Duration) error {
			waits++
			// The timer won the select as the context was canceled.
			cancel()
			return nil
		},
	}
	runs := 0
	s.supervise(ctx, ComponentFunc{
		ComponentName: "retry",
		RunFunc: func(context.Context) error {
			runs++
			return errors.New("retry")
		},
	})
	if runs != 1 || waits != 1 {
		t.Fatalf("component ran %d times and waited %d times, want one of each", runs, waits)
	}
}

// startedGateHandler blocks the gateAt-th lease_component_started record until
// it receives from release or abort is closed, as a slow diagnostics sink does.
type startedGateHandler struct {
	slog.Handler
	gateAt  int32
	seen    *atomic.Int32
	reached chan struct{}
	release chan struct{}
	abort   chan struct{}
}

func (h startedGateHandler) Handle(ctx context.Context, r slog.Record) error {
	if r.Message == "lease_component_started" && h.seen.Add(1) == h.gateAt {
		close(h.reached)
		select {
		case <-h.release:
		case <-h.abort:
		}
	}
	return h.Handler.Handle(ctx, r)
}

// TestSupervisorCancelDuringStartedLog checks that a component never runs when
// its context ends while the synchronous lease_component_started record is
// blocked, on the first start and on a restart, and that a live context still
// starts the component once per record.
func TestSupervisorCancelDuringStartedLog(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name     string
		gateAt   int32 // The lease_component_started record that blocks.
		cancel   bool  // Whether the context ends while the record is blocked.
		wantRuns int32
	}{
		{name: "first start canceled", gateAt: 1, cancel: true, wantRuns: 0},
		{name: "restart canceled", gateAt: 2, cancel: true, wantRuns: 1},
		{name: "first start live", gateAt: 1, cancel: false, wantRuns: 1},
		{name: "restart live", gateAt: 2, cancel: false, wantRuns: 2},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			h := startedGateHandler{
				Handler: slog.NewTextHandler(io.Discard, nil),
				gateAt:  tt.gateAt,
				seen:    new(atomic.Int32),
				reached: make(chan struct{}),
				release: make(chan struct{}),
				abort:   make(chan struct{}),
			}
			s := &Supervisor{
				Logger: slog.New(h),
				// Retry at once so that the restart record is reachable.
				sleep: func(context.Context, time.Duration) error { return nil },
			}
			var runs atomic.Int32
			s.Add(ComponentFunc{ComponentName: "c", RunFunc: func(ctx context.Context) error {
				// The first run of the restart cases fails so that the supervisor
				// logs and starts it again.
				if runs.Add(1) == 1 && tt.gateAt > 1 {
					return errors.New("boom")
				}
				<-ctx.Done()
				return nil
			}})
			// Cleanup frees a blocked record, then cancels and joins the worker,
			// so a failed assertion cannot leak the supervisor goroutine.
			abortGate := sync.OnceFunc(func() { close(h.abort) })
			t.Cleanup(func() {
				abortGate()
				stopped := make(chan struct{})
				go func() { defer close(stopped); s.Stop() }()
				select {
				case <-stopped:
				case <-time.After(5 * time.Second):
					t.Error("timed out stopping the component supervisor")
				}
			})
			s.Start()
			select {
			case <-h.reached:
			case <-time.After(5 * time.Second):
				t.Fatal("the lease_component_started record did not block")
			}
			// The record is blocked: the component of this record has not run yet.
			if got := runs.Load(); got != tt.gateAt-1 {
				t.Fatalf("component ran %d times before the record returned, want %d", got, tt.gateAt-1)
			}
			var stopped <-chan struct{}
			if tt.cancel {
				stopped = s.BeginStop()
			}
			close(h.release)
			if tt.cancel {
				select {
				case <-stopped:
				case <-time.After(5 * time.Second):
					t.Fatal("the component supervisor did not stop after the record returned")
				}
			} else {
				deadline := time.Now().Add(5 * time.Second)
				for runs.Load() != tt.wantRuns {
					if time.Now().After(deadline) {
						t.Fatalf("component ran %d times, want %d", runs.Load(), tt.wantRuns)
					}
					time.Sleep(time.Millisecond)
				}
			}
			s.Stop()
			if got := runs.Load(); got != tt.wantRuns {
				t.Fatalf("component ran %d times, want %d", got, tt.wantRuns)
			}
		})
	}
}

// TestSupervisorWithLease checks that the lease starts the components when
// it is acquired and stops them when it is released.
func TestSupervisorWithLease(t *testing.T) {
	t.Parallel()
	database := dbtest.New(t)
	logger := slog.New(slog.NewJSONHandler(io.Discard, nil))
	l := &Lease{DB: database, InstanceID: "a", Logger: logger, renewEvery: 20 * time.Millisecond, poll: 5 * time.Millisecond}
	s := &Supervisor{Logger: logger}
	started := make(chan struct{}, 1)
	var running atomic.Bool
	s.Add(ComponentFunc{ComponentName: "c", RunFunc: func(ctx context.Context) error {
		running.Store(true)
		started <- struct{}{}
		<-ctx.Done()
		running.Store(false)
		return nil
	}})
	l.OnAcquire = func(context.Context) { s.Start() }
	l.OnLose = s.Stop
	l.OnDrain = s.BeginStop
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); l.Run(ctx) }()
	t.Cleanup(func() { cancel(); <-done })
	select {
	case <-started:
	case <-time.After(10 * time.Second):
		t.Fatal("component did not start")
	}
	cancel()
	<-done
	if running.Load() {
		t.Fatal("component still runs after the release")
	}
}

// lostGateHandler blocks the lease_lost record until it receives from release
// or abort is closed, as a slow diagnostics sink does. Closing abort is the
// fixture cleanup path that frees a blocked record when an assertion ends the
// test early.
type lostGateHandler struct {
	slog.Handler
	reached chan struct{}
	release chan struct{}
	abort   chan struct{}
}

func (h lostGateHandler) Handle(ctx context.Context, r slog.Record) error {
	if r.Message == "lease_lost" {
		select {
		case h.reached <- struct{}{}:
		case <-h.abort:
			return h.Handler.Handle(ctx, r)
		}
		select {
		case <-h.release:
		case <-h.abort:
		}
	}
	return h.Handler.Handle(ctx, r)
}

// TestLeaseLossCancelsComponentsBeforeLostLog checks that the components
// are canceled before the synchronous lease_lost log, once per ownership
// period, while OnLose still waits for them and the next acquisition starts
// them again.
func TestLeaseLossCancelsComponentsBeforeLostLog(t *testing.T) {
	t.Parallel()
	clock := newTestClock()
	h := lostGateHandler{
		Handler: slog.NewTextHandler(io.Discard, nil),
		reached: make(chan struct{}, 1),
		release: make(chan struct{}),
		abort:   make(chan struct{}),
	}
	logger := slog.New(h)
	s := &Supervisor{Logger: slog.New(slog.NewTextHandler(io.Discard, nil))}
	started := make(chan context.Context, 2)
	s.Add(ComponentFunc{ComponentName: "c", RunFunc: func(ctx context.Context) error {
		started <- ctx
		<-ctx.Done()
		return nil
	}})
	var begins, loses atomic.Int32
	l := &Lease{
		InstanceID: "test", Logger: logger, DeadlineNow: clock.Now,
		OnAcquire:   func(context.Context) { s.Start() },
		OnLoseBegin: func() { begins.Add(1); s.BeginStop() },
		OnLose:      func() { s.Stop(); loses.Add(1) },
	}
	l.init()
	// If an assertion ends the test while a period is outstanding, the blocked
	// lease_lost log, the expiry goroutine and the component supervisor must
	// not outlive it. Cleanup releases the gate (idempotently), joins the
	// expiry goroutine with a bounded wait and stops the supervisor.
	var pending chan struct{}
	abortGate := sync.OnceFunc(func() { close(h.abort) })
	t.Cleanup(func() {
		abortGate()
		if pending != nil {
			select {
			case <-pending:
			case <-time.After(5 * time.Second):
				t.Error("timed out joining the lease expiry goroutine after releasing the lease_lost gate")
			}
		}
		stopped := make(chan struct{})
		go func() { defer close(stopped); s.Stop() }()
		select {
		case <-stopped:
		case <-time.After(5 * time.Second):
			t.Error("timed out stopping the component supervisor")
		}
	})
	for period := int32(1); period <= 2; period++ {
		epoch, _, _ := l.snapshot()
		l.applyRenewal(context.Background(), epoch, true, "", clock.Now().Add(time.Second))
		var ctx context.Context
		select {
		case ctx = <-started:
		case <-time.After(5 * time.Second):
			t.Fatalf("period %d: the component did not start", period)
		}
		clock.Advance(2 * time.Second)
		done := make(chan struct{})
		pending = done
		go func() { defer close(done); l.expireIfDue(nil) }()
		select {
		case <-h.reached:
		case <-time.After(5 * time.Second):
			t.Fatalf("period %d: the lease_lost log did not start", period)
		}
		// The log sink is blocked: the components must already be canceled.
		select {
		case <-ctx.Done():
		case <-time.After(5 * time.Second):
			t.Fatalf("period %d: the component runs while the lease_lost log is blocked", period)
		}
		if loses.Load() != period-1 {
			t.Fatalf("period %d: OnLose ran before the log returned", period)
		}
		h.release <- struct{}{}
		<-done
		if begins.Load() != period || loses.Load() != period {
			t.Fatalf("period %d: OnLoseBegin ran %d times and OnLose %d times, want %d each", period, begins.Load(), loses.Load(), period)
		}
		// A second expiry check of the lost period does nothing.
		l.expireIfDue(nil)
		if begins.Load() != period {
			t.Fatalf("period %d: OnLoseBegin ran again for the same period", period)
		}
	}
}

// TestLeaseLossDuringDrainSkipsLoseBegin checks that a period that ends while
// draining leaves the cancelation to OnDrain.
func TestLeaseLossDuringDrainSkipsLoseBegin(t *testing.T) {
	t.Parallel()
	l, lost := newTestLease()
	var begins atomic.Int32
	l.OnLoseBegin = func() { begins.Add(1) }
	l.init()
	acquireFor(t, l, time.Now().Add(time.Minute))
	l.mu.Lock()
	l.draining = true
	l.mu.Unlock()
	if !l.lose(reasonReleased) {
		t.Fatal("the loss did not run")
	}
	if begins.Load() != 0 || lost.Load() != 0 {
		t.Fatalf("OnLoseBegin ran %d times and OnLose %d times during a drain, want none", begins.Load(), lost.Load())
	}
}
