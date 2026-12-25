// SPDX-License-Identifier: FSL-1.1-ALv2

package api_test

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/delinoio/mono/servers/accounts-api/internal/testenv"
)

// Fixture for the invitation tests that need the acceptance to block on the
// billing account lock. The fixture moves the clock and releases the lock
// holder only after it has observed the acceptance statement waiting on the
// holder's backend, and it releases the holder by rollback when it cannot
// observe that, so a missing or unrelated waiter can never pass a test.

// lockWaitDeadline bounds the observation. It only limits how long a broken
// fixture can block the RPC; a working fixture returns as soon as it sees the
// waiter.
const lockWaitDeadline = 30 * time.Second

// errBlockedAcceptanceNotObserved reports that the observation ended, because
// its context ended, before it saw the acceptance statement blocked by the
// holder.
var errBlockedAcceptanceNotObserved = errors.New("the acceptance statement was not observed blocked by the lock holder")

// blockedAcceptanceObserver reports whether a statement of the acceptance is
// waiting for a lock that the backend with the given process ID holds.
type blockedAcceptanceObserver func(ctx context.Context, holderPID int32) (bool, error)

// acceptanceLockStatement matches the statement of AcceptInvitation that locks
// the billing account (a LIKE pattern over pg_stat_activity.query).
const acceptanceLockStatement = `%SELECT name, create_time FROM billing_accounts%FOR UPDATE%`

