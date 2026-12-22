// SPDX-License-Identifier: FSL-1.1-ALv2

package billing

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
)

const overlapTimeout = 20 * time.Second

// requirePoolCapacity fails the test at once when the fixture pool cannot hold
// the simultaneous transactions that an overlap checkpoint needs. With fewer
// pooled connections the transactions run one after another, and a test that
// asserts only the final state would pass without exercising the race. The
// lock holder and the observer use their own connections, so they are not part
// of the count.
func (f *fixture) requirePoolCapacity(simultaneous int32) {
	f.t.Helper()
	if maxConns := f.db.Pool.Config().MaxConns; maxConns < simultaneous {
		f.t.Fatalf("fixture pool_max_conns=%d, need at least %d pooled connections for %d overlapping transactions; raise pool_max_conns in the test database URL",
			maxConns, simultaneous, simultaneous)
	}
}

// holdLockOnDedicatedConn runs lockSQL in a transaction on a connection that
// the fixture owns, outside the application pool, so the holder does not take
// one of the pooled connections that the overlapping work needs. The returned
// release function rolls the transaction back and closes the connection; the
// cleanup calls it too, so it is safe to call it more than once.
func (f *fixture) holdLockOnDedicatedConn(lockSQL string, args ...any) (release func()) {
	f.t.Helper()
	setupCtx, cancel := context.WithTimeout(ctx(), overlapTimeout)
	defer cancel()
	conn, err := pgx.ConnectConfig(setupCtx, f.db.Pool.Config().ConnConfig)
	if err != nil {
		f.t.Fatalf("connect lock holder: %v", err)
	}
	released := false
	release = func() {
		if released {
			return
		}
		released = true
		// A failed observation can already have used all of its time.
		cleanupCtx, cancel := context.WithTimeout(ctx(), 5*time.Second)
		defer cancel()
		_ = conn.Close(cleanupCtx) // closing the connection rolls the transaction back
	}
	f.t.Cleanup(release)
	tx, err := conn.Begin(setupCtx)
	if err != nil {
		f.t.Fatalf("begin lock holder: %v", err)
	}
	if _, err := tx.Exec(setupCtx, lockSQL, args...); err != nil {
		f.t.Fatalf("take lock: %v", err)
	}
	return release
}

// beginDedicatedLockHolder opens a transaction on a connection that the
// fixture owns, outside the application pool, and returns it with the backend
// PID of that connection. The caller takes its row lock on the transaction and
// commits it at the point that the scenario needs. The holder does not take one
// of the pooled connections, so the worker under test can reach the lock even
// when pool_max_conns is 1. Cleanup closes the connection, which rolls back a
// transaction that the test left open.
func (f *fixture) beginDedicatedLockHolder(setupCtx context.Context) (tx pgx.Tx, holderPID int) {
	f.t.Helper()
	conn, err := pgx.ConnectConfig(setupCtx, f.db.Pool.Config().ConnConfig)
	if err != nil {
		f.t.Fatalf("connect lock holder: %v", err)
	}
	f.t.Cleanup(func() {
		// A failed observation can already have used all of its time.
		cleanupCtx, cancel := context.WithTimeout(ctx(), 5*time.Second)
		defer cancel()
		_ = conn.Close(cleanupCtx) // closing the connection rolls the transaction back
	})
	tx, err = conn.Begin(setupCtx)
	if err != nil {
		f.t.Fatalf("begin lock holder: %v", err)
	}
	return tx, int(conn.PgConn().PID())
}

// waitForLockWaiters blocks until exactly n sessions of the fixture database
// wait for a lock, which proves that n transactions are open at the same time.
// It queries over its own connection because the waiters can occupy every
// pooled connection.
func (f *fixture) waitForLockWaiters(n int) {
	f.t.Helper()
	waitCtx, cancel := context.WithTimeout(ctx(), overlapTimeout)
	defer cancel()
	if err := f.observeLockWaiters(waitCtx, n); err != nil {
		f.t.Fatal(err)
	}
}

func (f *fixture) observeLockWaiters(waitCtx context.Context, n int) (err error) {
	conn, err := pgx.ConnectConfig(waitCtx, f.db.Pool.Config().ConnConfig)
	if err != nil {
		return fmt.Errorf("connect PostgreSQL lock observer: %w", err)
	}
	defer func() {
		// The observation may have exhausted waitCtx.
		closeCtx, cancel := context.WithTimeout(ctx(), 5*time.Second)
		defer cancel()
		if closeErr := conn.Close(closeCtx); closeErr != nil {
			err = errors.Join(err, fmt.Errorf("close PostgreSQL lock observer: %w", closeErr))
		}
	}()
	poll := time.NewTicker(time.Millisecond)
	defer poll.Stop()
	waiting := 0
	for {
		if err := conn.QueryRow(waitCtx, `SELECT count(*) FROM pg_stat_activity
			WHERE datname = current_database() AND wait_event_type = 'Lock'`).Scan(&waiting); err != nil {
			if waitCtx.Err() != nil {
				return fmt.Errorf("expected %d lock waiters, last saw %d: %w", n, waiting, waitCtx.Err())
			}
			return fmt.Errorf("query PostgreSQL lock waits: %w", err)
		}
		if waiting == n {
			return nil
		}
		select {
		case <-waitCtx.Done():
			return fmt.Errorf("expected %d lock waiters, last saw %d: %w", n, waiting, waitCtx.Err())
		case <-poll.C:
		}
	}
}

// waitForRelationLockWait blocks until a session of the fixture database waits
// for a lock on the table relation. It proves that a worker passed the account
// lock and reached the query on the table. It queries over its own connection
// because the waiters can occupy every pooled connection.
func (f *fixture) waitForRelationLockWait(relation string) {
	f.t.Helper()
	waitCtx, cancel := context.WithTimeout(ctx(), overlapTimeout)
	defer cancel()
	conn, err := pgx.ConnectConfig(waitCtx, f.db.Pool.Config().ConnConfig)
	if err != nil {
		f.t.Fatalf("connect PostgreSQL relation lock observer: %v", err)
	}
	defer func() {
		closeCtx, cancel := context.WithTimeout(ctx(), 5*time.Second)
		defer cancel()
		if err := conn.Close(closeCtx); err != nil {
			f.t.Errorf("close PostgreSQL relation lock observer: %v", err)
		}
	}()
	poll := time.NewTicker(time.Millisecond)
	defer poll.Stop()
	for {
		var waiting bool
		if err := conn.QueryRow(waitCtx, `SELECT EXISTS (
			SELECT 1 FROM pg_locks l JOIN pg_stat_activity a ON a.pid = l.pid
			WHERE NOT l.granted AND l.locktype = 'relation' AND l.relation = $1::regclass
				AND a.datname = current_database())`, relation).Scan(&waiting); err != nil {
			f.t.Fatalf("query waits for a lock on %s: %v", relation, err)
		}
		if waiting {
			return
		}
		select {
		case <-waitCtx.Done():
			f.t.Fatalf("no session waited for a lock on %s: %v", relation, waitCtx.Err())
		case <-poll.C:
		}
	}
}
