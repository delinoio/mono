// SPDX-License-Identifier: FSL-1.1-ALv2

package layers_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5"

	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/servers/sandrun-api/internal/layers"
	"github.com/delinoio/mono/servers/sandrun-api/internal/ownsandclient/ownsandfake"
	"github.com/delinoio/mono/servers/sandrun-api/internal/testenv"
)

type world struct {
	env  *testenv.Env
	fake *ownsandfake.Fake
	l    *layers.Layers
	org  testenv.Org
}

func newWorld(t *testing.T, opts ...testenv.Option) *world {
	t.Helper()
	w := &world{fake: ownsandfake.New(), l: &layers.Layers{}}
	w.env = testenv.New(t, append([]testenv.Option{testenv.WithLayers(w.fake, w.l)}, opts...)...)
	w.org = w.env.NewOrg("alice")
	return w
}

// newWorldWithLayerOptions is newWorld with explicit layer options; it
// sets the fake OwnSand as the provider.
func newWorldWithLayerOptions(t *testing.T, opts layers.Options) *world {
	t.Helper()
	fake := ownsandfake.New()
	opts.OwnSand = fake
	w := &world{fake: fake, l: &layers.Layers{}}
	w.env = testenv.New(t, testenv.WithLayerOptions(opts, w.l))
	w.org = w.env.NewOrg("alice")
	return w
}

func ownsandKey(c byte) string { return "osk_" + strings.Repeat(string(c), 43) }

func wantCode(t *testing.T, what string, err error, want connect.Code) {
	t.Helper()
	if got := testenv.Code(err); got != want {
		t.Fatalf("%s: code %v (%v), want %v", what, got, err, want)
	}
}

// setLink sets the OwnSand link of the world organization. The call is
// bounded by the test context and testenv.FixtureRPCTimeout, so a stalled RPC
// fails before the package timeout and the test cleanups still run. The error
// of a call that the bound ended wraps the context error and keeps its code.
func (w *world) setLink(user, ownsandOrg, key string) (*sandrunv1.OwnSandLink, error) {
	return w.setLinkWithin(w.env.T.Context(), testenv.FixtureRPCTimeout(), user, ownsandOrg, key)
}

// setLinkWithin is setLink with a caller context and budget. A shorter
// deadline on parent stays effective.
func (w *world) setLinkWithin(parent context.Context, limit time.Duration, user, ownsandOrg, key string) (*sandrunv1.OwnSandLink, error) {
	ctx, cancel := context.WithTimeout(parent, limit)
	defer cancel()
	resp, err := w.env.User(user).OwnSandLink.SetOwnSandLink(ctx, connect.NewRequest(&sandrunv1.SetOwnSandLinkRequest{
		OrganizationId: w.org.ID, OwnsandOrganizationId: ownsandOrg, OwnsandApiKey: key}))
	if err != nil {
		if ctx.Err() != nil {
			return nil, fmt.Errorf("SetOwnSandLink did not finish within %v: %w", limit, err)
		}
		return nil, err
	}
	return resp.Msg.GetLink(), nil
}

// countAudit counts the audit events of one action. The query is bounded by
// the test context and testenv.FixtureRPCTimeout, so a pending query or pool
// acquisition fails the test before the package timeout.
func countAudit(t *testing.T, env *testenv.Env, orgID string, action sandrunv1.AuditAction) int {
	t.Helper()
	n, err := countAuditWithin(t.Context(), testenv.FixtureRPCTimeout(), env, orgID, action)
	if err != nil {
		t.Fatal(err)
	}
	return n
}

// countAuditWithin is countAudit with a caller context and budget that returns
// the error. A shorter deadline on parent stays effective.
func countAuditWithin(parent context.Context, limit time.Duration, env *testenv.Env, orgID string, action sandrunv1.AuditAction) (int, error) {
	ctx, cancel := context.WithTimeout(parent, limit)
	defer cancel()
	var n int
	if err := env.DB.Pool.QueryRow(ctx, "SELECT count(*) FROM audit_events WHERE organization_id = $1 AND action = $2", orgID, int16(action)).Scan(&n); err != nil {
		return 0, fmt.Errorf("count audit events of action %v within %v: %w", action, limit, err)
	}
	return n, nil
}

const lockWaitTimeout = 10 * time.Second

type heldTx struct {
	pid    int32
	commit func()
	// release rolls the transaction back and ends the lock wait of any staged
	// call that is blocked on it. It does nothing after commit and never fails
	// the test, so a failure path can call it before it joins a worker.
	release func()
}

// holdTx runs sql and holds its locks until commit or test cleanup.
func holdTx(t *testing.T, env *testenv.Env, sql string, args ...any) heldTx {
	t.Helper()
	return holdTxOn(t, env.DB.Pool.Begin, sql, args...)
}

func holdTxOutsidePool(t *testing.T, env *testenv.Env, sql string, args ...any) heldTx {
	t.Helper()
	conn, closeHolder := openLockFixtureConn(t, t.Context(), env, "holder")
	t.Cleanup(closeHolder)
	return holdTxOn(t, conn.Begin, sql, args...)
}

func holdTxOn(t *testing.T, begin func(context.Context) (pgx.Tx, error), sql string, args ...any) heldTx {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), lockWaitTimeout)
	defer cancel()
	tx, err := begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	release := func() {
		ctx, cancel := context.WithTimeout(context.Background(), lockWaitTimeout)
		defer cancel()
		_ = tx.Rollback(ctx)
	}
	t.Cleanup(release)
	if _, err := tx.Exec(ctx, sql, args...); err != nil {
		t.Fatal(err)
	}
	return heldTx{
		pid:     int32(tx.Conn().PgConn().PID()),
		release: release,
		commit: func() {
			t.Helper()
			ctx, cancel := context.WithTimeout(t.Context(), lockWaitTimeout)
			defer cancel()
			if err := tx.Commit(ctx); err != nil {
				t.Fatal(err)
			}
		},
	}
}

