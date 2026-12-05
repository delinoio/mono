// SPDX-License-Identifier: FSL-1.1-ALv2

package api_test

import (
	"context"
	"testing"
	"time"

	"connectrpc.com/connect"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/servers/ownsand-api/internal/testenv"
)

// TestMemberJoinTimeMatchesAcrossRPCs checks that AcceptInvitation returns the
// stored join_time. The column keeps microseconds, so a clock reading with
// sub-microsecond nanoseconds must not make the accept response differ from
// ListMembers and UpdateMemberRole.
func TestMemberJoinTimeMatchesAcrossRPCs(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	ctx := context.Background()
	org := env.NewOrg("alice")
	owner := org.OwnerClient
	inv, err := owner.Member.CreateInvitation(ctx, connect.NewRequest(&ownsandv1.CreateInvitationRequest{OrganizationId: org.ID, Role: ownsandv1.Role_ROLE_MEMBER}))
	if err != nil {
		t.Fatalf("create invitation: %v", err)
	}
	invitationID := inv.Msg.GetInvitation().GetInvitationId()
	// The clock starts on a millisecond; this leaves 567 ns of sub-microsecond time.
	env.Clock.Advance(1234567 * time.Nanosecond)
	if env.Clock.Now().Nanosecond()%int(time.Microsecond) == 0 {
		t.Fatal("fixture clock has no sub-microsecond part")
	}
	accepted, err := env.User("carol").Member.AcceptInvitation(ctx, connect.NewRequest(&ownsandv1.AcceptInvitationRequest{InvitationSecret: inv.Msg.GetInvitationSecret()}))
	if err != nil {
		t.Fatalf("accept: %v", err)
	}
	want := accepted.Msg.GetMember().GetJoinTime()
	if want.GetNanos()%int32(time.Microsecond) != 0 {
		t.Fatalf("accept join_time nanos = %d, want a multiple of 1000", want.GetNanos())
	}
	listed, err := owner.Member.ListMembers(ctx, connect.NewRequest(&ownsandv1.ListMembersRequest{OrganizationId: org.ID}))
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	var found bool
	for _, m := range listed.Msg.GetMembers() {
		if m.GetUserId() != accepted.Msg.GetMember().GetUserId() {
			continue
		}
		found = true
		if got := m.GetJoinTime(); got.GetSeconds() != want.GetSeconds() || got.GetNanos() != want.GetNanos() {
			t.Fatalf("list join_time = %v, accept returned %v", got, want)
		}
	}
	if !found {
		t.Fatal("accepted member missing from ListMembers")
	}
	updated, err := owner.Member.UpdateMemberRole(ctx, connect.NewRequest(&ownsandv1.UpdateMemberRoleRequest{
		OrganizationId: org.ID, UserId: accepted.Msg.GetMember().GetUserId(), Role: ownsandv1.Role_ROLE_ADMIN,
	}))
	if err != nil {
		t.Fatalf("update role: %v", err)
	}
	if got := updated.Msg.GetMember().GetJoinTime(); got.GetSeconds() != want.GetSeconds() || got.GetNanos() != want.GetNanos() {
		t.Fatalf("update join_time = %v, accept returned %v", got, want)
	}
	// The invitation is consumed and the join is audited in the same transaction.
	if got := countRows(t, env, "SELECT count(*) FROM invitations WHERE invitation_id = $1 AND accept_time IS NOT NULL AND accepted_by = $2", invitationID, accepted.Msg.GetMember().GetUserId()); got != 1 {
		t.Fatalf("consumed invitation rows = %d, want 1", got)
	}
	if got := countRows(t, env, "SELECT count(*) FROM audit_events WHERE organization_id = $1 AND action = $2 AND target_id = (SELECT membership_id::text FROM memberships WHERE organization_id = $1 AND user_id = $3)",
		org.ID, int16(ownsandv1.AuditAction_AUDIT_ACTION_MEMBER_JOINED), accepted.Msg.GetMember().GetUserId()); got != 1 {
		t.Fatalf("member-joined audits = %d, want 1", got)
	}
}
