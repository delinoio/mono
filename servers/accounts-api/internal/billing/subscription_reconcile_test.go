// SPDX-License-Identifier: FSL-1.1-ALv2

package billing

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Values of the cancellation reconcile tests. The budget is virtual: stepClock
// moves a fixed step on every reading, so a budget of 35 seconds with a step of
// 10 seconds allows exactly two attempts in a pass, whatever the speed of the
// machine: the pass reads the clock at its start, before each candidate-list
// query and before each candidate. A wrapped scan adds one reading, so a pass
// that wraps can attempt one candidate less. Only the lock waits of the
// contended rows use real time.
//
// The row timeout is real time and also applies to a healthy row, which runs
// a transaction of several queries. On a loaded runner, 100 ms was too short
// for a healthy row, and the pass then reported a failure that the test did
// not expect. A contended row waits the full timeout for its lock, so the
// timeout is a real slow wait: 1 second is far above the time of a healthy
// row and keeps the tests with up to four contended rows short.
const (
	cancelTestBudget     = 35 * time.Second
	cancelTestStep       = 10 * time.Second
	cancelTestRowTimeout = time.Second
)

// stepClock is a monotonic clock that moves one step on every reading.
type stepClock struct {
	mu    sync.Mutex
	now   time.Time
	step  time.Duration
	reads int
}

func (c *stepClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	t := c.now
	c.now = c.now.Add(c.step)
	c.reads++
	return t
}

// cancellationFixture returns a fixture whose cancellation reconcile has a
// virtual budget that allows two attempts per pass and a short attempt timeout.
func cancellationFixture(t *testing.T) *fixture {
	t.Helper()
	f := newFixture(t)
	clock := &stepClock{now: time.Date(2026, 5, 10, 12, 0, 0, 0, time.UTC), step: cancelTestStep}
	f.s.elapsed = clock.Now
	f.s.subscriptionCancellationBudget = cancelTestBudget
	f.s.subscriptionCancellationTimeout = cancelTestRowTimeout
	return f
}

// pendingCancellation creates a billing account whose current subscription is
// the Polar subscription id and saves a cancellation of it that a writer did
// not consume. IDs sort in the order the tests name them.
func (f *fixture) pendingCancellation(id string) string {
	f.t.Helper()
	acct := f.account()
	f.tx(func(tx pgx.Tx) error {
		now := f.s.timestamp()
		if err := recordProviderSubscription(ctx(), tx, id, acct, now); err != nil {
			return err
		}
		if err := saveSubscription(ctx(), tx, acct, Subscription{Status: SubscriptionActive, ProviderSubscriptionID: id}, "", now); err != nil {
			return err
		}
		eventID := "evt_" + id
		if _, err := tx.Exec(ctx(), `INSERT INTO paddle_events (paddle_event_id, event_type, result, process_time)
			VALUES ($1, 'subscription.canceled', 'pending', $2)`, eventID, now); err != nil {
			return err
		}
		return storePendingSubscriptionCancellation(ctx(), tx, id, eventID, now.Add(time.Minute))
	})
	return acct
}

func (f *fixture) cancellationPending(id string) bool {
	f.t.Helper()
	return f.count(`SELECT count(*) FROM pending_subscription_cancellations WHERE paddle_subscription_id = $1`, id) == 1
}

func (f *fixture) wantCanceled(acct string, canceled bool) {
	f.t.Helper()
	sub, err := LoadSubscription(ctx(), f.db.Pool, acct, false)
	if err != nil {
		f.t.Fatal(err)
	}
	if got := sub.Status == SubscriptionCanceled; got != canceled {
		f.t.Fatalf("subscription status = %q, canceled = %t, want %t", sub.Status, got, canceled)
	}
}

// lockSubscriptions holds the Polar subscription lock of every id on its own
// connection, like a slow transaction of another instance, until release.
func (f *fixture) lockSubscriptions(ids ...string) (release func()) {
	f.t.Helper()
	_, release = f.lockSubscriptionsWithPIDs(ids...)
	return release
}

