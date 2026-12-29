// SPDX-License-Identifier: FSL-1.1-ALv2

package api_test

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5"
	"google.golang.org/protobuf/types/known/durationpb"

	"github.com/delinoio/mono/go/uuidv7"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/servers/internal/clientaddr"
	"github.com/delinoio/mono/servers/internal/ratelimit"
	"github.com/delinoio/mono/servers/ownsand-api/internal/api"
	"github.com/delinoio/mono/servers/ownsand-api/internal/app"
	"github.com/delinoio/mono/servers/ownsand-api/internal/auth"
	"github.com/delinoio/mono/servers/ownsand-api/internal/testenv"
)

func TestOrganizationLifecycleAndPagination(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	ctx := context.Background()
	alice := env.User("alice")
	var ids []string
	for i := 0; i < 5; i++ {
		resp, err := alice.Organization.CreateOrganization(ctx, connect.NewRequest(&ownsandv1.CreateOrganizationRequest{Name: "org"}))
		if err != nil {
			t.Fatal(err)
		}
		if resp.Msg.GetOrganization().GetCallerRole() != ownsandv1.Role_ROLE_OWNER {
			t.Fatalf("caller role = %v", resp.Msg.GetOrganization().GetCallerRole())
		}
		ids = append(ids, resp.Msg.GetOrganization().GetOrganizationId())
	}
	var listed []string
	var pageSizes []int
	var nextTokens []string
	token := ""
	for {
		resp, err := alice.Organization.ListOrganizations(ctx, connect.NewRequest(&ownsandv1.ListOrganizationsRequest{PageSize: 2, PageToken: token}))
		if err != nil {
			t.Fatal(err)
		}
		for _, o := range resp.Msg.GetOrganizations() {
			listed = append(listed, o.GetOrganizationId())
		}
		pageSizes = append(pageSizes, len(resp.Msg.GetOrganizations()))
		token = resp.Msg.GetNextPageToken()
		nextTokens = append(nextTokens, token)
		if token == "" {
			break
		}
		if len(pageSizes) > len(ids) {
			t.Fatalf("pagination did not terminate: page sizes %v", pageSizes)
		}
	}
	if want := []int{2, 2, 1}; !slices.Equal(pageSizes, want) {
		t.Fatalf("page sizes = %v, want %v", pageSizes, want)
	}
	for i, next := range nextTokens {
		if last := i == len(nextTokens)-1; last == (next != "") {
			t.Fatalf("page %d next page token = %q; want a token on every page except the last (tokens %q)", i, next, nextTokens)
		}
	}
	if strings.Join(listed, ",") != strings.Join(ids, ",") {
		t.Fatalf("listed %v, want %v", listed, ids)
	}
	if _, err := alice.Organization.ListOrganizations(ctx, connect.NewRequest(&ownsandv1.ListOrganizationsRequest{PageToken: "bogus"})); testenv.Code(err) != connect.CodeInvalidArgument {
		t.Fatalf("bogus page token: %v", err)
	}
	if _, err := alice.Organization.CreateOrganization(ctx, connect.NewRequest(&ownsandv1.CreateOrganizationRequest{Name: " "})); testenv.Code(err) != connect.CodeInvalidArgument {
		t.Fatalf("blank name: %v", err)
	}
	// Another user sees none of them.
	resp, err := env.User("bob").Organization.ListOrganizations(ctx, connect.NewRequest(&ownsandv1.ListOrganizationsRequest{}))
	if err != nil || len(resp.Msg.GetOrganizations()) != 0 {
		t.Fatalf("bob sees %v, %v", resp, err)
	}
}

func TestTransferOwnershipAndLeave(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	ctx := context.Background()
	org := env.NewOrg("alice")
	owner := org.OwnerClient
	// The owner cannot leave.
	if _, err := owner.Member.RemoveMember(ctx, connect.NewRequest(&ownsandv1.RemoveMemberRequest{OrganizationId: org.ID, UserId: org.Owner})); testenv.Code(err) != connect.CodeFailedPrecondition {
		t.Fatalf("owner leave: %v", err)
	}
	// An admin cannot remove or demote the owner.
	admin := env.User(org.Admin)
	if _, err := admin.Member.RemoveMember(ctx, connect.NewRequest(&ownsandv1.RemoveMemberRequest{OrganizationId: org.ID, UserId: org.Owner})); testenv.Code(err) != connect.CodePermissionDenied {
		t.Fatalf("admin removes owner: %v", err)
	}
	if _, err := admin.Member.UpdateMemberRole(ctx, connect.NewRequest(&ownsandv1.UpdateMemberRoleRequest{OrganizationId: org.ID, UserId: org.Owner, Role: ownsandv1.Role_ROLE_MEMBER})); testenv.Code(err) != connect.CodePermissionDenied {
		t.Fatalf("admin demotes owner: %v", err)
	}
	if _, err := admin.Member.UpdateMemberRole(ctx, connect.NewRequest(&ownsandv1.UpdateMemberRoleRequest{OrganizationId: org.ID, UserId: org.Member, Role: ownsandv1.Role_ROLE_OWNER})); testenv.Code(err) != connect.CodeInvalidArgument {
		t.Fatalf("admin grants owner: %v", err)
	}
	if _, err := owner.Organization.TransferOwnership(ctx, connect.NewRequest(&ownsandv1.TransferOwnershipRequest{OrganizationId: org.ID, UserId: org.Member})); err != nil {
		t.Fatal(err)
	}
	members, err := owner.Member.ListMembers(ctx, connect.NewRequest(&ownsandv1.ListMembersRequest{OrganizationId: org.ID}))
	if err != nil {
		t.Fatal(err)
	}
	roles := map[string]ownsandv1.Role{}
	for _, m := range members.Msg.GetMembers() {
		roles[m.GetUserId()] = m.GetRole()
	}
	if roles[org.Owner] != ownsandv1.Role_ROLE_ADMIN || roles[org.Member] != ownsandv1.Role_ROLE_OWNER {
		t.Fatalf("roles after transfer: %v", roles)
	}
	// The previous owner, now an admin, can leave.
	if _, err := owner.Member.RemoveMember(ctx, connect.NewRequest(&ownsandv1.RemoveMemberRequest{OrganizationId: org.ID, UserId: org.Owner})); err != nil {
		t.Fatalf("former owner leaves: %v", err)
	}
	if _, err := owner.Organization.GetOrganization(ctx, connect.NewRequest(&ownsandv1.GetOrganizationRequest{OrganizationId: org.ID})); testenv.Code(err) != connect.CodeNotFound {
		t.Fatalf("after leaving: %v", err)
	}
	var revocations int
	if err := env.DB.Pool.QueryRow(ctx, "SELECT count(*) FROM control_events WHERE kind = 2 AND user_id = $1", org.Owner).Scan(&revocations); err != nil || revocations != 1 {
		t.Fatalf("membership revocation events = %d, %v", revocations, err)
	}
}

func TestUpdateMemberRoleSelfAuthorizationUsesLockedMembership(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	org := env.NewOrg("alice")
	admin := env.User(org.Admin)

	// A still-authorized administrator can change their own role.
	if _, err := admin.Member.UpdateMemberRole(ctx, connect.NewRequest(&ownsandv1.UpdateMemberRoleRequest{
		OrganizationId: org.ID, UserId: org.Admin, Role: ownsandv1.Role_ROLE_MEMBER,
	})); err != nil {
		t.Fatalf("admin self-demotion: %v", err)
	}
	if got := countRows(t, env, "SELECT count(*) FROM memberships WHERE organization_id = $1 AND user_id = $2 AND role = $3",
		org.ID, org.Admin, int16(ownsandv1.Role_ROLE_MEMBER)); got != 1 {
		t.Fatalf("self-demoted membership count = %d, want 1", got)
	}

	// Restore the fixture directly, then hold the row lock while the RPC reads
	// the old admin role for authorization. Once it is waiting on the lock,
	// commit a demotion and verify the RPC rechecks the locked member role.
	if _, err := env.DB.Pool.Exec(ctx, "UPDATE memberships SET role = $3 WHERE organization_id = $1 AND user_id = $2",
		org.ID, org.Admin, int16(ownsandv1.Role_ROLE_ADMIN)); err != nil {
		t.Fatal(err)
	}
	beforeAudits := countRows(t, env, "SELECT count(*) FROM audit_events WHERE organization_id = $1 AND action = $2",
		org.ID, int16(ownsandv1.AuditAction_AUDIT_ACTION_MEMBER_ROLE_CHANGED))
	blocker := holdFixtureLock(t, env.DB.Pool,
		"SELECT 1 FROM memberships WHERE organization_id = $1 AND user_id = $2 FOR UPDATE", org.ID, org.Admin)
	result := startFixtureLockWorker(t, "UpdateMemberRole", func(ctx context.Context) error {
		_, err := admin.Member.UpdateMemberRole(ctx, connect.NewRequest(&ownsandv1.UpdateMemberRoleRequest{
			OrganizationId: org.ID, UserId: org.Admin, Role: ownsandv1.Role_ROLE_MEMBER,
		}))
		return err
	})
	const membershipRoleLock = "SELECT membership_id::text, role FROM memberships WHERE organization_id = $1 AND user_id = $2 FOR UPDATE"
	waitForBlockedFixtureQuery(t, env, membershipRoleLock, blocker.Conn().PgConn().PID())
	if _, err := blocker.Exec(ctx, "UPDATE memberships SET role = $3 WHERE organization_id = $1 AND user_id = $2",
		org.ID, org.Admin, int16(ownsandv1.Role_ROLE_MEMBER)); err != nil {
		t.Fatal(err)
	}
	finishFixtureLock(t, "commit", blocker.Commit)
	select {
	case got := <-result:
		if testenv.Code(got) != connect.CodePermissionDenied {
			t.Fatalf("self role update after locked demotion: %v, want permission_denied", got)
		}
	case <-time.After(fixtureLockTimeout):
		t.Fatal("self role update did not finish after the membership lock was released")
	}
	if got := countRows(t, env, "SELECT count(*) FROM memberships WHERE organization_id = $1 AND user_id = $2 AND role = $3",
		org.ID, org.Admin, int16(ownsandv1.Role_ROLE_MEMBER)); got != 1 {
		t.Fatalf("membership after denied self update = %d, want one member row", got)
	}
	if got := countRows(t, env, "SELECT count(*) FROM audit_events WHERE organization_id = $1 AND action = $2",
		org.ID, int16(ownsandv1.AuditAction_AUDIT_ACTION_MEMBER_ROLE_CHANGED)); got != beforeAudits {
		t.Fatalf("role-change audits after denied self update = %d, want %d", got, beforeAudits)
	}
}

func TestInvitations(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	ctx := context.Background()
	org := env.NewOrg("alice")
	owner := org.OwnerClient
	inv, err := owner.Member.CreateInvitation(ctx, connect.NewRequest(&ownsandv1.CreateInvitationRequest{OrganizationId: org.ID, Role: ownsandv1.Role_ROLE_MEMBER}))
	if err != nil {
		t.Fatal(err)
	}
	secret := inv.Msg.GetInvitationSecret()
	if !strings.HasPrefix(secret, "osi_") || !strings.HasPrefix(secret, inv.Msg.GetInvitation().GetSecretPrefix()) {
		t.Fatalf("secret shape: prefix %q", inv.Msg.GetInvitation().GetSecretPrefix())
	}
	// An existing member gets already_exists and the invitation stays unused.
	if _, err := env.User(org.Member).Member.AcceptInvitation(ctx, connect.NewRequest(&ownsandv1.AcceptInvitationRequest{InvitationSecret: secret})); testenv.Code(err) != connect.CodeAlreadyExists {
		t.Fatalf("existing member accept: %v", err)
	}
	if _, err := env.User("carol").Member.AcceptInvitation(ctx, connect.NewRequest(&ownsandv1.AcceptInvitationRequest{InvitationSecret: secret})); err != nil {
		t.Fatalf("accept: %v", err)
	}
	// A used invitation fails with not_found.
	if _, err := env.User("dave").Member.AcceptInvitation(ctx, connect.NewRequest(&ownsandv1.AcceptInvitationRequest{InvitationSecret: secret})); testenv.Code(err) != connect.CodeNotFound {
		t.Fatalf("used invitation: %v", err)
	}
	// Revoked.
	inv2, err := owner.Member.CreateInvitation(ctx, connect.NewRequest(&ownsandv1.CreateInvitationRequest{OrganizationId: org.ID, Role: ownsandv1.Role_ROLE_ADMIN}))
	if err != nil {
		t.Fatalf("create invitation for the revocation case: %v", err)
	}
	if _, err := owner.Member.RevokeInvitation(ctx, connect.NewRequest(&ownsandv1.RevokeInvitationRequest{OrganizationId: org.ID, InvitationId: inv2.Msg.GetInvitation().GetInvitationId()})); err != nil {
		t.Fatal(err)
	}
	if _, err := env.User("dave").Member.AcceptInvitation(ctx, connect.NewRequest(&ownsandv1.AcceptInvitationRequest{InvitationSecret: inv2.Msg.GetInvitationSecret()})); testenv.Code(err) != connect.CodeNotFound {
		t.Fatalf("revoked invitation: %v", err)
	}
	// Expired after 7 days.
	inv3, err := owner.Member.CreateInvitation(ctx, connect.NewRequest(&ownsandv1.CreateInvitationRequest{OrganizationId: org.ID, Role: ownsandv1.Role_ROLE_MEMBER}))
	if err != nil {
		t.Fatalf("create invitation for the expiry case: %v", err)
	}
	env.Clock.Advance(7*24*time.Hour + time.Second)
	if _, err := env.User("dave").Member.AcceptInvitation(ctx, connect.NewRequest(&ownsandv1.AcceptInvitationRequest{InvitationSecret: inv3.Msg.GetInvitationSecret()})); testenv.Code(err) != connect.CodeNotFound {
		t.Fatalf("expired invitation: %v", err)
	}
	list, err := owner.Member.ListInvitations(ctx, connect.NewRequest(&ownsandv1.ListInvitationsRequest{OrganizationId: org.ID}))
	if err != nil || len(list.Msg.GetInvitations()) != 0 {
		t.Fatalf("pending invitations after expiry: %v, %v", list, err)
	}
	if _, err := owner.Member.CreateInvitation(ctx, connect.NewRequest(&ownsandv1.CreateInvitationRequest{OrganizationId: org.ID, Role: ownsandv1.Role_ROLE_OWNER})); testenv.Code(err) != connect.CodeInvalidArgument {
		t.Fatalf("owner invitation: %v", err)
	}
}

