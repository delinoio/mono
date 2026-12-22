// SPDX-License-Identifier: FSL-1.1-ALv2

package api_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/delinoio/mono/servers/ownsand-api/internal/db/dbtest"
	"github.com/delinoio/mono/servers/ownsand-api/internal/testenv"
)

const (
	fixtureLockTimeout        = 10 * time.Second
	fixtureLockCleanupTimeout = 5 * time.Second
)

// holdFixtureLock leaves the application pool available to the RPCs that
// participate in the test schedule.
func holdFixtureLock(t *testing.T, pool *pgxpool.Pool, query string, args ...any) pgx.Tx {
	t.Helper()
	tx := beginFixtureLock(t, pool)
	ctx, cancel := context.WithTimeout(t.Context(), fixtureLockTimeout)
	defer cancel()
	if _, err := tx.Exec(ctx, query, args...); err != nil {
		t.Fatalf("acquire fixture lock with %q", query)
	}
	return tx
}

func beginFixtureLock(t *testing.T, pool *pgxpool.Pool) pgx.Tx {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), fixtureLockTimeout)
	defer cancel()
	conn, err := pgx.ConnectConfig(ctx, pool.Config().ConnConfig)
	if err != nil {
		t.Fatal("connect fixture lock holder")
	}
	t.Cleanup(func() { closeFixtureLockConn(t, conn) })

	tx, err := conn.Begin(ctx)
	if err != nil {
		t.Fatal("begin fixture lock transaction")
	}
	t.Cleanup(func() { rollbackFixtureLock(t, tx) })
	return tx
}

func rollbackFixtureLock(t *testing.T, tx pgx.Tx) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), fixtureLockCleanupTimeout)
	defer cancel()
	if err := tx.Rollback(ctx); err != nil && !errors.Is(err, pgx.ErrTxClosed) {
		t.Error("roll back fixture lock transaction during cleanup")
	}
}

func finishFixtureLock(t *testing.T, action string, finish func(context.Context) error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), fixtureLockCleanupTimeout)
	defer cancel()
	if err := finish(ctx); err != nil {
		t.Fatalf("%s fixture lock transaction", action)
	}
}

func closeFixtureLockConn(t *testing.T, conn *pgx.Conn) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), fixtureLockCleanupTimeout)
	defer cancel()
	if err := conn.Close(ctx); err != nil {
		t.Error("close dedicated fixture lock connection")
	}
}

// waitForLockWaiter matches statements that contain every fragment.
func waitForLockWaiter(t *testing.T, env *testenv.Env, fragments ...string) {
	t.Helper()
	const query = `SELECT count(*) FROM pg_catalog.pg_stat_activity
		WHERE datname = current_database() AND pid <> pg_backend_pid()
			AND wait_event_type = 'Lock' AND query LIKE ALL($1::text[])`
	patterns := make([]string, len(fragments))
	for i, fragment := range fragments {
		patterns[i] = "%" + fragment + "%"
	}
	waitForFixtureLockCount(t, env, 1, fmt.Sprintf("on a statement containing %q", fragments), query, patterns)
}

// waitForOrganizationLockRelease blocks until every transaction that holds a
// lock on the organization row, such as an RPC handler that is still running
// after its client left, has ended. The caller must know that such a handler
// holds the lock, because the wait is not meaningful otherwise.
func waitForOrganizationLockRelease(t *testing.T, env *testenv.Env, orgID string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), fixtureLockTimeout)
	defer cancel()
	if err := env.DB.InTx(ctx, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, "SELECT 1 FROM organizations WHERE organization_id = $1 FOR NO KEY UPDATE", orgID)
		return err
	}); err != nil {
		t.Fatalf("wait for the organization lock to be released: %v", err)
	}
}

// waitForOrganizationLockWaiters matches RPCs blocked between their
// authorization pre-check and their authoritative owner check.
func waitForOrganizationLockWaiters(t *testing.T, env *testenv.Env, want int) {
	t.Helper()
	const query = `SELECT count(*) FROM pg_catalog.pg_stat_activity
		WHERE datname = current_database() AND wait_event_type = 'Lock'
			AND query LIKE '%FROM organizations WHERE organization_id%FOR UPDATE%'`
	waitForFixtureLockCount(t, env, want, "on the organization row", query)
}

func waitForDatabaseLockWaiters(t *testing.T, env *testenv.Env, want int) {
	t.Helper()
	const query = `SELECT count(*) FROM pg_catalog.pg_stat_activity
		WHERE datname = current_database() AND wait_event_type = 'Lock'`
	waitForFixtureLockCount(t, env, want, "in the test database", query)
}