// lockSubscriptionsWithPIDs is lockSubscriptions that also returns the
// backend PID of the connection that holds each lock, in the order of ids, so
// that a test can observe an attempt that waits behind it.
func (f *fixture) lockSubscriptionsWithPIDs(ids ...string) (holderPIDs []int32, release func()) {
	f.t.Helper()
	var txs []pgx.Tx
	var conns []*pgx.Conn
	release = func() {
		for _, tx := range txs {
			_ = tx.Rollback(ctx())
		}
		for _, conn := range conns {
			_ = conn.Close(ctx())
		}
		txs, conns = nil, nil
	}
	f.t.Cleanup(release)
	for _, id := range ids {
		conn, err := pgx.ConnectConfig(ctx(), f.db.Pool.Config().ConnConfig.Copy())
		if err != nil {
			f.t.Fatal(err)
		}
		conns = append(conns, conn)
		tx, err := conn.Begin(ctx())
		if err != nil {
			f.t.Fatal(err)
		}
		txs = append(txs, tx)
		if err := lockProviderSubscription(ctx(), tx, id); err != nil {
			f.t.Fatal(err)
		}
		holderPIDs = append(holderPIDs, int32(conn.PgConn().PID()))
	}
	return holderPIDs, release
}

func (f *fixture) cursor() string {
	if f.s.subscriptionCancellationCursor == nil {
		return ""
	}
	return *f.s.subscriptionCancellationCursor
}

// A prefix of cancellations whose locks are held must not use a whole pass:
// each pass stops when its budget is spent, the later task of the same
// RunOnce still runs, the next pass continues after the attempted rows and so
// reaches the healthy row after the prefix, and after the locks are released
// the earlier rows are tried again after the wrap.
func TestRunOnceBudgetsCancellationReconcileAcrossAContendedPrefix(t *testing.T) {
	t.Parallel()
	f := cancellationFixture(t)
	contended := []string{"sub_c1", "sub_c2", "sub_c3", "sub_c4"}
	accounts := map[string]string{}
	for _, id := range contended {
		accounts[id] = f.pendingCancellation(id)
	}
	accounts["sub_h5"] = f.pendingCancellation("sub_h5")
	release := f.lockSubscriptions(contended...)

	// Each pass has a due expiry notice for the later delivery task.
	passes := 0
	pass := func() {
		t.Helper()
		f.queueNotice(f.account())
		passes++
		before := len(f.email.Messages())
		f.s.RunOnce(ctx())
		if got := len(f.email.Messages()); got <= before {
			t.Fatalf("emails after pass %d = %d, were %d: a task after the cancellation reconcile did not run", passes, got, before)
		}
	}

	pass()
	if got := f.cursor(); got != "sub_c2" {
		t.Fatalf("cursor after the first pass = %q, want sub_c2 (two attempts of the budget)", got)
	}
	for _, id := range append(contended, "sub_h5") {
		if !f.cancellationPending(id) {
			t.Fatalf("cancellation %s is not pending after the first pass", id)
		}
	}
	f.wantCanceled(accounts["sub_h5"], false)

	pass()
	if got := f.cursor(); got != "sub_c4" {
		t.Fatalf("cursor after the second pass = %q, want sub_c4", got)
	}

	// The third pass reaches the healthy row before it wraps.
	pass()
	if f.cancellationPending("sub_h5") {
		t.Fatal("the healthy cancellation is still pending after the third pass")
	}
	f.wantCanceled(accounts["sub_h5"], true)
	for _, id := range contended {
		if !f.cancellationPending(id) {
			t.Fatalf("contended cancellation %s was consumed while its lock was held", id)
		}
		f.wantCanceled(accounts[id], false)
	}

	// Earlier rows stay eligible: after release, the next passes finish them.
	release()
	for range 3 {
		if f.count(`SELECT count(*) FROM pending_subscription_cancellations`) == 0 {
			break
		}
		pass()
	}
	if n := f.count(`SELECT count(*) FROM pending_subscription_cancellations`); n != 0 {
		t.Fatalf("%d cancellations are still pending after the locks were released", n)
	}
	for id, acct := range accounts {
		f.wantCanceled(acct, true)
		if f.cancellationPending(id) {
			t.Fatalf("cancellation %s is still pending", id)
		}
	}
}