func TestInvitationsRevokedWhenCreatorLosesMemberManagement(t *testing.T) {
	t.Parallel()
	for _, change := range []string{"remove", "leave", "demote"} {
		t.Run(change, func(t *testing.T) {
			env := testenv.New(t)
			ctx := context.Background()
			org := env.NewOrg("alice")
			admin := env.User(org.Admin)

			accepted := createMemberInvitation(t, ctx, admin, org.ID, ownsandv1.Role_ROLE_MEMBER)
			if _, err := env.User("accepted-user").Member.AcceptInvitation(ctx, connect.NewRequest(&ownsandv1.AcceptInvitationRequest{
				InvitationSecret: accepted.GetInvitationSecret(),
			})); err != nil {
				t.Fatal(err)
			}
			revoked := createMemberInvitation(t, ctx, admin, org.ID, ownsandv1.Role_ROLE_MEMBER)
			if _, err := org.OwnerClient.Member.RevokeInvitation(ctx, connect.NewRequest(&ownsandv1.RevokeInvitationRequest{
				OrganizationId: org.ID, InvitationId: revoked.GetInvitation().GetInvitationId(),
			})); err != nil {
				t.Fatal(err)
			}
			expired := createMemberInvitation(t, ctx, admin, org.ID, ownsandv1.Role_ROLE_MEMBER)
			env.Clock.Advance(7 * 24 * time.Hour)
			settled := []*ownsandv1.CreateInvitationResponse{accepted, revoked, expired}
			settledStates := make([][2]string, len(settled))
			for i, inv := range settled {
				settledStates[i] = invitationSettlement(t, env, inv.GetInvitation().GetInvitationId())
			}

			pending := []*ownsandv1.CreateInvitationResponse{
				createMemberInvitation(t, ctx, admin, org.ID, ownsandv1.Role_ROLE_ADMIN),
				createMemberInvitation(t, ctx, admin, org.ID, ownsandv1.Role_ROLE_MEMBER),
			}
			ownerInvite := createMemberInvitation(t, ctx, org.OwnerClient, org.ID, ownsandv1.Role_ROLE_MEMBER)
			other := env.NewOrg("bob")
			env.Join(other.ID, other.OwnerClient, org.Admin, ownsandv1.Role_ROLE_ADMIN)
			otherInvite := createMemberInvitation(t, ctx, admin, other.ID, ownsandv1.Role_ROLE_MEMBER)
			key, err := admin.APIKey.CreateApiKey(ctx, connect.NewRequest(&ownsandv1.CreateApiKeyRequest{OrganizationId: org.ID, Name: "admin key"}))
			if err != nil {
				t.Fatal(err)
			}
			token, err := admin.Device.CreateEnrollmentToken(ctx, connect.NewRequest(&ownsandv1.CreateEnrollmentTokenRequest{
				OrganizationId: org.ID, Ttl: durationpb.New(time.Hour),
			}))
			if err != nil {
				t.Fatal(err)
			}

			actor, reason := org.Owner, "membership_ended"
			switch change {
			case "remove":
				_, err = org.OwnerClient.Member.RemoveMember(ctx, connect.NewRequest(&ownsandv1.RemoveMemberRequest{OrganizationId: org.ID, UserId: org.Admin}))
			case "leave":
				actor = org.Admin
				_, err = admin.Member.RemoveMember(ctx, connect.NewRequest(&ownsandv1.RemoveMemberRequest{OrganizationId: org.ID, UserId: org.Admin}))
			case "demote":
				reason = "role_lost_member_management"
				updateInvitationCreatorRole(t, ctx, org, ownsandv1.Role_ROLE_ADMIN)
				assertPendingInvitations(t, ctx, org, pending[0], pending[1], ownerInvite)
				updateInvitationCreatorRole(t, ctx, org, ownsandv1.Role_ROLE_MEMBER)
				updateInvitationCreatorRole(t, ctx, org, ownsandv1.Role_ROLE_ADMIN)
			}
			if err != nil {
				t.Fatal(err)
			}

			for _, inv := range pending {
				id := inv.GetInvitation().GetInvitationId()
				if got := invitationSettlement(t, env, id); got[0] != "" || got[1] == "" {
					t.Fatalf("invitation %s settlement = %v, want revoked", id, got)
				}
				if _, err := env.User("invite-recipient").Member.AcceptInvitation(ctx, connect.NewRequest(&ownsandv1.AcceptInvitationRequest{
					InvitationSecret: inv.GetInvitationSecret(),
				})); testenv.Code(err) != connect.CodeNotFound {
					t.Fatalf("accept revoked invitation: %v", err)
				}
				if got := countRows(t, env, `SELECT count(*) FROM audit_events WHERE organization_id = $1 AND action = $2
					AND actor_id = $3 AND actor_kind = $4 AND target_kind = $5 AND target_id = $6`,
					org.ID, int16(ownsandv1.AuditAction_AUDIT_ACTION_INVITATION_REVOKED), actor, int16(ownsandv1.PrincipalKind_PRINCIPAL_KIND_USER),
					int16(ownsandv1.AuditTargetKind_AUDIT_TARGET_KIND_INVITATION), id); got != 1 {
					t.Fatalf("revocation audits for %s by %s = %d, want 1", id, actor, got)
				}
			}
			if got := countRows(t, env, "SELECT count(*) FROM audit_events WHERE organization_id = $1 AND action = $2",
				org.ID, int16(ownsandv1.AuditAction_AUDIT_ACTION_INVITATION_REVOKED)); got != 1+len(pending) {
				t.Fatalf("total revocation audits = %d, want %d", got, 1+len(pending))
			}
			assertPendingInvitations(t, ctx, org, ownerInvite)
			assertPendingInvitations(t, ctx, other, otherInvite)
			for i, inv := range settled {
				if got := invitationSettlement(t, env, inv.GetInvitation().GetInvitationId()); got != settledStates[i] {
					t.Fatalf("settled invitation %d changed: %v, want %v", i, got, settledStates[i])
				}
			}
			if got := countRows(t, env, "SELECT count(*) FROM api_keys WHERE api_key_id = $1 AND revoke_time IS NULL",
				key.Msg.GetApiKey().GetApiKeyId()); got != 1 {
				t.Fatal("organization API key was revoked")
			}
			if got := countRows(t, env, "SELECT count(*) FROM enrollment_tokens WHERE enrollment_token_id = $1 AND revoke_time IS NULL",
				token.Msg.GetToken().GetEnrollmentTokenId()); got != 1 {
				t.Fatal("organization enrollment token was revoked")
			}

			logs := env.Logs.String()
			if strings.Contains(logs, pending[0].GetInvitationSecret()) || strings.Contains(logs, pending[1].GetInvitationSecret()) {
				t.Fatal("logs contain an invitation secret")
			}
			var count int
			for _, line := range strings.Split(logs, "\n") {
				if !strings.Contains(line, "invitations_revoked_by_membership_change") {
					continue
				}
				count++
				var record struct {
					Level          string `json:"level"`
					OrganizationID string `json:"organization_id"`
					UserID         string `json:"user_id"`
					Count          int    `json:"count"`
					Reason         string `json:"reason"`
				}
				if err := json.Unmarshal([]byte(line), &record); err != nil {
					t.Fatal(err)
				}
				if record.Level != "INFO" || record.OrganizationID != org.ID || record.UserID != org.Admin || record.Count != len(pending) || record.Reason != reason {
					t.Fatalf("revocation log = %+v", record)
				}
			}
			if count != 1 {
				t.Fatalf("revocation log count = %d, want 1", count)
			}
		})
	}
}

func TestInvitationRevocationRollsBackWithMembershipChange(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	ctx := context.Background()
	org := env.NewOrg("alice")
	admin := env.User(org.Admin)
	inv := createMemberInvitation(t, ctx, admin, org.ID, ownsandv1.Role_ROLE_MEMBER)
	// Fail the final membership audit after the invitation update and audit.
	if _, err := env.DB.Pool.Exec(ctx, fmt.Sprintf("ALTER TABLE audit_events ADD CHECK (action <> %d)",
		ownsandv1.AuditAction_AUDIT_ACTION_MEMBER_REMOVED)); err != nil {
		t.Fatal(err)
	}
	_, err := org.OwnerClient.Member.RemoveMember(ctx, connect.NewRequest(&ownsandv1.RemoveMemberRequest{
		OrganizationId: org.ID, UserId: org.Admin,
	}))
	if testenv.Code(err) != connect.CodeInternal {
		t.Fatalf("remove member with a failed audit write: %v", err)
	}
	assertPendingInvitations(t, ctx, org, inv)
	if got := countRows(t, env, "SELECT count(*) FROM memberships WHERE organization_id = $1 AND user_id = $2", org.ID, org.Admin); got != 1 {
		t.Fatal("membership was deleted despite failed transaction")
	}
	if got := countRows(t, env, "SELECT count(*) FROM audit_events WHERE organization_id = $1 AND action = $2",
		org.ID, int16(ownsandv1.AuditAction_AUDIT_ACTION_INVITATION_REVOKED)); got != 0 {
		t.Fatalf("revocation audits = %d, want 0 after rollback", got)
	}
	if strings.Contains(env.Logs.String(), "invitations_revoked_by_membership_change") {
		t.Fatal("revocation logged despite failed transaction")
	}
}

func createMemberInvitation(t *testing.T, ctx context.Context, creator *testenv.Clients, orgID string, role ownsandv1.Role) *ownsandv1.CreateInvitationResponse {
	t.Helper()
	resp, err := creator.Member.CreateInvitation(ctx, connect.NewRequest(&ownsandv1.CreateInvitationRequest{OrganizationId: orgID, Role: role}))
	if err != nil {
		t.Fatal(err)
	}
	return resp.Msg
}

func updateInvitationCreatorRole(t *testing.T, ctx context.Context, org *testenv.Org, role ownsandv1.Role) {
	t.Helper()
	if _, err := org.OwnerClient.Member.UpdateMemberRole(ctx, connect.NewRequest(&ownsandv1.UpdateMemberRoleRequest{
		OrganizationId: org.ID, UserId: org.Admin, Role: role,
	})); err != nil {
		t.Fatal(err)
	}
}

func assertPendingInvitations(t *testing.T, ctx context.Context, org *testenv.Org, want ...*ownsandv1.CreateInvitationResponse) {
	t.Helper()
	list, err := org.OwnerClient.Member.ListInvitations(ctx, connect.NewRequest(&ownsandv1.ListInvitationsRequest{OrganizationId: org.ID}))
	if err != nil {
		t.Fatal(err)
	}
	if entries := list.Msg.GetInvitations(); len(entries) != len(want) {
		t.Fatalf("pending invitations = %d, want %d", len(entries), len(want))
	}
	for _, inv := range want {
		id := inv.GetInvitation().GetInvitationId()
		if !slices.ContainsFunc(list.Msg.GetInvitations(), func(entry *ownsandv1.Invitation) bool {
			return entry.GetInvitationId() == id && entry.GetState() == ownsandv1.InvitationState_INVITATION_STATE_PENDING
		}) {
			t.Fatalf("missing pending invitation %s", id)
		}
	}
}

