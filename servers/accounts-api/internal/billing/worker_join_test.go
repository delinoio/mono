// SPDX-License-Identifier: FSL-1.1-ALv2

package billing

import (
	"context"
	"fmt"
	"net/http"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/delinoio/mono/servers/accounts-api/internal/paddle"
	"github.com/delinoio/mono/servers/accounts-api/internal/paddle/paddletest"
)

// workerJoinTimeout bounds how long cleanup waits for a started worker.
const workerJoinTimeout = 30 * time.Second

// workerResultTimeout bounds how long a test waits for the result of a worker
// after it released the lock that the worker waited on.
const workerResultTimeout = 30 * time.Second

// awaitWorkerResult receives the result of a worker started by startWorker,
// and fails the test when none arrives within timeout. The failure names phase
// (for example, "webhook delivery after releasing the account lock") so that a
// stalled worker is not mistaken for another stall, and it lets the cleanup of
// startWorker cancel the worker and release its lock instead of waiting for the
// package timeout.
func awaitWorkerResult[T any](t interface {
	Helper()
	Fatalf(format string, args ...any)
}, result <-chan T, timeout time.Duration, phase string) T {
	t.Helper()
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case v := <-result:
		return v
	case <-timer.C:
		t.Fatalf("no worker result within %s during %s", timeout, phase)
		panic("unreachable: Fatalf stops the test")
	}
}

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

// fatalRecorder records a Fatalf call and ends the goroutine like
// testing.T.Fatalf does.
type fatalRecorder struct {
	message atomic.Value
}

func (*fatalRecorder) Helper() {}
func (r *fatalRecorder) Fatalf(format string, args ...any) {
	r.message.Store(fmt.Sprintf(format, args...))
	runtime.Goexit()
}

// TestAwaitWorkerResultNamesStalledPhase checks that a worker that returns no
// result fails the wait after its timeout with the name of the phase, and that
// a result that arrives in time is returned unchanged.
func TestAwaitWorkerResultNamesStalledPhase(t *testing.T) {
	t.Parallel()
	ready := make(chan int, 1)
	ready <- http.StatusOK
	if got := awaitWorkerResult(t, ready, time.Minute, "ready phase"); got != http.StatusOK {
		t.Fatalf("result %d, want %d", got, http.StatusOK)
	}

	recorder := &fatalRecorder{}
	done := make(chan struct{})
	go func() {
		defer close(done)
		awaitWorkerResult(recorder, make(chan int), 10*time.Millisecond, "stalled phase")
	}()
	select {
	case <-done:
	case <-time.After(workerJoinTimeout):
		t.Fatal("awaitWorkerResult did not return for a worker without a result")
	}
	message, _ := recorder.message.Load().(string)
	if !strings.Contains(message, "stalled phase") {
		t.Fatalf("failure message %q does not name the stalled phase", message)
	}
}

// TestWorkerCancellationReachesWebhookRequest holds the billing account lock,
// starts a webhook delivery that waits for it and cancels the worker context.
// The delivery must return while the lock is still held, which shows that the
// worker context reaches the handler through the request.
func TestWorkerCancellationReachesWebhookRequest(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	acct := f.account()
	eventTime := f.clock.Now()
	body := paddletest.Event("evt_cancelled_delivery", paddle.EventTransactionCompleted, eventTime,
		purchase("txn_cancelled_delivery", acct, LedgerManualTopUp, 2500))
	signature := paddle.SignatureHeaderValue(whSecret, eventTime, body)

	holderPID, release := f.holdAccountLock(acct)
	workerCtx, cancel := context.WithCancel(ctx())
	defer cancel()
	result := startWorker(t, workerCtx, release, func(runCtx context.Context) int {
		return f.deliverContext(runCtx, body, signature)
	})
	f.waitForAccountLockWait(holderPID)

	cancel()
	// The lock is still held here, so only the cancellation can end the wait.
	code := awaitWorkerResult(t, result, workerResultTimeout, "webhook delivery after cancelling the worker while the account lock is held")
	if code == http.StatusOK {
		t.Fatalf("cancelled delivery status %d, want an error status", code)
	}
	release()
	if got := f.count(`SELECT count(*) FROM paddle_events WHERE paddle_event_id = $1`, "evt_cancelled_delivery"); got != 0 {
		t.Fatalf("cancelled delivery recorded %d events, want 0", got)
	}
}