// A pass reports the first failure with the number of failed rows, and a row
// that failed stays stored and eligible, while a healthy row after it is
// reconciled in the same pass when the budget allows.
func TestReconcileCancellationsReportsFailuresAndKeepsFailedRows(t *testing.T) {
	t.Parallel()
	f := cancellationFixture(t)
	locked := f.pendingCancellation("sub_a1")
	healthy := f.pendingCancellation("sub_b2")
	f.lockSubscriptions("sub_a1")

	err := f.s.reconcilePendingSubscriptionCancellations(ctx())
	if err == nil || !strings.Contains(err.Error(), "1 pending subscription cancellations failed") ||
		!strings.Contains(err.Error(), "sub_a1") {
		t.Fatalf("pass error = %v, want the failed row and its count", err)
	}
	if !f.cancellationPending("sub_a1") {
		t.Fatal("the failed cancellation was not kept")
	}
	f.wantCanceled(locked, false)
	if f.cancellationPending("sub_b2") {
		t.Fatal("the healthy cancellation after the failed one is still pending")
	}
	f.wantCanceled(healthy, true)
	if got := f.cursor(); got != "sub_b2" {
		t.Fatalf("cursor = %q, want sub_b2", got)
	}
}

// Control: a short list that fits the budget is reconciled completely in one
// pass, whatever the cursor of an earlier pass was, and the cursor does not
// hide rows from the next pass.
func TestReconcileCancellationsSmallListFinishesInOnePass(t *testing.T) {
	t.Parallel()
	f := cancellationFixture(t)
	f.s.subscriptionCancellationBudget = time.Hour
	accounts := map[string]string{}
	for _, id := range []string{"sub_a1", "sub_b2", "sub_c3"} {
		accounts[id] = f.pendingCancellation(id)
	}
	// An earlier pass stopped after the middle row.
	middle := "sub_b2"
	f.s.subscriptionCancellationCursor = &middle

	if err := f.s.reconcilePendingSubscriptionCancellations(ctx()); err != nil {
		t.Fatal(err)
	}
	if n := f.count(`SELECT count(*) FROM pending_subscription_cancellations`); n != 0 {
		t.Fatalf("%d cancellations are pending after one pass over a small list", n)
	}
	for _, acct := range accounts {
		f.wantCanceled(acct, true)
	}
	// A later pass without candidates is a no-op that keeps the cursor usable.
	if err := f.s.reconcilePendingSubscriptionCancellations(ctx()); err != nil {
		t.Fatal(err)
	}
	later := f.pendingCancellation("sub_a0")
	if err := f.s.reconcilePendingSubscriptionCancellations(ctx()); err != nil {
		t.Fatal(err)
	}
	f.wantCanceled(later, true)
}

