// SPDX-License-Identifier: FSL-1.1-ALv2

package billing

import (
	"context"
	"errors"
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

// groupT is the part of testing.TB that startWorkerGroup uses. A test double
// implements it to run the cleanup after a simulated early failure or to
// record a timeout failure.
type groupT interface {
	cleanupT
	Fatalf(format string, args ...any)
}

// workerGroup is a set of workers that share one context with a deadline.
type workerGroup[T any] struct {
	// ctx is the worker context. It ends when the budget passes, when the
	// parent context ends, or when cleanup cancels it.
	ctx    context.Context
	cancel context.CancelFunc
	budget time.Duration
	// joinTimeout bounds how long cleanup waits for the workers after it
	// cancelled them. It starts a new timer, so the deadline of ctx does not
	// shorten it.
	joinTimeout time.Duration
	n           int
	// results holds room for every worker, so a worker returns even when the
	// test left before it read the results.
	results chan T
	// done closes after every worker returned.
	done chan struct{}
}

// startWorkerGroup starts n goroutines that run run with one worker context.
// The context ends budget after this call (before any worker starts), so one
// deadline covers pool admission, transaction control and the SQL of every
// worker. Cleanup cancels the context, calls unblock (for example, a lock
// release; it must be safe to call more than once) and waits for all workers
// with a new workerJoinTimeout timer. Call it after the fixture and the lock
// holder are set up and before the first worker starts, so that its cleanup
// runs before the fixture closes the pool and drops the database, also when a
// helper calls Fatal before the test reads the results.
func startWorkerGroup[T any](t groupT, parent context.Context, n int, budget time.Duration, unblock func(), run func(ctx context.Context) T) *workerGroup[T] {
	t.Helper()
	workerCtx, cancel := context.WithTimeout(parent, budget)
	g := &workerGroup[T]{
		ctx:         workerCtx,
		cancel:      cancel,
		budget:      budget,
		joinTimeout: workerJoinTimeout,
		n:           n,
		results:     make(chan T, n),
		done:        make(chan struct{}),
	}
	t.Cleanup(func() {
		cancel()
		if unblock != nil {
			unblock()
		}
		select {
		case <-g.done:
		case <-time.After(g.joinTimeout):
			t.Errorf("%d workers did not stop within %s of cleanup", n, g.joinTimeout)
		}
	})
	var wg sync.WaitGroup
	for range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			g.results <- run(workerCtx)
		}()
	}
	go func() {
		wg.Wait()
		close(g.done)
	}()
	return g
}

