// SPDX-License-Identifier: FSL-1.1-ALv2

package api_test

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5"

	accountsv1 "github.com/delinoio/mono/protos/delino/accounts/v1"
	"github.com/delinoio/mono/servers/accounts-api/internal/api"
	"github.com/delinoio/mono/servers/accounts-api/internal/testenv"
)

// businessState is the state a rejected mutation must leave unchanged.
type businessState struct {
	Roles       string
	Invitations int
	AuditEvents int
	Deleted     bool
}

func readBusinessState(t *testing.T, env *testenv.Env, accountID string) businessState {
	t.Helper()
	var s businessState
	if err := env.DB.Pool.QueryRow(ctx(), `SELECT COALESCE(string_agg(user_id || '=' || role, ',' ORDER BY user_id), '')
		FROM billing_account_members WHERE billing_account_id = $1`, accountID).Scan(&s.Roles); err != nil {
		t.Fatal(err)
	}
	if err := env.DB.Pool.QueryRow(ctx(), `SELECT count(*) FROM billing_account_invitations WHERE billing_account_id = $1`, accountID).Scan(&s.Invitations); err != nil {
		t.Fatal(err)
	}
	if err := env.DB.Pool.QueryRow(ctx(), `SELECT count(*) FROM billing_audit_events WHERE billing_account_id = $1`, accountID).Scan(&s.AuditEvents); err != nil {
		t.Fatal(err)
	}
	if err := env.DB.Pool.QueryRow(ctx(), `SELECT delete_time IS NOT NULL FROM billing_accounts WHERE billing_account_id = $1`, accountID).Scan(&s.Deleted); err != nil {
		t.Fatal(err)
	}
	return s
}

// raceMembershipChange holds the billing account lock in a second
// connection, starts call, waits until call blocks on the lock, applies
// change in the holder transaction, commits it and returns the error of
// call. It exercises a caller that was authorized before a serialized
// membership change and acquires the account lock after it.
func raceMembershipChange(t *testing.T, env *testenv.Env, accountID string, change func(tx pgx.Tx), call func(ctx context.Context) error) error {
	t.Helper()
	return raceLockWait(t, env, "billing account lock", func(tx pgx.Tx) {
		var locked int
		if err := tx.QueryRow(ctx(), `SELECT 1 FROM billing_accounts WHERE billing_account_id = $1 FOR UPDATE`, accountID).Scan(&locked); err != nil {
			t.Fatal(err)
		}
	}, change, call)
}

// lockRPCTimeout bounds the RPC that raceLockWait starts: the lock
// observation, the holder commit and the wait for the RPC result.
const lockRPCTimeout = 3 * lockObservationTimeout

// fixtureStopTimeout bounds how long stop waits for the call to return after
// it cancels the RPC context.
const fixtureStopTimeout = 5 * time.Second

// fixtureReporter is the part of *testing.T that stop uses to report a call
// that ignores cancellation. A test double lets a test observe that failure
// without failing itself.
type fixtureReporter interface {
	Helper()
	Errorf(format string, args ...any)
}

// startFixtureRPC runs call in a goroutine with a context that the fixture
// owns: it ends after timeout, when stop runs or when the test finishes.
// stop cancels the context and waits for call to return, so a stalled RPC
// releases its HTTP handler and connection instead of leaking past the test.
// The wait is bounded by fixtureStopTimeout: a call that ignores the
// cancellation fails the test with a fixture diagnostic instead of hanging
// the package until the test binary times out.
// It returns the channel that receives the result of call.
func startFixtureRPC(t *testing.T, timeout time.Duration, call func(ctx context.Context) error) (done <-chan error, stop func()) {
	t.Helper()
	return startFixtureRPCWithStopTimeout(t, t, timeout, fixtureStopTimeout, call)
}

// startFixtureRPCWithStopTimeout is startFixtureRPC with a configurable stop
// timeout and reporter. stop reports through report, and may run more than
// once: a later call waits again for the call to return.
func startFixtureRPCWithStopTimeout(t *testing.T, report fixtureReporter, timeout, stopTimeout time.Duration, call func(ctx context.Context) error) (done <-chan error, stop func()) {
	t.Helper()
	return startFixtureRPCWithContext(t, report, func(parent context.Context) (context.Context, context.CancelFunc) {
		return context.WithTimeout(parent, timeout)
	}, stopTimeout, call)
}

