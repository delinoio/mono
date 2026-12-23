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

// TestLedgerDeductionWorkersJoinAfterObserverFailure fails the observer after a
// worker reached the staged row lock. Cleanup alone must cancel the workers
// before it releases the staged lock, and it must return only after every
// worker returned.
func TestLedgerDeductionWorkersJoinAfterObserverFailure(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	acct := f.account()
	f.grant(acct, LedgerManualTopUp, 10*usd)
	const deductions = 20
	f.requirePoolCapacity(2)
	overlapping := min(deductions, int(f.db.Pool.Config().MaxConns))

	releaseAccount := f.holdLockOnDedicatedConn(`SELECT 1 FROM billing_accounts WHERE billing_account_id = $1 FOR UPDATE`, acct)
	fake := &fakeGroupT{}
	var workers *workerGroup[error]
	var releases int
	var cancelledBeforeRelease bool
	message := fake.runUntilFatal(func() {
		workers = f.startDeductionWorkers(fake, acct, deductions, deductionWorkerBudget, func() {
			releases++
			cancelledBeforeRelease = workers.ctx.Err() != nil
			releaseAccount()
		})
		f.waitForLockWaiters(overlapping)
		fake.Fatalf("observer failed after a worker reached the staged lock")
	})
	if message == "" {
		t.Fatal("scenario did not fail")
	}
	select {
	case <-workers.done:
		t.Fatal("workers returned before cleanup while the staged lock was held")
	default:
	}
	fake.runCleanups()
	if releases != 1 {
		t.Fatalf("cleanup released the staged lock %d times, want 1", releases)
	}
	if !cancelledBeforeRelease {
		t.Fatal("cleanup released the staged lock before it cancelled the workers")
	}
	select {
	case <-workers.done:
	default:
		t.Fatal("cleanup returned before every worker returned")
	}
	if len(fake.errs) != 0 {
		t.Fatalf("cleanup reported %v", fake.errs)
	}
}

// TestWorkerGroupCleanupReportsWorkerThatIgnoresCancellation checks that
// cleanup reports a worker group that outlasts the join timeout, and that the
// join timer starts again after the worker deadline expired.
func TestWorkerGroupCleanupReportsWorkerThatIgnoresCancellation(t *testing.T) {
	t.Parallel()
	fake := &fakeGroupT{}
	gate := make(chan struct{})
	started := make(chan struct{}, 2)
	g := startWorkerGroup(fake, t.Context(), 2, time.Millisecond, nil, func(context.Context) error {
		started <- struct{}{}
		<-gate
		return nil
	})
	g.joinTimeout = 50 * time.Millisecond
	<-started
	<-started
	// The worker deadline passed long before cleanup starts.
	<-g.ctx.Done()
	begin := time.Now()
	fake.runCleanups()
	if elapsed := time.Since(begin); elapsed < g.joinTimeout {
		t.Fatalf("cleanup returned after %s, before the join timeout %s", elapsed, g.joinTimeout)
	}
	if len(fake.errs) != 1 {
		t.Fatalf("cleanup reported %d errors, want 1", len(fake.errs))
	}
	close(gate)
	select {
	case <-g.done:
	case <-time.After(workerJoinTimeout):
		t.Fatal("workers did not return after the gate opened")
	}
}
