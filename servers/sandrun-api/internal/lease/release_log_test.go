// SPDX-License-Identifier: FSL-1.1-ALv2

package lease

import (
	"bytes"
	"context"
	"io"
	"log/slog"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/delinoio/mono/servers/sandrun-api/internal/db/dbtest"
)

// syncBuffer is a log destination that a test can read while a goroutine of
// the lease still writes to it.
type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// closedDrain is an OnDrain that reports the components as stopped at once.
func closedDrain() <-chan struct{} {
	drained := make(chan struct{})
	close(drained)
	return drained
}

// newBlockedLostLogger returns a logger whose lease_lost record blocks, as a
// full stdout pipe does. The returned function frees a record that is still
// blocked. It also runs at the end of the test, but a test that joins a
// goroutine in its own cleanup calls it first, so a failure does not hang.
func newBlockedLostLogger(t *testing.T) (*slog.Logger, lostGateHandler, func()) {
	t.Helper()
	h := lostGateHandler{
		Handler: slog.NewTextHandler(io.Discard, nil),
		reached: make(chan struct{}, 1),
		release: make(chan struct{}),
		abort:   make(chan struct{}),
	}
	free := sync.OnceFunc(func() { close(h.abort) })
	t.Cleanup(free)
	return slog.New(h), h, free
}

// TestLeaseRunReleaseDoesNotWaitForBlockedLostLog checks that a lease_lost log
// that blocks while the shutdown releases the lease after the component drain
// holds neither the delete of the row nor the return of Run, which the public
// HTTP drain waits for.
func TestLeaseRunReleaseDoesNotWaitForBlockedLostLog(t *testing.T) {
	t.Parallel()
	database := dbtest.New(t)
	logger, h, free := newBlockedLostLogger(t)
	var lost, drains int
	var mu sync.Mutex
	a := &Lease{DB: database, InstanceID: "a", Logger: logger,
		OnDrain:    func() <-chan struct{} { mu.Lock(); drains++; mu.Unlock(); return closedDrain() },
		OnLose:     func() { mu.Lock(); lost++; mu.Unlock() },
		renewEvery: 20 * time.Millisecond, poll: 5 * time.Millisecond}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() { defer close(done); a.Run(ctx) }()
	t.Cleanup(func() { free(); cancel(); <-done })
	waitForHeld(t, ctx, a, done)

	cancel()
	awaitLeaseEvent(t, done, "Run to return while the lease_lost log blocks")
	// The log was attempted and still blocks, so Run did not wait for it.
	select {
	case <-h.reached:
	case <-time.After(5 * time.Second):
		t.Fatal("the lease_lost log never reached the sink")
	}
	mu.Lock()
	defer mu.Unlock()
	if drains != 1 || lost != 0 {
		t.Fatalf("OnDrain ran %d times and OnLose %d times, want once and none", drains, lost)
	}
	b := &Lease{DB: database, InstanceID: "b", Logger: slog.New(slog.NewTextHandler(io.Discard, nil))}
	if held, err := b.TryAcquire(t.Context()); err != nil || !held {
		t.Fatalf("the released row blocked the successor: held=%v err=%v", held, err)
	}
}

// TestLeaseRunReleaseLogsLostWithAvailableSink checks that the release during
// a drain still writes the lease_lost record when the sink works, and still
// deletes the row of the holder.
func TestLeaseRunReleaseLogsLostWithAvailableSink(t *testing.T) {
	t.Parallel()
	database := dbtest.New(t)
	var logs syncBuffer
	a := &Lease{DB: database, InstanceID: "a", Logger: slog.New(slog.NewTextHandler(&logs, nil)),
		OnDrain:    closedDrain,
		renewEvery: 20 * time.Millisecond, poll: 5 * time.Millisecond}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() { defer close(done); a.Run(ctx) }()
	t.Cleanup(func() { cancel(); <-done })
	waitForHeld(t, ctx, a, done)

	cancel()
	awaitLeaseEvent(t, done, "Run to return")
	eventually(t, "the lease_lost record", func() bool {
		out := logs.String()
		return strings.Contains(out, "lease_lost") && strings.Contains(out, "reason=released")
	})
	b := &Lease{DB: database, InstanceID: "b", Logger: slog.New(slog.NewTextHandler(io.Discard, nil))}
	if held, err := b.TryAcquire(t.Context()); err != nil || !held {
		t.Fatalf("the released row blocked the successor: held=%v err=%v", held, err)
	}
}

// TestLeaseReleaseDuringDrainKeepsSuccessorRow checks that a release whose
// lease_lost log blocks still returns, and that its delete leaves the row of a
// successor instance.
func TestLeaseReleaseDuringDrainKeepsSuccessorRow(t *testing.T) {
	t.Parallel()
	database := dbtest.New(t)
	logger, h, _ := newBlockedLostLogger(t)
	a := &Lease{DB: database, InstanceID: "a", Logger: logger}
	a.init()
	acquireFor(t, a, time.Now().Add(time.Minute))
	a.mu.Lock()
	a.draining = true
	a.mu.Unlock()
	// The row belongs to a successor, as after a takeover at the expiry.
	b := &Lease{DB: database, InstanceID: "b", Logger: slog.New(slog.NewTextHandler(io.Discard, nil))}
	if held, err := b.TryAcquire(t.Context()); err != nil || !held {
		t.Fatalf("the successor could not take the row: held=%v err=%v", held, err)
	}

	released := make(chan struct{})
	go func() { defer close(released); a.Release() }()
	awaitLeaseEvent(t, released, "Release to return while the lease_lost log blocks")
	select {
	case <-h.reached:
	case <-time.After(5 * time.Second):
		t.Fatal("the lease_lost log never reached the sink")
	}
	if a.Held() {
		t.Fatal("the release kept the local ownership")
	}
	var holder string
	if err := database.Pool.QueryRow(t.Context(), "SELECT holder FROM instance_leases WHERE lease_name = $1", Name).Scan(&holder); err != nil || holder != "b" {
		t.Fatalf("the release removed the row of the successor: holder %q, error %v", holder, err)
	}
}

