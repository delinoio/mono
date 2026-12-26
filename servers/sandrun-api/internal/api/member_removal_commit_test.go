// SPDX-License-Identifier: FSL-1.1-ALv2

package api_test

import (
	"context"
	"errors"
	"strconv"
	"sync/atomic"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5"

	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/servers/internal/dbfixture"
	"github.com/delinoio/mono/servers/sandrun-api/internal/api"
	"github.com/delinoio/mono/servers/sandrun-api/internal/app"
	"github.com/delinoio/mono/servers/sandrun-api/internal/testenv"
)

// Queries that RemoveMember sends to confirm an uncertain COMMIT.
const (
	removalLockSQL   = "FROM memberships WHERE membership_id = $1 FOR KEY SHARE"
	removalLookupSQL = "SELECT EXISTS (SELECT 1 FROM audit_events"
)

// removalAuditAction is the audit action that RemoveMember writes last.
const removalAuditAction = int16(sandrunv1.AuditAction_AUDIT_ACTION_MEMBER_REMOVED)

// membershipEndCalls counts the calls of the membership end hook.
type membershipEndCalls struct {
	inTx, afterCommit atomic.Int32
	// failInTx makes the InTx step fail with this error when it is set.
	failInTx atomic.Pointer[error]
}

func (c *membershipEndCalls) extension() testenv.Option {
	return testenv.WithExtension(func(r *app.Registry) error {
		r.OnMembershipEnd(api.MembershipEndHook{
			Name: "count",
			InTx: func(context.Context, pgx.Tx, api.MembershipEnd) error {
				c.inTx.Add(1)
				if err := c.failInTx.Load(); err != nil {
					return *err
				}
				return nil
			},
			AfterCommit: func(context.Context, api.MembershipEnd) { c.afterCommit.Add(1) },
		})
		return nil
	})
}

// installRemovalTrigger adds a trigger on the MEMBER_REMOVED audit event. With a
// marker it announces the transaction to the commit fault; without one it
// fails the audit insert. The function sets client_min_messages itself, because
// the notice would otherwise follow the connection's threshold and a fixture URL
// that starts at warning would hide the marker from the fault wrapper.
func installRemovalTrigger(t *testing.T, env *testenv.Env, marker string) {
	t.Helper()
	body := "RAISE NOTICE '" + marker + "'; RETURN NEW;"
	if marker == "" {
		body = "RAISE EXCEPTION 'audit insert failed'; RETURN NEW;"
	}
	for _, stmt := range []string{
		`CREATE FUNCTION announce_removal() RETURNS trigger LANGUAGE plpgsql SET client_min_messages TO notice AS $$ BEGIN ` + body + ` END $$`,
		`CREATE TRIGGER announce_removal AFTER INSERT ON audit_events FOR EACH ROW WHEN (NEW.action = ` + strconv.Itoa(int(removalAuditAction)) + `) EXECUTE FUNCTION announce_removal()`,
	} {
		if _, err := env.DB.Pool.Exec(t.Context(), stmt); err != nil {
			t.Fatal(err)
		}
	}
}

// removalFixture is an organization whose admin has an active personal API key
// and a pending invitation, so a removal has every kind of revocation to make.
type removalFixture struct {
	org        testenv.Org
	apiKeyID   string
	invitation string
	// remover is the caller of RemoveMember: the owner for a removal, the
	// subject for a leave.
	remover string
}

func newRemovalFixture(t *testing.T, env *testenv.Env, leave bool) removalFixture {
	t.Helper()
	org := env.NewOrg("alice")
	keyID, _ := env.NewAPIKey(org.ID, org.Admin)
	inv := newMembershipInvitation(t, env, org.ID, org.Admin, sandrunv1.Role_ROLE_MEMBER)
	remover := org.Owner
	if leave {
		remover = org.Admin
	}
	return removalFixture{org: org, apiKeyID: keyID, invitation: inv.GetInvitation().GetInvitationId(), remover: remover}
}

