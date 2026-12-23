// SPDX-License-Identifier: FSL-1.1-ALv2

package billing_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/delinoio/mono/servers/ownsand-api/internal/db/dbtest"
)

// The lock-wait fixtures hold a lock, run a worker that waits for it and
// observe the wait. The holder and the observer use dedicated connections
// outside the application pool, so the fixtures still reach their assertions
// when pool_max_conns allows only the worker's own connections.
const (
	fixtureLockTimeout        = 10 * time.Second
	fixtureLockCleanupTimeout = 5 * time.Second
	fixtureLockPollInterval   = 10 * time.Millisecond
)

// connectFixtureLockConn opens a dedicated connection with the settings of the
// pool and closes it when the test ends.
func connectFixtureLockConn(ctx context.Context, t *testing.T, pool *pgxpool.Pool, purpose string) (*pgx.Conn, error) {
	t.Helper()
	conn, err := pgx.ConnectConfig(ctx, pool.Config().ConnConfig)
	if err != nil {
		// Connection errors can contain credentials.
		if ctx.Err() != nil {
			return nil, fmt.Errorf("connect %s: %w", purpose, ctx.Err())
		}
		return nil, fmt.Errorf("connect %s failed", purpose)
	}
	t.Cleanup(func() {
		closeCtx, cancel := context.WithTimeout(context.Background(), fixtureLockCleanupTimeout)
		defer cancel()
		if err := conn.Close(closeCtx); err != nil {
			t.Errorf("close dedicated %s connection", purpose)
		}
	})
	return conn, nil
}

// beginFixtureLock starts a transaction on a dedicated connection. The
// cleanup rolls back a transaction that the test did not finish.
func beginFixtureLock(t *testing.T, pool *pgxpool.Pool) pgx.Tx {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), fixtureLockTimeout)
	defer cancel()
	conn, err := connectFixtureLockConn(ctx, t, pool, "fixture lock holder")
	if err != nil {
		t.Fatal(err)
	}
	tx, err := conn.Begin(ctx)
	if err != nil {
		t.Fatal("begin fixture lock transaction")
	}
	t.Cleanup(func() {
		// A holder operation that timed out has closed the connection, and a
		// closed connection holds no transaction.
		if err := rollbackFixtureLockTx(tx, fixtureLockCleanupTimeout); err != nil && !errors.Is(err, pgx.ErrTxClosed) && !tx.Conn().IsClosed() {
			t.Error("roll back fixture lock transaction during cleanup")
		}
	})
	return tx
}

// runFixtureLockOperation runs one command of a lock holder under its own
// deadline. A command that stalls fails with the operation name and the
// deadline error instead of blocking the test goroutine, so the test still
// reaches the observer and the cleanup.
func runFixtureLockOperation(timeout time.Duration, operation string, run func(ctx context.Context) error) error {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	if err := run(ctx); err != nil {
		if ctx.Err() != nil {
			return fmt.Errorf("%s did not finish within %s: %w", operation, timeout, ctx.Err())
		}
		return fmt.Errorf("%s: %w", operation, err)
	}
	return nil
}

// execFixtureLockWithin runs a statement of a lock holder under the deadline
// timeout.
func execFixtureLockWithin(tx pgx.Tx, timeout time.Duration, operation, sql string, args ...any) error {
	return runFixtureLockOperation(timeout, operation, func(ctx context.Context) error {
		_, err := tx.Exec(ctx, sql, args...)
		return err
	})
}

// commitFixtureLockWithin commits a lock holder transaction under the deadline
// timeout.
func commitFixtureLockWithin(tx pgx.Tx, timeout time.Duration, operation string) error {
	return runFixtureLockOperation(timeout, operation, tx.Commit)
}

// rollbackFixtureLockTx rolls back a lock holder transaction under the
// deadline timeout.
func rollbackFixtureLockTx(tx pgx.Tx, timeout time.Duration) error {
	return runFixtureLockOperation(timeout, "roll back fixture lock transaction", tx.Rollback)
}

// execFixtureLock runs a statement of a lock holder, for example the
// acquisition of a row lock, under fixtureLockTimeout and fails the test when
// the statement fails or stalls.
func execFixtureLock(t *testing.T, tx pgx.Tx, operation, sql string, args ...any) {
	t.Helper()
	if err := execFixtureLockWithin(tx, fixtureLockTimeout, operation, sql, args...); err != nil {
		t.Fatal(err)
	}
}

