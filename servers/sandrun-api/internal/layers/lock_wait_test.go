// SPDX-License-Identifier: FSL-1.1-ALv2

package layers_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/delinoio/mono/servers/sandrun-api/internal/testenv"
)

func TestLockWaitObserverMatchesHolderAndStatement(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	// Holders and observers use dedicated connections, so a small application
	// pool limit cannot starve the fixture before it reaches the locks.
	holder := holdTxOutsidePool(t, env, "SELECT pg_advisory_xact_lock(101), pg_advisory_xact_lock(102)")
	other := holdTxOutsidePool(t, env, "SELECT pg_advisory_xact_lock(103)")

	// Use a separate pool so all three waiters can stay blocked during observation.
	config := env.DB.Pool.Config()
	config.MaxConns = 3
	waiters, err := pgxpool.NewWithConfig(t.Context(), config)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(waiters.Close)
	start := func(query string, key int64) <-chan error {
		done := make(chan error, 1)
		go func() {
			_, err := waiters.Exec(t.Context(), query, key)
			done <- err
		}()
		return done
	}

	const targetSQL = "SELECT pg_advisory_xact_lock($1)"
	const unrelatedSQL = "SELECT 1 FROM pg_advisory_xact_lock($1)"
	wrongHolder := start(targetSQL, 103)
	waitForLockWaiter(t, env, lockWait{blockerPID: other.pid, query: targetSQL})
	wrongStatement := start(unrelatedSQL, 102)
	waitForLockWaiter(t, env, lockWait{blockerPID: holder.pid, query: unrelatedSQL})

	wait := lockWait{blockerPID: holder.pid, query: targetSQL}
	// The negative check observes on its own connection so it examines the
	// decoys instead of waiting for an application pool slot.
	observer, closeObserver := openLockFixtureConn(t, t.Context(), env, "observer")
	t.Cleanup(closeObserver)
	// One bounded query must complete with no rows while only the decoys wait.
	// A timeout would not show that the matcher rejected them.
	ctx, cancel := context.WithTimeout(t.Context(), lockWaitTimeout)
	defer cancel()
	if err := requireNoLockWaiter(ctx, observer, wait); err != nil {
		t.Fatalf("observe with only unrelated waiters: %v", err)
	}

	target := start(targetSQL, 101)
	waitForLockWaiter(t, env, wait)
	holder.commit()
	other.commit()
	for _, done := range []<-chan error{target, wrongStatement, wrongHolder} {
		if err := <-done; err != nil {
			t.Fatalf("waiter after holder committed: %v", err)
		}
	}
}

func TestLockWaitObserverDeadline(t *testing.T) {
	t.Parallel()
	t.Run("pool acquisition", func(t *testing.T) {
		env := testenv.New(t)
		config := env.DB.Pool.Config()
		config.MaxConns = 1
		pool, err := pgxpool.NewWithConfig(t.Context(), config)
		if err != nil {
			t.Fatal(err)
		}
		defer pool.Close()

		t.Run("reserved connection", func(t *testing.T) {
			holder := holdTx(t, env, "SELECT pg_advisory_xact_lock(101)")
			conn, err := pool.Acquire(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			defer conn.Release()

			assertLockWaitDeadline(t, pool, holder.pid)
			if acquired := pool.Stat().AcquiredConns(); acquired != 1 {
				t.Fatalf("reserved connections = %d, want 1", acquired)
			}
		})

		var released bool
		if err := env.DB.Pool.QueryRow(t.Context(), "SELECT pg_try_advisory_xact_lock(101)").Scan(&released); err != nil || !released {
			t.Fatalf("fixture lock available after cleanup = %t, %v", released, err)
		}
	})

	t.Run("running query", func(t *testing.T) {
		env := testenv.New(t)
		// Shadow the system view only for the observer. The test user can
		// lock this table without needing privileges on the system view.
		_, err := env.DB.Pool.Exec(t.Context(), `
			CREATE SCHEMA observer_fixture;
			CREATE TABLE observer_fixture.pg_stat_activity (datname name, pid integer, wait_event_type text, query text)`)
		if err != nil {
			t.Fatal(err)
		}
		config := env.DB.Pool.Config()
		config.ConnConfig.RuntimeParams["search_path"] = "observer_fixture,pg_catalog"
		pool, err := pgxpool.NewWithConfig(t.Context(), config)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(pool.Close)
		if err := pool.Ping(t.Context()); err != nil {
			t.Fatal(err)
		}
		holder := holdTx(t, env, "LOCK TABLE observer_fixture.pg_stat_activity IN ACCESS EXCLUSIVE MODE")
		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		defer cancel()
		result := make(chan error, 1)
		go func() {
			_, err := observeLockWaiter(ctx, pool, lockWait{blockerPID: holder.pid, query: "SELECT pg_advisory_xact_lock($1)"})
			result <- err
		}()
		waitForLockWaiter(t, env, lockWait{blockerPID: holder.pid, query: "SELECT pid FROM pg_stat_activity"})
		requireLockWaitDeadline(t, result)
		holder.commit()
	})
}

func assertLockWaitDeadline(t *testing.T, pool *pgxpool.Pool, blockerPID int32) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 150*time.Millisecond)
	defer cancel()
	result := make(chan error, 1)
	go func() {
		_, err := observeLockWaiter(ctx, pool, lockWait{blockerPID: blockerPID, query: "SELECT pg_advisory_xact_lock($1)"})
		result <- err
	}()
	requireLockWaitDeadline(t, result)
}

