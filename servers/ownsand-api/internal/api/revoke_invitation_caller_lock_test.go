// SPDX-License-Identifier: FSL-1.1-ALv2

package api_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"connectrpc.com/connect"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/servers/ownsand-api/internal/testenv"
)

func revokeInvitation(ctx context.Context, c *testenv.Clients, orgID, invID string) error {
	_, err := c.Member.RevokeInvitation(ctx, connect.NewRequest(&ownsandv1.RevokeInvitationRequest{
		OrganizationId: orgID, InvitationId: invID,
	}))
	return err
}

func revocationAudits(t *testing.T, env *testenv.Env, orgID, invID string) int {
	t.Helper()
	return countRows(t, env, "SELECT count(*) FROM audit_events WHERE organization_id = $1 AND action = $2 AND target_id = $3",
		orgID, int16(ownsandv1.AuditAction_AUDIT_ACTION_INVITATION_REVOKED), invID)
}

// TestRevokeInvitationDuringCallerMembershipChange covers a removal or
// demotion of the caller that commits before the revocation decision
// (change_first) and one that arrives after the revocation took its locks
// (revoke_first).
func TestRevokeInvitationDuringCallerMembershipChange(t *testing.T) {
	t.Parallel()
	for _, change := range []struct {
		name       string
		write      string
		rejectCode connect.Code
		message    string
	}{
		{"removal", "DELETE FROM memberships WHERE organization_id = $1 AND user_id = $2", connect.CodeNotFound, "organization not found"},
		{"demotion", "UPDATE memberships SET role = 3 WHERE organization_id = $1 AND user_id = $2", connect.CodePermissionDenied, "the caller's role does not allow this action"},
	} {
		t.Run(change.name+"/change_first", func(t *testing.T) {
			env := testenv.New(t)
			org := env.NewOrg("alice")
			invID, _ := newInvitation(t, org)
			ctx, cancel := context.WithTimeout(t.Context(), fixtureLockTimeout)
			defer cancel()
			before := orgRecordCounts(t, env, org.ID, "invitations")

			// An uncommitted change of the caller's membership: the RPC's
			// first authorization still reads the old role.
			holder := beginFixtureLock(t, env.DB.Pool)
			if _, err := holder.Exec(ctx, "SELECT 1 FROM memberships WHERE organization_id = $1 AND user_id = $2 FOR UPDATE", org.ID, org.Admin); err != nil {
				t.Fatal(err)
			}
			if _, err := holder.Exec(ctx, change.write, org.ID, org.Admin); err != nil {
				t.Fatal(err)
			}

			admin := env.User(org.Admin)
			result := startFixtureLockWorker(t, "RevokeInvitation", func(ctx context.Context) error {
				return revokeInvitation(ctx, admin, org.ID, invID)
			})
			waitForBlockedFixtureQuery(t, env, "SELECT role FROM memberships%FOR SHARE", holder.Conn().PgConn().PID())
			finishFixtureLock(t, "commit", holder.Commit)
			var rpcErr *connect.Error
			if err := <-result; !errors.As(err, &rpcErr) || rpcErr.Code() != change.rejectCode || rpcErr.Message() != change.message {
				t.Fatalf("revoke invitation = %v, want %s: %s", err, change.rejectCode, change.message)
			}
			if got := invitationSettlement(t, env, invID); got != [2]string{} {
				t.Fatalf("invitation settlement = %v, want unchanged", got)
			}
			if got := revocationAudits(t, env, org.ID, invID); got != 0 {
				t.Fatalf("revocation audits = %d, want 0", got)
			}
			if after := orgRecordCounts(t, env, org.ID, "invitations"); after != before {
				t.Fatalf("invitation, audit and control event counts changed from %v to %v", before, after)
			}
		})

		t.Run(change.name+"/revoke_first", func(t *testing.T) {
			env := testenv.New(t)
			org := env.NewOrg("alice")
			invID, _ := newInvitation(t, org)
			ctx, cancel := context.WithTimeout(t.Context(), fixtureLockTimeout)
			defer cancel()

			// Pause the real revocation at its audit insert, after it took
			// every row lock. The membership RPC must then wait for it.
			holder := beginFixtureLock(t, env.DB.Pool)
			if _, err := holder.Exec(ctx, "LOCK TABLE audit_events IN SHARE MODE"); err != nil {
				t.Fatal(err)
			}
			admin := env.User(org.Admin)
			revoked := startFixtureLockWorker(t, "RevokeInvitation", func(ctx context.Context) error {
				return revokeInvitation(ctx, admin, org.ID, invID)
			})
			revokePID := waitForBlockedFixtureQuery(t, env, "INSERT INTO audit_events%", holder.Conn().PgConn().PID())
			changed := startFixtureLockWorker(t, "change the caller", func(ctx context.Context) error {
				if change.name == "removal" {
					_, err := org.OwnerClient.Member.RemoveMember(ctx, connect.NewRequest(&ownsandv1.RemoveMemberRequest{
						OrganizationId: org.ID, UserId: org.Admin,
					}))
					return err
				}
				_, err := org.OwnerClient.Member.UpdateMemberRole(ctx, connect.NewRequest(&ownsandv1.UpdateMemberRoleRequest{
					OrganizationId: org.ID, UserId: org.Admin, Role: ownsandv1.Role_ROLE_MEMBER,
				}))
				return err
			})
			waitForBlockedFixtureQuery(t, env, "SELECT membership_id::text, role FROM memberships%FOR UPDATE", revokePID)
			finishFixtureLock(t, "commit", holder.Commit)
			if err := <-revoked; err != nil {
				t.Fatalf("revoke invitation: %v", err)
			}
			if err := <-changed; err != nil {
				t.Fatalf("change the caller: %v", err)
			}
			if got := invitationSettlement(t, env, invID); got[0] != "" || got[1] == "" {
				t.Fatalf("invitation settlement = %v, want revoked", got)
			}
			if got := revocationAudits(t, env, org.ID, invID); got != 1 {
				t.Fatalf("revocation audits = %d, want 1", got)
			}
		})
	}
}

// TestRevokeInvitationAuthorizedCallers keeps the controls: an owner and an
// admin revoke a pending invitation with its audit event, and an expired
// invitation still fails with failed_precondition and no audit event.
func TestRevokeInvitationAuthorizedCallers(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	org := env.NewOrg("alice")
	for name, caller := range map[string]*testenv.Clients{"owner": org.OwnerClient, "admin": env.User(org.Admin)} {
		invID, _ := newInvitation(t, org)
		if err := revokeInvitation(t.Context(), caller, org.ID, invID); err != nil {
			t.Fatalf("%s revokes a pending invitation: %v", name, err)
		}
		if got := invitationSettlement(t, env, invID); got[0] != "" || got[1] == "" {
			t.Fatalf("%s: invitation settlement = %v, want revoked", name, got)
		}
		if got := revocationAudits(t, env, org.ID, invID); got != 1 {
			t.Fatalf("%s: revocation audits = %d, want 1", name, got)
		}
	}

	expiredID, _ := newInvitation(t, org)
	env.Clock.StepWall(8 * 24 * time.Hour)
	var rpcErr *connect.Error
	if err := revokeInvitation(t.Context(), org.OwnerClient, org.ID, expiredID); !errors.As(err, &rpcErr) || rpcErr.Code() != connect.CodeFailedPrecondition {
		t.Fatalf("revoke an expired invitation = %v, want failed_precondition", err)
	}
	if got := revocationAudits(t, env, org.ID, expiredID); got != 0 {
		t.Fatalf("revocation audits of the expired invitation = %d, want 0", got)
	}
}
