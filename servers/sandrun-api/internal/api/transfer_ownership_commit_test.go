// SPDX-License-Identifier: FSL-1.1-ALv2

package api_test

import (
	"context"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5"

	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/servers/internal/dbfixture"
	"github.com/delinoio/mono/servers/sandrun-api/internal/testenv"
)

// transferQueryHook calls fn before a query that contains match reaches
// PostgreSQL, in the goroutine of the request that sends it.
type transferQueryHook struct {
	match string
	fn    func(ctx context.Context, conn *pgx.Conn)
}

func (h transferQueryHook) TraceQueryStart(ctx context.Context, conn *pgx.Conn, data pgx.TraceQueryStartData) context.Context {
	if strings.Contains(data.SQL, h.match) {
		h.fn(ctx, conn)
	}
	return ctx
}

func (transferQueryHook) TraceQueryEnd(context.Context, *pgx.Conn, pgx.TraceQueryEndData) {}

// Queries that the ownership transfer recovery sends after an uncertain COMMIT.
const (
	transferLockSQL   = "FROM organizations WHERE organization_id = $1 FOR KEY SHARE"
	transferLookupSQL = "SELECT EXISTS (SELECT 1 FROM audit_events"
)

// transferAuditAction is the audit action that the ownership transfer writes.
const transferAuditAction = int16(sandrunv1.AuditAction_AUDIT_ACTION_OWNERSHIP_TRANSFERRED)

// installTransferTrigger adds a trigger on the transfer audit event. With a
// marker it announces the transaction to the commit fault; without one it
// fails the audit insert.
func installTransferTrigger(t *testing.T, env *testenv.Env, marker string) {
	t.Helper()
	body := "RAISE NOTICE '" + marker + "'; RETURN NEW;"
	if marker == "" {
		body = "RAISE EXCEPTION 'audit insert failed'; RETURN NEW;"
	}
	for _, stmt := range []string{
		`CREATE FUNCTION announce_transfer() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN ` + body + ` END $$`,
		`CREATE TRIGGER announce_transfer AFTER INSERT ON audit_events FOR EACH ROW WHEN (NEW.action = ` + strconv.Itoa(int(transferAuditAction)) + `) EXECUTE FUNCTION announce_transfer()`,
	} {
		if _, err := env.DB.Pool.Exec(t.Context(), stmt); err != nil {
			t.Fatal(err)
		}
	}
}

// transferState returns the role of each user and the number of transfer audit
// events of the organization.
func transferState(t *testing.T, env *testenv.Env, orgID string, users ...string) (map[string]sandrunv1.Role, int) {
	t.Helper()
	roles := map[string]sandrunv1.Role{}
	for _, u := range users {
		var role int16
		if err := env.DB.Pool.QueryRow(t.Context(), "SELECT role FROM memberships WHERE organization_id = $1 AND user_id = $2", orgID, u).Scan(&role); err != nil {
			t.Fatal(err)
		}
		roles[u] = sandrunv1.Role(role)
	}
	var events int
	if err := env.DB.Pool.QueryRow(t.Context(), "SELECT count(*) FROM audit_events WHERE organization_id = $1 AND action = $2", orgID, transferAuditAction).Scan(&events); err != nil {
		t.Fatal(err)
	}
	return roles, events
}

func transferOwnership(ctx context.Context, env *testenv.Env, from, orgID, to string) error {
	_, err := env.User(from).Organization.TransferOwnership(ctx, connect.NewRequest(&sandrunv1.TransferOwnershipRequest{OrganizationId: orgID, UserId: to}))
	return err
}

