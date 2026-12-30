// SPDX-License-Identifier: FSL-1.1-ALv2

package api_test

import (
	"context"
	"fmt"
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
	rpcCtx, cancel := context.WithTimeout(t.Context(), timeout)
	result := make(chan error, 1)
	finished := make(chan struct{})
	go func() {
		defer close(finished)
		result <- call(rpcCtx)
	}()
	return result, func() {
		t.Helper()
		cancel()
		timer := time.NewTimer(fixtureStopTimeout)
		defer timer.Stop()
		select {
		case <-finished:
		case <-timer.C:
			t.Errorf("fixture RPC: the call did not return within %s after stop canceled its context; the call must pass its context to the RPC", fixtureStopTimeout)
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

func TestOrganizationOwnershipTransferChecksDeletionAfterLockWait(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	const targetUser = "target"
	const memberID = "01900000-0000-7000-8000-000000000003"
	owner := env.Organizations("owner")
	created, err := owner.CreateOrganization(t.Context(), connect.NewRequest(&accountsv1.CreateOrganizationRequest{Slug: "studio", Name: "Studio"}))
	wantCode(t, err, 0)
	teamID := created.Msg.Organization.OrganizationId
	_, err = env.DB.Pool.Exec(t.Context(), `INSERT INTO organization_members (membership_id, organization_id, user_id, role)
		VALUES ($1, $2, $3, $4)`, memberID, teamID, targetUser, accountsv1.OrganizationRole_ORGANIZATION_ROLE_MEMBER)
	wantCode(t, err, 0)

	err = raceLockWait(t, env, "organization row", func(tx pgx.Tx) {
		execTx(t, tx, `SELECT 1 FROM organizations WHERE organization_id = $1 FOR UPDATE`, teamID)
	}, func(tx pgx.Tx) {
		execTx(t, tx, `INSERT INTO account_deletions (user_id, request_time) VALUES ($1, $2)`, targetUser, env.Clock.Now())
	}, func(ctx context.Context) error {
		_, err := owner.TransferOrganizationOwnership(ctx, connect.NewRequest(&accountsv1.TransferOrganizationOwnershipRequest{
			OrganizationId: teamID, MembershipId: memberID,
		}))
		return err
	})
	wantCode(t, err, connect.CodeFailedPrecondition)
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