// startFixtureRPCWithContext is startFixtureRPCWithStopTimeout with a
// caller-supplied RPC context. newContext derives that context from the test
// context; the cancel function it returns is what stop runs. A test that must
// control when the deadline expires supplies a context that expires on demand.
func startFixtureRPCWithContext(t *testing.T, report fixtureReporter, newContext func(parent context.Context) (context.Context, context.CancelFunc), stopTimeout time.Duration, call func(ctx context.Context) error) (done <-chan error, stop func()) {
	t.Helper()
	rpcCtx, cancel := newContext(t.Context())
	result := make(chan error, 1)
	finished := make(chan struct{})
	go func() {
		defer close(finished)
		result <- call(rpcCtx)
	}()
	return result, func() {
		report.Helper()
		cancel()
		timer := time.NewTimer(stopTimeout)
		defer timer.Stop()
		select {
		case <-finished:
		case <-timer.C:
			report.Errorf("fixture RPC: the call did not return within %s after stop canceled its context; the call must pass its context to the RPC", stopTimeout)
		}
	}
}

// raceLockWait runs an RPC while a separate transaction holds a lock.
// It runs change only after Postgres confirms the RPC is waiting on the holder.
// call must pass its context to the RPC: the fixture cancels that context when
// the test ends or times out, so a stalled RPC cannot outlive the test.
func raceLockWait(t *testing.T, env *testenv.Env, lockName string, lock, change func(pgx.Tx), call func(ctx context.Context) error) error {
	t.Helper()
	// The holder uses its own connection, not one from the application pool:
	// with pool_max_conns=1 the RPC could never obtain a pooled connection and
	// would not reach the PostgreSQL lock this fixture observes.
	tx := beginDedicatedHolder(t, env)
	// Release the lock when the fixture returns, not when the test ends, so a
	// test that calls the fixture more than once does not keep the first lock.
	// The test cleanup rolls back again (a no-op) and then closes the connection.
	defer rollbackLockHolder(t, tx)
	var holderPID int
	if err := tx.QueryRow(ctx(), `SELECT pg_backend_pid()`).Scan(&holderPID); err != nil {
		t.Fatal(err)
	}
	lock(tx)

	done, stop := startFixtureRPC(t, lockRPCTimeout, call)
	// Deferred after rollbackLockHolder, so it runs first: cancel the RPC
	// and let it return before the holder transaction is rolled back.
	defer stop()

	err := observeLockWaiters(env.DB.Pool, lockObservationTimeout, "observe the RPC waiting for the "+lockName,
		`SELECT count(*) FROM pg_stat_activity
			WHERE datname = current_database() AND wait_event_type = 'Lock'
			AND $1 = ANY(pg_blocking_pids(pid))`,
		func(waiting int) (bool, error) {
			if waiting > 0 {
				return true, nil
			}
			select {
			case err := <-done:
				return false, fmt.Errorf("the RPC returned (%v) before it waited", err)
			default:
				return false, nil
			}
		}, holderPID)
	if err != nil {
		t.Fatal(err)
	}

	change(tx)
	if err := tx.Commit(ctx()); err != nil {
		t.Fatal(err)
	}

	select {
	case err := <-done:
		return err
	case <-time.After(15 * time.Second):
		t.Fatal("the RPC did not finish after the lock holder committed")
		return nil
	}
}

func execTx(t *testing.T, tx pgx.Tx, sql string, args ...any) {
	t.Helper()
	if _, err := tx.Exec(ctx(), sql, args...); err != nil {
		t.Fatal(err)
	}
}