func invitationSettlement(t *testing.T, env *testenv.Env, id string) [2]string {
	t.Helper()
	var times [2]string
	if err := env.DB.Pool.QueryRow(context.Background(), `SELECT coalesce(accept_time::text, ''), coalesce(revoke_time::text, '')
		FROM invitations WHERE invitation_id = $1`, id).Scan(&times[0], &times[1]); err != nil {
		t.Fatal(err)
	}
	return times
}

// countJoined returns the number of MEMBER_JOINED audit events of an organization.
func countJoined(t *testing.T, ctx context.Context, env *testenv.Env, orgID string) int {
	t.Helper()
	var n int
	if err := env.DB.Pool.QueryRow(ctx, "SELECT count(*) FROM audit_events WHERE organization_id = $1 AND action = $2",
		orgID, int16(ownsandv1.AuditAction_AUDIT_ACTION_MEMBER_JOINED)).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// pendingInvitation reports whether the invitation still has no accept time.
func pendingInvitation(t *testing.T, ctx context.Context, env *testenv.Env, invitationID string) bool {
	t.Helper()
	var pending bool
	if err := env.DB.Pool.QueryRow(ctx, "SELECT accept_time IS NULL FROM invitations WHERE invitation_id = $1", invitationID).Scan(&pending); err != nil {
		t.Fatal(err)
	}
	return pending
}

// membershipInsertBlockedBy reports whether a membership insert of the
// current database waits on a lock held by the backend with the given PID.
// pg_stat_activity is cluster-wide, so the query also pins the database and
// the blocking backend: a blocked insert of another test database on the same
// server, or one blocked by another transaction, does not count.
func membershipInsertBlockedBy(ctx context.Context, observer *pgx.Conn, blockerPID int32) (bool, error) {
	var blocked bool
	err := observer.QueryRow(ctx, `SELECT EXISTS (
	SELECT 1 FROM pg_stat_activity
	WHERE datname = current_database()
	AND wait_event_type = 'Lock'
	AND query LIKE 'INSERT INTO memberships%'
	AND $1 = ANY(pg_blocking_pids(pid)))`, blockerPID).Scan(&blocked)
	return blocked, err
}

func rollbackMembershipHolder(t *testing.T, tx pgx.Tx) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), fixtureLockCleanupTimeout)
	defer cancel()
	if err := tx.Rollback(ctx); err != nil && !errors.Is(err, pgx.ErrTxClosed) {
		t.Errorf("roll back membership lock holder: %v", err)
	}
}

// A concurrent acceptance by the same user, which loses the race on the
// membership unique index, gets already_exists and leaves its invitation
// unused and unaudited.
func TestInvitationsConcurrentAcceptByMember(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	org := env.NewOrg("alice")
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	invB, err := org.OwnerClient.Member.CreateInvitation(ctx, connect.NewRequest(&ownsandv1.CreateInvitationRequest{OrganizationId: org.ID, Role: ownsandv1.Role_ROLE_MEMBER}))
	if err != nil {
		t.Fatal(err)
	}
	joinedBefore := countJoined(t, ctx, env, org.ID)
	// This transaction plays the first acceptance: its membership insert is
	// not committed yet, so the second acceptance passes its existence check
	// and then waits on the unique index.
	membershipID, err := uuidv7.NewString()
	if err != nil {
		t.Fatal(err)
	}
	tx, err := env.DB.Pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer rollbackMembershipHolder(t, tx)
	if _, err := tx.Exec(ctx, "INSERT INTO memberships (membership_id, organization_id, user_id, role, join_time) VALUES ($1, $2, 'erin', $3, now())",
		membershipID, org.ID, int16(ownsandv1.Role_ROLE_MEMBER)); err != nil {
		t.Fatal(err)
	}
	var blockerPID int32
	if err := tx.QueryRow(ctx, "SELECT pg_backend_pid()").Scan(&blockerPID); err != nil {
		t.Fatal(err)
	}
	acceptDone := make(chan struct{})
	var acceptErr error
	t.Cleanup(func() { <-acceptDone })
	go func() {
		defer close(acceptDone)
		_, acceptErr = env.User("erin").Member.AcceptInvitation(ctx, connect.NewRequest(&ownsandv1.AcceptInvitationRequest{InvitationSecret: invB.Msg.GetInvitationSecret()}))
	}()

	// The holder and acceptance can occupy the whole application pool.
	observeCtx, cancelObservation := context.WithTimeout(ctx, fixtureLockTimeout)
	defer cancelObservation()
	if err := pollFixtureLockWait(observeCtx, t, env.DB.Pool, "the second acceptance blocked on the membership insert", func(ctx context.Context, observer *pgx.Conn) (bool, error) {
		return membershipInsertBlockedBy(ctx, observer, blockerPID)
	}); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	<-acceptDone
	if testenv.Code(acceptErr) != connect.CodeAlreadyExists {
		t.Fatalf("losing concurrent accept: %v", acceptErr)
	}
	var memberships int
	if err := env.DB.Pool.QueryRow(ctx, "SELECT count(*) FROM memberships WHERE organization_id = $1 AND user_id = 'erin'", org.ID).Scan(&memberships); err != nil || memberships != 1 {
		t.Fatalf("memberships of erin = %d, %v", memberships, err)
	}
	if got := countJoined(t, ctx, env, org.ID); got != joinedBefore {
		t.Fatalf("MEMBER_JOINED events = %d, want %d", got, joinedBefore)
	}
	if !pendingInvitation(t, ctx, env, invB.Msg.GetInvitation().GetInvitationId()) {
		t.Fatal("the losing acceptance used the invitation")
	}
	if _, err := env.User("frank").Member.AcceptInvitation(ctx, connect.NewRequest(&ownsandv1.AcceptInvitationRequest{InvitationSecret: invB.Msg.GetInvitationSecret()})); err != nil {
		t.Fatalf("another user accepts the unused invitation: %v", err)
	}
}

// A unique violation other than the (organization, user) membership key
// still fails as internal and leaves the invitation pending.
func TestInvitationsUnrelatedUniqueViolation(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	ctx := context.Background()
	org := env.NewOrg("alice")
	other := env.NewOrg("bob")
	// gina already belongs to another organization. The test-only index
	// then makes a second membership of gina violate a unique key that is
	// not the (organization, user) key.
	env.Join(other.ID, other.OwnerClient, "gina", ownsandv1.Role_ROLE_MEMBER)
	if _, err := env.DB.Pool.Exec(ctx, "CREATE UNIQUE INDEX test_memberships_gina_only ON memberships (user_id) WHERE user_id = 'gina'"); err != nil {
		t.Fatal(err)
	}
	inv, err := org.OwnerClient.Member.CreateInvitation(ctx, connect.NewRequest(&ownsandv1.CreateInvitationRequest{OrganizationId: org.ID, Role: ownsandv1.Role_ROLE_MEMBER}))
	if err != nil {
		t.Fatal(err)
	}
	joinedBefore := countJoined(t, ctx, env, org.ID)
	if _, err := env.User("gina").Member.AcceptInvitation(ctx, connect.NewRequest(&ownsandv1.AcceptInvitationRequest{InvitationSecret: inv.Msg.GetInvitationSecret()})); testenv.Code(err) != connect.CodeInternal {
		t.Fatalf("unrelated unique violation: %v", err)
	}
	var memberships int
	if err := env.DB.Pool.QueryRow(ctx, "SELECT count(*) FROM memberships WHERE organization_id = $1 AND user_id = 'gina'", org.ID).Scan(&memberships); err != nil || memberships != 0 {
		t.Fatalf("memberships of gina = %d, %v", memberships, err)
	}
	if got := countJoined(t, ctx, env, org.ID); got != joinedBefore {
		t.Fatalf("MEMBER_JOINED events = %d, want %d", got, joinedBefore)
	}
	if !pendingInvitation(t, ctx, env, inv.Msg.GetInvitation().GetInvitationId()) {
		t.Fatal("the failed acceptance used the invitation")
	}
}

func TestAPIKeyLifecycle(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	ctx := context.Background()
	org := env.NewOrg("alice")
	key := env.Clients(org.APIKey)
	if _, err := key.Device.ListDevices(ctx, connect.NewRequest(&ownsandv1.ListDevicesRequest{OrganizationId: org.ID})); err != nil {
		t.Fatalf("api key list devices: %v", err)
	}
	if _, err := org.OwnerClient.APIKey.RevokeApiKey(ctx, connect.NewRequest(&ownsandv1.RevokeApiKeyRequest{OrganizationId: org.ID, ApiKeyId: org.APIKeyID})); err != nil {
		t.Fatal(err)
	}
	if _, err := key.Device.ListDevices(ctx, connect.NewRequest(&ownsandv1.ListDevicesRequest{OrganizationId: org.ID})); testenv.Code(err) != connect.CodeUnauthenticated {
		t.Fatalf("revoked key: %v", err)
	}
	// A well-formed but unknown key and a malformed key are rejected.
	if _, err := env.Clients("osk_AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA").Device.ListDevices(ctx, connect.NewRequest(&ownsandv1.ListDevicesRequest{OrganizationId: org.ID})); testenv.Code(err) != connect.CodeUnauthenticated {
		t.Fatalf("unknown key: %v", err)
	}
	// An enrollment token is not a bearer credential.
	if _, err := env.Clients("ose_AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA").Device.ListDevices(ctx, connect.NewRequest(&ownsandv1.ListDevicesRequest{OrganizationId: org.ID})); testenv.Code(err) != connect.CodeUnauthenticated {
		t.Fatalf("enrollment token as bearer: %v", err)
	}
	var revoked int
	if err := env.DB.Pool.QueryRow(ctx, "SELECT count(*) FROM control_events WHERE kind = 1 AND api_key_id = $1", org.APIKeyID).Scan(&revoked); err != nil || revoked != 1 {
		t.Fatalf("api key revocation events = %d, %v", revoked, err)
	}
}

func TestAPIKeyOrganizationIDCase(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	ctx := context.Background()
	org := newCaseOrg(t, env, "alice")
	other := newCaseOrg(t, env, "bob")
	key := env.Clients(org.APIKey)
	list := func(id string) (*connect.Response[ownsandv1.ListDevicesResponse], error) {
		return key.Device.ListDevices(ctx, connect.NewRequest(&ownsandv1.ListDevicesRequest{OrganizationId: id}))
	}
	lower, err := list(org.ID)
	if err != nil {
		t.Fatal(err)
	}
	upper, err := list(mustUpper(t, org.ID))
	if err != nil {
		t.Fatalf("uppercase own organization id: %v", err)
	}
	if len(lower.Msg.GetDevices()) != len(upper.Msg.GetDevices()) {
		t.Fatal("results differ between spellings")
	}
	if _, err := list(mustUpper(t, other.ID)); testenv.Code(err) != connect.CodeNotFound {
		t.Fatalf("other organization: %v", err)
	}
	if _, err := list("not-a-uuid"); testenv.Code(err) != connect.CodeInvalidArgument {
		t.Fatalf("invalid id: %v", err)
	}
}

func TestAgentAuthenticationFailureLimitSharesBucketAcrossCase(t *testing.T) {
	t.Parallel()
	limits := api.Limits{
		PerDevice: ratelimit.New(0.001, 2, nil),
		PerPrefix: ratelimit.New(1000, 1000, nil),
		PerClient: ratelimit.New(1000, 1000, nil),
	}
	env := testenv.New(t, func(o *app.Options) { o.Limits = &limits })
	ctx := context.Background()
	const id = "01900000-0000-7000-8000-000000000abc"
	epoch, _ := uuidv7.NewString()
	agent := env.Clients("").Agent
	challenge, err := agent.CreateChallenge(ctx, connect.NewRequest(&ownsandv1.CreateChallengeRequest{DeviceId: id}))
	if err != nil {
		t.Fatal(err)
	}
	call := func(d string, nonce []byte) error {
		_, err := agent.Authenticate(ctx, connect.NewRequest(&ownsandv1.AuthenticateRequest{DeviceId: d, Nonce: nonce, StateEpoch: epoch}))
		return err
	}
	if err := call(id, nil); testenv.Code(err) != connect.CodeUnauthenticated {
		t.Fatalf("invalid nonce: %v", err)
	}
	if err := call(strings.ToUpper(id), challenge.Msg.GetNonce()); testenv.Code(err) != connect.CodeNotFound {
		t.Fatalf("unknown device: %v", err)
	}
	if err := call(id, nil); rateLimitRetry(t, err) <= 0 {
		t.Fatalf("third spelling-mixed failure: %v", err)
	}
}