func requireLockWaitDeadline(t *testing.T, result <-chan error) {
	t.Helper()
	select {
	case err := <-result:
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("observe with blocked pool or query = %v, want deadline exceeded", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("lock observation did not return after its deadline")
	}
}

// scriptedLockWaitQuerier returns one scripted result from QueryRow.
type scriptedLockWaitQuerier struct {
	pid int32
	err error
}

func (q scriptedLockWaitQuerier) QueryRow(context.Context, string, ...any) pgx.Row {
	return scriptedLockWaitRow(q)
}

type scriptedLockWaitRow scriptedLockWaitQuerier

func (r scriptedLockWaitRow) Scan(dest ...any) error {
	if r.err != nil {
		return r.err
	}
	*dest[0].(*int32) = r.pid
	return nil
}

func TestLockWaitNegativeObservation(t *testing.T) {
	t.Parallel()
	wait := lockWait{blockerPID: 1, query: "SELECT pg_advisory_xact_lock($1)"}
	tests := []struct {
		name    string
		querier scriptedLockWaitQuerier
	}{
		{name: "no rows", querier: scriptedLockWaitQuerier{err: pgx.ErrNoRows}},
		{name: "returned PID", querier: scriptedLockWaitQuerier{pid: 42}},
		{name: "deadline", querier: scriptedLockWaitQuerier{err: context.DeadlineExceeded}},
		{name: "other query error", querier: scriptedLockWaitQuerier{err: errors.New("connection reset")}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			err := requireNoLockWaiter(t.Context(), tt.querier, wait)
			switch tt.name {
			case "no rows":
				if err != nil {
					t.Fatalf("no rows = %v, want pass", err)
				}
			case "returned PID":
				if err == nil || !strings.Contains(err.Error(), "PID 42") {
					t.Fatalf("returned PID = %v, want failure naming PID 42", err)
				}
			case "deadline":
				if !errors.Is(err, context.DeadlineExceeded) {
					t.Fatalf("deadline = %v, want failure wrapping deadline exceeded", err)
				}
			default:
				if err == nil || errors.Is(err, pgx.ErrNoRows) {
					t.Fatalf("query error = %v, want failure", err)
				}
			}
		})
	}
}

// expiredContext returns a context whose deadline is already observable.
func expiredContext(t *testing.T) context.Context {
	t.Helper()
	ctx, cancel := context.WithDeadline(t.Context(), time.Now().Add(-time.Second))
	t.Cleanup(cancel)
	if ctx.Err() == nil {
		t.Fatal("context not expired")
	}
	return ctx
}

func TestLockWaitObserverPreservesCompletedQuery(t *testing.T) {
	t.Parallel()
	wait := lockWait{blockerPID: 1, query: "SELECT pg_advisory_xact_lock($1)"}
	errQuery := errors.New("connection reset")

	t.Run("matched PID after the deadline", func(t *testing.T) {
		t.Parallel()
		pid, err := observeLockWaiter(expiredContext(t), scriptedLockWaitQuerier{pid: 42}, wait)
		if err != nil || pid != 42 {
			t.Fatalf("observe = %d, %v, want PID 42 and no error", pid, err)
		}
	})

	t.Run("independent query error after the deadline", func(t *testing.T) {
		t.Parallel()
		_, err := observeLockWaiter(expiredContext(t), scriptedLockWaitQuerier{err: errQuery}, wait)
		if !errors.Is(err, errQuery) {
			t.Fatalf("observe = %v, want the independent query error", err)
		}
		if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
			t.Fatalf("observe = %v, must not report a context error", err)
		}
	})

	t.Run("context-interrupted query", func(t *testing.T) {
		t.Parallel()
		_, err := observeLockWaiter(expiredContext(t), scriptedLockWaitQuerier{err: context.DeadlineExceeded}, wait)
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("observe = %v, want deadline exceeded", err)
		}
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		_, err = observeLockWaiter(ctx, scriptedLockWaitQuerier{err: context.Canceled}, wait)
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("observe = %v, want canceled", err)
		}
	})

	t.Run("no match polls until the deadline", func(t *testing.T) {
		t.Parallel()
		ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
		defer cancel()
		result := make(chan error, 1)
		go func() {
			_, err := observeLockWaiter(ctx, scriptedLockWaitQuerier{err: pgx.ErrNoRows}, wait)
			result <- err
		}()
		requireLockWaitDeadline(t, result)
	})
}