// TestTransferOwnershipUncertainCommit loses or prevents the COMMIT of
// TransferOwnership. The old owner is an admin after a committed transfer, so
// an error for a committed transfer would turn a retry into permission_denied.
func TestTransferOwnershipUncertainCommit(t *testing.T) {
	t.Parallel()
	const marker = "transfer-ownership-commit-fault"
	for _, tc := range []struct {
		name string
		// mode is the injected commit fault; CommitFaultOff injects nothing.
		mode dbfixture.CommitFaultMode
		// failAudit makes the audit insert fail inside the transaction.
		failAudit bool
		committed bool
	}{
		{name: "acknowledged commit", mode: dbfixture.CommitFaultOff, committed: true},
		{name: "lost commit reply is recovered", mode: dbfixture.CommitFaultLoseReply, committed: true},
		{name: "connection lost before commit keeps the error", mode: dbfixture.CommitFaultDropBeforeCommit},
		{name: "audit insert failure keeps the error", failAudit: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			fault := dbfixture.NewCommitFault(marker)
			env := testenv.New(t, testenv.WithCommitFault(t, fault))
			ctx := t.Context()
			if tc.failAudit {
				installTransferTrigger(t, env, "")
			} else {
				installTransferTrigger(t, env, marker)
			}
			org := env.NewOrg("alice")
			fault.Arm(tc.mode)
			err := transferOwnership(ctx, env, org.Owner, org.ID, org.Admin)
			wantFired := 0
			if tc.mode != dbfixture.CommitFaultOff {
				wantFired = 1
			}
			if fault.Fired() != wantFired {
				t.Fatalf("faults fired = %d, want %d", fault.Fired(), wantFired)
			}
			roles, events := transferState(t, env, org.ID, org.Owner, org.Admin)
			wantOwner, wantNewOwner, wantEvents := sandrunv1.Role_ROLE_OWNER, sandrunv1.Role_ROLE_ADMIN, 0
			if tc.committed {
				if err != nil {
					t.Fatalf("TransferOwnership: %v", err)
				}
				wantOwner, wantNewOwner, wantEvents = sandrunv1.Role_ROLE_ADMIN, sandrunv1.Role_ROLE_OWNER, 1
			} else {
				wantCode(t, "transfer without commit", err, connect.CodeInternal)
			}
			if roles[org.Owner] != wantOwner || roles[org.Admin] != wantNewOwner || events != wantEvents {
				t.Fatalf("roles = %v, transfer events = %d, want %s/%s and %d", roles, events, wantOwner, wantNewOwner, wantEvents)
			}
			var owners int
			if err := env.DB.Pool.QueryRow(ctx, "SELECT count(*) FROM memberships WHERE organization_id = $1 AND role = $2", org.ID, int16(sandrunv1.Role_ROLE_OWNER)).Scan(&owners); err != nil || owners != 1 {
				t.Fatalf("owners = %d (%v), want 1", owners, err)
			}
		})
	}
}

// TestTransferOwnershipOtherAttemptCannotConfirm rolls this attempt back
// and then makes the roles and a transfer audit event of another attempt look
// like a committed transfer before the lookup runs. Neither the roles nor the
// other attempt's event can establish success.
func TestTransferOwnershipOtherAttemptCannotConfirm(t *testing.T) {
	t.Parallel()
	const marker = "transfer-ownership-other-attempt"
	fault := dbfixture.NewCommitFault(marker)
	var env *testenv.Env
	var org testenv.Org
	var hooked atomic.Bool
	hook := transferQueryHook{match: transferLookupSQL, fn: func(ctx context.Context, _ *pgx.Conn) {
		if !hooked.CompareAndSwap(false, true) {
			return
		}
		// Demote the old owner before the new owner is promoted: the partial
		// unique index memberships_one_owner_idx allows one owner per
		// organization and PostgreSQL checks it per statement. A map would
		// iterate in random order and sometimes promote first.
		for _, change := range []struct {
			user string
			role sandrunv1.Role
		}{
			{org.Owner, sandrunv1.Role_ROLE_ADMIN},
			{org.Admin, sandrunv1.Role_ROLE_OWNER},
		} {
			if _, err := env.DB.Pool.Exec(ctx, "UPDATE memberships SET role = $3 WHERE organization_id = $1 AND user_id = $2", org.ID, change.user, int16(change.role)); err != nil {
				t.Errorf("simulate another transfer: %v", err)
			}
		}
		if _, err := env.DB.Pool.Exec(ctx, `INSERT INTO audit_events (audit_event_id, organization_id, action, actor_user_id, target_kind, target_id, subject_user_id, rpc_id, create_time)
			VALUES (gen_random_uuid(), $1, $2, $3, $4, '', $5, '', now())`,
			org.ID, transferAuditAction, org.Owner, int16(sandrunv1.AuditTargetKind_AUDIT_TARGET_KIND_MEMBERSHIP), org.Admin); err != nil {
			t.Errorf("write the audit event of another attempt: %v", err)
		}
	}}
	env = testenv.New(t, testenv.WithCommitFault(t, fault), testenv.WithQueryTracer(t, hook))
	installTransferTrigger(t, env, marker)
	org = env.NewOrg("alice")
	fault.Arm(dbfixture.CommitFaultDropBeforeCommit)
	err := transferOwnership(t.Context(), env, org.Owner, org.ID, org.Admin)
	if fault.Fired() != 1 || !hooked.Load() {
		t.Fatalf("faults fired = %d, lookup ran = %v, want 1 and true", fault.Fired(), hooked.Load())
	}
	wantCode(t, "transfer whose event is missing", err, connect.CodeInternal)
	if _, events := transferState(t, env, org.ID, org.Owner); events != 1 {
		t.Fatalf("transfer events = %d, want only the event of the other attempt", events)
	}
}

