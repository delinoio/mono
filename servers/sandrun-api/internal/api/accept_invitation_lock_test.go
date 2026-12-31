// SPDX-License-Identifier: FSL-1.1-ALv2

package api_test

import (
	"context"
	"testing"
	"time"

	"connectrpc.com/connect"

	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/servers/sandrun-api/internal/testenv"
)

func TestAcceptInvitationChecksExpiryAfterLockWait(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name   string
		offset time.Duration
		accept bool
	}{
		// The offsets are one nanosecond wide so the clock sample keeps a
		// sub-microsecond remainder that PostgreSQL does not store.
		{name: "one nanosecond before expiry", offset: -time.Nanosecond, accept: true},
		{name: "at expiry"},
		{name: "one nanosecond after expiry", offset: time.Nanosecond},
	} {
		t.Run(tc.name, func(t *testing.T) {
			env := testenv.New(t)
			ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
			defer cancel()

			owner := env.User("alice")
			org, err := owner.Organization.CreateOrganization(ctx, connect.NewRequest(&sandrunv1.CreateOrganizationRequest{Name: "org"}))
			if err != nil {
				t.Fatal(err)
			}
			orgID := org.Msg.GetOrganization().GetOrganizationId()
			const role = sandrunv1.Role_ROLE_ADMIN
			created, err := owner.Member.CreateInvitation(ctx, connect.NewRequest(&sandrunv1.CreateInvitationRequest{
				OrganizationId: orgID, Role: role,
			}))
			if err != nil {
				t.Fatal(err)
			}
			inv := created.Msg.GetInvitation()
			holder := holdTx(t, env, "SELECT 1 FROM invitations WHERE invitation_id = $1 FOR UPDATE", inv.GetInvitationId())
			const user = "carol"
			client := env.User(user).Member
			accept := func(ctx context.Context) (*connect.Response[sandrunv1.AcceptInvitationResponse], error) {
				return client.AcceptInvitation(ctx, connect.NewRequest(&sandrunv1.AcceptInvitationRequest{
					InvitationSecret: created.Msg.GetInvitationSecret(),
				}))
			}
			call := startStagedCall(ctx, "AcceptInvitation by "+user, accept)

			// The wait watches the request, so an early result is reported as such. Observation
			// still comes before the clock advance and the commit.
			waitForLockWaiterOrResult(t, ctx, env, holder, lockWait{blockerPID: holder.pid, queryPrefix: "SELECT i.invitation_id::text, i.organization_id::text, i.role, i.secret_sha256"},
				"invitation expiry staging", call)
			checkTime := inv.GetExpireTime().AsTime().Add(tc.offset)
			env.Clock.Advance(checkTime.Sub(env.Clock.Now()))
			holder.commit()
			response, acceptErr := call.wait()

			wantWrites := 0
			if tc.accept {
				if acceptErr != nil {
					t.Fatal(acceptErr)
				}
				member := response.Msg.GetMember()
				// The response carries the stored join time, which PostgreSQL
				// keeps at microsecond precision, not the clock sample.
				wantJoin := checkTime.Truncate(time.Microsecond)
				if member.GetRole() != role || !member.GetJoinTime().AsTime().Equal(wantJoin) || member.GetJoinTime().GetNanos()%1000 != 0 {
					t.Fatalf("returned role and join time = %v, %v, want %v, %v", member.GetRole(), member.GetJoinTime(), role, wantJoin)
				}
				_, err := accept(ctx)
				wantCode(t, "reused invitation", err, connect.CodeNotFound)
				wantWrites = 1
			} else {
				wantCode(t, "invitation expired during lock wait", acceptErr, connect.CodeNotFound)
			}

			var acceptTime, joinTime *time.Time
			var acceptedBy *string
			var storedRole *int16
			var memberships int
			err = env.DB.Pool.QueryRow(ctx, `SELECT i.accept_time, i.accepted_by_user_id, m.join_time, m.role,
				(SELECT count(*) FROM memberships WHERE organization_id = i.organization_id AND user_id = $2)
				FROM invitations i LEFT JOIN memberships m ON m.organization_id = i.organization_id AND m.user_id = $2
				WHERE i.invitation_id = $1`, inv.GetInvitationId(), user).Scan(&acceptTime, &acceptedBy, &joinTime, &storedRole, &memberships)
			if err != nil {
				t.Fatal(err)
			}
			if memberships != wantWrites {
				t.Errorf("membership count = %d, want %d", memberships, wantWrites)
			}
			if tc.accept {
				member := response.Msg.GetMember()
				if joinTime == nil || !joinTime.Equal(member.GetJoinTime().AsTime()) || member.GetJoinTime().GetNanos() != int32(joinTime.Nanosecond()) {
					t.Errorf("stored join time = %v, response join time = %v, want them identical", joinTime, member.GetJoinTime())
				}
				if acceptTime == nil || !acceptTime.Equal(checkTime.Truncate(time.Microsecond)) || acceptedBy == nil || *acceptedBy != user ||
					joinTime == nil || storedRole == nil || sandrunv1.Role(*storedRole) != role {
					t.Error("stored acceptance or membership did not match the user, role, and post-lock time")
				}
			} else if acceptTime != nil || acceptedBy != nil {
				t.Error("expired invitation was consumed")
			}
			if n := countAction(auditActionsCtx(t, ctx, env, orgID, "post-acceptance MEMBER_JOINED audit read"), sandrunv1.AuditAction_AUDIT_ACTION_MEMBER_JOINED); n != wantWrites {
				t.Errorf("join audit events = %d, want %d", n, wantWrites)
			}
		})
	}
}

func TestAcceptInvitationRejectsOrganizationDeletedDuringLockWait(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	org := env.NewOrg("alice")
	created, err := env.User(org.Owner).Member.CreateInvitation(ctx, connect.NewRequest(&sandrunv1.CreateInvitationRequest{
		OrganizationId: org.ID, Role: sandrunv1.Role_ROLE_MEMBER,
	}))
	if err != nil {
		t.Fatal(err)
	}
	// The acceptance sees the invitation until the deletion commits, but
	// it must wait for the organization row lock before it can proceed.
	holder := holdTx(t, env, "DELETE FROM organizations WHERE organization_id = $1", org.ID)
	call := startStagedCall(ctx, "AcceptInvitation by carol", func(ctx context.Context) (struct{}, error) {
		_, err := env.User("carol").Member.AcceptInvitation(ctx, connect.NewRequest(&sandrunv1.AcceptInvitationRequest{
			InvitationSecret: created.Msg.GetInvitationSecret(),
		}))
		return struct{}{}, err
	})
	waitForLockWaiterOrResult(t, ctx, env, holder, lockWait{blockerPID: holder.pid, queryPrefix: "SELECT 1 FROM organizations WHERE organization_id = $1 FOR KEY SHARE"},
		"organization deletion staging", call)
	holder.commit()
	_, acceptErr := call.wait()
	wantCode(t, "deleted organization invitation", acceptErr, connect.CodeNotFound)
}