func (f removalFixture) remove(ctx context.Context, env *testenv.Env) error {
	_, err := env.User(f.remover).Member.RemoveMember(ctx, connect.NewRequest(&sandrunv1.RemoveMemberRequest{OrganizationId: f.org.ID, UserId: f.org.Admin}))
	return err
}

// removalState is the persisted state that a removal of the admin changes.
type removalState struct {
	memberships, activeKeys, pendingInvitations int
	removedEvents, keyEvents, invitationEvents  int
}

func (f removalFixture) state(t *testing.T, env *testenv.Env) removalState {
	t.Helper()
	var s removalState
	if err := env.DB.Pool.QueryRow(t.Context(), `SELECT
		(SELECT count(*) FROM memberships WHERE organization_id = $1 AND user_id = $2),
		(SELECT count(*) FROM api_keys WHERE organization_id = $1 AND user_id = $2 AND revoke_time IS NULL),
		(SELECT count(*) FROM invitations WHERE organization_id = $1 AND invitation_id = $3 AND accept_time IS NULL AND revoke_time IS NULL)`,
		f.org.ID, f.org.Admin, f.invitation).
		Scan(&s.memberships, &s.activeKeys, &s.pendingInvitations); err != nil {
		t.Fatal(err)
	}
	actions := auditActions(t, env, f.org.ID)
	s.removedEvents = countAction(actions, sandrunv1.AuditAction_AUDIT_ACTION_MEMBER_REMOVED)
	s.keyEvents = countAction(actions, sandrunv1.AuditAction_AUDIT_ACTION_API_KEY_REVOKED)
	s.invitationEvents = countAction(actions, sandrunv1.AuditAction_AUDIT_ACTION_INVITATION_REVOKED)
	return s
}

var (
	removalUntouched = removalState{memberships: 1, activeKeys: 1, pendingInvitations: 1}
	removalCommitted = removalState{removedEvents: 1, keyEvents: 1, invitationEvents: 1}
)

// TestRemoveMemberUncertainCommit loses or prevents the COMMIT of RemoveMember,
// for a removal by the owner and for leaving. A committed removal ends the
// membership, so the console would show an error for a removal that already
// happened and the sandbox clean-up callback would be skipped.
func TestRemoveMemberUncertainCommit(t *testing.T) {
	t.Parallel()
	const marker = "remove-member-commit-fault"
	for _, leave := range []bool{false, true} {
		who := "removal"
		if leave {
			who = "leave"
		}
		for _, tc := range []struct {
			name string
			// mode is the injected commit fault; CommitFaultOff injects nothing.
			mode dbfixture.CommitFaultMode
			// failAudit makes the audit insert fail inside the transaction and
			// failHook makes the membership end hook fail in the transaction.
			failAudit, failHook bool
			committed           bool
		}{
			{name: "acknowledged commit", mode: dbfixture.CommitFaultOff, committed: true},
			{name: "lost commit reply is recovered", mode: dbfixture.CommitFaultLoseReply, committed: true},
			{name: "connection lost before commit keeps the error", mode: dbfixture.CommitFaultDropBeforeCommit},
			{name: "audit insert failure keeps the error", failAudit: true},
			{name: "hook failure keeps the error", failHook: true},
		} {
			t.Run(who+"/"+tc.name, func(t *testing.T) {
				t.Parallel()
				fault := dbfixture.NewCommitFault(marker)
				var calls membershipEndCalls
				env := testenv.New(t, testenv.WithCommitFault(t, fault), calls.extension())
				if tc.failAudit {
					installRemovalTrigger(t, env, "")
				} else {
					installRemovalTrigger(t, env, marker)
				}
				f := newRemovalFixture(t, env, leave)
				if tc.failHook {
					err := errors.New("hook failed")
					calls.failInTx.Store(&err)
				}
				fault.Arm(tc.mode)
				err := f.remove(t.Context(), env)
				wantFired := 0
				if tc.mode != dbfixture.CommitFaultOff {
					wantFired = 1
				}
				if fault.Fired() != wantFired {
					t.Fatalf("faults fired = %d, want %d", fault.Fired(), wantFired)
				}
				wantState, wantAfterCommit := removalUntouched, int32(0)
				if tc.committed {
					if err != nil {
						t.Fatalf("RemoveMember: %v", err)
					}
					wantState, wantAfterCommit = removalCommitted, 1
				} else {
					wantCode(t, "remove without commit", err, connect.CodeInternal)
				}
				if got := f.state(t, env); got != wantState {
					t.Fatalf("state = %+v, want %+v", got, wantState)
				}
				if got := calls.afterCommit.Load(); got != wantAfterCommit {
					t.Fatalf("membership end callbacks = %d, want %d", got, wantAfterCommit)
				}
				if tc.committed && calls.inTx.Load() != 1 {
					t.Fatalf("membership end in-transaction calls = %d, want 1 (recovery performs no writes)", calls.inTx.Load())
				}
			})
		}
	}
}