func TestAPIKeyFailureRateLimit(t *testing.T) {
	t.Parallel()
	limits := api.Limits{
		PerDevice: ratelimit.New(1000, 1000, nil),
		PerPrefix: ratelimit.New(0.001, 3, nil),
		PerClient: ratelimit.New(1000, 1000, nil),
	}
	env := testenv.New(t, func(o *app.Options) { o.Limits = &limits })
	ctx := context.Background()
	const badKey = "osk_BBBBAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"
	prefix := auth.DisplayPrefix(badKey)
	list := func(key string) error {
		req := connect.NewRequest(&ownsandv1.ListDevicesRequest{OrganizationId: "01900000-0000-7000-8000-000000000000"})
		req.Header().Set("X-Forwarded-For", "192.0.2.1")
		_, err := env.Clients(key).Device.ListDevices(ctx, req)
		return err
	}
	for i := 0; i < 3; i++ {
		if err := list(badKey); testenv.Code(err) != connect.CodeUnauthenticated {
			t.Fatalf("attempt %d: %v", i, err)
		}
	}
	err := list(badKey)
	if testenv.Code(err) != connect.CodeResourceExhausted {
		t.Fatalf("after failures: %v", err)
	}
	var ce *connect.Error
	if !errorsAs(err, &ce) || len(ce.Details()) == 0 {
		t.Fatalf("missing retry detail: %v", err)
	}
	v, derr := ce.Details()[0].Value()
	if detail, ok := v.(*ownsandv1.ErrorDetail); derr != nil || !ok || detail.GetRetryAfter().AsDuration() <= 0 {
		t.Fatalf("retry detail = %v, %v", v, derr)
	}
	env.Clock.Advance(9 * time.Second)
	if err := list(prefix); testenv.Code(err) != connect.CodeResourceExhausted {
		t.Fatalf("bare prefix after failures: %v", err)
	}
	env.Clock.Advance(time.Second)
	if err := list(prefix); testenv.Code(err) != connect.CodeResourceExhausted {
		t.Fatalf("bare prefix after warning interval: %v", err)
	}

	logs := env.Logs.String()
	if strings.Contains(logs, badKey) {
		t.Fatal("logs contain the full API key")
	}
	var prefixes []string
	for line := range strings.SplitSeq(strings.TrimSpace(logs), "\n") {
		var record struct {
			Message string `json:"msg"`
			Level   string `json:"level"`
			Prefix  string `json:"key_prefix"`
			Client  string `json:"client_address"`
		}
		if err := json.Unmarshal([]byte(line), &record); err != nil {
			t.Fatal(err)
		}
		if record.Message == "api_key_prefix_rate_limited" {
			if record.Level != "WARN" || record.Client != "127.0.0.1" {
				t.Fatalf("prefix warning level = %q and client = %q", record.Level, record.Client)
			}
			prefixes = append(prefixes, record.Prefix)
		}
	}
	if !slices.Equal(prefixes, []string{prefix, "[redacted]"}) {
		t.Fatal("expected one display prefix warning and one redacted warning 10 seconds later")
	}
}

func TestValidAPIKeyAcceptedWhenPrefixIsRateLimited(t *testing.T) {
	t.Parallel()
	env := testenv.New(t, func(o *app.Options) {
		o.Limits.PerPrefix = ratelimit.New(0.001, 3, o.Now)
		// Organization setup accepts two invitations from the same client.
		o.Limits.PerClient = ratelimit.New(0.001, 6, o.Now)
	})
	org := env.NewOrg("alice")
	bad := env.Clients(otherAPIKeyWithSamePrefix(org.APIKey))
	for i := 0; i < 3; i++ {
		_, err := bad.Device.ListDevices(t.Context(), connect.NewRequest(&ownsandv1.ListDevicesRequest{OrganizationId: org.ID}))
		if testenv.Code(err) != connect.CodeUnauthenticated {
			t.Fatalf("failed validation %d: %v", i, err)
		}
	}
	_, err := bad.Device.ListDevices(t.Context(), connect.NewRequest(&ownsandv1.ListDevicesRequest{OrganizationId: org.ID}))
	if testenv.Code(err) != connect.CodeResourceExhausted {
		t.Fatalf("exhausted prefix: %v", err)
	}
	if _, err := env.Clients(org.APIKey).Device.ListDevices(t.Context(), connect.NewRequest(&ownsandv1.ListDevicesRequest{OrganizationId: org.ID})); err != nil {
		t.Fatalf("valid key with exhausted prefix: %v", err)
	}
}

func TestValidAPIKeyTakesNoRateLimitToken(t *testing.T) {
	t.Parallel()
	env := testenv.New(t, func(o *app.Options) {
		o.Limits.PerPrefix = ratelimit.New(0.001, 3, o.Now)
		// Organization setup accepts two invitations from the same client.
		o.Limits.PerClient = ratelimit.New(0.001, 5, o.Now)
	})
	org := env.NewOrg("alice")
	client := env.Clients(org.APIKey)
	for i := 0; i < 5; i++ {
		if _, err := client.Device.ListDevices(t.Context(), connect.NewRequest(&ownsandv1.ListDevicesRequest{OrganizationId: org.ID})); err != nil {
			t.Fatalf("valid key attempt %d: %v", i, err)
		}
	}
	bad := env.Clients(otherAPIKeyWithSamePrefix(org.APIKey))
	for i := 0; i < 3; i++ {
		_, err := bad.Device.ListDevices(t.Context(), connect.NewRequest(&ownsandv1.ListDevicesRequest{OrganizationId: org.ID}))
		if testenv.Code(err) != connect.CodeUnauthenticated {
			t.Fatalf("failed validation %d: %v", i, err)
		}
	}
	if _, err := client.Device.ListDevices(t.Context(), connect.NewRequest(&ownsandv1.ListDevicesRequest{OrganizationId: org.ID})); testenv.Code(err) != connect.CodeResourceExhausted {
		t.Fatalf("valid key from a rate-limited client: %v", err)
	}
}

func otherAPIKeyWithSamePrefix(key string) string {
	n := len(auth.DisplayPrefix(key))
	replacement := "A"
	if key[n] == 'A' {
		replacement = "B"
	}
	return key[:n] + replacement + key[n+1:]
}

func TestEnrollment(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	ctx := context.Background()
	org := env.NewOrg("alice")
	owner := org.OwnerClient
	agent := env.Clients("").Agent
	// newToken creates an enrollment token and returns its secret and its ID.
	newToken := func(ttl time.Duration) (string, string) {
		resp, err := owner.Device.CreateEnrollmentToken(ctx, connect.NewRequest(&ownsandv1.CreateEnrollmentTokenRequest{OrganizationId: org.ID, Ttl: durationpb.New(ttl)}))
		if err != nil {
			t.Fatal(err)
		}
		return resp.Msg.GetEnrollmentToken(), resp.Msg.GetToken().GetEnrollmentTokenId()
	}
	enroll := func(token string, pub ed25519.PublicKey) (*ownsandv1.EnrollResponse, error) {
		resp, err := agent.Enroll(ctx, connect.NewRequest(&ownsandv1.EnrollRequest{
			EnrollmentToken: token, PublicKey: pub, Name: "host", HostOs: ownsandv1.HostOs_HOST_OS_LINUX, Arch: ownsandv1.Arch_ARCH_AMD64, AgentVersion: "1.0.0",
		}))
		if err != nil {
			return nil, err
		}
		return resp.Msg, nil
	}
	pub, _, _ := ed25519.GenerateKey(rand.Reader)
	pub2, _, _ := ed25519.GenerateKey(rand.Reader)

	if _, err := owner.Device.CreateEnrollmentToken(ctx, connect.NewRequest(&ownsandv1.CreateEnrollmentTokenRequest{OrganizationId: org.ID, Ttl: durationpb.New(25 * time.Hour)})); testenv.Code(err) != connect.CodeInvalidArgument {
		t.Fatalf("ttl over 24h: %v", err)
	}
	token, usedID := newToken(time.Hour)
	if usedID == "" {
		t.Fatal("created token has no ID")
	}
	first, err := enroll(token, pub)
	if err != nil {
		t.Fatal(err)
	}
	if first.GetOrganizationId() != org.ID {
		t.Fatalf("organization = %s", first.GetOrganizationId())
	}
	// A retry with the same key returns the same device.
	again, err := enroll(token, pub)
	if err != nil || again.GetDeviceId() != first.GetDeviceId() {
		t.Fatalf("retry: %v, %v", again, err)
	}
	// Reuse with another key fails like a used token.
	if _, err := enroll(token, pub2); testenv.Code(err) != connect.CodeUnauthenticated {
		t.Fatalf("reuse: %v", err)
	}
	// Revoked token.
	revoked, pendingID := newToken(time.Hour)
	list, err := owner.Device.ListEnrollmentTokens(ctx, connect.NewRequest(&ownsandv1.ListEnrollmentTokensRequest{OrganizationId: org.ID}))
	if err != nil {
		t.Fatal(err)
	}
	listed := map[string]*ownsandv1.EnrollmentToken{}
	for _, tk := range list.Msg.GetTokens() {
		listed[tk.GetEnrollmentTokenId()] = tk
	}
	// The list must contain the used token with its device, and the pending token.
	usedRow, ok := listed[usedID]
	if !ok {
		t.Fatalf("used token %s missing from the list", usedID)
	}
	if usedRow.GetState() != ownsandv1.EnrollmentTokenState_ENROLLMENT_TOKEN_STATE_USED {
		t.Fatalf("used token state = %v", usedRow.GetState())
	}
	if usedRow.GetDeviceId() != first.GetDeviceId() {
		t.Fatalf("used token device = %s, want %s", usedRow.GetDeviceId(), first.GetDeviceId())
	}
	if _, err := owner.Device.RevokeEnrollmentToken(ctx, connect.NewRequest(&ownsandv1.RevokeEnrollmentTokenRequest{OrganizationId: org.ID, EnrollmentTokenId: usedID})); testenv.Code(err) != connect.CodeFailedPrecondition {
		t.Fatalf("revoke used token: %v", err)
	}
	pendingRow, ok := listed[pendingID]
	if !ok {
		t.Fatalf("pending token %s missing from the list", pendingID)
	}
	if pendingRow.GetState() != ownsandv1.EnrollmentTokenState_ENROLLMENT_TOKEN_STATE_PENDING {
		t.Fatalf("pending token state = %v", pendingRow.GetState())
	}
	if _, err := owner.Device.RevokeEnrollmentToken(ctx, connect.NewRequest(&ownsandv1.RevokeEnrollmentTokenRequest{OrganizationId: org.ID, EnrollmentTokenId: pendingID})); err != nil {
		t.Fatal(err)
	}
	if _, err := enroll(revoked, pub2); testenv.Code(err) != connect.CodeUnauthenticated {
		t.Fatalf("revoked: %v", err)
	}
	// Expired token.
	expired, _ := newToken(time.Minute)
	env.Clock.Advance(2 * time.Minute)
	if _, err := enroll(expired, pub2); testenv.Code(err) != connect.CodeUnauthenticated {
		t.Fatalf("expired: %v", err)
	}
	// Garbage token and bad key.
	if _, err := enroll("ose_nope", pub2); testenv.Code(err) != connect.CodeUnauthenticated {
		t.Fatalf("garbage: %v", err)
	}
	shortKeyToken, _ := newToken(time.Hour)
	if _, err := enroll(shortKeyToken, pub2[:10]); testenv.Code(err) != connect.CodeInvalidArgument {
		t.Fatalf("short key: %v", err)
	}
	// The new device starts with zero limits and 100 percent overcommit.
	dev, err := owner.Device.GetDevice(ctx, connect.NewRequest(&ownsandv1.GetDeviceRequest{OrganizationId: org.ID, DeviceId: first.GetDeviceId()}))
	if err != nil {
		t.Fatal(err)
	}
	l := dev.Msg.GetDevice().GetLimits()
	if l.GetVcpuCount() != 0 || l.GetVcpuOvercommitPercent() != 100 || dev.Msg.GetDevice().GetState() != ownsandv1.DeviceState_DEVICE_STATE_OFFLINE {
		t.Fatalf("new device = %v", dev.Msg.GetDevice())
	}
}

