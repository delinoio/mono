// SPDX-License-Identifier: FSL-1.1-ALv2

package api_test

import (
	"context"
	"errors"
	"fmt"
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