// TestRemoveMemberRejoinBeforeLookup loses the COMMIT reply of a removal and
// lets the user rejoin under a new membership ID before the lookup. The new
// membership says nothing about this attempt, but its own event still does, so
// the removal succeeds and the new membership stays.
func TestRemoveMemberRejoinBeforeLookup(t *testing.T) {
	t.Parallel()
	const marker = "remove-member-rejoin"
	fault := dbfixture.NewCommitFault(marker)
	var env *testenv.Env
	var org testenv.Org
	var rejoined atomic.Bool
	var calls membershipEndCalls
	hook := transferQueryHook{match: removalLockSQL, fn: func(ctx context.Context, _ *pgx.Conn) {
		if fault.Fired() != 1 || !rejoined.CompareAndSwap(false, true) {
			return
		}
		env.JoinContext(ctx, org.ID, org.Owner, org.Admin, sandrunv1.Role_ROLE_ADMIN)
	}}
	env = testenv.New(t, testenv.WithCommitFault(t, fault), testenv.WithQueryTracer(t, hook), calls.extension())
	installRemovalTrigger(t, env, marker)
	org = env.NewOrg("alice")
	var oldID string
	if err := env.DB.Pool.QueryRow(t.Context(), "SELECT membership_id::text FROM memberships WHERE organization_id = $1 AND user_id = $2", org.ID, org.Admin).Scan(&oldID); err != nil {
		t.Fatal(err)
	}
	fault.Arm(dbfixture.CommitFaultLoseReply)
	_, err := env.User(org.Owner).Member.RemoveMember(t.Context(), connect.NewRequest(&sandrunv1.RemoveMemberRequest{OrganizationId: org.ID, UserId: org.Admin}))
	if fault.Fired() != 1 || !rejoined.Load() {
		t.Fatalf("faults fired = %d, rejoined = %v, want 1 and true", fault.Fired(), rejoined.Load())
	}
	if err != nil {
		t.Fatalf("RemoveMember after a lost reply and a rejoin: %v", err)
	}
	var newID string
	if err := env.DB.Pool.QueryRow(t.Context(), "SELECT membership_id::text FROM memberships WHERE organization_id = $1 AND user_id = $2", org.ID, org.Admin).Scan(&newID); err != nil || newID == oldID {
		t.Fatalf("membership after the rejoin = %q (%v), want a new one besides %q", newID, err, oldID)
	}
	if got := calls.afterCommit.Load(); got != 1 {
		t.Fatalf("membership end callbacks = %d, want 1", got)
	}
}