func waitForFixtureLockCount(t *testing.T, env *testenv.Env, want int, location, query string, args ...any) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), fixtureLockTimeout)
	defer cancel()
	expected := fmt.Sprintf("at least %d lock waiter(s) %s", want, location)
	if err := pollFixtureLockWait(ctx, t, env.DB.Pool, expected, func(ctx context.Context, conn *pgx.Conn) (bool, error) {
		var waiting int
		err := conn.QueryRow(ctx, query, args...).Scan(&waiting)
		return waiting >= want, err
	}); err != nil {
		t.Fatal(err)
	}
}

const (
	organizationUpdateLock = "SELECT 1 FROM organizations WHERE organization_id = $1 FOR UPDATE"
	organizationShareLock  = "SELECT 1 FROM organizations WHERE organization_id = $1 FOR KEY SHARE"
	deviceRemovalLock      = "SELECT d.state FROM devices d WHERE%FOR UPDATE OF d"
	deviceRemovalUpdate    = "UPDATE devices SET state = $3%"
	deviceHeartbeatUpdate  = "UPDATE devices SET last_seen_time = $2%"
	// organizationDeviceLock is the statement of an organization deletion
	// that locks every device row of the organization before any removal.
	organizationDeviceLock = "SELECT device_id::text FROM devices WHERE organization_id = $1%FOR UPDATE"
	deviceSnapshotLock     = "SELECT snapshot_id FROM snapshots WHERE device_id = $1 OR snapshot_id = ANY($2::uuid[]) ORDER BY snapshot_id FOR UPDATE"
	snapshotDeletionLock   = "SELECT % FROM snapshots WHERE organization_id = $1 AND snapshot_id = $2 FOR UPDATE"
	reportDeviceLock       = "SELECT state, capabilities FROM devices WHERE device_id = $1 FOR UPDATE"
)

// waitForBlockedFixtureQuery returns the PID of a waiter matching pattern
// and blocked by the given session. A second waiter on the same row
// can wait on the first waiter while the first waits on the holder.
func waitForBlockedFixtureQuery(t *testing.T, env *testenv.Env, pattern string, blockerPID uint32) uint32 {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), fixtureLockTimeout)
	defer cancel()
	sqlPattern := strings.ReplaceAll(pattern, "_", `\_`)
	const query = `SELECT pid FROM pg_catalog.pg_stat_activity
		WHERE datname = current_database() AND state = 'active' AND wait_event_type = 'Lock'
			AND query LIKE $1 AND $2 = ANY(pg_blocking_pids(pid)) LIMIT 1`
	var pid uint32
	expected := fmt.Sprintf("query %q waiting on PID %d", pattern, blockerPID)
	if err := pollFixtureLockWait(ctx, t, env.DB.Pool, expected, func(ctx context.Context, conn *pgx.Conn) (bool, error) {
		err := conn.QueryRow(ctx, query, sqlPattern, int32(blockerPID)).Scan(&pid)
		if errors.Is(err, pgx.ErrNoRows) {
			return false, nil
		}
		return err == nil, err
	}); err != nil {
		t.Fatal(err)
	}
	t.Logf("observed backend %d: %s", pid, expected)
	return pid
}

// startFixtureLockWorker joins a worker during cleanup if a test fails before
// it reads the result. The test context is canceled before cleanup runs.
func startFixtureLockWorker[T any](t *testing.T, name string, run func(context.Context) T) <-chan T {
	t.Helper()
	done, _ := startCancelableFixtureLockWorker(t, name, run)
	return done
}

// startCancelableFixtureLockWorker is startFixtureLockWorker with a handle
// that cancels the context of the worker, so a test can abandon an RPC that
// does not finish.
func startCancelableFixtureLockWorker[T any](t *testing.T, name string, run func(context.Context) T) (<-chan T, context.CancelFunc) {
	t.Helper()
	done := make(chan T, 1)
	finished := make(chan struct{})
	ctx, cancel := context.WithTimeout(t.Context(), 40*time.Second)
	go func() {
		defer close(finished)
		defer cancel()
		done <- run(ctx)
	}()
	t.Cleanup(func() {
		select {
		case <-finished:
		case <-time.After(fixtureLockCleanupTimeout):
			t.Errorf("%s did not finish during cleanup", name)
		}
	})
	return done, cancel
}

