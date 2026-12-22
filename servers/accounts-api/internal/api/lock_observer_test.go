// SPDX-License-Identifier: FSL-1.1-ALv2

package api_test

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/delinoio/mono/servers/accounts-api/internal/testenv"
)

const lockObservationTimeout = 15 * time.Second

// stagedRequestConns is the pool size that a fixture needs when two
// application operations wait in PostgreSQL at once behind a lock holder on a
// dedicated connection. It is the testenv.WithMinPoolConns value of those
// fixtures, so a test URL with pool_max_conns=1 still lets both operations
// reach PostgreSQL.
const stagedRequestConns = 2

func observeLockWaiters(pool *pgxpool.Pool, timeout time.Duration, observation, query string,
	ready func(waiting int) (bool, error), args ...any) error {
	waitCtx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()

	// The holder and waiting RPCs can occupy every connection in the pool.
	conn, err := pgx.ConnectConfig(waitCtx, pool.Config().ConnConfig)
	if err != nil {
		return fmt.Errorf("%s: connect to PostgreSQL: %w", observation, err)
	}
	defer closeLockObserver(conn)

	for waitCtx.Err() == nil {
		var waiting int
		if err := conn.QueryRow(waitCtx, query, args...).Scan(&waiting); err != nil {
			return fmt.Errorf("%s: query PostgreSQL: %w", observation, err)
		}
		matched, err := ready(waiting)
		if err != nil {
			return fmt.Errorf("%s: %w", observation, err)
		}
		if matched && waitCtx.Err() == nil {
			return nil
		}
		pauseBetweenPolls(waitCtx)
	}
	return fmt.Errorf("%s: %w", observation, waitCtx.Err())
}

func closeLockObserver(conn *pgx.Conn) {
	cleanupCtx, cancel := context.WithTimeout(context.Background(), lockObservationTimeout)
	defer cancel()
	_ = conn.Close(cleanupCtx)
}

func waitForLockWaiterCount(t *testing.T, pool *pgxpool.Pool, lockName string, n int, query string) {
	t.Helper()
	observation := fmt.Sprintf("observe %s waiters (expected %d)", lockName, n)
	if err := observeLockWaiters(pool, lockObservationTimeout, observation, query, func(waiting int) (bool, error) {
		return waiting == n, nil
	}); err != nil {
		t.Fatal(err)
	}
}

// beginDedicatedHolder starts a transaction on a connection that the fixture
// owns, outside the application pool. The holder then does not consume one of
// the connections that the staged RPCs need, so both RPCs reach PostgreSQL
// even when the pool has only the documented minimum of two connections. The
// cleanup rolls the transaction back and then closes the connection.
func beginDedicatedHolder(t *testing.T, env *testenv.Env) pgx.Tx {
	t.Helper()
	setupCtx, cancel := context.WithTimeout(t.Context(), lockObservationTimeout)
	defer cancel()
	conn, err := pgx.ConnectConfig(setupCtx, env.DB.Pool.Config().ConnConfig)
	if err != nil {
		t.Fatalf("connect lock holder: %v", err)
	}
	// Cleanups run last in, first out: the rollback runs before the close.
	t.Cleanup(func() { closeLockObserver(conn) })
	tx, err := conn.Begin(setupCtx)
	if err != nil {
		t.Fatalf("begin lock holder: %v", err)
	}
	t.Cleanup(func() { rollbackLockHolder(t, tx) })
	return tx
}

// openDedicatedHolder is beginDedicatedHolder for callers that run outside the
// test goroutine, such as an HTTP handler, where t.Fatalf and t.Cleanup are not
// allowed. It returns an error instead, and a release function that rolls the
// transaction back (a no-op after a commit) and then closes the connection.
// The caller must call release on every path; calling it again is safe.
// Connecting and beginning share one lockObservationTimeout budget.
func openDedicatedHolder(env *testenv.Env) (pgx.Tx, func(), error) {
	setupCtx, cancel := context.WithTimeout(context.Background(), lockObservationTimeout)
	defer cancel()
	return openDedicatedHolderContext(setupCtx, env)
}

// openDedicatedHolderContext is openDedicatedHolder with the caller's setup
// context, so that the caller can share one deadline between the connection,
// the transaction start and the statements that follow. The context only
// bounds the setup; the returned release function uses its own bounded
// context.
func openDedicatedHolderContext(setupCtx context.Context, env *testenv.Env) (pgx.Tx, func(), error) {
	conn, err := pgx.ConnectConfig(setupCtx, env.DB.Pool.Config().ConnConfig)
	if err != nil {
		return nil, nil, fmt.Errorf("connect lock holder: %w", err)
	}
	tx, err := conn.Begin(setupCtx)
	if err != nil {
		closeLockObserver(conn)
		return nil, nil, fmt.Errorf("begin lock holder: %w", err)
	}
	// The rollback and the close each use a fresh bounded context, because a
	// failed or stalled query can already have used all of its time. Once makes
	// release idempotent, so a caller can use it in a defer and on an error path.
	var once sync.Once
	release := func() {
		once.Do(func() {
			cleanupCtx, cancel := context.WithTimeout(context.Background(), lockObservationTimeout)
			defer cancel()
			_ = tx.Rollback(cleanupCtx)
			closeLockObserver(conn)
		})
	}
	return tx, release, nil
}