// When the pass context has a deadline, the budget is a part of the time that
// remains, so a pass that is short on time still leaves time for later tasks.
// The deadline gives a budget of 35 seconds, and the configured budget is far
// larger, so only the pass share can stop the pass. The budget is spent on the
// virtual clock, so runner scheduling does not change how many attempts fit.
// The real deadline is far enough away that the time before the pass computes
// its budget does not matter.
func TestReconcileCancellationsBudgetIsAPartOfTheRemainingPass(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name     string
		step     time.Duration
		attempts int
		cursor   string
	}{
		// The pass reads the clock at its start, before the candidate-list
		// query and before each candidate.
		{name: "second attempt fits", step: cancelTestStep, attempts: 2, cursor: "sub_c2"},
		{name: "budget spent before second attempt", step: 15 * time.Second, attempts: 1, cursor: "sub_c1"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := cancellationFixture(t)
			clock := &stepClock{now: time.Date(2026, 5, 10, 12, 0, 0, 0, time.UTC), step: tc.step}
			f.s.elapsed = clock.Now
			f.s.subscriptionCancellationBudget = time.Hour
			f.s.subscriptionCancellationTimeout = 300 * time.Millisecond
			ids := []string{"sub_c1", "sub_c2", "sub_c3", "sub_c4"}
			for _, id := range ids {
				f.pendingCancellation(id)
			}
			f.lockSubscriptions(ids...)

			passCtx, cancel := context.WithTimeout(ctx(), subscriptionCancellationPassShare*cancelTestBudget)
			defer cancel()
			err := f.s.reconcilePendingSubscriptionCancellations(passCtx)
			want := fmt.Sprintf("%d pending subscription cancellations failed", tc.attempts)
			if err == nil || !strings.Contains(err.Error(), want) {
				t.Fatalf("pass error = %v, want %q", err, want)
			}
			if got := f.cursor(); got != tc.cursor {
				t.Fatalf("cursor = %q, want %s", got, tc.cursor)
			}
		})
	}
}

// Worker stop ends the pass in the attempt that waits for a lock. The test
// stops the worker only after PostgreSQL reports that the attempt waits behind
// the held lock, so the stop cannot be seen before the attempt starts. The row
// did not get a result, so the cursor stays before it.
func TestReconcileCancellationsStopsWithTheWorker(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.pendingCancellation("sub_c1")
	holderPIDs, release := f.lockSubscriptionsWithPIDs("sub_c1")
	passCtx, cancel := context.WithCancel(ctx())
	defer cancel()

	done := make(chan error, 1)
	go func() { done <- f.s.reconcilePendingSubscriptionCancellations(passCtx) }()
	f.waitForAccountLockWait(holderPIDs[0])

	stopped := time.Now()
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("pass error = %v, want context.Canceled", err)
		}
		if took := time.Since(stopped); took > subscriptionCancellationTimeout/2 {
			t.Fatalf("the pass took %v after the worker stopped, want it to stop at once", took)
		}
	case <-time.After(subscriptionCancellationTimeout):
		release()
		<-done
		t.Fatal("the pass did not stop after the worker stopped")
	}
	if f.s.subscriptionCancellationCursor != nil {
		t.Fatalf("cursor = %q after an attempt that the worker stopped, want none", f.cursor())
	}
	if !f.cancellationPending("sub_c1") {
		t.Fatal("the cancellation was consumed although its attempt was stopped")
	}
}

// lockPendingCancellations holds the table of the saved cancellations on its
// own connection, like a slow migration or maintenance statement, so a
// candidate-list query waits until release.
func (f *fixture) lockPendingCancellations() (holderPID int32, release func()) {
	f.t.Helper()
	conn, err := pgx.ConnectConfig(ctx(), f.db.Pool.Config().ConnConfig.Copy())
	if err != nil {
		f.t.Fatal(err)
	}
	release = sync.OnceFunc(func() { _ = conn.Close(ctx()) })
	f.t.Cleanup(release)
	if _, err := conn.Exec(ctx(), `BEGIN; LOCK TABLE pending_subscription_cancellations IN ACCESS EXCLUSIVE MODE`); err != nil {
		f.t.Fatal(err)
	}
	return int32(conn.PgConn().PID()), release
}

