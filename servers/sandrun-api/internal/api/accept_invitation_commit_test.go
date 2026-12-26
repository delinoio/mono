// SPDX-License-Identifier: FSL-1.1-ALv2

package api_test

import (
	"context"
	"strings"
	"testing"

	"connectrpc.com/connect"

	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/servers/internal/dbfixture"
	"github.com/delinoio/mono/servers/sandrun-api/internal/testenv"
)

// announceAcceptanceTrigger makes the AcceptInvitation transaction visible to
// the commit fault, which selects it by this notice.
func announceAcceptanceTrigger(t *testing.T, env *testenv.Env, marker string) {
	t.Helper()
	for _, stmt := range []string{
		`CREATE FUNCTION announce_acceptance() RETURNS trigger LANGUAGE plpgsql SET client_min_messages TO notice AS $$ BEGIN RAISE NOTICE '` + marker + `'; RETURN NEW; END $$`,
		`CREATE TRIGGER announce_acceptance AFTER UPDATE OF accept_time ON invitations FOR EACH ROW EXECUTE FUNCTION announce_acceptance()`,
	} {
		if _, err := env.DB.Pool.Exec(t.Context(), stmt); err != nil {
			t.Fatal(err)
		}
	}
}

// joins counts the memberships of a user and the MEMBER_JOINED audit events of
// an organization.
func joins(t *testing.T, ctx context.Context, env *testenv.Env, orgID, userID string) (memberships, audits int) {
	t.Helper()
	if err := env.DB.Pool.QueryRow(ctx, "SELECT count(*) FROM memberships WHERE organization_id = $1 AND user_id = $2", orgID, userID).Scan(&memberships); err != nil {
		t.Fatal(err)
	}
	for _, a := range auditActions(t, env, orgID) {
		if a == sandrunv1.AuditAction_AUDIT_ACTION_MEMBER_JOINED {
			audits++
		}
	}
	return memberships, audits
}

// TestAcceptInvitationUncertainCommit loses or prevents the COMMIT of
// AcceptInvitation. A committed acceptance must reach its caller, and an
// acceptance that did not commit must leave the invitation usable.
func TestAcceptInvitationUncertainCommit(t *testing.T) {
	t.Parallel()
	const marker = "accept-invitation-commit-fault"
	for _, tc := range []struct {
		name      string
		mode      dbfixture.CommitFaultMode
		committed bool
	}{
		{name: "lost commit reply returns the membership", mode: dbfixture.CommitFaultLoseReply, committed: true},
		{name: "connection lost before commit is retryable", mode: dbfixture.CommitFaultDropBeforeCommit},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			fault := dbfixture.NewCommitFault(marker)
			env := testenv.New(t, testenv.WithCommitFault(t, fault))
			ctx := t.Context()
			org := env.NewOrg("alice")
			created, err := env.User(org.Owner).Member.CreateInvitation(ctx, createInvitationRequest(org.ID))
			if err != nil {
				t.Fatal(err)
			}
			secret := created.Msg.GetInvitationSecret()
			const joiner = "newcomer"
			_, baseAudits := joins(t, ctx, env, org.ID, joiner)
			announceAcceptanceTrigger(t, env, marker)
			accept := func(user string) (*connect.Response[sandrunv1.AcceptInvitationResponse], error) {
				return env.User(user).Member.AcceptInvitation(ctx, connect.NewRequest(&sandrunv1.AcceptInvitationRequest{InvitationSecret: secret}))
			}

			fault.Arm(tc.mode)
			resp, err := accept(joiner)
			if fault.Fired() != 1 {
				t.Fatalf("faults fired = %d, want 1", fault.Fired())
			}
			if !tc.committed {
				wantCode(t, "accept without commit", err, connect.CodeUnavailable)
				if memberships, audits := joins(t, ctx, env, org.ID, joiner); memberships != 0 || audits != baseAudits {
					t.Fatalf("memberships = %d, audits = %d, want 0 and %d", memberships, audits, baseAudits)
				}
				// The invitation is still usable.
				resp, err = accept(joiner)
			}
			if err != nil {
				t.Fatalf("AcceptInvitation: %v", err)
			}
			if resp.Msg.GetOrganization().GetOrganizationId() != org.ID || resp.Msg.GetMember().GetUserId() != joiner {
				t.Fatalf("response = %v, want %s joined to %s", resp.Msg, joiner, org.ID)
			}
			if memberships, audits := joins(t, ctx, env, org.ID, joiner); memberships != 1 || audits != baseAudits+1 {
				t.Fatalf("memberships = %d, audits = %d, want 1 and %d", memberships, audits, baseAudits+1)
			}
			// The used invitation grants nothing more.
			for _, user := range []string{joiner, "another-user"} {
				_, err := accept(user)
				wantCode(t, "accept a used invitation as "+user, err, connect.CodeNotFound)
			}
			if memberships, _ := joins(t, ctx, env, org.ID, "another-user"); memberships != 0 {
				t.Fatalf("another caller has %d memberships, want 0", memberships)
			}
			logs := env.Logs.String()
			want := `"msg":"invitation_accept_commit_aborted"`
			if tc.committed {
				want = `"msg":"invitation_accept_commit_recovered"`
			}
			if strings.Contains(logs, secret) || !strings.Contains(logs, want) {
				t.Fatalf("logs must contain %s and exclude the secret:\n%s", want, logs)
			}
		})
	}
}