func rollbackLockHolder(t *testing.T, tx pgx.Tx) {
	t.Helper()
	// A failed observation can already have used all of its time.
	cleanupCtx, cancel := context.WithTimeout(context.Background(), lockObservationTimeout)
	defer cancel()
	if err := tx.Rollback(cleanupCtx); err != nil && !errors.Is(err, pgx.ErrTxClosed) {
		t.Errorf("roll back lock holder: %v", err)
	}
}

func TestLockObserverWithPostgres(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	const shortTimeout = time.Second
	expectOne := func(waiting int) (bool, error) { return waiting == 1, nil }

	originalParams := maps.Clone(env.DB.Pool.Config().ConnConfig.RuntimeParams)
	config := env.DB.Pool.Config()
	config.MaxConns = 1
	config.MinConns = 0
	config.MinIdleConns = 0
	// This server-side limit lets the test fail if the observer loses its context.
	// Config returns a deep copy, so these writes do not change the fixture pool.
	config.ConnConfig.RuntimeParams["lock_timeout"] = "5s"
	// A statement_timeout from the fixture URL could end the blocked query with
	// SQLSTATE 57014 before the Go deadline. Startup-packet runtime parameters
	// are applied after the options switches, so this also overrides a value
	// from the URL options parameter.
	config.ConnConfig.RuntimeParams["statement_timeout"] = "0"
	// The clone must not change the fixture pool and must keep unrelated options.
	fixtureParams := env.DB.Pool.Config().ConnConfig.RuntimeParams
	for key, want := range originalParams {
		if got := fixtureParams[key]; got != want {
			t.Fatalf("fixture runtime parameter %s = %q, want %q", key, got, want)
		}
		if key == "statement_timeout" || key == "lock_timeout" {
			continue
		}
		if got := config.ConnConfig.RuntimeParams[key]; got != want {
			t.Fatalf("clone runtime parameter %s = %q, want %q", key, got, want)
		}
	}
	pool, err := pgxpool.NewWithConfig(ctx(), config)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)

	t.Run("saturated pool", func(t *testing.T) {
		tx, err := pool.Begin(ctx())
		if err != nil {
			t.Fatal(err)
		}
		defer rollbackLockHolder(t, tx)

		// Confirm the shared pool cannot provide a connection.
		poolCtx, cancel := context.WithTimeout(ctx(), shortTimeout)
		defer cancel()
		var count int
		err = pool.QueryRow(poolCtx, "SELECT 1").Scan(&count)
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("saturated pool query error = %v, want deadline exceeded", err)
		}
		t.Logf("shared pool query: %v", err)
		if err := observeLockWaiters(pool, shortTimeout, "observe with a saturated pool", "SELECT 1", expectOne); err != nil {
			t.Fatal(err)
		}
		t.Log("the observer queried PostgreSQL while the holder occupied the only pooled connection")
	})

	t.Run("stalled query", func(t *testing.T) {
		holdKey(t, env, pauseReportKey)
		const observation = "observe the stalled advisory lock query"
		err := observeLockWaiters(pool, shortTimeout, observation,
			"SELECT 1 FROM pg_advisory_xact_lock($1)", expectOne, pauseReportKey)
		if !errors.Is(err, context.DeadlineExceeded) || !strings.Contains(err.Error(), observation+": query PostgreSQL") {
			t.Fatalf("stalled observation error = %v, want a deadline error naming the observation and query", err)
		}
		t.Log(err)

		// PostgreSQL can still be waiting after the client deadline. Keep the
		// holder in place until cancellation or lock_timeout clears the waiter.
		waitAdvisoryWaiters(t, env, 0)
	})

	// The stalled subtest has finished running the holder cleanup.
	checkCtx, cancel := context.WithTimeout(ctx(), shortTimeout)
	defer cancel()
	var acquired bool
	if err := env.DB.Pool.QueryRow(checkCtx, "SELECT pg_try_advisory_xact_lock($1)", pauseReportKey).Scan(&acquired); err != nil || !acquired {
		t.Fatalf("acquire advisory lock after observer timeout = %t, %v", acquired, err)
	}
	t.Log("fixture cleanup released the advisory lock after the stalled query timed out")
}