// A candidate-list query that waits past the budget ends the reconciliation
// while the pass context is live: the later tasks of the same RunOnce run,
// and a later pass scans again.
func TestRunOnceBoundsAHeldCancellationScanByTheBudget(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	logs := f.captureLogs()
	f.s.subscriptionCancellationBudget = 500 * time.Millisecond
	acct := f.pendingCancellation("sub_a1")
	_, release := f.lockPendingCancellations()
	f.queueNotice(f.account())

	// The deadline of a worker pass only ends a scan that the budget does not
	// bound. A shorter deadline would leave no time to deliver notifications.
	passCtx, cancel := context.WithTimeout(ctx(), workerRunTimeout)
	defer cancel()
	f.s.RunOnce(passCtx)

	if err := passCtx.Err(); err != nil {
		t.Fatalf("the pass context ended: %v", err)
	}
	if len(f.email.Messages()) == 0 {
		t.Fatal("a task after the cancellation reconcile did not run")
	}
	if got := logs.String(); !strings.Contains(got, "billing_subscription_cancellation_budget_spent") ||
		strings.Contains(got, "billing_worker_task_failed") {
		t.Fatalf("logs = %s, want a spent budget and no failed task", got)
	}
	if f.s.subscriptionCancellationCursor != nil {
		t.Fatalf("cursor = %q after a scan without a result, want none", f.cursor())
	}

	release()
	f.wantCanceled(acct, false)
	f.s.subscriptionCancellationBudget = time.Hour
	if err := f.s.reconcilePendingSubscriptionCancellations(ctx()); err != nil {
		t.Fatal(err)
	}
	f.wantCanceled(acct, true)
}

// A wrapped scan that waits past the budget ends the pass with the failures of
// the attempts before it, and keeps the cursor of the last attempt.
func TestReconcileCancellationsBoundsAHeldWrappedScanByTheBudget(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	logs := f.captureLogs()
	f.s.subscriptionCancellationBudget = 3 * time.Second
	f.s.subscriptionCancellationTimeout = cancelTestRowTimeout
	earlier := f.pendingCancellation("sub_a1")
	failing := f.pendingCancellation("sub_c3")
	releaseRow := f.lockSubscriptions("sub_c3")
	cursor := "sub_b2"
	f.s.subscriptionCancellationCursor = &cursor

	// Lock the table at the first clock reading after the attempt of sub_c3,
	// which comes before the wrapped scan.
	var releaseTable func()
	f.s.elapsed = func() time.Time {
		if releaseTable == nil && f.cursor() == "sub_c3" {
			_, releaseTable = f.lockPendingCancellations()
		}
		return time.Now()
	}

	passCtx, cancel := context.WithTimeout(ctx(), 30*time.Second)
	defer cancel()
	err := f.s.reconcilePendingSubscriptionCancellations(passCtx)
	if err == nil || !strings.Contains(err.Error(), "1 pending subscription cancellations failed") ||
		!strings.Contains(err.Error(), "sub_c3") {
		t.Fatalf("pass error = %v, want the failed row and its count", err)
	}
	if ctxErr := passCtx.Err(); ctxErr != nil {
		t.Fatalf("the pass context ended: %v", ctxErr)
	}
	if got := logs.String(); !strings.Contains(got, "billing_subscription_cancellation_budget_spent") {
		t.Fatalf("logs = %s, want a spent budget", got)
	}
	if got := f.cursor(); got != "sub_c3" {
		t.Fatalf("cursor = %q, want sub_c3", got)
	}

	releaseTable()
	releaseRow()
	f.wantCanceled(earlier, false)
	f.s.subscriptionCancellationBudget = time.Hour
	if err := f.s.reconcilePendingSubscriptionCancellations(ctx()); err != nil {
		t.Fatal(err)
	}
	f.wantCanceled(earlier, true)
	f.wantCanceled(failing, true)
}

