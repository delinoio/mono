// SPDX-License-Identifier: FSL-1.1-ALv2

package billing_test

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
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
		rollbackCtx, cancel := context.WithTimeout(context.Background(), fixtureLockCleanupTimeout)
		defer cancel()
		if err := tx.Rollback(rollbackCtx); err != nil && !errors.Is(err, pgx.ErrTxClosed) {
			t.Error("roll back fixture lock transaction during cleanup")
		}
	})
	return tx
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
