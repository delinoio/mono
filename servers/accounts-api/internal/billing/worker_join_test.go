// SPDX-License-Identifier: FSL-1.1-ALv2

package billing

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// workerJoinTimeout bounds how long cleanup waits for a started worker.
const workerJoinTimeout = 30 * time.Second

// cleanupT is the part of testing.TB that startWorker uses. A test double
// implements it to run cleanup after a simulated early failure.
type cleanupT interface {
	Helper()
	Cleanup(func())
	Errorf(format string, args ...any)
}

// startWorker runs a billing worker in a goroutine and returns the channel
// that receives its result. Cleanup cancels the worker context, calls unblock
// (for example, a lock release or a gate close; it must be safe to call more
// than once) and waits for the worker to return. Register the worker after the
// fixture so that its cleanup runs before the fixture closes the pool and
// drops the database, even when a helper calls Fatal before the test reads the
// result. Tests still receive from the channel to check the worker result.
func startWorker[T any](t cleanupT, parent context.Context, unblock func(), run func(ctx context.Context) T) <-chan T {
	t.Helper()
	workerCtx, cancel := context.WithCancel(parent)
	result := make(chan T, 1)
	done := make(chan struct{})
	go func() {
		defer close(done)
		result <- run(workerCtx)
	}()
	t.Cleanup(func() {
		cancel()
		if unblock != nil {
			unblock()
		}
		select {
		case <-done:
		case <-time.After(workerJoinTimeout):
			t.Errorf("worker did not stop within %s of cleanup", workerJoinTimeout)
		}
	})
	return result
}

// onceFunc returns a function that calls f only on its first call.
func onceFunc(f func()) func() {
	var once sync.Once
	return func() { once.Do(f) }
}

// fakeCleanupT records cleanups so a test can run them after a simulated early
// failure.
type fakeCleanupT struct {
	cleanups []func()
	errs     []string
}

func (*fakeCleanupT) Helper()                          {}
func (f *fakeCleanupT) Cleanup(fn func())              { f.cleanups = append(f.cleanups, fn) }
func (f *fakeCleanupT) Errorf(format string, _ ...any) { f.errs = append(f.errs, format) }

// runCleanups runs the cleanups in last-in, first-out order like testing.T.
func (f *fakeCleanupT) runCleanups() {
	for i := len(f.cleanups) - 1; i >= 0; i-- {
		f.cleanups[i]()
	}
}

// TestStartWorkerJoinsWorkerAfterEarlyFailure simulates a helper that fails
// after the worker started: the worker blocks until the test releases it, and
// cleanup alone must release it by calling the unblock callback, and wait for
// it to return. Cancelling the context also ends the worker, so the test
// records that the callback ran and that it closed the gate.
func TestStartWorkerJoinsWorkerAfterEarlyFailure(t *testing.T) {
	t.Parallel()
	fake := &fakeCleanupT{}
	gate := make(chan struct{})
	var finished, unblocked atomic.Bool
	unblock := onceFunc(func() {
		unblocked.Store(true)
		close(gate)
	})
	result := startWorker(fake, t.Context(), unblock, func(ctx context.Context) error {
		select {
		case <-gate:
		case <-ctx.Done():
		}
		finished.Store(true)
		return ctx.Err()
	})
	// A helper would call Fatal here, and the test would never read result.
	fake.runCleanups()
	if !finished.Load() {
		t.Fatal("cleanup returned before the worker finished")
	}
	if !unblocked.Load() {
		t.Fatal("cleanup did not call the unblock callback")
	}
	select {
	case <-gate:
	default:
		t.Fatal("cleanup did not release the gate")
	}
	if len(fake.errs) != 0 {
		t.Fatalf("cleanup reported %v", fake.errs)
	}
	if err := <-result; err == nil {
		t.Fatal("cancelled worker returned no error")
	}
}