// TestTransferOwnershipLookupFailureKeepsError loses the COMMIT reply after
// PostgreSQL committed and breaks the connection of the recovery lookup. The
// outcome is unknown, so the original error stays.
func TestTransferOwnershipLookupFailureKeepsError(t *testing.T) {
	t.Parallel()
	const marker = "transfer-ownership-lookup-failure"
	fault := dbfixture.NewCommitFault(marker)
	var broke atomic.Bool
	hook := transferQueryHook{match: transferLookupSQL, fn: func(ctx context.Context, conn *pgx.Conn) {
		broke.Store(true)
		_ = conn.PgConn().Close(ctx)
	}}
	env := testenv.New(t, testenv.WithCommitFault(t, fault), testenv.WithQueryTracer(t, hook))
	installTransferTrigger(t, env, marker)
	org := env.NewOrg("alice")
	fault.Arm(dbfixture.CommitFaultLoseReply)
	err := transferOwnership(t.Context(), env, org.Owner, org.ID, org.Admin)
	if fault.Fired() != 1 || !broke.Load() {
		t.Fatalf("faults fired = %d, lookup broken = %v, want 1 and true", fault.Fired(), broke.Load())
	}
	wantCode(t, "transfer with a failed lookup", err, connect.CodeInternal)
	roles, events := transferState(t, env, org.ID, org.Owner, org.Admin)
	if roles[org.Admin] != sandrunv1.Role_ROLE_OWNER || events != 1 {
		t.Fatalf("roles = %v, transfer events = %d, want the committed transfer", roles, events)
	}
}

// TestTransferOwnershipSecondTransferBeforeLookup commits a transfer, loses its
// reply and lets the new owner transfer ownership back before the first attempt
// looks up its audit event. The roles look like those before the first attempt,
// but its own event exists, so it still succeeds.
func TestTransferOwnershipSecondTransferBeforeLookup(t *testing.T) {
	t.Parallel()
	const marker = "transfer-ownership-second-transfer"
	fault := dbfixture.NewCommitFault(marker)
	var env *testenv.Env
	var org testenv.Org
	var secondErr error
	var second atomic.Bool
	hook := transferQueryHook{match: transferLockSQL, fn: func(ctx context.Context, _ *pgx.Conn) {
		// The first KEY SHARE lock after the lost reply belongs to the lookup.
		// Run the second transfer before it takes the lock.
		if fault.Fired() != 1 || !second.CompareAndSwap(false, true) {
			return
		}
		secondErr = transferOwnership(ctx, env, org.Admin, org.ID, org.Owner)
	}}
	env = testenv.New(t, testenv.WithCommitFault(t, fault), testenv.WithQueryTracer(t, hook))
	installTransferTrigger(t, env, marker)
	org = env.NewOrg("alice")
	fault.Arm(dbfixture.CommitFaultLoseReply)
	err := transferOwnership(t.Context(), env, org.Owner, org.ID, org.Admin)
	if fault.Fired() != 1 || !second.Load() {
		t.Fatalf("faults fired = %d, second transfer ran = %v, want 1 and true", fault.Fired(), second.Load())
	}
	if secondErr != nil {
		t.Fatalf("second transfer: %v", secondErr)
	}
	if err != nil {
		t.Fatalf("first transfer after a lost COMMIT reply and a second transfer: %v", err)
	}
	roles, events := transferState(t, env, org.ID, org.Owner, org.Admin)
	if roles[org.Owner] != sandrunv1.Role_ROLE_OWNER || roles[org.Admin] != sandrunv1.Role_ROLE_ADMIN || events != 2 {
		t.Fatalf("roles = %v, transfer events = %d, want the original owner back and 2 events", roles, events)
	}
}