// awaitFixtureLockWorker returns the result of a worker within
// fixtureLockTimeout. On a timeout it cancels the worker and fails with the
// phase that did not finish.
func awaitFixtureLockWorker[T any](t *testing.T, done <-chan T, cancel context.CancelFunc, phase string) T {
	t.Helper()
	out, err := awaitFixtureLockWorkerWithin(fixtureLockTimeout, done, cancel, phase)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// awaitFixtureLockWorkerWithin waits up to limit for a worker result. When the
// worker stays pending it cancels the worker, so the cleanup of
// startCancelableFixtureLockWorker can join it, and returns an error that
// names the phase that did not finish.
func awaitFixtureLockWorkerWithin[T any](limit time.Duration, done <-chan T, cancel context.CancelFunc, phase string) (T, error) {
	timer := time.NewTimer(limit)
	defer timer.Stop()
	select {
	case out := <-done:
		return out, nil
	case <-timer.C:
		cancel()
		var zero T
		return zero, fmt.Errorf("%s did not finish within %s; its worker was canceled", phase, limit)
	}
}

// errFixtureLockNoObservation reports that the deadline ended
// pollFixtureLockWait before the observer completed a single query. A deadline
// after at least one completed observation that found no match wraps
// context.DeadlineExceeded (or context.Canceled) instead, so a negative fixture
// can tell "the absent state was observed" from "nothing was observed".
var errFixtureLockNoObservation = errors.New("no completed observation")

// noObservationError wraps errFixtureLockNoObservation. A cancellation also
// wraps context.Canceled so callers can still tell the observer was canceled;
// a deadline is deliberately not wrapped, which is what tells a stalled
// observer from an observer that saw the absent state.
func noObservationError(ctx context.Context, what string) error {
	if errors.Is(ctx.Err(), context.Canceled) {
		return fmt.Errorf("%s: %w: %w", what, errFixtureLockNoObservation, ctx.Err())
	}
	return fmt.Errorf("%s: %w (%v)", what, errFixtureLockNoObservation, ctx.Err())
}

// pollFixtureLockWait uses the same deadline for the connection, queries,
// results and polling. A separate connection can observe a full application pool.
// It returns an error that wraps errFixtureLockNoObservation when the context
// ends before the observer connects and completes one observe call.
func pollFixtureLockWait(ctx context.Context, t *testing.T, pool *pgxpool.Pool, expected string, observe func(context.Context, *pgx.Conn) (bool, error)) error {
	t.Helper()
	conn, err := pgx.ConnectConfig(ctx, pool.Config().ConnConfig)
	if err != nil {
		// Connection errors can contain credentials.
		if ctx.Err() != nil {
			return noObservationError(ctx, fmt.Sprintf("connect observer for %s", expected))
		}
		return fmt.Errorf("connect observer for %s failed", expected)
	}
	defer closeFixtureLockConn(t, conn)

	ticker := time.NewTicker(20 * time.Millisecond)
	defer ticker.Stop()
	completed := 0
	for ctx.Err() == nil {
		waiting, err := observe(ctx, conn)
		if ctx.Err() != nil {
			break
		}
		completed++
		if err != nil {
			return fmt.Errorf("query observer for %s failed", expected)
		}
		if waiting {
			return nil
		}
		select {
		case <-ctx.Done():
		case <-ticker.C:
		}
	}
	if completed == 0 {
		return noObservationError(ctx, fmt.Sprintf("observe %s", expected))
	}
	return fmt.Errorf("observe %s after %d completed observations: %w", expected, completed, ctx.Err())
}

func TestFixtureLockObservationWithFullPool(t *testing.T) {
	t.Parallel()
	cfg, err := pgxpool.ParseConfig(dbtest.NewURL(t))
	if err != nil {
		t.Fatal("parse generated fixture database configuration")
	}
	cfg.MaxConns = 2
	cfg.MinConns = 0
	cfg.MinIdleConns = 0
	ctx, cancel := context.WithTimeout(t.Context(), fixtureLockTimeout)
	defer cancel()
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal("open two-connection fixture pool")
	}
	t.Cleanup(pool.Close)
	if _, err := pool.Exec(ctx, "CREATE TABLE fixture_lock_probe AS SELECT 1 AS id"); err != nil {
		t.Fatal(err)
	}
	for range cfg.MaxConns {
		conn, err := pool.Acquire(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer conn.Release()
	}

	var observerPID uint32
	if err := pollFixtureLockWait(ctx, t, pool, "a read from the generated database", func(ctx context.Context, conn *pgx.Conn) (bool, error) {
		observerPID = conn.PgConn().PID()
		var correctDatabase bool
		err := conn.QueryRow(ctx, "SELECT current_database() = $1", cfg.ConnConfig.Database).Scan(&correctDatabase)
		return correctDatabase, err
	}); err != nil {
		t.Fatal(err)
	}

	const lockRow = "SELECT id FROM fixture_lock_probe WHERE id = 1 FOR UPDATE"
	var holderPID, stalledObserverPID uint32
	if !t.Run("query deadline", func(t *testing.T) {
		holder := holdFixtureLock(t, pool, lockRow)
		holderPID = holder.Conn().PgConn().PID()
		observeCtx, cancel := context.WithTimeout(t.Context(), time.Second)
		defer cancel()
		const expected = "a waiter on the fixture probe row"
		start := time.Now()
		err := pollFixtureLockWait(observeCtx, t, pool, expected, func(ctx context.Context, conn *pgx.Conn) (bool, error) {
			stalledObserverPID = conn.PgConn().PID()
			var id int
			err := conn.QueryRow(ctx, lockRow).Scan(&id)
			return id == 1, err
		})
		elapsed := time.Since(start)
		// The first query never completes, so the deadline is not a completed
		// observation of an absent waiter.
		if stalledObserverPID == 0 || !errors.Is(err, errFixtureLockNoObservation) ||
			!strings.Contains(err.Error(), expected) || elapsed > 3*time.Second {
			t.Fatalf("stalled query returned after %v with %v, want no completed observation for %s", elapsed, err, expected)
		}
		t.Logf("stalled observer returned after %v: %v", elapsed, err)
		// Leave the transaction open to exercise fixture cleanup.
	}) {
		t.FailNow()
	}

	// All dedicated sessions must leave PostgreSQL. After a client deadline,
	// closing the stalled observer connection returns before its backend
	// leaves: the backend stays queued for the row lock, takes the lock when
	// the holder rolls back and holds it until it finishes the statement.
	// Probe the lock only after every dedicated session has disconnected.
	//
	// The cleanup check gets its own deadline: the setup context above has
	// been running since the pool opened, and the "query deadline" subtest has
	// spent part of its budget, so reusing it could leave the check with too
	// little time. The budget covers the connection, the polling in
	// testenv.Eventually (up to fixtureLockTimeout) and the NOWAIT probe.
	checkCtx, cancelCheck := context.WithTimeout(t.Context(), fixtureLockTimeout+fixtureLockCleanupTimeout)
	defer cancelCheck()
	checker, err := pgx.ConnectConfig(checkCtx, pool.Config().ConnConfig)
	if err != nil {
		t.Fatal("connect fixture cleanup checker")
	}
	defer closeFixtureLockConn(t, checker)
	testenv.Eventually(t, "dedicated holder and observers to disconnect", func() bool {
		var count int
		if err := checker.QueryRow(checkCtx, `SELECT count(*) FROM pg_catalog.pg_stat_activity
			WHERE datname = current_database() AND pid IN ($1, $2, $3)`,
			int32(holderPID), int32(observerPID), int32(stalledObserverPID)).Scan(&count); err != nil {
			t.Fatal(err)
		}
		return count == 0
	})
	// A fresh session can take the same lock while both pooled sessions are
	// still checked out.
	var id int
	if err := checker.QueryRow(checkCtx, lockRow+" NOWAIT").Scan(&id); err != nil || id != 1 {
		t.Fatalf("lock probe row after cleanup: id = %d, error = %v", id, err)
	}
}

// TestFixtureLockObservationCompletion checks that pollFixtureLockWait
// reports a deadline as a negative observation only after the observer
// completed at least one query.
func TestFixtureLockObservationCompletion(t *testing.T) {
	t.Parallel()
	cfg, err := pgxpool.ParseConfig(dbtest.NewURL(t))
	if err != nil {
		t.Fatal("parse generated fixture database configuration")
	}
	cfg.MaxConns = 2
	cfg.MinConns = 0
	cfg.MinIdleConns = 0
	setupCtx, cancelSetup := context.WithTimeout(t.Context(), fixtureLockTimeout)
	defer cancelSetup()
	pool, err := pgxpool.NewWithConfig(setupCtx, cfg)
	if err != nil {
		t.Fatal("open fixture pool")
	}
	t.Cleanup(pool.Close)
	if _, err := pool.Exec(setupCtx, "CREATE TABLE fixture_lock_probe AS SELECT 1 AS id"); err != nil {
		t.Fatal(err)
	}
	const lockRow = "SELECT id FROM fixture_lock_probe WHERE id = 1 FOR UPDATE"
	const expected = "an absent waiter"

	t.Run("live holder without a waiter", func(t *testing.T) {
		holder := holdFixtureLock(t, pool, lockRow)
		holderPID := holder.Conn().PgConn().PID()
		ctx, cancel := context.WithTimeout(t.Context(), 500*time.Millisecond)
		defer cancel()
		completed := 0
		err := pollFixtureLockWait(ctx, t, pool, expected, func(ctx context.Context, conn *pgx.Conn) (bool, error) {
			var pid uint32
			err := conn.QueryRow(ctx, `SELECT pid FROM pg_catalog.pg_stat_activity
				WHERE datname = current_database() AND $1 = ANY(pg_blocking_pids(pid)) LIMIT 1`, int32(holderPID)).Scan(&pid)
			if errors.Is(err, pgx.ErrNoRows) {
				completed++
				return false, nil
			}
			return err == nil, err
		})
		if completed == 0 || !errors.Is(err, context.DeadlineExceeded) || errors.Is(err, errFixtureLockNoObservation) ||
			!strings.Contains(err.Error(), expected) {
			t.Fatalf("observation returned %v after %d no-match queries, want a deadline after completed observations", err, completed)
		}
	})

	t.Run("observer startup failure", func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		called := false
		err := pollFixtureLockWait(ctx, t, pool, expected, func(context.Context, *pgx.Conn) (bool, error) {
			called = true
			return false, nil
		})
		if called || !errors.Is(err, errFixtureLockNoObservation) || errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("observation returned %v (observe called = %v), want no completed observation", err, called)
		}
	})

	t.Run("stalled first query", func(t *testing.T) {
		holdFixtureLock(t, pool, lockRow)
		ctx, cancel := context.WithTimeout(t.Context(), 500*time.Millisecond)
		defer cancel()
		err := pollFixtureLockWait(ctx, t, pool, expected, func(ctx context.Context, conn *pgx.Conn) (bool, error) {
			var id int
			err := conn.QueryRow(ctx, lockRow).Scan(&id)
			return id == 1, err
		})
		if !errors.Is(err, errFixtureLockNoObservation) || errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("observation returned %v, want no completed observation", err)
		}
	})
}