type lockWait struct {
	blockerPID int32
	waiterPID  int32
	query      string
	// A second row-lock waiter can queue behind the first waiter.
	earlierWaiterPID int32
}

func waitForLockWaiter(t *testing.T, env *testenv.Env, wait lockWait) int32 {
	t.Helper()
	return waitForLockWaiterOrError(t, env, wait, nil)
}

// waitForLockWaiterOrError waits for a lock waiter like waitForLockWaiter. A
// delivery worker sends its error to workerErrs (nil for no workers); the
// wait then ends at once and reports that error, because a failed delivery
// never reaches the lock.
func waitForLockWaiterOrError(t *testing.T, env *testenv.Env, wait lockWait, workerErrs <-chan error) int32 {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), lockWaitTimeout)
	defer cancel()
	observer, closeObserver := openLockFixtureConn(t, ctx, env, "observer")
	defer closeObserver()
	type observed struct {
		pid int32
		err error
	}
	found := make(chan observed, 1)
	go func() {
		pid, err := observeLockWaiter(ctx, observer, wait)
		found <- observed{pid: pid, err: err}
	}()
	select {
	case o := <-found:
		if o.err != nil {
			t.Fatal(o.err)
		}
		return o.pid
	case err := <-workerErrs:
		cancel()
		<-found
		t.Fatalf("delivery worker failed before the lock wait: %v", err)
		return 0
	}
}

// Fixture sessions leave every application pool connection available to the
// transactions under test.
func openLockFixtureConn(t *testing.T, ctx context.Context, env *testenv.Env, role string) (*pgx.Conn, func()) {
	t.Helper()
	connectCtx, cancel := context.WithTimeout(ctx, lockWaitTimeout)
	defer cancel()
	conn, err := pgx.ConnectConfig(connectCtx, env.DB.Pool.Config().ConnConfig)
	if err != nil {
		t.Fatalf("connect PostgreSQL lock %s: %v", role, err)
	}
	return conn, func() {
		closeCtx, cancel := context.WithTimeout(context.Background(), lockWaitTimeout)
		defer cancel()
		if err := conn.Close(closeCtx); err != nil {
			t.Errorf("close PostgreSQL lock %s: %v", role, err)
		}
		// pgx can close a canceled query's connection asynchronously.
		select {
		case <-conn.PgConn().CleanupDone():
		case <-closeCtx.Done():
			t.Errorf("wait for PostgreSQL lock %s to close: %v", role, closeCtx.Err())
		}
	}
}

type lockWaitQuerier interface {
	QueryRow(context.Context, string, ...any) pgx.Row
}

// queryLockWaiter runs the lock-observer SQL once. It returns the PID of a
// waiter that matches wait, or an error that wraps pgx.ErrNoRows when the query
// completed and no session matches. Any other error means the observation did
// not complete, including a context deadline.
func queryLockWaiter(ctx context.Context, observer lockWaitQuerier, wait lockWait) (int32, error) {
	var pid int32
	err := observer.QueryRow(ctx, `
		SELECT pid FROM pg_stat_activity
		WHERE datname = current_database() AND wait_event_type = 'Lock'
		  AND ($2::int = 0 OR pid = $2)
		  AND strpos(query, $3) > 0
		  AND pid <> $4
		  AND pg_blocking_pids(pid) && ARRAY[$1::int, NULLIF($4::int, 0)]
		LIMIT 1`, wait.blockerPID, wait.waiterPID, wait.query, wait.earlierWaiterPID).Scan(&pid)
	return pid, err
}

// requireNoLockWaiter runs one bounded observation and passes only when the
// query completed with no matching waiter. A deadline or any other query error
// is not proof that the matcher rejected the waiters, so it fails like a
// returned PID does.
func requireNoLockWaiter(ctx context.Context, observer lockWaitQuerier, wait lockWait) error {
	pid, err := queryLockWaiter(ctx, observer, wait)
	switch {
	case err == nil:
		return fmt.Errorf("observer matched PID %d, want no matching waiter", pid)
	case errors.Is(err, pgx.ErrNoRows):
		return nil
	default:
		return fmt.Errorf("observer did not complete a no-match query: %w", err)
	}
}

// observeLockWaiter matches the fixture holder and the expected waiter.
// The context bounds query execution and polling, including acquisition when using a pool.
// A completed query outcome is never replaced by a deadline that became observable
// afterward: a matched PID is returned, and any other query error is reported as is.
// An interrupted query already wraps its context error.
func observeLockWaiter(ctx context.Context, observer lockWaitQuerier, wait lockWait) (int32, error) {
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	for {
		pid, err := queryLockWaiter(ctx, observer, wait)
		if err == nil {
			return pid, nil
		}
		if errors.Is(err, pgx.ErrNoRows) {
			select {
			case <-ticker.C:
				continue
			case <-ctx.Done():
				err = ctx.Err()
			}
		}
		return 0, fmt.Errorf("wait for PostgreSQL lock held by PID %d (waiter PID %d, SQL fragment %q, earlier waiter PID %d): %w",
			wait.blockerPID, wait.waiterPID, wait.query, wait.earlierWaiterPID, err)
	}
}
