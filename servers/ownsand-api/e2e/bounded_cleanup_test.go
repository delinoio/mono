// SPDX-License-Identifier: FSL-1.1-ALv2

package e2e

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/jackc/pgx/v5"
)

// databaseCleanupBound is the longest that a deferred database cleanup step
// (a rollback or a connection close) of a fixture can hold up the remaining
// cleanup. It is the same bound as the database timeout in the billing link
// tests.
const databaseCleanupBound = 5 * time.Second

// cleanupLogger is the part of testing.TB that the bounded cleanup helpers
// use. A cleanup failure is only logged, so the failure that ended the
// scenario stays the reported result.
type cleanupLogger interface {
	Helper()
	Logf(format string, args ...any)
}

type rollbacker interface {
	Rollback(context.Context) error
}

type connCloser interface {
	Close(context.Context) error
}

// boundedCleanup runs step with a context that is independent of the
// scenario context, because a scenario that ran out of time has a canceled
// context, and waits at most bound for it. A step that does not answer in
// time is abandoned and logged: a later cleanup step must still run.
//
// The abandoned step keeps its goroutine until its own context ends, which
// pgx honors by closing the connection. A step that ignores its context stays
// until the test process exits, which is acceptable for a fixture that fails.
func boundedCleanup(t cleanupLogger, name string, bound time.Duration, step func(context.Context) error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), bound)
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- step(ctx) }()
	select {
	case err := <-done:
		if err != nil && !errors.Is(err, pgx.ErrTxClosed) {
			t.Logf("fixture cleanup %s failed: %v", name, err)
		}
	case <-ctx.Done():
		t.Logf("fixture cleanup %s did not finish within %s; continuing with the remaining cleanup", name, bound)
	}
}

// boundedRollback rolls back tx within bound. A transaction that already
// committed answers pgx.ErrTxClosed without a database query, which is not
// reported.
func boundedRollback(t cleanupLogger, tx rollbacker, bound time.Duration) {
	t.Helper()
	boundedCleanup(t, "rollback", bound, tx.Rollback)
}

// boundedClose closes conn within bound.
func boundedClose(t cleanupLogger, conn connCloser, bound time.Duration) {
	t.Helper()
	boundedCleanup(t, "connection close", bound, conn.Close)
}

type recordedLogs struct {
	lines atomic.Int32
}

func (r *recordedLogs) Helper()             {}
func (r *recordedLogs) Logf(string, ...any) { r.lines.Add(1) }
func (r *recordedLogs) count() int          { return int(r.lines.Load()) }

// blockingRollback is a transaction whose database does not answer. It ends
// when its context ends, as pgx does, unless ignoreContext is set, which
// models a step that never returns until release is closed.
type blockingRollback struct {
	ignoreContext bool
	release       chan struct{}
	calls         atomic.Int32
}

func (b *blockingRollback) Rollback(ctx context.Context) error {
	b.calls.Add(1)
	if b.ignoreContext {
		<-b.release
		return nil
	}
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-b.release:
		return nil
	}
}

type fakeConn struct{ closed atomic.Int32 }

func (c *fakeConn) Close(context.Context) error { c.closed.Add(1); return nil }

// TestBoundedRollbackReleasesAfterAnUnansweredRollback checks that a rollback
// that never gets an answer holds the fixture for the bound at most, and that
// the cleanup steps after it still run.
func TestBoundedRollbackReleasesAfterAnUnansweredRollback(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name          string
		ignoreContext bool
	}{
		{"database honors the context", false},
		{"database ignores the context", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				tx := &blockingRollback{ignoreContext: tc.ignoreContext, release: make(chan struct{})}
				// Unblock a step that ignores its context, so the bubble can end.
				defer close(tx.release)
				logs := &recordedLogs{}
				observer, blocker := &fakeConn{}, &fakeConn{}

				start := time.Now()
				func() {
					// The same order as the fixture: the rollback defer runs
					// first, then the connection closes.
					defer boundedClose(logs, observer, databaseCleanupBound)
					defer boundedClose(logs, blocker, databaseCleanupBound)
					defer boundedRollback(logs, tx, databaseCleanupBound)
				}()

				if elapsed := time.Since(start); elapsed != databaseCleanupBound {
					t.Fatalf("cleanup took %s, want exactly the %s bound", elapsed, databaseCleanupBound)
				}
				if tx.calls.Load() != 1 {
					t.Fatalf("rollback calls = %d, want 1", tx.calls.Load())
				}
				if observer.closed.Load() != 1 || blocker.closed.Load() != 1 {
					t.Fatalf("closed observer=%d blocker=%d, want both released after the unanswered rollback",
						observer.closed.Load(), blocker.closed.Load())
				}
				if logs.count() != 1 {
					t.Fatalf("logged %d lines, want the unanswered rollback reported once", logs.count())
				}
			})
		})
	}
}

// TestBoundedRollbackKeepsTheScenarioFailure checks that the cleanup reports
// through Logf, so the failure that ended the scenario is not replaced, and
// that a scenario context that already expired does not cut the cleanup short.
func TestBoundedRollbackKeepsTheScenarioFailure(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		scenario, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		<-scenario.Done()
		tx := &answeringRollback{}
		logs := &recordedLogs{}
		boundedRollback(logs, tx, databaseCleanupBound)
		if tx.calls != 1 || tx.ctxErr != nil {
			t.Fatalf("rollback calls=%d ctx error=%v, want one call with a usable context", tx.calls, tx.ctxErr)
		}
		if logs.count() != 0 {
			t.Fatalf("logged %d lines for a rollback that succeeded", logs.count())
		}
	})
}

// answeringRollback answers at once and records the state of its context.
type answeringRollback struct {
	calls  int
	ctxErr error
	err    error
}

func (a *answeringRollback) Rollback(ctx context.Context) error {
	a.calls++
	a.ctxErr = ctx.Err()
	return a.err
}

// TestBoundedRollbackOnACommittedTransaction is the control: a transaction
// that already committed answers pgx.ErrTxClosed, which is not a failure,
// and a rollback that fails for another reason is logged but not fatal.
func TestBoundedRollbackOnACommittedTransaction(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name     string
		err      error
		wantLogs int
	}{
		{"committed", pgx.ErrTxClosed, 0},
		{"rollback fails", errors.New("connection reset"), 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			tx := &answeringRollback{err: tc.err}
			logs := &recordedLogs{}
			boundedRollback(logs, tx, databaseCleanupBound)
			if tx.calls != 1 {
				t.Fatalf("rollback calls = %d, want 1", tx.calls)
			}
			if logs.count() != tc.wantLogs {
				t.Fatalf("logged %d lines, want %d", logs.count(), tc.wantLogs)
			}
		})
	}
}
