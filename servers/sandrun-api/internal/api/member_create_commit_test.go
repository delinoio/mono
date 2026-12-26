// SPDX-License-Identifier: FSL-1.1-ALv2

package api_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"

	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/servers/internal/dbfixture"
	"github.com/delinoio/mono/servers/sandrun-api/internal/auth"
	"github.com/delinoio/mono/servers/sandrun-api/internal/testenv"
)

// announceInvitationTrigger makes the CreateInvitation transaction visible to
// the commit fault, which selects it by this notice. The function sets
// client_min_messages itself, because the notice would otherwise follow the
// connection's threshold and hide the marker from the fault wrapper.
func announceInvitationTrigger(t *testing.T, env *testenv.Env, marker string) {
	t.Helper()
	for _, stmt := range []string{
		`CREATE FUNCTION announce_invitation() RETURNS trigger LANGUAGE plpgsql SET client_min_messages TO notice AS $$ BEGIN RAISE NOTICE '` + marker + `'; RETURN NEW; END $$`,
		`CREATE TRIGGER announce_invitation AFTER INSERT ON invitations FOR EACH ROW EXECUTE FUNCTION announce_invitation()`,
	} {
		if _, err := env.DB.Pool.Exec(t.Context(), stmt); err != nil {
			t.Fatal(err)
		}
	}
}

func createInvitationRequest(orgID string) *connect.Request[sandrunv1.CreateInvitationRequest] {
	return connect.NewRequest(&sandrunv1.CreateInvitationRequest{OrganizationId: orgID, Role: sandrunv1.Role_ROLE_MEMBER})
}

// invitationCreations counts the invitations of an organization, and the
// INVITATION_CREATED audit events that belong to the organization.
func invitationCreations(t *testing.T, ctx context.Context, env *testenv.Env, orgID string) (invitations, audits int) {
	t.Helper()
	if err := env.DB.Pool.QueryRow(ctx, "SELECT count(*) FROM invitations WHERE organization_id = $1", orgID).Scan(&invitations); err != nil {
		t.Fatal(err)
	}
	for _, a := range auditActions(t, env, orgID) {
		if a == sandrunv1.AuditAction_AUDIT_ACTION_INVITATION_CREATED {
			audits++
		}
	}
	return invitations, audits
}