// TestRemoveMemberOtherAttemptCannotConfirm rolls this attempt back and then,
// before the lookup takes its lock, ends the old membership with another
// attempt, whose event names the same
// membership and organization. Only this attempt's own event can establish
// success, so the original error stays and no callback runs.
func TestRemoveMemberOtherAttemptCannotConfirm(t *testing.T) {
	t.Parallel()
	const marker = "remove-member-other-attempt"
	fault := dbfixture.NewCommitFault(marker)
	var env *testenv.Env
	var org testenv.Org
	var hooked atomic.Bool
	var calls membershipEndCalls
	hook := transferQueryHook{match: removalLockSQL, fn: func(ctx context.Context, _ *pgx.Conn) {
		if !hooked.CompareAndSwap(false, true) {
			return
		}
		if _, err := env.DB.Pool.Exec(ctx, `WITH gone AS (DELETE FROM memberships WHERE organization_id = $1 AND user_id = $2 RETURNING membership_id)
			INSERT INTO audit_events (audit_event_id, organization_id, action, actor_user_id, target_kind, target_id, subject_user_id, rpc_id, create_time)
			SELECT gen_random_uuid(), $1, $3, $4, $5, membership_id::text, $2, '', now() FROM gone`,
			org.ID, org.Admin, removalAuditAction, org.Owner, int16(sandrunv1.AuditTargetKind_AUDIT_TARGET_KIND_MEMBERSHIP)); err != nil {
			t.Errorf("simulate another removal: %v", err)
		}
	}}
	env = testenv.New(t, testenv.WithCommitFault(t, fault), testenv.WithQueryTracer(t, hook), calls.extension())
	installRemovalTrigger(t, env, marker)
	org = env.NewOrg("alice")
	fault.Arm(dbfixture.CommitFaultDropBeforeCommit)
	_, err := env.User(org.Owner).Member.RemoveMember(t.Context(), connect.NewRequest(&sandrunv1.RemoveMemberRequest{OrganizationId: org.ID, UserId: org.Admin}))
	if fault.Fired() != 1 || !hooked.Load() {
		t.Fatalf("faults fired = %d, lookup ran = %v, want 1 and true", fault.Fired(), hooked.Load())
	}
	wantCode(t, "removal whose event is missing", err, connect.CodeInternal)
	if got := calls.afterCommit.Load(); got != 0 {
		t.Fatalf("membership end callbacks = %d, want 0", got)
	}
	if got := countAction(auditActions(t, env, org.ID), sandrunv1.AuditAction_AUDIT_ACTION_MEMBER_REMOVED); got != 1 {
		t.Fatalf("member removal events = %d, want only the event of the other attempt", got)
	}
}

// TestRemoveMemberLookupFailureKeepsError loses the COMMIT reply after
// PostgreSQL committed and breaks the connection of the recovery lookup. The
// outcome is unknown, so the original error stays and no callback runs.
func TestRemoveMemberLookupFailureKeepsError(t *testing.T) {
	t.Parallel()
	const marker = "remove-member-lookup-failure"
	fault := dbfixture.NewCommitFault(marker)
	var broke atomic.Bool
	var calls membershipEndCalls
	hook := transferQueryHook{match: removalLookupSQL, fn: func(ctx context.Context, conn *pgx.Conn) {
		broke.Store(true)
		_ = conn.PgConn().Close(ctx)
	}}
	env := testenv.New(t, testenv.WithCommitFault(t, fault), testenv.WithQueryTracer(t, hook), calls.extension())
	installRemovalTrigger(t, env, marker)
	f := newRemovalFixture(t, env, false)
	fault.Arm(dbfixture.CommitFaultLoseReply)
	err := f.remove(t.Context(), env)
	if fault.Fired() != 1 || !broke.Load() {
		t.Fatalf("faults fired = %d, lookup broken = %v, want 1 and true", fault.Fired(), broke.Load())
	}
	wantCode(t, "removal with a failed lookup", err, connect.CodeInternal)
	if got := calls.afterCommit.Load(); got != 0 {
		t.Fatalf("membership end callbacks = %d, want 0", got)
	}
	if got := f.state(t, env); got != removalCommitted {
		t.Fatalf("state = %+v, want the committed removal %+v", got, removalCommitted)
	}
}

