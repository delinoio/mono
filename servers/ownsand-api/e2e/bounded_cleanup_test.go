// SPDX-License-Identifier: FSL-1.1-ALv2

package e2e

import (
	"context"
	"errors"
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