// TestCreateInvitationUncertainCommit loses or prevents the COMMIT of
// CreateInvitation and checks that the response matches what PostgreSQL
// stored: the one-time secret reaches the caller only for a committed
// invitation, and a retry cannot leave a second invitation behind.
func TestCreateInvitationUncertainCommit(t *testing.T) {
	t.Parallel()
	const marker = "create-invitation-commit-fault"
	for _, tc := range []struct {
		name      string
		mode      dbfixture.CommitFaultMode
		wantStore int
	}{
		{name: "lost commit reply returns the committed invitation and secret", mode: dbfixture.CommitFaultLoseReply, wantStore: 1},
		{name: "connection lost before commit is retryable", mode: dbfixture.CommitFaultDropBeforeCommit},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			fault := dbfixture.NewCommitFault(marker)
			env := testenv.New(t, testenv.WithCommitFault(t, fault))
			ctx := t.Context()
			org := env.NewOrg("alice")
			baseInvitations, baseAudits := invitationCreations(t, ctx, env, org.ID)
			announceInvitationTrigger(t, env, marker)
			owner := env.User(org.Owner)
			fault.Arm(tc.mode)
			resp, err := owner.Member.CreateInvitation(ctx, createInvitationRequest(org.ID))
			if fault.Fired() != 1 {
				t.Fatalf("faults fired = %d, want 1", fault.Fired())
			}
			invitations, audits := invitationCreations(t, ctx, env, org.ID)
			if invitations != baseInvitations+tc.wantStore || audits != baseAudits+tc.wantStore {
				t.Fatalf("invitations = %d, audits = %d, want +%d over %d and %d", invitations, audits, tc.wantStore, baseInvitations, baseAudits)
			}
			if tc.wantStore == 0 {
				wantCode(t, "create invitation without commit", err, connect.CodeUnavailable)
				// The retry creates exactly one invitation.
				if _, err := owner.Member.CreateInvitation(ctx, createInvitationRequest(org.ID)); err != nil {
					t.Fatalf("retry: %v", err)
				}
				invitations, audits = invitationCreations(t, ctx, env, org.ID)
				if invitations != baseInvitations+1 || audits != baseAudits+1 {
					t.Fatalf("after retry invitations = %d, audits = %d, want +1 over %d and %d", invitations, audits, baseInvitations, baseAudits)
				}
				return
			}
			if err != nil {
				t.Fatalf("CreateInvitation after lost COMMIT reply: %v", err)
			}
			secret := resp.Msg.GetInvitationSecret()
			inv := resp.Msg.GetInvitation()
			if !auth.WellFormed(auth.SecretInvitation, secret) {
				t.Fatalf("secret %q is not a well-formed invitation secret", secret)
			}
			// The returned secret belongs to the single committed invitation.
			var storedID string
			if err := env.DB.Pool.QueryRow(ctx, "SELECT invitation_id::text FROM invitations WHERE secret_sha256 = $1", auth.HashSecret(secret)).Scan(&storedID); err != nil {
				t.Fatalf("no stored invitation has the hash of the returned secret: %v", err)
			}
			if inv.GetInvitationId() != storedID {
				t.Fatalf("response invitation %q does not match the stored invitation %q of the secret hash", inv.GetInvitationId(), storedID)
			}
			if inv.GetState() != sandrunv1.InvitationState_INVITATION_STATE_PENDING || inv.GetRole() != sandrunv1.Role_ROLE_MEMBER || inv.GetCreatedByUserId() != org.Owner {
				t.Fatalf("response invitation = %v, want a pending member invitation of %s", inv, org.Owner)
			}
			// The secret is usable, and neither lists nor logs expose it.
			listed, err := owner.Member.ListInvitations(ctx, connect.NewRequest(&sandrunv1.ListInvitationsRequest{OrganizationId: org.ID}))
			if err != nil {
				t.Fatal(err)
			}
			if strings.Contains(listed.Msg.String(), secret) {
				t.Fatalf("ListInvitations exposes the invitation secret")
			}
			if logs := env.Logs.String(); strings.Contains(logs, secret) || !strings.Contains(logs, `"msg":"invitation_create_commit_recovered"`) {
				t.Fatalf("logs must record the recovery and exclude the secret:\n%s", logs)
			}
			if _, err := env.User("newcomer").Member.AcceptInvitation(ctx, connect.NewRequest(&sandrunv1.AcceptInvitationRequest{InvitationSecret: secret})); err != nil {
				t.Fatalf("accept the recovered invitation: %v", err)
			}
		})
	}
}

// TestCreateInvitationRejectedCommitLeavesNothing makes PostgreSQL reject the
// COMMIT with a deferred trigger. The caller gets the error and no secret, and
// no invitation or creation audit event remains.
func TestCreateInvitationRejectedCommitLeavesNothing(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	ctx := t.Context()
	org := env.NewOrg("alice")
	baseInvitations, baseAudits := invitationCreations(t, ctx, env, org.ID)
	for _, stmt := range []string{
		`CREATE FUNCTION reject_invitation_commit() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RAISE EXCEPTION 'reject the commit' USING ERRCODE = '23505'; END $$`,
		`CREATE CONSTRAINT TRIGGER reject_invitation_commit AFTER INSERT ON invitations DEFERRABLE INITIALLY DEFERRED FOR EACH ROW EXECUTE FUNCTION reject_invitation_commit()`,
	} {
		if _, err := env.DB.Pool.Exec(ctx, stmt); err != nil {
			t.Fatal(err)
		}
	}
	resp, err := env.User(org.Owner).Member.CreateInvitation(ctx, createInvitationRequest(org.ID))
	if err == nil {
		t.Fatalf("CreateInvitation with a rejected COMMIT returned %v, want an error", resp.Msg.GetInvitation())
	}
	wantCode(t, "create invitation with a rejected commit", err, connect.CodeInternal)
	if resp != nil {
		t.Fatalf("response with a rejected COMMIT = %v, want none", resp)
	}
	if invitations, audits := invitationCreations(t, ctx, env, org.ID); invitations != baseInvitations || audits != baseAudits {
		t.Fatalf("invitations = %d, audits = %d, want %d and %d", invitations, audits, baseInvitations, baseAudits)
	}
}

