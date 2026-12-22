// SPDX-License-Identifier: FSL-1.1-ALv2

package api_test

import (
	"context"
	"errors"
	"fmt"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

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

// fakeLockHolderTx records how the fixture ends the holder.
type fakeLockHolderTx struct {
	events    *[]string
	commitErr error
}

func (f fakeLockHolderTx) Commit(context.Context) error {
	*f.events = append(*f.events, "commit")
	return f.commitErr
}

func (f fakeLockHolderTx) Rollback(context.Context) error {
	*f.events = append(*f.events, "rollback")
	return nil
}

func noPause(context.Context) {}

func TestReleaseOnVerifiedWaitAdvancesBeforeCommit(t *testing.T) {
	t.Parallel()
	var events []string
	polls := 0
	observe := func(_ context.Context, pid int32) (bool, error) {
		polls++
		if pid != 4242 {
			t.Errorf("observed holder pid %d, want 4242", pid)
		}
		return polls == 3, nil
	}
	got := releaseOnVerifiedWait(context.Background(), fakeLockHolderTx{events: &events}, 4242, observe, noPause,
		func() { events = append(events, "advance") })
	if got.waitErr != nil || got.commitErr != nil {
		t.Fatalf("result = %+v, want no error", got)
	}
	if len(events) != 2 || events[0] != "advance" || events[1] != "commit" || polls != 3 {
		t.Fatalf("events = %v after %d polls, want [advance commit] after 3", events, polls)
	}
}

func TestReleaseOnVerifiedWaitReportsCommitError(t *testing.T) {
	t.Parallel()
	var events []string
	commitErr := errors.New("commit failed")
	got := releaseOnVerifiedWait(context.Background(), fakeLockHolderTx{events: &events, commitErr: commitErr}, 1,
		func(context.Context, int32) (bool, error) { return true, nil }, noPause, func() {})
	if got.waitErr != nil || !errors.Is(got.commitErr, commitErr) {
		t.Fatalf("result = %+v, want only the commit error", got)
	}
}

// Without any matching waiter the observation ends with its context. The
// holder is rolled back, the clock does not move and the timeout is reported.
func TestReleaseOnVerifiedWaitWithoutWaiterRollsBack(t *testing.T) {
	t.Parallel()
	var events []string
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	polls := 0
	observe := func(context.Context, int32) (bool, error) {
		polls++
		if polls == 3 {
			cancel() // Stands in for the deadline: the waiter never shows up.
		}
		return false, nil
	}
	got := releaseOnVerifiedWait(ctx, fakeLockHolderTx{events: &events}, 1, observe, noPause,
		func() { events = append(events, "advance") })
	if !errors.Is(got.waitErr, errBlockedAcceptanceNotObserved) || !errors.Is(got.waitErr, context.Canceled) {
		t.Fatalf("waitErr = %v, want the missing waiter with its context error", got.waitErr)
	}
	if got.commitErr != nil {
		t.Fatalf("rollback error = %v", got.commitErr)
	}
	if len(events) != 1 || events[0] != "rollback" {
		t.Fatalf("events = %v, want only [rollback]", events)
	}
}

func TestReleaseOnVerifiedWaitLateMatchRollsBack(t *testing.T) {
	t.Parallel()
	var events []string
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	observe := func(context.Context, int32) (bool, error) {
		cancel()
		return true, nil
	}
	got := releaseOnVerifiedWait(ctx, fakeLockHolderTx{events: &events}, 1, observe, noPause,
		func() { events = append(events, "advance") })
	if !errors.Is(got.waitErr, errBlockedAcceptanceNotObserved) || !errors.Is(got.waitErr, context.Canceled) {
		t.Fatalf("waitErr = %v, want the missing waiter with its context error", got.waitErr)
	}
	if got.commitErr != nil {
		t.Fatalf("rollback error = %v", got.commitErr)
	}
	if len(events) != 1 || events[0] != "rollback" {
		t.Fatalf("events = %v, want only [rollback]", events)
	}
}

// An observation that fails must not be read as a wait.
func TestReleaseOnVerifiedWaitObservationErrorRollsBack(t *testing.T) {
	t.Parallel()
	var events []string
	queryErr := errors.New("pg_stat_activity query failed")
	got := releaseOnVerifiedWait(context.Background(), fakeLockHolderTx{events: &events}, 1,
		func(context.Context, int32) (bool, error) { return false, queryErr }, noPause,
		func() { events = append(events, "advance") })
	if !errors.Is(got.waitErr, queryErr) || errors.Is(got.waitErr, errBlockedAcceptanceNotObserved) {
		t.Fatalf("waitErr = %v, want the observation error itself", got.waitErr)
	}
	if len(events) != 1 || events[0] != "rollback" {
		t.Fatalf("events = %v, want only [rollback]", events)
	}
}

// A context that ended before the first poll never reports a wait.
func TestWaitForBlockedAcceptanceEndedContext(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	called := false
	err := waitForBlockedAcceptance(ctx, func(context.Context, int32) (bool, error) {
		called = true
		return true, nil
	}, 1, noPause)
	if !errors.Is(err, errBlockedAcceptanceNotObserved) || called {
		t.Fatalf("err = %v, observed = %v, want the missing waiter without a poll", err, called)
	}
}

// backendBlockedOn starts a backend that runs statement and blocks on a lock,
// and returns once Postgres reports that backend waiting. The returned channel
// receives the error of the statement after the lock holder ended. The
// backend is released and joined by the test cleanup.
func backendBlockedOn(t *testing.T, pool *pgxpool.Pool, statement string, args ...any) <-chan error {
	t.Helper()
	setupCtx, cancel := context.WithTimeout(t.Context(), lockWaitDeadline)
	defer cancel()
	conn, err := pool.Acquire(setupCtx)
	if err != nil {
		t.Fatalf("acquire the waiter connection: %v", err)
	}
	pid := conn.Conn().PgConn().PID()
	done := make(chan error, 1)
	go func() {
		_, err := conn.Exec(t.Context(), statement, args...)
		conn.Release()
		done <- err
	}()
	err = observeLockWaiters(pool, lockWaitDeadline, "read the waiter state",
		`SELECT count(*) FROM pg_stat_activity WHERE pid = $1 AND wait_event_type = 'Lock'`,
		func(waiting int) (bool, error) { return waiting == 1, nil }, pid)
	if err != nil {
		t.Fatal(err)
	}
	return done
}

// The observer matches the acceptance lock statement blocked by the holder
// backend, and neither a different statement blocked by the holder nor the
// acceptance statement blocked by another backend.
func TestPgBlockedAcceptanceObserverMatchesOnlyTheAcceptanceWaiter(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	owner := newPerson(env, "owner")
	accountID := createAccount(t, owner, "Team").GetBillingAccountId()
	pool := env.DB.Pool
	connectCtx, cancel := context.WithTimeout(t.Context(), lockWaitDeadline)
	defer cancel()
	conn, err := pgx.ConnectConfig(connectCtx, pool.Config().ConnConfig)
	if err != nil {
		t.Fatalf("connect to PostgreSQL to observe the blocked acceptance: %v", err)
	}
	t.Cleanup(func() { closeLockObserver(conn) })
	observe := pgBlockedAcceptanceObserver(conn)

	holderTx := func() (pgx.Tx, int32) {
		// The holder has its own connection, so it does not take the pooled
		// connection that the waiter needs when the pool has one connection.
		// Its cleanup rolls back (a no-op after the test released the holder)
		// and then closes the connection.
		tx := beginDedicatedHolder(t, env)
		if _, err := tx.Exec(context.Background(), `SELECT 1 FROM billing_accounts WHERE billing_account_id = $1 FOR UPDATE`, accountID); err != nil {
			t.Fatalf("hold the account lock: %v", err)
		}
		var pid int32
		if err := tx.QueryRow(context.Background(), `SELECT pg_backend_pid()`).Scan(&pid); err != nil {
			t.Fatalf("read the holder backend pid: %v", err)
		}
		return tx, pid
	}
	check := func(label string, pid int32, want bool) {
		t.Helper()
		ctx, cancel := context.WithTimeout(t.Context(), lockWaitDeadline)
		defer cancel()
		got, err := observe(ctx, pid)
		if err != nil {
			t.Fatalf("%s: observe: %v", label, err)
		}
		if got != want {
			t.Fatalf("%s: observed = %v, want %v", label, got, want)
		}
	}

	tx, pid := holderTx()
	check("nothing waits", pid, false)

	// A waiter that locks the same row with a different statement. It ends
	// before the next phase, because a row lock waiter queued behind another
	// waiter is blocked by that waiter and not by the holder.
	unrelated := backendBlockedOn(t, pool, `SELECT 1 FROM billing_accounts WHERE billing_account_id = $1 FOR UPDATE`, accountID)
	check("unrelated statement", pid, false)
	release := func(tx pgx.Tx, waiter <-chan error) {
		t.Helper()
		if err := tx.Rollback(context.Background()); err != nil {
			t.Fatalf("release the holder: %v", err)
		}
		if err := <-waiter; err != nil {
			t.Fatalf("waiter statement: %v", err)
		}
	}
	release(tx, unrelated)

	// The acceptance statement, blocked by a new holder.
	tx, pid = holderTx()
	acceptance := backendBlockedOn(t, pool, `SELECT name, create_time FROM billing_accounts
		WHERE billing_account_id = $1 AND delete_time IS NULL FOR UPDATE`, accountID)
	check("acceptance statement blocked by the holder", pid, true)
	// The same waiter is not blocked by a backend that holds nothing.
	check("acceptance statement, other holder", pid+1000000, false)
	release(tx, acceptance)
	check("after the release", pid, false)
}

func TestReleaseOnPostgresWaitRollsBackOnObserverFailure(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	pool := env.DB.Pool
	// A view earlier in the observer's search path makes the real query
	// fail without altering pg_catalog or the pooled sessions.
	if _, err := pool.Exec(t.Context(), "CREATE SCHEMA broken_observer"); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(t.Context(), "CREATE VIEW broken_observer.pg_stat_activity AS SELECT 1 AS pid"); err != nil {
		t.Fatal(err)
	}
	const observerName = "test_invitation_lock_observer_failure"
	for _, name := range []string{"connection timeout", "query error"} {
		t.Run(name, func(t *testing.T) {
			const key = 70509
			holder, err := pool.Begin(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			defer rollbackLockHolder(t, holder)
			if _, err := holder.Exec(t.Context(), "SELECT pg_advisory_xact_lock($1)", key); err != nil {
				t.Fatal(err)
			}
			config := pool.Config().ConnConfig
			config.RuntimeParams["application_name"] = observerName
			config.RuntimeParams["search_path"] = "broken_observer,pg_catalog"
			if name == "connection timeout" {
				config.DialFunc = func(ctx context.Context, _, _ string) (net.Conn, error) {
					<-ctx.Done()
					return nil, ctx.Err()
				}
			}
			waitCtx, cancel := context.WithTimeout(t.Context(), time.Second)
			defer cancel()
			advanced := false
			got := releaseOnPostgresWait(waitCtx, holder, 0, config, func() { advanced = true })
			if advanced || got.commitErr != nil {
				t.Fatalf("advanced = %t, release error = %v", advanced, got.commitErr)
			}
			if name == "connection timeout" {
				if !errors.Is(got.waitErr, context.DeadlineExceeded) {
					t.Fatalf("wait error = %v, want a connection timeout", got.waitErr)
				}
			} else {
				var pgErr *pgconn.PgError
				if !errors.As(got.waitErr, &pgErr) || pgErr.Code != "42703" {
					t.Fatalf("wait error = %v, want an undefined column error", got.waitErr)
				}
			}
			var acquired bool
			if err := pool.QueryRow(t.Context(), "SELECT pg_try_advisory_xact_lock($1)", key).Scan(&acquired); err != nil || !acquired {
				t.Fatalf("acquire lock after observation failure = %t, %v", acquired, err)
			}
			err = observeLockWaiters(pool, lockObservationTimeout, "check observer cleanup",
				`SELECT count(*) FROM pg_stat_activity WHERE datname = current_database() AND application_name = $1`,
				func(waiting int) (bool, error) { return waiting == 0, nil }, observerName)
			if err != nil {
				t.Fatal(err)
			}
		})
	}
}

// failingHolderTx fails one statement of the holder setup with err, to show
// the failure stage without a database fault.
type failingHolderTx struct {
	pgx.Tx
	failExec     error
	failQueryRow error
}

func (f failingHolderTx) Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error) {
	if f.failExec != nil {
		return pgconn.CommandTag{}, f.failExec
	}
	return f.Tx.Exec(ctx, sql, args...)
}

func (f failingHolderTx) QueryRow(ctx context.Context, sql string, args ...any) pgx.Row {
	if f.failQueryRow != nil {
		return errRow{err: f.failQueryRow}
	}
	return f.Tx.QueryRow(ctx, sql, args...)
}

type errRow struct{ err error }

func (r errRow) Scan(...any) error { return r.err }

// waitForNoSetupHolderBackends waits until no backend with the application name
// remains. The release function closes the connection, but pgx sends Terminate
// and closes the socket without waiting for the server backend to exit, so one
// immediate count can still see the backend of a released holder. A backend
// that is still there when the observation deadline ends is a leak.
func waitForNoSetupHolderBackends(t *testing.T, env *testenv.Env, applicationName string) {
	t.Helper()
	observation := "observe the holder setup backends of " + applicationName + " (expected 0)"
	const query = `SELECT count(*) FROM pg_stat_activity WHERE datname = current_database() AND application_name = $1`
	err := observeLockWaiters(env.DB.Pool, lockObservationTimeout, observation, query,
		func(remaining int) (bool, error) { return remaining == 0, nil }, applicationName)
	if err != nil {
		t.Fatalf("a holder backend remains after the setup failure: %v", err)
	}
}

// openNamedHolder opens the holder like holdAccountLock does, on a connection
// that waitForNoSetupHolderBackends can find, and wraps the transaction with wrap.
func openNamedHolder(env *testenv.Env, applicationName string, wrap func(pgx.Tx) holderSetupTx) openHolderFunc {
	return func(ctx context.Context) (holderSetupTx, func(), error) {
		config := env.DB.Pool.Config().ConnConfig.Copy()
		config.RuntimeParams["application_name"] = applicationName
		conn, err := pgx.ConnectConfig(ctx, config)
		if err != nil {
			return nil, nil, err
		}
		tx, err := conn.Begin(ctx)
		if err != nil {
			closeLockObserver(conn)
			return nil, nil, err
		}
		return wrap(tx), func() {
			cleanupCtx, cancel := context.WithTimeout(context.Background(), lockObservationTimeout)
			defer cancel()
			_ = tx.Rollback(cleanupCtx)
			closeLockObserver(conn)
		}, nil
	}
}

// requireAccountRowFree fails when a fresh session cannot lock the account row
// at once, which is the case while a holder transaction is still open.
func requireAccountRowFree(t *testing.T, env *testenv.Env, accountID string) {
	t.Helper()
	tx, err := env.DB.Pool.Begin(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer rollbackLockHolder(t, tx)
	if _, err := tx.Exec(t.Context(), `SELECT 1 FROM billing_accounts WHERE billing_account_id = $1 FOR UPDATE NOWAIT`, accountID); err != nil {
		t.Fatalf("a fresh session cannot lock the account row after the setup failure: %v", err)
	}
}

// Every setup stage reports its own name and the original error, rolls the
// holder back and releases its connection before it returns.
func TestHoldAccountLockSetupFailureStages(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	owner := newPerson(env, "owner")
	accountID := createAccount(t, owner, "Team").GetBillingAccountId()
	injected := errors.New("injected failure")

	t.Run("connect", func(t *testing.T) {
		open := func(context.Context) (holderSetupTx, func(), error) { return nil, nil, injected }
		_, _, _, failed := setupAccountLockHolder(t.Context(), open, accountID)
		if failed == nil || !errors.Is(failed.waitErr, injected) || !strings.HasPrefix(failed.waitErr.Error(), holderSetupStageOpen+": ") {
			t.Fatalf("result = %+v, want the %q stage with the injected error", failed, holderSetupStageOpen)
		}
	})

	for _, tc := range []struct {
		name  string
		stage string
		wrap  func(pgx.Tx) holderSetupTx
	}{
		{"row lock", holderSetupStageLock, func(tx pgx.Tx) holderSetupTx { return failingHolderTx{Tx: tx, failExec: injected} }},
		{"pid lookup after the row lock", holderSetupStagePID, func(tx pgx.Tx) holderSetupTx { return failingHolderTx{Tx: tx, failQueryRow: injected} }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			applicationName := "test_holder_setup_" + strings.ReplaceAll(tc.name, " ", "_")
			open := openNamedHolder(env, applicationName, tc.wrap)
			_, _, _, failed := setupAccountLockHolder(t.Context(), open, accountID)
			if failed == nil || !errors.Is(failed.waitErr, injected) || !strings.HasPrefix(failed.waitErr.Error(), tc.stage+": ") {
				t.Fatalf("result = %+v, want the %q stage with the injected error", failed, tc.stage)
			}
			if failed.commitErr != nil {
				t.Fatalf("rollback error = %v", failed.commitErr)
			}
			waitForNoSetupHolderBackends(t, env, applicationName)
			requireAccountRowFree(t, env, accountID)
		})
	}
}

// A stalled connection ends with the setup deadline, and a stalled row lock
// ends with the same deadline while a competing session keeps the lock.
func TestHoldAccountLockSetupStallsEndWithTheDeadline(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	owner := newPerson(env, "owner")
	accountID := createAccount(t, owner, "Team").GetBillingAccountId()

	t.Run("connect", func(t *testing.T) {
		config := env.DB.Pool.Config().ConnConfig.Copy()
		config.DialFunc = func(ctx context.Context, _, _ string) (net.Conn, error) {
			<-ctx.Done()
			return nil, ctx.Err()
		}
		open := func(ctx context.Context) (holderSetupTx, func(), error) {
			_, err := pgx.ConnectConfig(ctx, config)
			return nil, nil, err
		}
		setupCtx, cancel := context.WithTimeout(t.Context(), 500*time.Millisecond)
		defer cancel()
		_, _, _, failed := setupAccountLockHolder(setupCtx, open, accountID)
		if failed == nil || !errors.Is(failed.waitErr, context.DeadlineExceeded) || !strings.HasPrefix(failed.waitErr.Error(), holderSetupStageOpen+": ") {
			t.Fatalf("result = %+v, want the %q stage with a deadline error", failed, holderSetupStageOpen)
		}
	})

	t.Run("row lock", func(t *testing.T) {
		// The competing session holds the row until the holder reports its
		// row-lock timeout, and is released only afterwards.
		competing := beginDedicatedHolder(t, env)
		if _, err := competing.Exec(t.Context(), `SELECT 1 FROM billing_accounts WHERE billing_account_id = $1 FOR UPDATE`, accountID); err != nil {
			t.Fatalf("hold the account row on a separate session: %v", err)
		}
		const applicationName = "test_holder_setup_row_lock_timeout"
		open := openNamedHolder(env, applicationName, func(tx pgx.Tx) holderSetupTx { return tx })
		setupCtx, cancel := context.WithTimeout(t.Context(), time.Second)
		defer cancel()
		_, _, _, failed := setupAccountLockHolder(setupCtx, open, accountID)
		if failed == nil || !errors.Is(failed.waitErr, context.DeadlineExceeded) || !strings.HasPrefix(failed.waitErr.Error(), holderSetupStageLock+": ") {
			t.Fatalf("result = %+v, want the %q stage with a deadline error", failed, holderSetupStageLock)
		}
		// The competing lock was held for the whole attempt.
		if err := competing.QueryRow(t.Context(), `SELECT 1`).Scan(new(int)); err != nil {
			t.Fatalf("the competing session ended before the holder timed out: %v", err)
		}
		// The holder released its connection, and its server-side wait ended.
		err := observeLockWaiters(env.DB.Pool, lockObservationTimeout, "check the holder setup cleanup",
			`SELECT count(*) FROM pg_stat_activity WHERE datname = current_database() AND application_name = $1`,
			func(n int) (bool, error) { return n == 0, nil }, applicationName)
		if err != nil {
			t.Fatal(err)
		}
		rollbackLockHolder(t, competing)
		requireAccountRowFree(t, env, accountID)
	})
}