// TestMutationUsesMembershipAfterLockWait covers a caller that waits for the
// account lock while another transaction changes the caller's membership:
// the mutation must see the committed membership, not the one from before
// the wait.
func TestMutationUsesMembershipAfterLockWait(t *testing.T) {
	t.Parallel()
	demote := func(member func(f fixture) person) func(t *testing.T, f fixture) func(tx pgx.Tx) {
		return func(t *testing.T, f fixture) func(tx pgx.Tx) {
			return func(tx pgx.Tx) {
				execTx(t, tx, `UPDATE billing_account_members SET role = 'viewer' WHERE billing_account_id = $1 AND user_id = $2`, f.AccountID, member(f).ID)
			}
		}
	}
	remove := func(member func(f fixture) person) func(t *testing.T, f fixture) func(tx pgx.Tx) {
		return func(t *testing.T, f fixture) func(tx pgx.Tx) {
			return func(tx pgx.Tx) {
				execTx(t, tx, `DELETE FROM billing_account_members WHERE billing_account_id = $1 AND user_id = $2`, f.AccountID, member(f).ID)
			}
		}
	}
	// A committed TransferOwnership: the viewer becomes the owner and the
	// previous owner an admin.
	transfer := func(t *testing.T, f fixture) func(tx pgx.Tx) {
		return func(tx pgx.Tx) {
			execTx(t, tx, `UPDATE billing_account_members SET role = 'admin' WHERE billing_account_id = $1 AND user_id = $2`, f.AccountID, f.Owner.ID)
			execTx(t, tx, `UPDATE billing_account_members SET role = 'owner' WHERE billing_account_id = $1 AND user_id = $2`, f.AccountID, f.Viewer.ID)
		}
	}
	createInvitation := func(p person, f fixture) func(ctx context.Context) error {
		return func(ctx context.Context) error {
			_, err := p.Client.CreateInvitation(ctx, connect.NewRequest(&accountsv1.CreateInvitationRequest{
				BillingAccountId: f.AccountID, Email: fmt.Sprintf("late-%d@example.com", userSeq.Add(1)), Role: roleViewer,
			}))
			return err
		}
	}
	deleteAccount := func(p person, f fixture) func(ctx context.Context) error {
		return func(ctx context.Context) error {
			_, err := p.Client.DeleteBillingAccount(ctx, connect.NewRequest(&accountsv1.DeleteBillingAccountRequest{BillingAccountId: f.AccountID}))
			return err
		}
	}
	transferOwnership := func(p person, f fixture) func(ctx context.Context) error {
		return func(ctx context.Context) error {
			_, err := p.Client.TransferOwnership(ctx, connect.NewRequest(&accountsv1.TransferOwnershipRequest{BillingAccountId: f.AccountID, UserId: f.Viewer2.ID}))
			return err
		}
	}

	tests := []struct {
		name   string
		change func(t *testing.T, f fixture) func(tx pgx.Tx)
		caller func(f fixture) person
		call   func(p person, f fixture) func(ctx context.Context) error
		want   connect.Code
	}{
		{"demoted admin cannot create an invitation", demote(func(f fixture) person { return f.Admin }), func(f fixture) person { return f.Admin }, createInvitation, connect.CodePermissionDenied},
		{"removed admin cannot create an invitation", remove(func(f fixture) person { return f.Admin }), func(f fixture) person { return f.Admin }, createInvitation, connect.CodeNotFound},
		{"former owner cannot delete the account after a transfer", transfer, func(f fixture) person { return f.Owner }, deleteAccount, connect.CodePermissionDenied},
		{"former owner cannot transfer ownership after a transfer", transfer, func(f fixture) person { return f.Owner }, transferOwnership, connect.CodePermissionDenied},
		{"removed owner cannot delete the account", remove(func(f fixture) person { return f.Owner }), func(f fixture) person { return f.Owner }, deleteAccount, connect.CodeNotFound},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			env := testenv.New(t)
			f := newFixture(t, env)
			before := readBusinessState(t, env, f.AccountID)
			err := raceMembershipChange(t, env, f.AccountID, tc.change(t, f), tc.call(tc.caller(f), f))
			wantCode(t, err, tc.want)

			// The holder's membership change is the only business change; the
			// rejected RPC adds no invitation, no success audit event and no
			// deletion.
			after := readBusinessState(t, env, f.AccountID)
			if after.Roles == before.Roles {
				t.Fatalf("the holder did not change the memberships: %q", after.Roles)
			}
			if after.Invitations != before.Invitations || after.AuditEvents != before.AuditEvents || after.Deleted {
				t.Fatalf("a rejected operation changed the business state: before=%+v after=%+v", before, after)
			}
		})
	}
}