// wait returns the results of all workers. It fails the test with the name of
// phase (for example, "deductions after releasing the account lock") when the
// workers do not all return before the worker context ends, so a stalled
// worker is reported by the fixture and not by the package timeout. Cleanup
// still joins the workers that the failure left behind.
func (g *workerGroup[T]) wait(t groupT, phase string) []T {
	t.Helper()
	select {
	case <-g.done:
	case <-g.ctx.Done():
		t.Fatalf("%d workers did not return within the %s worker budget during %s: %v", g.n, g.budget, phase, g.ctx.Err())
	}
	// Workers that return because the deadline cancelled them also close done.
	if errors.Is(g.ctx.Err(), context.DeadlineExceeded) {
		t.Fatalf("%d workers did not return within the %s worker budget during %s: %v", g.n, g.budget, phase, g.ctx.Err())
	}
	results := make([]T, 0, g.n)
	for range g.n {
		results = append(results, <-g.results)
	}
	return results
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

// fakeGroupT is a fakeCleanupT whose Fatalf records the message and ends the
// goroutine like testing.T.Fatalf does. Run the code that can call Fatalf in
// its own goroutine.
type fakeGroupT struct {
	fakeCleanupT
	fatal atomic.Value
}

func (f *fakeGroupT) Fatalf(format string, args ...any) {
	f.fatal.Store(fmt.Sprintf(format, args...))
	runtime.Goexit()
}

// runUntilFatal runs scenario in its own goroutine, waits for it to end and
// returns the Fatalf message ("" when the scenario returned normally).
func (f *fakeGroupT) runUntilFatal(scenario func()) string {
	done := make(chan struct{})
	go func() {
		defer close(done)
		scenario()
	}()
	<-done
	message, _ := f.fatal.Load().(string)
	return message
}

// TestLedgerDeductionWorkersStallAfterRelease stalls the deductions after the
// staged account lock checkpoint: a second dedicated connection holds an
// ACCESS EXCLUSIVE lock on credit_grants, which the first deduction that gets
// the account lock queries next. The group wait must fail with its own
// timeout that names the phase, the workers must return while that lock is
// still held (the worker context reaches transaction control and the blocked
// SQL), and the lock is released only afterwards.
func TestLedgerDeductionWorkersStallAfterRelease(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	acct := f.account()
	f.grant(acct, LedgerManualTopUp, 10*usd)
	const deductions = 20
	f.requirePoolCapacity(2)
	overlapping := min(deductions, int(f.db.Pool.Config().MaxConns))
	// The budget covers the observations below, which take milliseconds; it
	// is long enough for a starved runner and short enough to keep the test
	// quick.
	const budget = 10 * time.Second

	releaseAccount := f.holdLockOnDedicatedConn(`SELECT 1 FROM billing_accounts WHERE billing_account_id = $1 FOR UPDATE`, acct)
	releaseGrants := f.holdLockOnDedicatedConn(`LOCK TABLE credit_grants IN ACCESS EXCLUSIVE MODE`)
	fake := &fakeGroupT{}
	var workers *workerGroup[error]
	message := fake.runUntilFatal(func() {
		workers = f.startDeductionWorkers(fake, acct, deductions, budget, func() {
			releaseAccount()
			releaseGrants()
		})
		f.waitForLockWaiters(overlapping)
		releaseAccount()
		// A worker passed the account lock and waits at the grants query.
		f.waitForRelationLockWait("credit_grants")
		workers.wait(fake, "deductions after releasing the account lock while credit_grants is locked")
	})
	if !strings.Contains(message, "deductions after releasing the account lock while credit_grants is locked") ||
		!strings.Contains(message, "worker budget") {
		t.Fatalf("fixture failure %q does not report the worker timeout and its phase", message)
	}
	// The grants lock is still held: only the worker context ended the workers.
	select {
	case <-workers.done:
	case <-time.After(workerResultTimeout):
		t.Fatal("workers did not return while the credit_grants lock was held")
	}
	for range deductions {
		if err := <-workers.results; err == nil {
			t.Fatal("a deduction succeeded while the credit_grants lock was held")
		}
	}
	// Cleanup runs before the fixture closes the pool and drops the database.
	fake.runCleanups()
	if len(fake.errs) != 0 {
		t.Fatalf("cleanup reported %v", fake.errs)
	}
}

// TestOverlappingAdjustmentStallAfterRelease stalls the overlapping deliveries
// after the staged purchase lock checkpoint: a second dedicated connection
// holds an ACCESS EXCLUSIVE lock on credit_grants, which the first delivery
// that gets the purchase lock queries next. The group wait must fail with its
// own timeout that names the phase, the workers must return while that lock is
// still held (the worker context reaches the request, the transaction control
// and the blocked SQL), and cleanup must join them without errors.
func TestOverlappingAdjustmentStallAfterRelease(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	const deliveries = 4
	f.requirePoolCapacity(deliveries)
	acct := f.account()
	const txn = "txn_stall"
	pay := purchase(txn, acct, LedgerSubscriptionCredit, 1000)
	refund := paddletest.Adjustment("adj_stall", "refund", "approved", txn, 300)
	// The budget covers the observations below, which take milliseconds; it
	// is long enough for a starved runner and short enough to keep the test
	// quick.
	const budget = 10 * time.Second

	releasePurchase := f.holdLockOnDedicatedConn(
		`SELECT pg_advisory_xact_lock(hashtextextended('paddle_credit_txn:' || $1::text, 0))`, txn)
	releaseGrants := f.holdLockOnDedicatedConn(`LOCK TABLE credit_grants IN ACCESS EXCLUSIVE MODE`)
	fake := &fakeGroupT{}
	var workers *workerGroup[int]
	message := fake.runUntilFatal(func() {
		workers = f.startDeliveryWorkers(fake, []signedDelivery{
			f.signDelivery(paddle.EventAdjustmentCreated, refund),
			f.signDelivery(paddle.EventAdjustmentUpdated, refund),
			f.signDelivery(paddle.EventTransactionCompleted, pay),
			f.signDelivery(paddle.EventTransactionCompleted, pay),
		}, budget, func() {
			releasePurchase()
			releaseGrants()
		})
		f.waitForLockWaiters(deliveries)
		releasePurchase()
		// A delivery passed the purchase lock and waits at the grants query.
		f.waitForRelationLockWait("credit_grants")
		workers.wait(fake, "overlapping deliveries after releasing the purchase lock while credit_grants is locked")
	})
	if !strings.Contains(message, "overlapping deliveries after releasing the purchase lock while credit_grants is locked") ||
		!strings.Contains(message, "worker budget") {
		t.Fatalf("fixture failure %q does not report the worker timeout and its phase", message)
	}
	// The grants lock is still held: only the worker context ended the workers.
	select {
	case <-workers.done:
	case <-time.After(workerResultTimeout):
		t.Fatal("workers did not return while the credit_grants lock was held")
	}
	for range deliveries {
		if code := <-workers.results; code == http.StatusOK {
			t.Fatalf("a delivery succeeded while the credit_grants lock was held, status %d", code)
		}
	}
	// Cleanup runs before the fixture closes the pool and drops the database.
	fake.runCleanups()
	if len(fake.errs) != 0 {
		t.Fatalf("cleanup reported %v", fake.errs)
	}
}