// TestLeaseRunShutdownWhileAcquisitionLogBlocks checks that a lease_acquired
// log that blocks past the component drain deadline holds neither the release
// of the row nor the return of Run, and that no component starts. The second
// case is the control with a sink that returns when the worker is canceled.
func TestLeaseRunShutdownWhileAcquisitionLogBlocks(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name            string
		returnsOnCancel bool
	}{
		{name: "the log stays blocked"},
		{name: "the log returns at cancellation", returnsOnCancel: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			database := dbtest.New(t)
			h := gateHandler{
				Handler: slog.NewTextHandler(io.Discard, nil),
				reached: make(chan struct{}),
				release: make(chan struct{}),
			}
			free := sync.OnceFunc(func() { close(h.release) })
			var acquired atomic.Int32
			a := &Lease{DB: database, InstanceID: "a", Logger: slog.New(h),
				OnAcquire: func(context.Context) { acquired.Add(1) },
				OnDrain:   closedDrain,
				// Long enough for the delete to complete in the release reserve.
				componentDrainTimeout: 2 * time.Second}
			ctx, cancel := context.WithCancel(t.Context())
			done := make(chan struct{})
			go func() { defer close(done); a.Run(ctx) }()
			t.Cleanup(func() { free(); cancel(); <-done })
			select {
			case <-h.reached:
			case <-time.After(5 * time.Second):
				t.Fatal("the lease_acquired log did not start")
			}

			cancel()
			if tc.returnsOnCancel {
				free()
			}
			awaitLeaseEvent(t, done, "Run to return")
			if got := acquired.Load(); got != 0 {
				t.Fatalf("OnAcquire ran %d times after the worker was canceled, want 0", got)
			}
			// The release deleted the row, so a successor takes it at once.
			b := &Lease{DB: database, InstanceID: "b", Logger: slog.New(slog.NewTextHandler(io.Discard, nil))}
			if held, err := b.TryAcquire(t.Context()); err != nil || !held {
				t.Fatalf("the released row blocked the successor: held=%v err=%v", held, err)
			}
		})
	}
}

// gatedRecordWriter is a log sink that blocks the write of one record, as a
// full stdout pipe does. The JSON handler holds its lock during the write, so
// every later record of the same logger waits behind it.
type gatedRecordWriter struct {
	record  []byte
	block   bool
	reached chan struct{}
	free    chan struct{}
}

func (w *gatedRecordWriter) Write(p []byte) (int, error) {
	if bytes.Contains(p, w.record) {
		w.reached <- struct{}{}
		if w.block {
			<-w.free
		}
	}
	return len(p), nil
}

// TestLeaseRunDrainTimeoutDoesNotWaitForBlockedLog checks that a drain timeout
// warning that blocks holds neither the release of the lease nor the return of
// Run, which the public HTTP drain waits for. An available sink still receives
// the warning.
func TestLeaseRunDrainTimeoutDoesNotWaitForBlockedLog(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name  string
		block bool
	}{
		{name: "blocked sink", block: true},
		{name: "available sink"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			database := dbtest.New(t)
			w := &gatedRecordWriter{record: []byte(`"msg":"lease_component_drain_timed_out"`), block: tc.block,
				reached: make(chan struct{}, 1), free: make(chan struct{})}
			free := sync.OnceFunc(func() { close(w.free) })
			t.Cleanup(free)
			// The components never report that they stopped.
			never := make(chan struct{})
			a := &Lease{DB: database, InstanceID: "a", Logger: slog.New(slog.NewJSONHandler(w, nil)),
				OnDrain: func() <-chan struct{} { return never },
				// Long enough for the delete to complete in the release reserve.
				componentDrainTimeout: 2 * time.Second, renewEvery: 20 * time.Millisecond, poll: 5 * time.Millisecond}
			ctx, cancel := context.WithCancel(t.Context())
			done := make(chan struct{})
			go func() { defer close(done); a.Run(ctx) }()
			t.Cleanup(func() { free(); cancel(); <-done })
			waitForHeld(t, ctx, a, done)

			cancel()
			awaitLeaseEvent(t, done, "Run to return after the component drain deadline")
			select {
			case <-w.reached:
			case <-time.After(5 * time.Second):
				t.Fatal("the drain timeout warning never reached the sink")
			}
			b := &Lease{DB: database, InstanceID: "b", Logger: slog.New(slog.DiscardHandler)}
			if held, err := b.TryAcquire(t.Context()); err != nil || !held {
				t.Fatalf("the released row blocked the successor: held=%v err=%v", held, err)
			}
		})
	}
}