// TestMutationAfterUnrelatedLockWaitSucceeds is the control of
// TestMutationUsesMembershipAfterLockWait: a caller whose membership does not
// change while it waits for the account lock still succeeds.
func TestMutationAfterUnrelatedLockWaitSucceeds(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	f := newFixture(t, env)
	wantRole := func(userID string, want api.Role) {
		t.Helper()
		var got string
		if err := env.DB.Pool.QueryRow(ctx(), `SELECT role FROM billing_account_members
			WHERE billing_account_id = $1 AND user_id = $2`, f.AccountID, userID).Scan(&got); err != nil {
			t.Fatalf("read role for %q: %v", userID, err)
		}
		if api.Role(got) != want {
			t.Fatalf("role for %q = %q, want %q", userID, got, want)
		}
	}
	wantRole(f.Viewer2.ID, api.RoleViewer)
	wantRole(f.Admin.ID, api.RoleAdmin)
	before := readBusinessState(t, env, f.AccountID)
	err := raceMembershipChange(t, env, f.AccountID, func(tx pgx.Tx) {
		execTx(t, tx, `UPDATE billing_account_members SET role = $3 WHERE billing_account_id = $1 AND user_id = $2`, f.AccountID, f.Viewer2.ID, api.RoleAdmin)
	}, func(ctx context.Context) error {
		_, err := f.Admin.Client.CreateInvitation(ctx, connect.NewRequest(&accountsv1.CreateInvitationRequest{
			BillingAccountId: f.AccountID, Email: fmt.Sprintf("control-%d@example.com", userSeq.Add(1)), Role: roleViewer,
		}))
		return err
	})
	wantCode(t, err, 0)
	wantRole(f.Viewer2.ID, api.RoleAdmin)
	wantRole(f.Admin.ID, api.RoleAdmin)
	after := readBusinessState(t, env, f.AccountID)
	if after.Invitations != before.Invitations+1 || after.AuditEvents != before.AuditEvents+1 {
		t.Fatalf("the invitation was not recorded: before=%+v after=%+v", before, after)
	}
}

// manualDeadlineContext is a context whose deadline expires when expire runs
// instead of after a duration. It reports context.DeadlineExceeded through
// both Err and context.Cause, as an expired context.WithTimeout does, and
// reports context.Canceled when the cancel function runs first.
type manualDeadlineContext struct {
	context.Context
	cancel  context.CancelCauseFunc
	expired atomic.Bool
}

func newManualDeadlineContext(parent context.Context) *manualDeadlineContext {
	ctx, cancel := context.WithCancelCause(parent)
	return &manualDeadlineContext{Context: ctx, cancel: cancel}
}

// Err reports DeadlineExceeded once expire has run, even in the instant before
// the cancellation of the embedded context becomes visible.
func (c *manualDeadlineContext) Err() error {
	if c.expired.Load() {
		return context.DeadlineExceeded
	}
	return c.Context.Err()
}

// expire ends the context with context.DeadlineExceeded. It has no effect on a
// context that already ended.
func (c *manualDeadlineContext) expire() {
	if c.Context.Err() != nil {
		return
	}
	c.expired.Store(true)
	c.cancel(context.DeadlineExceeded)
}

// TestStartFixtureRPCCancelsStalledHandler proves that the fixture context
// reaches the HTTP handler: a handler that blocks until its request context
// ends sees the cancellation when the fixture deadline expires, and closing the
// server returns instead of waiting for the stalled handler. The test expires
// the deadline only after the handler is observed stalled, so a slow request
// start cannot expire the deadline before the handler runs.
func TestStartFixtureRPCCancelsStalledHandler(t *testing.T) {
	t.Parallel()
	entered := make(chan struct{})
	handlerCanceled := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		close(entered)
		<-r.Context().Done()
		close(handlerCanceled)
	}))
	// Close the server on every exit, including an early t.Fatal. The deferred
	// stop below runs first and cancels the request, so Close does not wait
	// for a stalled handler.
	t.Cleanup(server.Close)

	var rpcCtx *manualDeadlineContext
	done, stop := startFixtureRPCWithContext(t, t, func(parent context.Context) (context.Context, context.CancelFunc) {
		rpcCtx = newManualDeadlineContext(parent)
		return rpcCtx, func() { rpcCtx.cancel(context.Canceled) }
	}, fixtureStopTimeout, func(ctx context.Context) error {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, server.URL, nil)
		if err != nil {
			return err
		}
		resp, err := server.Client().Do(req)
		if err == nil {
			_ = resp.Body.Close()
		}
		return err
	})
	defer stop()

	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("the stalled handler was never reached")
	}
	// The handler is stalled and the deadline has not expired: the RPC has not
	// returned and the handler has not seen a cancellation.
	select {
	case err := <-done:
		t.Fatalf("the RPC returned %v before the deadline expired", err)
	case <-handlerCanceled:
		t.Fatal("the handler observed a cancellation before the deadline expired")
	default:
	}
	serverClosed := make(chan struct{})
	go func() {
		defer close(serverClosed)
		// Close blocks until every outstanding request has finished.
		server.Close()
	}()
	rpcCtx.expire()
	select {
	case err := <-done:
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("the RPC returned %v, want context.DeadlineExceeded", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the fixture deadline did not end the RPC")
	}
	select {
	case <-handlerCanceled:
	case <-time.After(5 * time.Second):
		t.Fatal("the handler did not observe the request cancellation")
	}
	select {
	case <-serverClosed:
	case <-time.After(5 * time.Second):
		t.Fatal("the server did not close after the deadline")
	}
}