// The budget also bounds the wait for a pooled connection of the scan.
func TestReconcileCancellationsBoundsTheScanConnectionWaitByTheBudget(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	logs := f.captureLogs()
	f.s.subscriptionCancellationBudget = 500 * time.Millisecond
	acct := f.pendingCancellation("sub_a1")
	var held []*pgxpool.Conn
	release := func() {
		for _, conn := range held {
			conn.Release()
		}
		held = nil
	}
	t.Cleanup(release)
	for range f.db.Pool.Config().MaxConns {
		conn, err := f.db.Pool.Acquire(ctx())
		if err != nil {
			t.Fatal(err)
		}
		held = append(held, conn)
	}

	passCtx, cancel := context.WithTimeout(ctx(), 30*time.Second)
	defer cancel()
	if err := f.s.reconcilePendingSubscriptionCancellations(passCtx); err != nil {
		t.Fatalf("pass error = %v, want none", err)
	}
	if err := passCtx.Err(); err != nil {
		t.Fatalf("the pass context ended: %v", err)
	}
	if got := logs.String(); !strings.Contains(got, "billing_subscription_cancellation_budget_spent") {
		t.Fatalf("logs = %s, want a spent budget", got)
	}

	release()
	f.s.subscriptionCancellationBudget = time.Hour
	if err := f.s.reconcilePendingSubscriptionCancellations(ctx()); err != nil {
		t.Fatal(err)
	}
	f.wantCanceled(acct, true)
}

// A worker stop during a candidate-list query returns the context error, not a
// spent budget.
func TestReconcileCancellationsStopsAHeldScanWithTheWorker(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	logs := f.captureLogs()
	f.pendingCancellation("sub_a1")
	holderPID, release := f.lockPendingCancellations()
	passCtx, cancel := context.WithCancel(ctx())
	defer cancel()

	done := make(chan error, 1)
	go func() { done <- f.s.reconcilePendingSubscriptionCancellations(passCtx) }()
	f.waitForAccountLockWait(holderPID)
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("pass error = %v, want context.Canceled", err)
		}
	case <-time.After(subscriptionCancellationTimeout):
		release()
		<-done
		t.Fatal("the pass did not stop after the worker stopped")
	}
	if got := logs.String(); strings.Contains(got, "billing_subscription_cancellation_budget_spent") {
		t.Fatalf("logs = %s, want no spent budget", got)
	}
}

// A worker stop that interrupts a pass does not hide the failure of an earlier
// attempt: RunOnce reports it once, also when the failure is the timeout of
// that attempt. A stop before any failure stays quiet. The rows stay stored.
// The test stops the worker on a clock reading of the pass, which reads the
// clock at its start, before each candidate-list query and before each
// candidate.
func TestRunOnceReportsCancellationFailuresOfAnInterruptedPass(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name       string
		cursor     string
		locked     string
		stopAtRead int
	}{
		{name: "during the next attempt", locked: "sub_a1", stopAtRead: 4},
		{name: "during the wrapped scan", cursor: "sub_b2", locked: "sub_c3", stopAtRead: 4},
		{name: "before any failure", stopAtRead: 3},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t)
			logs := f.captureLogs()
			f.s.subscriptionCancellationTimeout = cancelTestRowTimeout
			ids := []string{"sub_a1", "sub_c3"}
			for _, id := range ids {
				f.pendingCancellation(id)
			}
			if tc.locked != "" {
				f.lockSubscriptions(tc.locked)
			}
			if tc.cursor != "" {
				f.s.subscriptionCancellationCursor = &tc.cursor
			}
			passCtx, cancel := context.WithCancel(ctx())
			defer cancel()
			reads := 0
			f.s.elapsed = func() time.Time {
				if reads++; reads == tc.stopAtRead {
					cancel()
				}
				return time.Now()
			}

			f.s.RunOnce(passCtx)

			if passCtx.Err() == nil {
				t.Fatal("the worker was not stopped")
			}
			got := logs.String()
			want := 0
			if tc.locked != "" {
				want = 1
				if !strings.Contains(got, "1 pending subscription cancellations failed") ||
					!strings.Contains(got, "subscription "+tc.locked) {
					t.Fatalf("logs = %s, want the failure of %s and its count", got, tc.locked)
				}
			}
			if n := strings.Count(got, "billing_worker_task_failed"); n != want {
				t.Fatalf("task failure records = %d, want %d: %s", n, want, got)
			}
			for _, id := range ids {
				if !f.cancellationPending(id) {
					t.Fatalf("cancellation %s is not pending", id)
				}
			}
		})
	}
}