// TestCreateInvitationUnsettledCommitHidesSecret keeps the COMMIT in progress
// after the client lost the connection, so PostgreSQL reports no final status
// within the settlement timeout. The create must not return the unconfirmed
// secret and must not tell the client to retry, because the transaction still
// commits later and a retry would create a second invitation.
func TestCreateInvitationUnsettledCommitHidesSecret(t *testing.T) {
	t.Parallel()
	const marker = "create-invitation-unsettled-commit"
	const lockKey = 4403
	fault := dbfixture.NewCommitFault(marker)
	env := testenv.New(t, testenv.WithCommitFault(t, fault))
	ctx := t.Context()
	org := env.NewOrg("alice")
	baseInvitations, baseAudits := invitationCreations(t, ctx, env, org.ID)
	announceInvitationTrigger(t, env, marker)
	// A deferred trigger holds the COMMIT until the test releases the advisory
	// lock that it holds on its own connection.
	for _, stmt := range []string{
		`CREATE FUNCTION wait_for_invitation_commit() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN PERFORM pg_advisory_lock(4403); PERFORM pg_advisory_unlock(4403); RETURN NULL; END $$`,
		`CREATE CONSTRAINT TRIGGER wait_for_invitation_commit AFTER INSERT ON invitations DEFERRABLE INITIALLY DEFERRED FOR EACH ROW EXECUTE FUNCTION wait_for_invitation_commit()`,
	} {
		if _, err := env.DB.Pool.Exec(ctx, stmt); err != nil {
			t.Fatal(err)
		}
	}
	holder, err := env.DB.Pool.Acquire(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer holder.Release()
	if _, err := holder.Exec(ctx, "SELECT pg_advisory_lock($1)", lockKey); err != nil {
		t.Fatal(err)
	}
	released := false
	release := func() {
		if released {
			return
		}
		released = true
		if _, err := holder.Exec(context.WithoutCancel(ctx), "SELECT pg_advisory_unlock($1)", lockKey); err != nil {
			t.Errorf("release the COMMIT hold: %v", err)
		}
	}
	defer release()

	owner := env.User(org.Owner)
	fault.Arm(dbfixture.CommitFaultDropAfterSend)
	resp, err := owner.Member.CreateInvitation(ctx, createInvitationRequest(org.ID))
	if fault.Fired() != 1 {
		t.Fatalf("faults fired = %d, want 1", fault.Fired())
	}
	wantCode(t, "create invitation with an unsettled commit", err, connect.CodeInternal)
	if resp != nil {
		t.Fatalf("response with an unsettled COMMIT = %v, want none", resp)
	}
	if invitations, audits := invitationCreations(t, ctx, env, org.ID); invitations != baseInvitations || audits != baseAudits {
		t.Fatalf("while the COMMIT is held invitations = %d, audits = %d, want %d and %d", invitations, audits, baseInvitations, baseAudits)
	}
	if logs := env.Logs.String(); !strings.Contains(logs, `"msg":"invitation_create_commit_unknown"`) {
		t.Fatalf("logs must record the unknown outcome:\n%s", logs)
	}

	// The held COMMIT completes: exactly one invitation and one creation audit
	// event exist, which a client retry would have duplicated.
	release()
	deadline := time.Now().Add(10 * time.Second)
	for {
		invitations, audits := invitationCreations(t, ctx, env, org.ID)
		if invitations == baseInvitations+1 && audits == baseAudits+1 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("the held COMMIT did not complete: invitations = %d, audits = %d", invitations, audits)
		}
		time.Sleep(50 * time.Millisecond)
	}
	// The unconfirmed secret never reached the logs.
	if strings.Contains(env.Logs.String(), "sri_") {
		t.Fatalf("logs contain an invitation secret:\n%s", env.Logs.String())
	}
}

// TestCreateInvitationIndependentRequestsAreDistinct checks that independent
// successful requests still create distinct invitations with distinct secrets
// and one creation audit event each.
func TestCreateInvitationIndependentRequestsAreDistinct(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	ctx := t.Context()
	org := env.NewOrg("alice")
	baseInvitations, baseAudits := invitationCreations(t, ctx, env, org.ID)
	owner := env.User(org.Owner)
	first, err := owner.Member.CreateInvitation(ctx, createInvitationRequest(org.ID))
	if err != nil {
		t.Fatal(err)
	}
	second, err := owner.Member.CreateInvitation(ctx, createInvitationRequest(org.ID))
	if err != nil {
		t.Fatal(err)
	}
	if first.Msg.GetInvitationSecret() == second.Msg.GetInvitationSecret() || first.Msg.GetInvitation().GetInvitationId() == second.Msg.GetInvitation().GetInvitationId() {
		t.Fatalf("independent invitations share an ID or a secret")
	}
	if invitations, audits := invitationCreations(t, ctx, env, org.ID); invitations != baseInvitations+2 || audits != baseAudits+2 {
		t.Fatalf("invitations = %d, audits = %d, want +2 over %d and %d", invitations, audits, baseInvitations, baseAudits)
	}
}