// TestStartFixtureRPCStopCancelsStalledCall proves that stop, which a failing
// fixture runs on exit, cancels the context and waits for the call to return.
func TestStartFixtureRPCStopCancelsStalledCall(t *testing.T) {
	t.Parallel()
	started := make(chan struct{})
	// escape releases the call if cancellation regresses, so that the failure
	// below ends the test instead of leaking a blocked goroutine.
	escape := make(chan struct{})
	t.Cleanup(func() { close(escape) })
	var canceled atomic.Bool
	done, stop := startFixtureRPC(t, time.Hour, func(ctx context.Context) error {
		close(started)
		select {
		case <-ctx.Done():
			canceled.Store(true)
			return ctx.Err()
		case <-escape:
			return nil
		}
	})
	<-started
	stop()
	if !canceled.Load() {
		t.Fatal("stop returned before the call observed the cancellation")
	}
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("the call returned %v, want context.Canceled", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the call did not report a result after stop")
	}
}

// recordingReporter is a fixtureReporter that records failures instead of
// failing the test.
type recordingReporter struct {
	mu       sync.Mutex
	failures []string
}

func (r *recordingReporter) Helper() {}

func (r *recordingReporter) Errorf(format string, args ...any) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.failures = append(r.failures, fmt.Sprintf(format, args...))
}

func (r *recordingReporter) recorded() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.failures...)
}

// TestStartFixtureRPCStopBoundsCallThatIgnoresCancellation covers a call that
// suppresses the cancellation of its context: stop must report a fixture
// failure within its bound instead of waiting forever, and the call must
// still be releasable so that cleanup completes.
func TestStartFixtureRPCStopBoundsCallThatIgnoresCancellation(t *testing.T) {
	t.Parallel()
	const stopTimeout = 50 * time.Millisecond
	started := make(chan struct{})
	// escape releases the suppressed call once the bounded failure is seen.
	escape := make(chan struct{})
	var released sync.Once
	release := func() { released.Do(func() { close(escape) }) }
	t.Cleanup(release)
	report := &recordingReporter{}
	done, stop := startFixtureRPCWithStopTimeout(t, report, time.Hour, stopTimeout, func(context.Context) error {
		close(started)
		// The context is ignored on purpose: this call suppresses the cancel.
		<-escape
		return errors.New("released through the escape channel")
	})
	<-started

	stopReturned := make(chan struct{})
	begin := time.Now()
	go func() {
		defer close(stopReturned)
		stop()
	}()
	select {
	case <-stopReturned:
	case <-time.After(5 * time.Second):
		t.Fatal("stop did not return although its wait is bounded")
	}
	if elapsed := time.Since(begin); elapsed < stopTimeout {
		t.Fatalf("stop returned after %s, before its %s bound", elapsed, stopTimeout)
	}
	failures := report.recorded()
	if len(failures) != 1 || !strings.Contains(failures[0], "fixture RPC: the call did not return within") {
		t.Fatalf("stop reported %q, want one fixture diagnostic", failures)
	}

	// Cleanup: release the call; stop must now return without a new failure.
	release()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("the released call returned no error")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the released call did not finish")
	}
	stop()
	if got := report.recorded(); len(got) != 1 {
		t.Fatalf("stop reported %q after the call was released, want no new failure", got)
	}
}
