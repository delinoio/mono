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

	"github.com/delinoio/mono/servers/sandrun-api/internal/testenv"
)

func TestLockObserverMatchesExpectedWait(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	ctx, cancel := context.WithTimeout(t.Context(), lockWaitTimeout)
	defer cancel()

	const statement = "SELECT pg_advisory_xact_lock($1)"
	intendedHolder := holdTx(t, env, statement, int64(1))
	unrelatedHolder := holdTx(t, env, statement, int64(2))
	unrelatedPID := startAdvisoryLockWaiter(t, ctx, env, statement, 2)
	waitForLockWaiter(t, ctx, env, lockWait{
		blockerPID: unrelatedHolder.pid, waiterPID: unrelatedPID, queryPrefix: statement,
	})

	// The same SQL is waiting in the database, but behind a different holder.
	requireUnobservedLock(t, ctx, env, lockWait{
		blockerPID: intendedHolder.pid, queryPrefix: statement,
	})

	intendedPID := startAdvisoryLockWaiter(t, ctx, env, statement, 1)
	if got := waitForLockWaiter(t, ctx, env, lockWait{
		blockerPID: intendedHolder.pid, queryPrefix: statement,
	}); got != intendedPID {
		t.Fatalf("waiter PID = %d, want %d", got, intendedPID)
	}
	requireUnobservedLock(t, ctx, env, lockWait{
		blockerPID: intendedHolder.pid, waiterPID: unrelatedPID, queryPrefix: statement,
	})
	requireUnobservedLock(t, ctx, env, lockWait{
		blockerPID: intendedHolder.pid, waiterPID: intendedPID, queryPrefix: "SELECT pg_advisory_lock($1)",
	})
}

func startAdvisoryLockWaiter(t *testing.T, ctx context.Context, env *testenv.Env, statement string, key int64) uint32 {
	t.Helper()
	conn, err := env.DB.ConnectSession(ctx)
	if err != nil {
		t.Fatal(err)
	}
	pid := conn.PgConn().PID()
	ctx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		_, _ = conn.Exec(ctx, statement, key)
		closeCtx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		_ = conn.Close(closeCtx)
	}()
	t.Cleanup(func() {
		cancel()
		<-done
	})
	return pid
}

func requireUnobservedLock(t *testing.T, parent context.Context, env *testenv.Env, wait lockWait) {
	t.Helper()
	if err := checkUnobservedLock(parent, env.DB.ConnectSession, wait); err != nil {
		t.Fatal(err)
	}
}

// checkUnobservedLock succeeds only when the observer connects, completes at least one query
// that returns no matching waiter and then reaches its short polling deadline. A startup or
// first-query failure or timeout is an error, so it cannot pass as a negative observation.
func checkUnobservedLock(parent context.Context, connectSession func(context.Context) (*pgx.Conn, error), wait lockWait) error {
	// Connecting has its own bound, so a slow startup does not consume the polling window.
	connectCtx, cancelConnect := context.WithTimeout(parent, lockWaitTimeout)
	defer cancelConnect()
	observer, err := connectLockObserver(connectCtx, connectSession, wait)
	if err != nil {
		return err
	}
	defer closeLockObserver(observer)

	// The first query on a new session plans and sends its statement, which can take longer than
	// the polling window on a loaded runner. Give it the same bound as the connection, so the
	// window below only limits how long later queries keep looking.
	firstCtx, cancelFirst := context.WithTimeout(parent, lockWaitTimeout)
	defer cancelFirst()
	switch pid, err := queryLockWaiter(firstCtx, observer, wait); {
	case err == nil:
		return wait.failure(fmt.Errorf("observed unexpected waiter PID %d", pid))
	case !errors.Is(err, pgx.ErrNoRows):
		return wait.failure(fmt.Errorf("first observation query: %w", err))
	}

	pollCtx, cancelPoll := context.WithTimeout(parent, 100*time.Millisecond)
	defer cancelPoll()
	pid, _, err := pollLockWaiter(pollCtx, observer, wait)
	switch {
	case pid != 0:
		return wait.failure(fmt.Errorf("observed unexpected waiter PID %d", pid))
	case !errors.Is(err, context.DeadlineExceeded):
		if err == nil {
			err = errors.New("observer stopped without a deadline")
		}
		return err
	}
	return nil
}

func TestLockObserverRequiresCompletedNoMatchQuery(t *testing.T) {
	t.Parallel()
	wait := lockWait{blockerPID: 42, waiterPID: 43, queryPrefix: "SELECT fixture"}
	errConnect := errors.New("fixture connect failure")
	err := checkUnobservedLock(t.Context(), func(context.Context) (*pgx.Conn, error) {
		return nil, errConnect
	}, wait)
	if !errors.Is(err, errConnect) {
		t.Fatalf("checkUnobservedLock error = %v, want %v", err, errConnect)
	}
	if !strings.Contains(err.Error(), "connect observer") {
		t.Errorf("error %q does not contain wait.failure diagnostics", err)
	}
}

func TestLockObserverStalledStartupIsNotNegativeObservation(t *testing.T) {
	t.Parallel()
	// The listener accepts the TCP connection but never answers the startup message.
	var lc net.ListenConfig
	listener, err := lc.Listen(t.Context(), "tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	config, err := pgx.ParseConfig("postgres://fixture@" + listener.Addr().String() + "/fixture?sslmode=disable")
	if err != nil {
		t.Fatal(err)
	}
	parent, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	err = checkUnobservedLock(parent, func(ctx context.Context) (*pgx.Conn, error) {
		return pgx.ConnectConfig(ctx, config)
	}, lockWait{blockerPID: 42, queryPrefix: "SELECT fixture"})
	if err == nil || !strings.Contains(err.Error(), "connect observer") {
		t.Fatalf("checkUnobservedLock error = %v, want connect observer failure", err)
	}
}

func TestLockObserverConnectionDeadline(t *testing.T) {
	t.Parallel()
	// The TCP connection succeeds, but the listener never sends a startup reply.
	var lc net.ListenConfig
	listener, err := lc.Listen(t.Context(), "tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	config, err := pgx.ParseConfig("postgres://fixture@" + listener.Addr().String() + "/fixture?sslmode=disable")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	wait := lockWait{blockerPID: 42, waiterPID: 43, queryPrefix: "SELECT fixture"}
	pid, err := observeLockWaiter(ctx, func(ctx context.Context) (*pgx.Conn, error) {
		return pgx.ConnectConfig(ctx, config)
	}, wait)
	if pid != 0 || !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("observe lock = PID %d, %v, want deadline exceeded", pid, err)
	}
	for _, message := range []string{"held by PID 42", "waiter PID 43", wait.queryPrefix, "connect observer"} {
		if !strings.Contains(err.Error(), message) {
			t.Errorf("error %q does not contain %q", err, message)
		}
	}
}