// TestRemoveMemberRecoveryWaitsForInFlightCommit drops the connection right
// after it sends COMMIT while a deferred trigger keeps that COMMIT in progress.
// The lookup must wait for the deletion of the membership row to finish before
// it reads the audit event, and then confirm the attempt.
func TestRemoveMemberRecoveryWaitsForInFlightCommit(t *testing.T) {
	t.Parallel()
	const marker = "remove-member-in-flight"
	const lockKey = 4403
	fault := dbfixture.NewCommitFault(marker)
	var env *testenv.Env
	var release func()
	var waiting atomic.Bool
	// releaseDone closes when the delayed release has finished with the
	// holder connection, so the test does not return that connection to the
	// pool while the release still uses it.
	releaseDone := make(chan struct{})
	var calls membershipEndCalls
	hook := transferQueryHook{match: removalLockSQL, fn: func(context.Context, *pgx.Conn) {
		if fault.Fired() != 1 || !waiting.CompareAndSwap(false, true) {
			return
		}
		// The lookup takes the lock after this statement starts. Let the held
		// COMMIT finish while the lookup waits for it.
		go func() {
			defer close(releaseDone)
			time.Sleep(300 * time.Millisecond)
			release()
		}()
	}}
	env = testenv.New(t, testenv.WithCommitFault(t, fault), testenv.WithQueryTracer(t, hook), calls.extension())
	ctx := t.Context()
	installRemovalTrigger(t, env, marker)
	for _, stmt := range []string{
		`CREATE FUNCTION wait_for_removal_commit() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN PERFORM pg_advisory_lock(4403); PERFORM pg_advisory_unlock(4403); RETURN NULL; END $$`,
		`CREATE CONSTRAINT TRIGGER wait_for_removal_commit AFTER DELETE ON memberships DEFERRABLE INITIALLY DEFERRED FOR EACH ROW EXECUTE FUNCTION wait_for_removal_commit()`,
	} {
		if _, err := env.DB.Pool.Exec(ctx, stmt); err != nil {
			t.Fatal(err)
		}
	}
	f := newRemovalFixture(t, env, false)
	holder, err := env.DB.Pool.Acquire(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer holder.Release()
	if _, err := holder.Exec(ctx, "SELECT pg_advisory_lock($1)", lockKey); err != nil {
		t.Fatal(err)
	}
	var released atomic.Bool
	release = func() {
		if released.Swap(true) {
			return
		}
		if _, err := holder.Exec(context.WithoutCancel(ctx), "SELECT pg_advisory_unlock($1)", lockKey); err != nil {
			t.Errorf("release the COMMIT hold: %v", err)
		}
	}
	defer func() {
		release()
		if waiting.Load() {
			<-releaseDone
		}
	}()

	fault.Arm(dbfixture.CommitFaultDropAfterSend)
	err = f.remove(ctx, env)
	if fault.Fired() != 1 || !waiting.Load() {
		t.Fatalf("faults fired = %d, lookup started = %v, want 1 and true", fault.Fired(), waiting.Load())
	}
	if err != nil {
		t.Fatalf("RemoveMember with an in-flight COMMIT: %v", err)
	}
	if got := calls.afterCommit.Load(); got != 1 {
		t.Fatalf("membership end callbacks = %d, want 1", got)
	}
	if got := f.state(t, env); got != removalCommitted {
		t.Fatalf("state = %+v, want %+v", got, removalCommitted)
	}
}

// TestRemoveMemberRetriesMembershipEnd keeps three attempts when the
// membership end hook asks for a retry and returns unavailable afterwards,
// without ending the membership.
func TestRemoveMemberRetriesMembershipEnd(t *testing.T) {
	t.Parallel()
	var calls membershipEndCalls
	env := testenv.New(t, calls.extension())
	f := newRemovalFixture(t, env, false)
	retry := api.ErrRetryMembershipEnd
	calls.failInTx.Store(&retry)
	err := f.remove(t.Context(), env)
	wantCode(t, "retry exhaustion", err, connect.CodeUnavailable)
	if got := calls.inTx.Load(); got != 3 {
		t.Fatalf("attempts = %d, want 3", got)
	}
	if got := calls.afterCommit.Load(); got != 0 {
		t.Fatalf("membership end callbacks = %d, want 0", got)
	}
	if got := f.state(t, env); got != removalUntouched {
		t.Fatalf("state = %+v, want %+v", got, removalUntouched)
	}
}