// pgBlockedAcceptanceObserver observes pg_stat_activity of the current
// database. A match needs a backend that waits for a lock, that runs the
// acceptance lock statement and that the holder backend blocks.
func pgBlockedAcceptanceObserver(conn *pgx.Conn) blockedAcceptanceObserver {
	return func(ctx context.Context, holderPID int32) (bool, error) {
		var blocked bool
		err := conn.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM pg_stat_activity a
			WHERE a.datname = current_database()
			AND a.pid <> pg_backend_pid()
			AND a.wait_event_type = 'Lock'
			AND a.query LIKE $1
			AND $2::int = ANY (pg_blocking_pids(a.pid)))`, acceptanceLockStatement, holderPID).Scan(&blocked)
		if err != nil {
			return false, fmt.Errorf("query PostgreSQL for the blocked acceptance: %w", err)
		}
		return blocked, nil
	}
}

// waitForBlockedAcceptance polls observe until it reports true. It returns
// the error of observe, or errBlockedAcceptanceNotObserved joined with the
// reason of the ended context. pause is the delay between two polls.
func waitForBlockedAcceptance(ctx context.Context, observe blockedAcceptanceObserver, holderPID int32, pause func(context.Context)) error {
	for {
		if err := ctx.Err(); err != nil {
			return errors.Join(errBlockedAcceptanceNotObserved, err)
		}
		blocked, err := observe(ctx, holderPID)
		if err != nil {
			return err
		}
		if blocked {
			if err := ctx.Err(); err != nil {
				return errors.Join(errBlockedAcceptanceNotObserved, err)
			}
			return nil
		}
		pause(ctx)
	}
}

// pauseBetweenPolls waits for a short interval or until ctx ends.
func pauseBetweenPolls(ctx context.Context) {
	timer := time.NewTimer(10 * time.Millisecond)
	defer timer.Stop()
	select {
	case <-ctx.Done():
	case <-timer.C:
	}
}

// lockHolderTx is the part of pgx.Tx that the fixture ends the holder with.
type lockHolderTx interface {
	Commit(ctx context.Context) error
	Rollback(ctx context.Context) error
}

// lockHolderResult separates the outcome of the fixture from the RPC result.
// A test checks both. waitErr is set when the fixture could not observe the
// blocked acceptance; then the holder was rolled back and the clock is
// unchanged.
type lockHolderResult struct {
	waitErr   error
	commitErr error
}

// releaseOnVerifiedWait waits until the acceptance is observed blocked by the
// holder, then calls advance (the clock move) and commits the holder. When the
// wait fails, it rolls the holder back without calling advance, so the
// blocked RPC finishes.
func releaseOnVerifiedWait(ctx context.Context, tx lockHolderTx, holderPID int32,
	observe blockedAcceptanceObserver, pause func(context.Context), advance func()) lockHolderResult {
	if err := waitForBlockedAcceptance(ctx, observe, holderPID, pause); err != nil {
		return rollbackAfterFailedWait(tx, err)
	}
	advance()
	cleanupCtx, cancel := context.WithTimeout(context.Background(), lockObservationTimeout)
	defer cancel()
	return lockHolderResult{commitErr: tx.Commit(cleanupCtx)}
}

func rollbackAfterFailedWait(tx lockHolderTx, waitErr error) lockHolderResult {
	// The wait may have used its entire budget.
	cleanupCtx, cancel := context.WithTimeout(context.Background(), lockObservationTimeout)
	defer cancel()
	return lockHolderResult{waitErr: waitErr, commitErr: tx.Rollback(cleanupCtx)}
}

func releaseOnPostgresWait(ctx context.Context, tx lockHolderTx, holderPID int32,
	config *pgx.ConnConfig, advance func()) lockHolderResult {
	// The holder and acceptance can occupy every pooled connection.
	conn, err := pgx.ConnectConfig(ctx, config)
	if err != nil {
		return rollbackAfterFailedWait(tx, fmt.Errorf("connect to PostgreSQL to observe the blocked acceptance: %w", err))
	}
	defer closeLockObserver(conn)
	return releaseOnVerifiedWait(ctx, tx, holderPID, pgBlockedAcceptanceObserver(conn), pauseBetweenPolls, advance)
}

// Stages of the holder setup. A setup failure names the stage that failed and
// wraps the original error.
const (
	holderSetupStageOpen = "connect/begin holder"
	holderSetupStageLock = "lock account row"
	holderSetupStagePID  = "read holder pid"
)

// holderSetupTx is the part of pgx.Tx that the holder setup uses, and that the
// fixture ends the holder with.
type holderSetupTx interface {
	lockHolderTx
	Exec(ctx context.Context, sql string, arguments ...any) (pgconn.CommandTag, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

// openHolderFunc opens the holder connection and its transaction within ctx.
// The release function that it returns rolls back and closes the connection.
type openHolderFunc func(ctx context.Context) (holderSetupTx, func(), error)

// setupAccountLockHolder opens the holder, locks the billing account row and
// reads the holder backend PID. All three stages share the deadline of
// setupCtx. The directory hook that calls the fixture cannot return while a
// stage stalls, and the observation deadline starts only after setup, so
// setupCtx is the only bound for these stages.
//
// When a stage fails, the error names the stage and wraps the original error.
// After the transaction started, the holder is rolled back with a fresh
// bounded context and its connection is released before this function
// returns, so the row lock is free. The result then carries that error; the
// clock was not touched.
func setupAccountLockHolder(setupCtx context.Context, open openHolderFunc, accountID string) (holderSetupTx, func(), int32, *lockHolderResult) {
	tx, release, err := open(setupCtx)
	if err != nil {
		return nil, nil, 0, &lockHolderResult{waitErr: fmt.Errorf("%s: %w", holderSetupStageOpen, err)}
	}
	fail := func(stage string, err error) (holderSetupTx, func(), int32, *lockHolderResult) {
		res := rollbackAfterFailedWait(tx, fmt.Errorf("%s: %w", stage, err))
		release()
		return nil, nil, 0, &res
	}
	if _, err := tx.Exec(setupCtx, `SELECT 1 FROM billing_accounts WHERE billing_account_id = $1 FOR UPDATE`, accountID); err != nil {
		return fail(holderSetupStageLock, err)
	}
	var pid int32
	if err := tx.QueryRow(setupCtx, `SELECT pg_backend_pid()`).Scan(&pid); err != nil {
		return fail(holderSetupStagePID, err)
	}
	return tx, release, pid, nil
}

// holdAccountLock starts a transaction that locks the billing account and
// returns a channel with exactly one result. The holder is committed after
// advance, once the acceptance is observed waiting for the lock. It is meant
// to be called from a directory hook, so the lock is held before the
// acceptance transaction starts.
//
// The holder uses its own connection, outside the application pool, so it does
// not take a pooled connection from the acceptance when the pool has one
// connection. The connection is closed after the commit or rollback on every
// path, before the result is sent.
//
// One lockObservationTimeout deadline bounds the setup (the connection, the
// transaction start, the row lock and the PID lookup). The separate
// lockWaitDeadline starts after the setup and bounds only the observation.
func holdAccountLock(env *testenv.Env, accountID string, advance func()) <-chan lockHolderResult {
	done := make(chan lockHolderResult, 1)
	setupCtx, cancelSetup := context.WithTimeout(context.Background(), lockObservationTimeout)
	defer cancelSetup()
	tx, release, pid, failed := setupAccountLockHolder(setupCtx, func(ctx context.Context) (holderSetupTx, func(), error) {
		return openDedicatedHolderContext(ctx, env)
	}, accountID)
	if failed != nil {
		done <- *failed
		return done
	}
	go func() {
		waitCtx, cancel := context.WithTimeout(context.Background(), lockWaitDeadline)
		defer cancel()
		res := releaseOnPostgresWait(waitCtx, tx, pid, env.DB.Pool.Config().ConnConfig, advance)
		release()
		done <- res
	}()
	return done
}