// commitFixtureLock commits a lock holder transaction under
// fixtureLockTimeout and fails the test when the commit fails or stalls.
func commitFixtureLock(t *testing.T, tx pgx.Tx, operation string) {
	t.Helper()
	if err := commitFixtureLockWithin(tx, fixtureLockTimeout, operation); err != nil {
		t.Fatal(err)
	}
}

// pollFixtureLockWait runs observe on a dedicated connection until it reports
// true. The one deadline of ctx covers connecting and every query, so a stalled
// observer fails the test instead of hanging.
func pollFixtureLockWait(ctx context.Context, t *testing.T, pool *pgxpool.Pool, expected string, observe func(context.Context, *pgx.Conn) (bool, error)) error {
	t.Helper()
	conn, err := connectFixtureLockConn(ctx, t, pool, "fixture lock observer")
	if err != nil {
		return fmt.Errorf("observe %s: %w", expected, err)
	}
	ticker := time.NewTicker(fixtureLockPollInterval)
	defer ticker.Stop()
	for ctx.Err() == nil {
		done, err := observe(ctx, conn)
		if ctx.Err() != nil {
			break
		}
		if err != nil {
			return fmt.Errorf("query observer for %s: %w", expected, err)
		}
		if done {
			return nil
		}
		select {
		case <-ctx.Done():
		case <-ticker.C:
		}
	}
	return fmt.Errorf("observe %s: %w", expected, ctx.Err())
}

// waitForFixtureLockWaiter waits until a session of the test database waits
// for a lock and the optional query fragment matches it.
func waitForFixtureLockWaiter(t *testing.T, pool *pgxpool.Pool, expected, query string, args ...any) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), fixtureLockTimeout)
	defer cancel()
	if err := pollFixtureLockWait(ctx, t, pool, expected, func(ctx context.Context, conn *pgx.Conn) (bool, error) {
		var waiting bool
		err := conn.QueryRow(ctx, query, args...).Scan(&waiting)
		return waiting, err
	}); err != nil {
		t.Fatal(err)
	}
}

// TestFixtureLockStalledHolderOperations checks that a stalled holder command
// fails within its own deadline and that cleanup still releases the holder.
// A second holder takes an advisory lock, and the first holder stalls behind
// it: its statement waits for the lock.
func TestFixtureLockStalledHolderOperations(t *testing.T) {
	t.Parallel()
	const (
		advisoryKey = 6073
		deadline    = 200 * time.Millisecond
		// The operation must fail at its own deadline, long before the
		// fixture deadline.
		limit = fixtureLockTimeout / 2
	)
	d := dbtest.New(t)
	blocker := beginFixtureLock(t, d.Pool)
	execFixtureLock(t, blocker, "take the advisory lock", "SELECT pg_advisory_xact_lock($1)", advisoryKey)

	t.Run("statement", func(t *testing.T) {
		holder := beginFixtureLock(t, d.Pool)
		start := time.Now()
		err := execFixtureLockWithin(holder, deadline, "acquire the advisory lock", "SELECT pg_advisory_xact_lock($1)", advisoryKey)
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("stalled statement error = %v, want the deadline error", err)
		}
		if !strings.Contains(err.Error(), "acquire the advisory lock") {
			t.Fatalf("stalled statement error %q does not name the operation", err)
		}
		if elapsed := time.Since(start); elapsed > limit {
			t.Fatalf("stalled statement failed after %s, want within %s", elapsed, limit)
		}
		// The cleanup of beginFixtureLock then rolls back the holder under
		// its own deadline and reports no error.
	})

	// Commit and rollback use the same wrapper. PostgreSQL does not stall a
	// COMMIT or ROLLBACK behind a lock, so a blocked operation stands for
	// them.
	t.Run("blocked operation", func(t *testing.T) {
		start := time.Now()
		err := runFixtureLockOperation(deadline, "commit the fixture lock transaction", func(ctx context.Context) error {
			<-ctx.Done()
			return ctx.Err()
		})
		if !errors.Is(err, context.DeadlineExceeded) || !strings.Contains(err.Error(), "commit the fixture lock transaction") {
			t.Fatalf("blocked operation error = %v, want the operation name and the deadline error", err)
		}
		if elapsed := time.Since(start); elapsed > limit {
			t.Fatalf("blocked operation failed after %s, want within %s", elapsed, limit)
		}
	})

	// The blocker is still usable and releases the lock by itself.
	commitFixtureLock(t, blocker, "release the advisory lock")
}