func TestDeviceAuthenticationAndRemoval(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	ctx := context.Background()
	org := env.NewOrg("alice")
	dev := env.EnrollDevice(org.ID, org.OwnerClient, ownsandv1.HostOs_HOST_OS_LINUX, ownsandv1.Arch_ARCH_AMD64)
	agent := env.Clients("").Agent

	resp, err := env.Authenticate(dev)
	if err != nil {
		t.Fatal(err)
	}
	s := resp.GetSession()
	if !strings.HasPrefix(s.GetDeviceSessionCredential(), "osd_") || s.GetExpiresIn().AsDuration() != 15*time.Minute || s.GetOrganizationId() != org.ID {
		t.Fatalf("session = %v", s)
	}

	// A nonce is single-use, bound to the device and to the purpose label.
	ch, _ := agent.CreateChallenge(ctx, connect.NewRequest(&ownsandv1.CreateChallengeRequest{DeviceId: dev.ID}))
	nonce := ch.Msg.GetNonce()
	req := &ownsandv1.AuthenticateRequest{DeviceId: dev.ID, Nonce: nonce, Signature: dev.Sign(auth.PurposeConfirmRemoval, nonce), StateEpoch: dev.Epoch}
	if _, err := agent.Authenticate(ctx, connect.NewRequest(req)); testenv.Code(err) != connect.CodeUnauthenticated {
		t.Fatalf("wrong purpose: %v", err)
	}
	req.Signature = dev.Sign(auth.PurposeAuthenticate, nonce)
	if _, err := agent.Authenticate(ctx, connect.NewRequest(req)); err != nil {
		t.Fatal(err)
	}
	if _, err := agent.Authenticate(ctx, connect.NewRequest(req)); testenv.Code(err) != connect.CodeUnauthenticated {
		t.Fatalf("replay: %v", err)
	}
	// Expired nonce.
	ch, _ = agent.CreateChallenge(ctx, connect.NewRequest(&ownsandv1.CreateChallengeRequest{DeviceId: dev.ID}))
	env.Clock.Advance(61 * time.Second)
	nonce = ch.Msg.GetNonce()
	if _, err := agent.Authenticate(ctx, connect.NewRequest(&ownsandv1.AuthenticateRequest{DeviceId: dev.ID, Nonce: nonce, Signature: dev.Sign(auth.PurposeAuthenticate, nonce), StateEpoch: dev.Epoch})); testenv.Code(err) != connect.CodeUnauthenticated {
		t.Fatalf("expired nonce: %v", err)
	}
	// Unknown device.
	unknownID, _ := uuidv7.NewString()
	ghost := &testenv.Device{ID: unknownID, PrivateKey: dev.PrivateKey, Epoch: dev.Epoch}
	if _, err := env.Authenticate(ghost); testenv.Code(err) != connect.CodeNotFound {
		t.Fatalf("unknown device: %v", err)
	}
	// ConfirmRemoval before removal.
	confirm := func(d *testenv.Device) error {
		ch, err := agent.CreateChallenge(ctx, connect.NewRequest(&ownsandv1.CreateChallengeRequest{DeviceId: d.ID}))
		if err != nil {
			return err
		}
		_, err = agent.ConfirmRemoval(ctx, connect.NewRequest(&ownsandv1.ConfirmRemovalRequest{DeviceId: d.ID, Nonce: ch.Msg.GetNonce(), Signature: d.Sign(auth.PurposeConfirmRemoval, ch.Msg.GetNonce())}))
		return err
	}
	if err := confirm(dev); testenv.Code(err) != connect.CodeFailedPrecondition {
		t.Fatalf("confirm before removal: %v", err)
	}

	cred := env.SessionCredential(dev)
	removed, err := org.OwnerClient.Device.RemoveDevice(ctx, connect.NewRequest(&ownsandv1.RemoveDeviceRequest{OrganizationId: org.ID, DeviceId: dev.ID}))
	if err != nil || removed.Msg.GetDevice().GetState() != ownsandv1.DeviceState_DEVICE_STATE_REMOVED {
		t.Fatalf("remove: %v, %v", removed, err)
	}
	// The removal invalidated the session credential.
	if _, err := env.Clients(cred).Organization.GetOrganization(ctx, connect.NewRequest(&ownsandv1.GetOrganizationRequest{OrganizationId: org.ID})); testenv.Code(err) != connect.CodeUnauthenticated {
		t.Fatalf("removed device credential: %v", err)
	}
	// A removed device gets only the removal notice.
	resp, err = env.Authenticate(dev)
	if err != nil || resp.GetRemovalNotice() == nil || resp.GetSession() != nil {
		t.Fatalf("removed authenticate: %v, %v", resp, err)
	}
	if err := confirm(dev); err != nil {
		t.Fatalf("confirm removal: %v", err)
	}
	// After the confirmation the device is unknown.
	if err := confirm(dev); testenv.Code(err) != connect.CodeNotFound {
		t.Fatalf("confirm again: %v", err)
	}
	if _, err := env.Authenticate(dev); testenv.Code(err) != connect.CodeNotFound {
		t.Fatalf("authenticate after confirm: %v", err)
	}

	// Tombstone expiry: one year after the removal the device is unknown.
	dev2 := env.EnrollDevice(org.ID, org.OwnerClient, ownsandv1.HostOs_HOST_OS_LINUX, ownsandv1.Arch_ARCH_AMD64)
	if _, err := org.OwnerClient.Device.RemoveDevice(ctx, connect.NewRequest(&ownsandv1.RemoveDeviceRequest{OrganizationId: org.ID, DeviceId: dev2.ID})); err != nil {
		t.Fatal(err)
	}
	env.Clock.Advance(366 * 24 * time.Hour)
	if _, err := env.Authenticate(dev2); testenv.Code(err) != connect.CodeNotFound {
		t.Fatalf("expired tombstone: %v", err)
	}
}