// TestFixtureLockWorkerDeadline checks the bounded wait for a worker RPC: a
// worker that stays pending after the staged release is canceled through its
// context, the wait fails with an error that names the stalled operation, and
// the cleanup of the worker has nothing left to join.
func TestFixtureLockWorkerDeadline(t *testing.T) {
	t.Parallel()
	var finished atomic.Bool
	done, cancel := startCancelableFixtureLockWorker(t, "stalled fixture RPC", func(ctx context.Context) error {
		// The worker never returns on its own, like an RPC that ignores the
		// staged lock release.
		<-ctx.Done()
		finished.Store(true)
		return ctx.Err()
	})
	start := time.Now()
	_, err := awaitFixtureLockWorkerWithin(200*time.Millisecond, done, cancel, "stalled fixture RPC after the lock release")
	if err == nil || !strings.Contains(err.Error(), "stalled fixture RPC after the lock release did not finish within 200ms") {
		t.Fatalf("wait for a stalled worker returned %v, want an error that names the operation and the deadline", err)
	}
	if elapsed := time.Since(start); elapsed > 5*time.Second {
		t.Fatalf("wait for a stalled worker took %v, want about 200ms", elapsed)
	}
	// The cancellation reaches the worker, which then returns its result.
	testenv.Eventually(t, "the canceled worker to finish", finished.Load)
	if got := <-done; !errors.Is(got, context.Canceled) {
		t.Fatalf("stalled worker result = %v, want a cancellation", got)
	}
}

// TestFixtureLockWorkerResult checks that a worker that finishes in time
// returns its result and that the wait does not cancel it.
func TestFixtureLockWorkerResult(t *testing.T) {
	t.Parallel()
	done, cancel := startCancelableFixtureLockWorker(t, "prompt fixture RPC", func(ctx context.Context) error {
		return errors.New("worker result")
	})
	got, err := awaitFixtureLockWorkerWithin(fixtureLockTimeout, done, cancel, "prompt fixture RPC")
	if err != nil || got == nil || got.Error() != "worker result" {
		t.Fatalf("wait for a prompt worker returned %v, %v, want the worker result", got, err)
	}
}