func TestRemovedDeviceAfterOrganizationDeletion(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	ctx := context.Background()
	org := env.NewOrg("alice")
	dev := env.EnrollDevice(org.ID, org.OwnerClient, ownsandv1.HostOs_HOST_OS_LINUX, ownsandv1.Arch_ARCH_AMD64)
	// A sandbox and an exported snapshot record, written directly.
	sandboxID, _ := uuidv7.NewString()
	if _, err := env.DB.Pool.Exec(ctx, `INSERT INTO sandboxes (sandbox_id, organization_id, device_id, agent_state, vcpu_count, memory_mib, disk_gib,
		guest_os, host_os, arch, network_mode, idle_ttl_ms, max_ttl_ms, max_deadline, created_by_kind, created_by_id, create_time)
		VALUES ($1, $2, $3, 2, 1, 512, 1, 1, 1, 1, 1, 60000, 60000, now() + interval '1 hour', 1, 'alice', now())`, sandboxID, org.ID, dev.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := org.OwnerClient.Organization.DeleteOrganization(ctx, connect.NewRequest(&ownsandv1.DeleteOrganizationRequest{OrganizationId: org.ID})); err != nil {
		t.Fatal(err)
	}
	// The removal tombstone stays after the organization deletion.
	resp, err := env.Authenticate(dev)
	if err != nil || resp.GetRemovalNotice() == nil {
		t.Fatalf("authenticate after organization deletion: %v, %v", resp, err)
	}
	var audits, jobs, orgs int
	if err := env.DB.Pool.QueryRow(ctx, "SELECT count(*) FROM audit_events WHERE organization_id = $1 AND action = 18 AND end_reason = 5", org.ID).Scan(&audits); err != nil {
		t.Fatalf("count audit events: %v", err)
	}
	if err := env.DB.Pool.QueryRow(ctx, "SELECT count(*) FROM r2_cleanup_jobs WHERE prefix = $1", "organizations/"+org.ID+"/").Scan(&jobs); err != nil {
		t.Fatalf("count r2 cleanup jobs: %v", err)
	}
	if err := env.DB.Pool.QueryRow(ctx, "SELECT count(*) FROM organizations WHERE organization_id = $1", org.ID).Scan(&orgs); err != nil {
		t.Fatalf("count organizations: %v", err)
	}
	if audits != 1 || jobs != 1 || orgs != 0 {
		t.Fatalf("sandbox audits = %d, cleanup jobs = %d, organizations = %d", audits, jobs, orgs)
	}
	// The API key of the deleted organization no longer authenticates.
	if _, err := env.Clients(org.APIKey).Device.ListDevices(ctx, connect.NewRequest(&ownsandv1.ListDevicesRequest{OrganizationId: org.ID})); testenv.Code(err) != connect.CodeUnauthenticated {
		t.Fatalf("api key after deletion: %v", err)
	}
	if _, err := org.OwnerClient.Organization.GetOrganization(ctx, connect.NewRequest(&ownsandv1.GetOrganizationRequest{OrganizationId: org.ID})); testenv.Code(err) != connect.CodeNotFound {
		t.Fatalf("get after deletion: %v", err)
	}
}

// TestRemovedDeviceRowsHoldNoInventory removes one device with RemoveDevice
// and another with DeleteOrganization, and checks that both tombstones hold
// no inventory (also after a late capability and update-field write), keep
// their identity and expiry, and still answer the signed removal paths.
func TestRemovedDeviceRowsHoldNoInventory(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	ctx := context.Background()
	org := env.NewOrg("alice")
	viaRPC := env.EnrollDevice(org.ID, org.OwnerClient, ownsandv1.HostOs_HOST_OS_MACOS, ownsandv1.Arch_ARCH_ARM64)
	viaOrg := env.EnrollDevice(org.ID, org.OwnerClient, ownsandv1.HostOs_HOST_OS_LINUX, ownsandv1.Arch_ARCH_AMD64)
	keep := env.EnrollDevice(org.ID, org.OwnerClient, ownsandv1.HostOs_HOST_OS_LINUX, ownsandv1.Arch_ARCH_AMD64)
	for _, d := range []*testenv.Device{viaRPC, viaOrg, keep} {
		if _, err := org.OwnerClient.Device.UpdateDeviceLimits(ctx, connect.NewRequest(&ownsandv1.UpdateDeviceLimitsRequest{OrganizationId: org.ID, DeviceId: d.ID,
			Limits: &ownsandv1.DeviceLimits{VcpuCount: 8, MemoryMib: 4096, DiskGib: 100, VcpuOvercommitPercent: 150}})); err != nil {
			t.Fatal(err)
		}
		if _, err := env.DB.Pool.Exec(ctx, `UPDATE devices SET name = 'secret-name', agent_version = '2.3.4', update_state = 2, update_target_version = '2.4.0',
			update_offer_id = $2::text::uuid, pending_idle_since = now(), capabilities = '\x0a00', last_seen_time = now(), state_epoch = $2 WHERE device_id = $1`, d.ID, d.Epoch); err != nil {
			t.Fatal(err)
		}
	}
	inventoryRows := func(id string) (name, version, epoch string, limit, overcommit int32, caps, idle, seen bool) {
		t.Helper()
		if err := env.DB.Pool.QueryRow(ctx, `SELECT name, agent_version, state_epoch, limit_vcpu_count, vcpu_overcommit_percent,
			capabilities IS NOT NULL, pending_idle_since IS NOT NULL, last_seen_time IS NOT NULL FROM devices WHERE device_id = $1`, id).
			Scan(&name, &version, &epoch, &limit, &overcommit, &caps, &idle, &seen); err != nil {
			t.Fatal(err)
		}
		return
	}
	// The remaining inventory columns of a tombstone: host OS, architecture,
	// memory and disk limits and the update fields.
	type inventoryColumns struct {
		hostOS, arch, updateState int16
		memoryMiB, diskGiB        int64
		updateTarget              string
	}
	inventoryColumnsOf := func(id string) (c inventoryColumns) {
		t.Helper()
		if err := env.DB.Pool.QueryRow(ctx, `SELECT host_os, arch, limit_memory_mib, limit_disk_gib, update_state, update_target_version
			FROM devices WHERE device_id = $1`, id).Scan(&c.hostOS, &c.arch, &c.memoryMiB, &c.diskGiB, &c.updateState, &c.updateTarget); err != nil {
			t.Fatal(err)
		}
		return
	}
	if name, version, _, limit, _, caps, _, _ := inventoryRows(viaRPC.ID); name != "secret-name" || version != "2.3.4" || limit != 8 || !caps {
		t.Fatalf("active device before removal holds no inventory: %q %q %d %v", name, version, limit, caps)
	}
	// Every seeded column holds a non-neutral value before removal, so a
	// tombstone that keeps one of them fails the checks below.
	for _, d := range []*testenv.Device{viaRPC, viaOrg, keep} {
		if c := inventoryColumnsOf(d.ID); c.hostOS == 0 || c.arch == 0 || c.memoryMiB != 4096 || c.diskGiB != 100 || c.updateState != 2 || c.updateTarget != "2.4.0" {
			t.Fatalf("active device %s seed = %+v", d.ID, c)
		}
	}

	removed, err := org.OwnerClient.Device.RemoveDevice(ctx, connect.NewRequest(&ownsandv1.RemoveDeviceRequest{OrganizationId: org.ID, DeviceId: viaRPC.ID}))
	if err != nil {
		t.Fatal(err)
	}
	// The RemoveDevice response reads the tombstone: state and IDs stay, the
	// inventory fields are blank.
	rd := removed.Msg.GetDevice()
	if rd.GetState() != ownsandv1.DeviceState_DEVICE_STATE_REMOVED || rd.GetDeviceId() != viaRPC.ID || rd.GetOrganizationId() != org.ID ||
		rd.GetName() != "" || rd.GetAgentVersion() != "" || rd.GetCapabilities() != nil || rd.GetLimits().GetVcpuCount() != 0 || rd.GetEffectiveVcpuLimit() != 0 ||
		rd.GetHostOs() != ownsandv1.HostOs_HOST_OS_UNSPECIFIED || rd.GetArch() != ownsandv1.Arch_ARCH_UNSPECIFIED ||
		rd.GetLimits().GetMemoryMib() != 0 || rd.GetLimits().GetDiskGib() != 0 ||
		rd.GetUpdateState() != ownsandv1.AgentUpdateState_AGENT_UPDATE_STATE_UNSPECIFIED {
		t.Fatalf("RemoveDevice response = %v", rd)
	}
	// ListDevices(state=REMOVED) shows the same blank tombstone.
	removedState := ownsandv1.DeviceState_DEVICE_STATE_REMOVED
	list, err := org.OwnerClient.Device.ListDevices(ctx, connect.NewRequest(&ownsandv1.ListDevicesRequest{OrganizationId: org.ID, State: &removedState}))
	if err != nil || len(list.Msg.GetDevices()) != 1 || list.Msg.GetDevices()[0].GetName() != "" || list.Msg.GetDevices()[0].GetDeviceId() != viaRPC.ID {
		t.Fatalf("ListDevices(removed) = %v, %v", list, err)
	}
	if ld := list.Msg.GetDevices()[0]; ld.GetHostOs() != ownsandv1.HostOs_HOST_OS_UNSPECIFIED || ld.GetArch() != ownsandv1.Arch_ARCH_UNSPECIFIED ||
		ld.GetLimits().GetMemoryMib() != 0 || ld.GetLimits().GetDiskGib() != 0 || ld.GetUpdateState() != ownsandv1.AgentUpdateState_AGENT_UPDATE_STATE_UNSPECIFIED {
		t.Fatalf("ListDevices(removed) inventory = %v", ld)
	}

	// A late capability report, update fields and built images on the
	// tombstone cannot restore inventory.
	if _, err := env.DB.Pool.Exec(ctx, `UPDATE devices SET capabilities = '\x0a00', update_state = 2, update_target_version = '9.9.9', name = 'late',
		limit_vcpu_count = 16, limit_memory_mib = 8192, limit_disk_gib = 200, host_os = 1, arch = 1,
		last_seen_time = now(), update_offer_id = $2 WHERE device_id = $1`, viaRPC.ID, viaRPC.Epoch); err != nil {
		t.Fatal(err)
	}
	if _, err := org.OwnerClient.Organization.DeleteOrganization(ctx, connect.NewRequest(&ownsandv1.DeleteOrganizationRequest{OrganizationId: org.ID})); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{viaRPC.ID, viaOrg.ID, keep.ID} {
		name, version, epoch, limit, overcommit, caps, idle, seen := inventoryRows(id)
		if name != "" || version != "" || epoch != "" || limit != 0 || overcommit != 100 || caps || idle || seen {
			t.Fatalf("tombstone %s holds inventory: %q %q %q %d %d %v %v %v", id, name, version, epoch, limit, overcommit, caps, idle, seen)
		}
		if c := inventoryColumnsOf(id); c != (inventoryColumns{}) {
			t.Fatalf("tombstone %s holds inventory columns: %+v", id, c)
		}
		var state int16
		var key []byte
		var orgID string
		var removeTime, expire *time.Time
		var hasUpdateOffer bool
		if err := env.DB.Pool.QueryRow(ctx, "SELECT state, public_key, organization_id::text, remove_time, tombstone_expire_time, update_offer_id IS NOT NULL FROM devices WHERE device_id = $1", id).
			Scan(&state, &key, &orgID, &removeTime, &expire, &hasUpdateOffer); err != nil {
			t.Fatal(err)
		}
		if hasUpdateOffer {
			t.Fatalf("tombstone %s holds an update offer", id)
		}
		if ownsandv1.DeviceState(state) != ownsandv1.DeviceState_DEVICE_STATE_REMOVED || len(key) != 32 || orgID != org.ID || removeTime == nil || expire == nil {
			t.Fatalf("tombstone %s identity: state %d, key %d bytes, org %s, remove %v, expire %v", id, state, len(key), orgID, removeTime, expire)
		}
	}

	// The removal notice and the signed confirmation work on a scrubbed row.
	for _, d := range []*testenv.Device{viaRPC, viaOrg} {
		resp, err := env.Authenticate(d)
		if err != nil || resp.GetRemovalNotice() == nil || resp.GetSession() != nil {
			t.Fatalf("authenticate removed device %s: %v, %v", d.ID, resp, err)
		}
	}
	agent := env.Clients("").Agent
	ch, err := agent.CreateChallenge(ctx, connect.NewRequest(&ownsandv1.CreateChallengeRequest{DeviceId: viaRPC.ID}))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := agent.ConfirmRemoval(ctx, connect.NewRequest(&ownsandv1.ConfirmRemovalRequest{DeviceId: viaRPC.ID, Nonce: ch.Msg.GetNonce(),
		Signature: viaRPC.Sign(auth.PurposeConfirmRemoval, ch.Msg.GetNonce())})); err != nil {
		t.Fatalf("confirm removal: %v", err)
	}
	var left int
	if err := env.DB.Pool.QueryRow(ctx, "SELECT count(*) FROM devices WHERE device_id = $1", viaRPC.ID).Scan(&left); err != nil || left != 0 {
		t.Fatalf("tombstone rows after confirmation = %d, %v", left, err)
	}
	// An unconfirmed tombstone still expires.
	env.Clock.Advance(366 * 24 * time.Hour)
	if _, err := env.Authenticate(viaOrg); testenv.Code(err) != connect.CodeNotFound {
		t.Fatalf("expired tombstone: %v", err)
	}
}

func TestDeviceLimitsAndAllocation(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	ctx := context.Background()
	org := env.NewOrg("alice")
	dev := env.EnrollDevice(org.ID, org.OwnerClient, ownsandv1.HostOs_HOST_OS_MACOS, ownsandv1.Arch_ARCH_ARM64)
	update := func(l *ownsandv1.DeviceLimits) (*ownsandv1.Device, error) {
		resp, err := org.OwnerClient.Device.UpdateDeviceLimits(ctx, connect.NewRequest(&ownsandv1.UpdateDeviceLimitsRequest{OrganizationId: org.ID, DeviceId: dev.ID, Limits: l}))
		if err != nil {
			return nil, err
		}
		return resp.Msg.GetDevice(), nil
	}
	// A newly enrolled device has zero limits and reports a zero effective limit.
	fresh, err := org.OwnerClient.Device.GetDevice(ctx, connect.NewRequest(&ownsandv1.GetDeviceRequest{OrganizationId: org.ID, DeviceId: dev.ID}))
	if err != nil {
		t.Fatal(err)
	}
	if fresh.Msg.GetDevice().GetEffectiveVcpuLimit() != 0 || fresh.Msg.GetDevice().GetEffectiveVcpuLimitCount() != 0 {
		t.Fatalf("new device effective = %d / %d", fresh.Msg.GetDevice().GetEffectiveVcpuLimit(), fresh.Msg.GetDevice().GetEffectiveVcpuLimitCount())
	}
	for _, bad := range []int32{0, 99, 110, 425, 50} {
		if _, err := update(&ownsandv1.DeviceLimits{VcpuCount: 8, MemoryMib: 1024, DiskGib: 10, VcpuOvercommitPercent: bad}); testenv.Code(err) != connect.CodeInvalidArgument {
			t.Fatalf("overcommit %d: %v", bad, err)
		}
	}
	d, err := update(&ownsandv1.DeviceLimits{VcpuCount: 5, MemoryMib: 1024, DiskGib: 10, VcpuOvercommitPercent: 150})
	if err != nil {
		t.Fatal(err)
	}
	if d.GetEffectiveVcpuLimit() != 7 || d.GetEffectiveVcpuLimitCount() != 7 { // floor(5 * 150 / 100)
		t.Fatalf("effective vcpu = %d / %d", d.GetEffectiveVcpuLimit(), d.GetEffectiveVcpuLimitCount())
	}
	// A limit that exceeds the int32 range is exact in the int64 field and
	// capped in the legacy field, on the update, get and list responses.
	// The last case restores the limits of the allocation checks below.
	wide := []struct {
		vcpu, percent int32
		count         int64
		legacy        int32
	}{
		{536870912, 400, 2147483648, math.MaxInt32},
		{math.MaxInt32, 400, 8589934588, math.MaxInt32},
		{math.MaxInt32, 100, math.MaxInt32, math.MaxInt32},
		{5, 150, 7, 7},
	}
	for _, tc := range wide {
		big, err := update(&ownsandv1.DeviceLimits{VcpuCount: tc.vcpu, MemoryMib: 1024, DiskGib: 10, VcpuOvercommitPercent: tc.percent})
		if err != nil {
			t.Fatalf("update %d at %d: %v", tc.vcpu, tc.percent, err)
		}
		got, err := org.OwnerClient.Device.GetDevice(ctx, connect.NewRequest(&ownsandv1.GetDeviceRequest{OrganizationId: org.ID, DeviceId: dev.ID}))
		if err != nil {
			t.Fatal(err)
		}
		list, err := org.OwnerClient.Device.ListDevices(ctx, connect.NewRequest(&ownsandv1.ListDevicesRequest{OrganizationId: org.ID}))
		if err != nil || len(list.Msg.GetDevices()) != 1 {
			t.Fatalf("list: %v, %v", list, err)
		}
		for name, d := range map[string]*ownsandv1.Device{"update": big, "get": got.Msg.GetDevice(), "list": list.Msg.GetDevices()[0]} {
			if d.GetEffectiveVcpuLimitCount() != tc.count || d.GetEffectiveVcpuLimit() != tc.legacy {
				t.Errorf("%s %d vCPU at %d percent: count = %d, legacy = %d, want %d, %d", name, tc.vcpu, tc.percent, d.GetEffectiveVcpuLimitCount(), d.GetEffectiveVcpuLimit(), tc.count, tc.legacy)
			}
		}
	}
	// Both active guest OSes contribute resources. Only active macOS guests
	// contribute to the macOS guest count.
	for _, sandbox := range []struct {
		state   ownsandv1.SandboxState
		guestOS ownsandv1.GuestOs
	}{
		{ownsandv1.SandboxState_SANDBOX_STATE_CREATING, ownsandv1.GuestOs_GUEST_OS_MACOS},
		{ownsandv1.SandboxState_SANDBOX_STATE_RUNNING, ownsandv1.GuestOs_GUEST_OS_LINUX},
		{ownsandv1.SandboxState_SANDBOX_STATE_PAUSED, ownsandv1.GuestOs_GUEST_OS_MACOS},
		{ownsandv1.SandboxState_SANDBOX_STATE_DELETING, ownsandv1.GuestOs_GUEST_OS_LINUX},
		{ownsandv1.SandboxState_SANDBOX_STATE_DELETED, ownsandv1.GuestOs_GUEST_OS_MACOS},
		{ownsandv1.SandboxState_SANDBOX_STATE_FAILED, ownsandv1.GuestOs_GUEST_OS_MACOS},
	} {
		id, _ := uuidv7.NewString()
		if _, err := env.DB.Pool.Exec(ctx, `INSERT INTO sandboxes (sandbox_id, organization_id, device_id, agent_state, vcpu_count, memory_mib, disk_gib,
			guest_os, host_os, arch, network_mode, idle_ttl_ms, max_ttl_ms, max_deadline, created_by_kind, created_by_id, create_time)
			VALUES ($1, $2, $3, $4, 2, 100, 1, $5, 2, 2, 1, 60000, 60000, now(), 1, 'alice', now())`, id, org.ID, dev.ID, sandbox.state, sandbox.guestOS); err != nil {
			t.Fatal(err)
		}
	}
	got, err := org.OwnerClient.Device.GetDevice(ctx, connect.NewRequest(&ownsandv1.GetDeviceRequest{OrganizationId: org.ID, DeviceId: dev.ID}))
	if err != nil {
		t.Fatal(err)
	}
	a := got.Msg.GetDevice().GetAllocation()
	if a.GetVcpuCount() != 8 || a.GetMemoryMib() != 400 || a.GetDiskGib() != 4 {
		t.Errorf("allocation = %v, want 8 vCPUs, 400 MiB and 4 GiB", a)
	}
	if count := a.GetMacosGuestCount(); count != 2 {
		t.Errorf("macOS guest count = %d, want 2", count)
	}
	var events int
	_ = env.DB.Pool.QueryRow(ctx, "SELECT count(*) FROM control_events WHERE kind = 4 AND device_id = $1", dev.ID).Scan(&events)
	if want := 1 + len(wide); events != want { // every accepted update writes one
		t.Fatalf("config events = %d, want %d", events, want)
	}
}

func TestAgentVersionPolicy(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	ctx := context.Background()
	org := env.NewOrg("alice")
	if _, err := env.DB.Pool.Exec(ctx, "INSERT INTO agent_releases (version, host_os, arch, is_default, revoked) VALUES ('1.0.0', 1, 1, false, true), ('1.1.0', 1, 1, true, false)"); err != nil {
		t.Fatal(err)
	}
	dc := org.OwnerClient.Device
	policy, err := dc.GetAgentVersionPolicy(ctx, connect.NewRequest(&ownsandv1.GetAgentVersionPolicyRequest{OrganizationId: org.ID}))
	if err != nil || policy.Msg.GetPolicy().GetMode() != ownsandv1.AgentVersionPolicyMode_AGENT_VERSION_POLICY_MODE_FOLLOW_DEFAULT {
		t.Fatalf("default policy: %v, %v", policy, err)
	}
	if _, err := dc.UpdateAgentVersionPolicy(ctx, connect.NewRequest(&ownsandv1.UpdateAgentVersionPolicyRequest{OrganizationId: org.ID, Mode: ownsandv1.AgentVersionPolicyMode_AGENT_VERSION_POLICY_MODE_PIN, PinnedVersion: "1.0.0"})); testenv.Code(err) != connect.CodeInvalidArgument {
		t.Fatalf("pin revoked: %v", err)
	}
	if _, err := dc.UpdateAgentVersionPolicy(ctx, connect.NewRequest(&ownsandv1.UpdateAgentVersionPolicyRequest{OrganizationId: org.ID, Mode: ownsandv1.AgentVersionPolicyMode_AGENT_VERSION_POLICY_MODE_PIN})); testenv.Code(err) != connect.CodeInvalidArgument {
		t.Fatalf("pin without version: %v", err)
	}
	if _, err := dc.UpdateAgentVersionPolicy(ctx, connect.NewRequest(&ownsandv1.UpdateAgentVersionPolicyRequest{OrganizationId: org.ID})); testenv.Code(err) != connect.CodeInvalidArgument {
		t.Fatalf("unspecified mode: %v", err)
	}
	updated, err := dc.UpdateAgentVersionPolicy(ctx, connect.NewRequest(&ownsandv1.UpdateAgentVersionPolicyRequest{OrganizationId: org.ID, Mode: ownsandv1.AgentVersionPolicyMode_AGENT_VERSION_POLICY_MODE_PIN, PinnedVersion: "1.1.0"}))
	if err != nil || updated.Msg.GetPolicy().GetPinnedVersion() != "1.1.0" || updated.Msg.GetPolicy().GetUpdatedBy().GetId() != org.Owner {
		t.Fatalf("pin: %v, %v", updated, err)
	}
}

// TestAuditAndLogRedaction checks that audit events are written for admin
// actions and that no secret appears in the logs or the audit table.
func TestAuditAndLogRedaction(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	ctx := context.Background()
	org := env.NewOrg("alice")
	dev := env.EnrollDevice(org.ID, org.OwnerClient, ownsandv1.HostOs_HOST_OS_LINUX, ownsandv1.Arch_ARCH_AMD64)
	cred := env.SessionCredential(dev)
	tok, err := org.OwnerClient.Device.CreateEnrollmentToken(ctx, connect.NewRequest(&ownsandv1.CreateEnrollmentTokenRequest{OrganizationId: org.ID, Ttl: durationpb.New(time.Hour)}))
	if err != nil {
		t.Fatalf("create enrollment token: %v", err)
	}
	inv, err := org.OwnerClient.Member.CreateInvitation(ctx, connect.NewRequest(&ownsandv1.CreateInvitationRequest{OrganizationId: org.ID, Role: ownsandv1.Role_ROLE_MEMBER}))
	if err != nil {
		t.Fatalf("create invitation: %v", err)
	}

	// The same five synthetic credentials are checked against the logs and
	// against every column of each audit row. Failure messages name only the
	// credential category, never the value or the row.
	secrets := []struct{ name, value string }{
		{"api key", org.APIKey},
		{"device credential", cred},
		{"enrollment token", tok.Msg.GetEnrollmentToken()},
		{"invitation", inv.Msg.GetInvitationSecret()},
		{"user token", testenv.UserToken(org.Owner)},
	}
	for _, s := range secrets {
		if s.value == "" {
			t.Fatalf("%s is empty", s.name)
		}
	}

	logs := env.Logs.String()
	for _, s := range secrets {
		if strings.Contains(logs, s.value) {
			t.Fatalf("%s appears in the logs", s.name)
		}
	}
	if !strings.Contains(logs, `"procedure":"/delino.ownsand.v1.OrganizationService/CreateOrganization"`) {
		t.Fatalf("missing RPC log record")
	}
	// to_jsonb serializes every column of the row, so a credential stored in
	// any text column (actor_id, target_id, request_id, ...) is detected.
	rows, err := env.DB.Pool.Query(ctx, "SELECT action, to_jsonb(audit_events)::text FROM audit_events WHERE organization_id = $1 ORDER BY create_time, audit_event_id", org.ID)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	seen := map[ownsandv1.AuditAction]int{}
	for rows.Next() {
		var a int16
		var row string
		if err := rows.Scan(&a, &row); err != nil {
			t.Fatalf("scan audit row: %v", err)
		}
		for _, s := range secrets {
			if strings.Contains(row, s.value) {
				t.Fatalf("%s appears in an audit row with action %v", s.name, ownsandv1.AuditAction(a))
			}
		}
		seen[ownsandv1.AuditAction(a)]++
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("iterate audit rows: %v", err)
	}
	for _, want := range []ownsandv1.AuditAction{
		ownsandv1.AuditAction_AUDIT_ACTION_ORGANIZATION_CREATED,
		ownsandv1.AuditAction_AUDIT_ACTION_INVITATION_CREATED,
		ownsandv1.AuditAction_AUDIT_ACTION_MEMBER_JOINED,
		ownsandv1.AuditAction_AUDIT_ACTION_API_KEY_CREATED,
		ownsandv1.AuditAction_AUDIT_ACTION_ENROLLMENT_TOKEN_CREATED,
		ownsandv1.AuditAction_AUDIT_ACTION_DEVICE_ENROLLED,
	} {
		if seen[want] == 0 {
			t.Fatalf("missing audit action %v (have %v)", want, seen)
		}
	}
}

func TestChallengeRateLimit(t *testing.T) {
	t.Parallel()
	env := testenv.New(t, clientBucketLimits)
	ctx := context.Background()
	id, _ := uuidv7.NewString()
	agent := fromAddress(env, "", "192.0.2.1").Agent
	for i := 0; i < 2; i++ {
		if _, err := agent.CreateChallenge(ctx, connect.NewRequest(&ownsandv1.CreateChallengeRequest{DeviceId: id})); err != nil {
			t.Fatal(err)
		}
	}
	other, _ := uuidv7.NewString()
	if _, err := agent.CreateChallenge(ctx, connect.NewRequest(&ownsandv1.CreateChallengeRequest{DeviceId: other})); rateLimitRetry(t, err) <= 0 {
		t.Fatalf("third challenge: %v", err)
	}
	if _, err := agent.Authenticate(ctx, connect.NewRequest(&ownsandv1.AuthenticateRequest{DeviceId: id})); rateLimitRetry(t, err) <= 0 {
		t.Fatalf("authenticate on exhausted client bucket: %v", err)
	}
	if _, err := agent.ConfirmRemoval(ctx, connect.NewRequest(&ownsandv1.ConfirmRemovalRequest{DeviceId: id})); rateLimitRetry(t, err) <= 0 {
		t.Fatalf("confirm removal on exhausted client bucket: %v", err)
	}
}

func TestSignedDeviceRPCFailureLimit(t *testing.T) {
	t.Parallel()
	env := testenv.New(t, func(o *app.Options) {
		o.Limits = &api.Limits{
			PerDevice: ratelimit.New(0.001, 3, o.Now),
			PerPrefix: ratelimit.New(1000, 1000, o.Now),
			PerClient: ratelimit.New(1000, 1000, o.Now),
		}
	})
	ctx := t.Context()
	org := env.NewOrg("alice")
	agent := env.Clients("").Agent
	for _, purpose := range []string{auth.PurposeAuthenticate, auth.PurposeConfirmRemoval} {
		t.Run(purpose, func(t *testing.T) {
			enroll := func(t *testing.T) *testenv.Device {
				t.Helper()
				dev := env.EnrollDeviceT(t, org.ID, org.OwnerClient, ownsandv1.HostOs_HOST_OS_LINUX, ownsandv1.Arch_ARCH_AMD64)
				if purpose == auth.PurposeConfirmRemoval {
					if _, err := org.OwnerClient.Device.RemoveDevice(ctx, connect.NewRequest(&ownsandv1.RemoveDeviceRequest{OrganizationId: org.ID, DeviceId: dev.ID})); err != nil {
						t.Fatal(err)
					}
				}
				return dev
			}
			challenge := func(t *testing.T, dev *testenv.Device) []byte {
				t.Helper()
				resp, err := agent.CreateChallenge(ctx, connect.NewRequest(&ownsandv1.CreateChallengeRequest{DeviceId: dev.ID}))
				if err != nil {
					t.Fatal(err)
				}
				return resp.Msg.GetNonce()
			}
			call := func(ctx context.Context, dev *testenv.Device, nonce, signature []byte) error {
				if purpose == auth.PurposeConfirmRemoval {
					_, err := agent.ConfirmRemoval(ctx, connect.NewRequest(&ownsandv1.ConfirmRemovalRequest{DeviceId: dev.ID, Nonce: nonce, Signature: signature}))
					return err
				}
				resp, err := agent.Authenticate(ctx, connect.NewRequest(&ownsandv1.AuthenticateRequest{DeviceId: dev.ID, Nonce: nonce, Signature: signature, StateEpoch: dev.Epoch}))
				if err == nil && resp.Msg.GetSession().GetDeviceSessionCredential() == "" {
					return errors.New("authentication returned no session credential")
				}
				return err
			}
			t.Run("valid proof leaves the last failure token", func(t *testing.T) {
				dev := enroll(t)
				invalidNonce := func() {
					t.Helper()
					if err := call(ctx, dev, nil, nil); testenv.Code(err) != connect.CodeUnauthenticated {
						t.Fatalf("invalid nonce with a failure token available: %v", err)
					}
				}
				invalidNonce()
				invalidNonce()
				nonce := challenge(t, dev)
				if err := call(ctx, dev, nonce, dev.Sign(purpose, nonce)); err != nil {
					t.Fatalf("valid signature with one failure token left: %v", err)
				}
				// Nonce validation still charges the bucket after ConfirmRemoval deletes the tombstone.
				invalidNonce()
				if err := call(ctx, dev, nil, nil); rateLimitRetry(t, err) <= 0 {
					t.Fatalf("invalid nonce with an empty failure bucket: want a retry delay, got %v", err)
				}
			})
			dev := enroll(t)
			nonce := challenge(t, dev)
			badSignature := dev.Sign(purpose, nonce)
			badSignature[0] ^= 1
			t.Run("invalid signatures do not wait for a row lock", func(t *testing.T) {
				tx, err := env.DB.Pool.Begin(ctx)
				if err != nil {
					t.Fatal(err)
				}
				defer tx.Rollback(context.Background())
				if _, err := tx.Exec(ctx, "SELECT 1 FROM devices WHERE device_id = $1 FOR UPDATE", dev.ID); err != nil {
					t.Fatal(err)
				}
				lockCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
				defer cancel()
				if err := call(lockCtx, dev, nonce, badSignature); testenv.Code(err) != connect.CodeUnauthenticated {
					t.Fatalf("invalid signature while the device row is locked: %v", err)
				}
			})
			for i := 1; i < 10; i++ {
				err := call(ctx, dev, nonce, badSignature)
				if i < 3 && testenv.Code(err) != connect.CodeUnauthenticated {
					t.Fatalf("invalid signature %d: %v", i+1, err)
				}
				if i >= 3 && rateLimitRetry(t, err) <= 0 {
					t.Fatalf("invalid signature %d: want a retry delay, got %v", i+1, err)
				}
			}
			nonce = challenge(t, dev)
			if err := call(ctx, dev, nonce, dev.Sign(purpose, nonce)); err != nil {
				t.Fatalf("valid signature with an exhausted failure bucket: %v", err)
			}
			if purpose == auth.PurposeConfirmRemoval {
				var exists bool
				if err := env.DB.Pool.QueryRow(ctx, "SELECT EXISTS (SELECT 1 FROM devices WHERE device_id = $1)", dev.ID).Scan(&exists); err != nil || exists {
					t.Fatalf("tombstone remains: %t, lookup error: %v", exists, err)
				}
			}
		})
	}
}

// clientBucketLimits returns limits with a two-token client bucket that
// refills one token per second on the test clock and generous per-device and
// per-prefix limits, so only the shared per-client bucket can reject.
func clientBucketLimits(o *app.Options) {
	o.ClientAddressMode = clientaddr.ModeVerifiedProxy
	o.Limits = &api.Limits{
		PerDevice: ratelimit.New(1000, 1000, o.Now),
		PerPrefix: ratelimit.New(1000, 1000, o.Now),
		PerClient: ratelimit.New(1, 2, o.Now),
	}
}

// fromAddress returns clients whose requests carry the proxy-appended client
// address addr.
func fromAddress(env *testenv.Env, token, addr string) *testenv.Clients {
	return env.ClientsWith(token, http.Header{"X-Forwarded-For": []string{addr}})
}

// rateLimitRetry returns the retry delay of a resource_exhausted error, or 0
// when err is another error.
func rateLimitRetry(t *testing.T, err error) time.Duration {
	t.Helper()
	var ce *connect.Error
	if testenv.Code(err) != connect.CodeResourceExhausted || !errorsAs(err, &ce) || len(ce.Details()) == 0 {
		return 0
	}
	v, derr := ce.Details()[0].Value()
	detail, ok := v.(*ownsandv1.ErrorDetail)
	if derr != nil || !ok {
		t.Fatalf("retry detail = %v, %v", v, derr)
	}
	return detail.GetRetryAfter().AsDuration()
}

// TestClientRateLimitSharedBucket checks that device RPCs, AcceptInvitation
// and failed API key validations draw from one per-client-address bucket.
func TestClientRateLimitSharedBucket(t *testing.T) {
	t.Parallel()
	env := testenv.New(t, clientBucketLimits)
	ctx := context.Background()
	org := env.NewOrg("alice")
	newInvitation := func() string {
		inv, err := org.OwnerClient.Member.CreateInvitation(ctx, connect.NewRequest(&ownsandv1.CreateInvitationRequest{OrganizationId: org.ID, Role: ownsandv1.Role_ROLE_MEMBER}))
		if err != nil {
			t.Fatal(err)
		}
		return inv.Msg.GetInvitationSecret()
	}
	users := 0
	// Each category makes one request that passes its other limits. It returns
	// the error of the request and whether the request is otherwise eligible.
	type category struct {
		name string
		call func(addr string) error
		// ok reports whether err is the answer of a request that the limiter let
		// through.
		ok func(err error) bool
	}
	categories := []category{
		{"device RPC", func(addr string) error {
			id, _ := uuidv7.NewString()
			_, err := fromAddress(env, "", addr).Agent.CreateChallenge(ctx, connect.NewRequest(&ownsandv1.CreateChallengeRequest{DeviceId: id}))
			return err
		}, func(err error) bool { return err == nil }},
		{"AcceptInvitation", func(addr string) error {
			users++
			secret := newInvitation()
			_, err := fromAddress(env, testenv.UserToken(fmt.Sprintf("joiner-%d", users)), addr).Member.AcceptInvitation(ctx, connect.NewRequest(&ownsandv1.AcceptInvitationRequest{InvitationSecret: secret}))
			return err
		}, func(err error) bool { return err == nil }},
		{"failed API key validation", func(addr string) error {
			_, err := fromAddress(env, "osk_BBBBAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA", addr).Device.ListDevices(ctx, connect.NewRequest(&ownsandv1.ListDevicesRequest{OrganizationId: org.ID}))
			return err
		}, func(err error) bool { return testenv.Code(err) == connect.CodeUnauthenticated }},
	}
	orders := [][3]int{{0, 1, 2}, {0, 2, 1}, {1, 0, 2}, {1, 2, 0}, {2, 0, 1}, {2, 1, 0}}
	for n, order := range orders {
		addr := fmt.Sprintf("203.0.113.%d", n+1)
		first, second, third := categories[order[0]], categories[order[1]], categories[order[2]]
		t.Run(first.name+" then "+second.name+" then "+third.name, func(t *testing.T) {
			for _, c := range []category{first, second} {
				if err := c.call(addr); !c.ok(err) {
					t.Fatalf("%s before exhaustion: %v", c.name, err)
				}
			}
			err := third.call(addr)
			retry := rateLimitRetry(t, err)
			if retry <= 0 {
				t.Fatalf("%s after two other categories: want resource_exhausted with positive retry_after, got %v", third.name, err)
			}
			// The rejected request took no token: one second on the fixed clock
			// refills exactly one.
			env.Clock.Advance(retry)
			if err := third.call(addr); !third.ok(err) {
				t.Fatalf("%s after waiting %s: %v", third.name, retry, err)
			}
		})
	}

	t.Run("other address keeps its allowance", func(t *testing.T) {
		const exhausted, other = "198.51.100.1", "198.51.100.2"
		for _, c := range categories[:2] {
			if err := c.call(exhausted); !c.ok(err) {
				t.Fatalf("%s: %v", c.name, err)
			}
		}
		if rateLimitRetry(t, categories[2].call(exhausted)) <= 0 {
			t.Fatal("the exhausted address is not limited")
		}
		for _, c := range categories {
			if err := c.call(other); !c.ok(err) {
				t.Fatalf("%s from another address: %v", c.name, err)
			}
			env.Clock.Advance(time.Second)
		}
	})

	t.Run("valid API key validation takes no token", func(t *testing.T) {
		const addr = "198.51.100.3"
		keyClient := fromAddress(env, org.APIKey, addr)
		for i := 0; i < 5; i++ {
			if _, err := keyClient.Device.ListDevices(ctx, connect.NewRequest(&ownsandv1.ListDevicesRequest{OrganizationId: org.ID})); err != nil {
				t.Fatalf("valid API key call %d: %v", i, err)
			}
		}
		for _, c := range categories[:2] {
			if err := c.call(addr); !c.ok(err) {
				t.Fatalf("%s after valid API key calls: %v", c.name, err)
			}
		}
		if rateLimitRetry(t, categories[2].call(addr)) <= 0 {
			t.Fatal("two charged calls do not exhaust the bucket")
		}
	})
}

// TestClientRateLimitUnresolvedAddressAndOtherLimits checks that a request
// without a resolved client address skips only the client bucket and that
// the per-device limit still applies next to it.
func TestClientRateLimitUnresolvedAddressAndOtherLimits(t *testing.T) {
	t.Parallel()
	env := testenv.New(t, func(o *app.Options) {
		clientBucketLimits(o)
		o.Limits.PerDevice = ratelimit.New(0.001, 3, o.Now)
	})
	ctx := context.Background()
	challenge := func(c *testenv.Clients, id string) error {
		_, err := c.Agent.CreateChallenge(ctx, connect.NewRequest(&ownsandv1.CreateChallengeRequest{DeviceId: id}))
		return err
	}
	// Behind a trusted proxy, a request without a valid X-Forwarded-For entry
	// has no client address and takes no client token.
	noAddr := env.Clients("")
	for i := 0; i < 3; i++ {
		id, _ := uuidv7.NewString()
		if err := challenge(noAddr, id); err != nil {
			t.Fatalf("request %d without address: %v", i, err)
		}
	}
	// The per-device limit (burst 3) rejects the fourth invalid nonce for one
	// device although each client address (burst 2) still has tokens left.
	same, _ := uuidv7.NewString()
	fail := func(addr string) error {
		_, err := fromAddress(env, "", addr).Agent.ConfirmRemoval(ctx, connect.NewRequest(&ownsandv1.ConfirmRemovalRequest{DeviceId: same}))
		return err
	}
	for i := 0; i < 3; i++ {
		if err := fail(fmt.Sprintf("192.0.2.%d", i+1)); testenv.Code(err) != connect.CodeUnauthenticated {
			t.Fatalf("device call %d: %v", i, err)
		}
	}
	if rateLimitRetry(t, fail("192.0.2.4")) <= 0 {
		t.Fatal("the per-device limit does not reject the fourth call of one device")
	}
}

func errorsAs(err error, target **connect.Error) bool { return errors.As(err, target) }

// addressBurstLimits returns limits with a one-token client bucket and
// generous per-device and per-prefix limits, so only the per-client bucket can
// reject, and a per-device challenge budget of two.
func addressBurstLimits(mode clientaddr.Mode) func(*app.Options) {
	return func(o *app.Options) {
		o.ClientAddressMode = mode
		o.Limits = &api.Limits{
			PerDevice: ratelimit.New(0.001, 2, o.Now),
			PerPrefix: ratelimit.New(1000, 1000, o.Now),
			PerClient: ratelimit.New(0.001, 1, o.Now),
		}
	}
}

// TestClientAddressModes checks which requests the per-client bucket limits
// in each mode, with a one-token bucket and requests that name distinct
// devices from one TCP peer behind a proxy.
func TestClientAddressModes(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	challenge := func(c *testenv.Clients) error {
		id, _ := uuidv7.NewString()
		_, err := c.Agent.CreateChallenge(ctx, connect.NewRequest(&ownsandv1.CreateChallengeRequest{DeviceId: id}))
		return err
	}
	for _, tc := range []struct {
		name            string
		mode            clientaddr.Mode
		firstForwarded  string
		secondForwarded string
		// limited reports whether the second request from the same peer is
		// rejected by the client bucket.
		limited bool
	}{
		{"none ignores the peer", clientaddr.ModeNone, "", "", false},
		{"none ignores forwarded headers", clientaddr.ModeNone, "203.0.113.9", "203.0.113.9", false},
		{"direct uses the peer", clientaddr.ModeDirect, "", "", true},
		{"direct ignores forwarded headers", clientaddr.ModeDirect, "203.0.113.9", "203.0.113.10", true},
		{"verified proxy uses the forwarded address", clientaddr.ModeVerifiedProxy, "203.0.113.9", "203.0.113.9", true},
		{"verified proxy without the header has no address", clientaddr.ModeVerifiedProxy, "", "", false},
		{"verified proxy with an invalid final value has no address", clientaddr.ModeVerifiedProxy, "203.0.113.9, not-an-ip", "203.0.113.9, not-an-ip", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			env := testenv.New(t, addressBurstLimits(tc.mode))
			client := func(forwarded string) *testenv.Clients {
				if forwarded == "" {
					return env.Clients("")
				}
				return fromAddress(env, "", forwarded)
			}
			if err := challenge(client(tc.firstForwarded)); err != nil {
				t.Fatalf("first request: %v", err)
			}
			err := challenge(client(tc.secondForwarded))
			if tc.limited {
				if rateLimitRetry(t, err) <= 0 {
					t.Fatalf("second request: want resource_exhausted with a retry delay, got %v", err)
				}
				return
			}
			if err != nil {
				t.Fatalf("second request from a distinct device: %v", err)
			}
		})
	}
}

// TestChallengeLimitWithoutClientAddress checks that a challenge takes no
// per-device token and succeeds when no client address is available.
func TestChallengeLimitWithoutClientAddress(t *testing.T) {
	t.Parallel()
	env := testenv.New(t, addressBurstLimits(clientaddr.ModeNone))
	ctx := context.Background()
	id, _ := uuidv7.NewString()
	agent := env.Clients("").Agent
	for i := 0; i < 3; i++ {
		if _, err := agent.CreateChallenge(ctx, connect.NewRequest(&ownsandv1.CreateChallengeRequest{DeviceId: id})); err != nil {
			t.Fatalf("challenge %d: %v", i, err)
		}
	}
}
