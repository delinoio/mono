// SPDX-License-Identifier: FSL-1.1-ALv2

package api

import (
	"context"
	"errors"
	"time"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5"
	"google.golang.org/protobuf/types/known/timestamppb"

	v1 "github.com/delinoio/mono/protos/delino/accounts/v1"
	"github.com/delinoio/mono/servers/accounts-api/internal/db"
)

type orgChange struct {
	ctx     context.Context
	tx      pgx.Tx
	id      string
	actor   *v1.OrganizationMember
	target  *v1.OrganizationMember
	details map[string]string
}

func (change orgChange) exec(query string, args ...any) error {
	_, err := change.tx.Exec(change.ctx, query, args...)
	return err
}

func lockOrganization(ctx context.Context, tx pgx.Tx, id string) error {
	var exists bool
	err := tx.QueryRow(ctx, `SELECT true FROM organizations WHERE organization_id=$1 AND delete_time IS NULL FOR UPDATE`, id).Scan(&exists)
	if errors.Is(err, pgx.ErrNoRows) {
		return notFound("organization not found")
	}
	return err
}

type membershipTarget interface{ GetMembershipId() string }

func changeOrganization[Response any](ctx context.Context, handler *OrganizationHandler, request interface{ GetOrganizationId() string }, operation string, apply func(orgChange, *Response) error) (*connect.Response[Response], error) {
	id, err := normalizeID("organization_id", request.GetOrganizationId())
	if err != nil {
		return nil, err
	}
	return organizationWrite(ctx, handler, operation, func(tx pgx.Tx, user string, out *Response) error {
		if err := lockOrganization(ctx, tx, id); err != nil {
			return err
		}
		org, err := findOrganization(ctx, tx, user, id, "")
		if err != nil {
			return err
		}
		if org.Kind == v1.OrganizationKind_ORGANIZATION_KIND_PERSONAL && operation != "organization_renamed" {
			return failedPrecondition("personal organization membership is fixed")
		}
		change := orgChange{ctx: ctx, tx: tx, id: id, actor: org.Membership, details: map[string]string{"organization_id": id}}
		if targeted, ok := request.(membershipTarget); ok {
			targetID, err := normalizeID("membership_id", targeted.GetMembershipId())
			if err != nil {
				return err
			}
			change.target, err = scanOrgMember(tx.QueryRow(ctx, `SELECT `+memberFields+` FROM organization_members m WHERE m.organization_id=$1 AND m.membership_id=$2`, id, targetID))
			if errors.Is(err, pgx.ErrNoRows) {
				return notFound("membership not found")
			}
			if err != nil {
				return err
			}
			if change.target.Role == orgOwner {
				return failedPrecondition("transfer ownership first")
			}
			change.details["membership_id"] = targetID
		}
		if (operation == "organization_deleted" || operation == "organization_ownership_transferred") && org.Membership.Role == orgOwner {
			if err := requireProductsUnlinked(ctx, tx, id); err != nil {
				return err
			}
		}
		if err := apply(change, out); err != nil {
			return err
		}
		return handler.recordAccountAudit(ctx, tx, user, operation, change.details, handler.timestamp())
	})
}

func (handler *OrganizationHandler) RenameOrganization(ctx context.Context, req *connect.Request[v1.RenameOrganizationRequest]) (*connect.Response[v1.RenameOrganizationResponse], error) {
	name, err := billingAccountName(req.Msg.Name)
	if err != nil {
		return nil, err
	}
	return changeOrganization(ctx, handler, req.Msg, "organization_renamed", func(change orgChange, _ *v1.RenameOrganizationResponse) error {
		if change.actor.Role != orgOwner {
			return permissionDenied("owner required")
		}
		return change.exec(`UPDATE organizations SET name=$2 WHERE organization_id=$1`, change.id, name)
	})
}

func (handler *OrganizationHandler) DeleteOrganization(ctx context.Context, req *connect.Request[v1.DeleteOrganizationRequest]) (*connect.Response[v1.DeleteOrganizationResponse], error) {
	return changeOrganization(ctx, handler, req.Msg, "organization_deleted", func(change orgChange, _ *v1.DeleteOrganizationResponse) error {
		if change.actor.Role != orgOwner {
			return permissionDenied("owner required")
		}
		if err := change.exec(`DELETE FROM organization_members WHERE organization_id=$1`, change.id); err != nil {
			return err
		}
		return change.exec(`UPDATE organizations SET delete_time=$2 WHERE organization_id=$1`, change.id, handler.timestamp())
	})
}

func (handler *OrganizationHandler) InviteOrganizationMember(ctx context.Context, req *connect.Request[v1.InviteOrganizationMemberRequest]) (*connect.Response[v1.InviteOrganizationMemberResponse], error) {
	addr, err := invitationEmail(req.Msg.Email)
	if err != nil {
		return nil, err
	}
	user, err := callerUserID(ctx)
	if err != nil {
		return nil, err
	}
	// The caller could not accept an invitation to their own primary email,
	// because they are already a member. The profile is read before the
	// transaction, and an unreadable profile does not block the invitation.
	profile, hasProfile := handler.lookupDirectoryUser(ctx, user)
	selfInvitation := hasProfile && emailKey(profile.PrimaryEmail) == emailKey(addr)
	return changeOrganization(ctx, handler, req.Msg, "organization_invitation_created", func(change orgChange, out *v1.InviteOrganizationMemberResponse) error {
		if change.actor.Role == orgMember {
			return permissionDenied("admin required")
		}
		if selfInvitation {
			return alreadyExists("already a member")
		}
		invitation, err := newID()
		if err != nil {
			return err
		}
		expires := handler.timestamp().Add(7 * 24 * time.Hour)
		out.InvitationId = invitation
		out.ExpireTime = timestamppb.New(expires)
		change.details["invitation_id"] = invitation
		return change.exec(`INSERT INTO organization_invitations (invitation_id,organization_id,inviter_id,email_key,expire_time)
   VALUES ($1,$2,$3,$4,$5) ON CONFLICT (organization_id,email_key) DO UPDATE SET
   invitation_id=EXCLUDED.invitation_id,inviter_id=EXCLUDED.inviter_id,expire_time=EXCLUDED.expire_time`, invitation, change.id, change.actor.MembershipId, emailKey(addr), expires)
	})
}

func (handler *OrganizationHandler) ListOrganizationInvitations(ctx context.Context, req *connect.Request[v1.ListOrganizationInvitationsRequest]) (*connect.Response[v1.ListOrganizationInvitationsResponse], error) {
	user, err := callerUserID(ctx)
	if err != nil {
		return nil, err
	}
	id, err := normalizeID("organization_id", req.Msg.OrganizationId)
	if err != nil {
		return nil, err
	}
	out := new(v1.ListOrganizationInvitationsResponse)
	err = handler.db.InReadSnapshot(ctx, func(tx pgx.Tx) error {
		org, err := findOrganization(ctx, tx, user, id, "")
		if err != nil {
			return err
		}
		if org.Kind != v1.OrganizationKind_ORGANIZATION_KIND_TEAM {
			return failedPrecondition("personal organization membership is fixed")
		}
		member := org.Membership
		if member.Role != orgOwner && member.Role != orgAdmin {
			return permissionDenied("admin required")
		}
		token, limit, err := orgPage(req.Msg.PageToken, "ListOrganizationInvitations", id+":"+member.MembershipId, req.Msg.PageSize)
		if err != nil {
			return err
		}
		rows, err := tx.Query(ctx, `SELECT invitation_id::text,email_key,expire_time
FROM organization_invitations WHERE organization_id=$1 AND inviter_id=$2 AND expire_time>$3
  AND ($4::text='' OR invitation_id<NULLIF($4,'')::uuid)
ORDER BY invitation_id DESC LIMIT $5`, id, member.MembershipId, handler.timestamp(), token.After, limit+1)
		if err != nil {
			return err
		}
		items, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (*v1.OrganizationInvitation, error) {
			invitation := new(v1.OrganizationInvitation)
			var expires time.Time
			if err := row.Scan(&invitation.InvitationId, &invitation.Email, &expires); err != nil {
				return nil, err
			}
			invitation.ExpireTime = timestamppb.New(expires)
			return invitation, nil
		})
		if err != nil {
			return err
		}
		if len(items) > limit {
			items = items[:limit]
			token.After = items[limit-1].InvitationId
			out.NextPageToken = encodePageToken(token)
		}
		out.Invitations = items
		return nil
	})
	if err != nil {
		return nil, handler.internal(ctx, "list_organization_invitations", err)
	}
	return connect.NewResponse(out), nil
}

func (handler *OrganizationHandler) RevokeOrganizationInvitation(ctx context.Context, req *connect.Request[v1.RevokeOrganizationInvitationRequest]) (*connect.Response[v1.RevokeOrganizationInvitationResponse], error) {
	invitation, err := normalizeID("invitation_id", req.Msg.InvitationId)
	if err != nil {
		return nil, err
	}
	return changeOrganization(ctx, handler, req.Msg, "organization_invitation_revoked", func(change orgChange, _ *v1.RevokeOrganizationInvitationResponse) error {
		if change.actor.Role == orgMember {
			return permissionDenied("admin required")
		}
		change.details["invitation_id"] = invitation
		result, err := change.tx.Exec(ctx, `DELETE FROM organization_invitations WHERE organization_id=$1 AND invitation_id=$2`, change.id, invitation)
		if err == nil && result.RowsAffected() == 0 {
			return notFound("invitation not found")
		}
		return err
	})
}

func (handler *OrganizationHandler) AcceptOrganizationInvitation(ctx context.Context, req *connect.Request[v1.AcceptOrganizationInvitationRequest]) (*connect.Response[v1.AcceptOrganizationInvitationResponse], error) {
	invitation, err := normalizeID("invitation_id", req.Msg.InvitationId)
	if err != nil {
		return nil, err
	}
	user, err := callerUserID(ctx)
	if err != nil {
		return nil, err
	}
	profile, ok := handler.lookupDirectoryUser(ctx, user)
	if !ok {
		return nil, unavailable("account directory unavailable")
	}
	if !profile.EmailVerified || profile.PrimaryEmail == "" {
		return nil, failedPrecondition("verify your email before joining")
	}
	return organizationWrite(ctx, handler, "join_organization", func(tx pgx.Tx, user string, out *v1.AcceptOrganizationInvitationResponse) error {
		var id string
		err := tx.QueryRow(ctx, `SELECT organization_id::text FROM organization_invitations WHERE invitation_id=$1 AND email_key=$2`, invitation, emailKey(profile.PrimaryEmail)).Scan(&id)
		if errors.Is(err, pgx.ErrNoRows) {
			return notFound("invitation not found")
		}
		if err != nil {
			return err
		}
		if err = lockOrganization(ctx, tx, id); err != nil {
			return err
		}
		now := handler.timestamp()
		result, err := tx.Exec(ctx, `DELETE FROM organization_invitations WHERE invitation_id=$1 AND organization_id=$2 AND expire_time>$3`, invitation, id, now)
		if err != nil {
			return err
		}
		if result.RowsAffected() == 0 {
			return notFound("invitation not found")
		}
		member, err := newID()
		if err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `INSERT INTO organization_members (membership_id,organization_id,user_id,role) VALUES ($1,$2,$3,$4)`, member, id, user, orgMember)
		if db.IsUniqueViolation(err) {
			return alreadyExists("already a member")
		}
		if err != nil {
			return err
		}
		out.Organization, err = findOrganization(ctx, tx, user, id, "")
		if err != nil {
			return err
		}
		return handler.recordAccountAudit(ctx, tx, user, "organization_joined", map[string]string{"organization_id": id, "membership_id": member}, now)
	})
}

func (handler *OrganizationHandler) SetOrganizationRole(ctx context.Context, req *connect.Request[v1.SetOrganizationRoleRequest]) (*connect.Response[v1.SetOrganizationRoleResponse], error) {
	return changeOrganization(ctx, handler, req.Msg, "organization_role_changed", func(change orgChange, _ *v1.SetOrganizationRoleResponse) error {
		if change.actor.Role != orgOwner {
			return permissionDenied("owner required")
		}
		role := req.Msg.Role
		if role != orgMember && role != orgAdmin {
			return invalidArgument("role must be member or admin")
		}
		change.details["role"] = role.String()
		if role == orgMember {
			if err := change.exec(`DELETE FROM organization_invitations WHERE inviter_id=$1`, change.target.MembershipId); err != nil {
				return err
			}
		}
		return change.exec(`UPDATE organization_members SET role=$2 WHERE membership_id=$1`, change.target.MembershipId, role)
	})
}

func (handler *OrganizationHandler) RemoveOrganizationMember(ctx context.Context, req *connect.Request[v1.RemoveOrganizationMemberRequest]) (*connect.Response[v1.RemoveOrganizationMemberResponse], error) {
	return changeOrganization(ctx, handler, req.Msg, "organization_member_removed", func(change orgChange, _ *v1.RemoveOrganizationMemberResponse) error {
		if change.actor.UserId != change.target.UserId && change.actor.Role != orgOwner && !(change.actor.Role == orgAdmin && change.target.Role == orgMember) {
			return permissionDenied("cannot remove this member")
		}
		return change.exec(`DELETE FROM organization_members WHERE membership_id=$1`, change.target.MembershipId)
	})
}

func (handler *OrganizationHandler) TransferOrganizationOwnership(ctx context.Context, req *connect.Request[v1.TransferOrganizationOwnershipRequest]) (*connect.Response[v1.TransferOrganizationOwnershipResponse], error) {
	return changeOrganization(ctx, handler, req.Msg, "organization_ownership_transferred", func(change orgChange, _ *v1.TransferOrganizationOwnershipResponse) error {
		if change.actor.Role != orgOwner {
			return permissionDenied("owner required")
		}
		if err := change.exec(`DELETE FROM organization_grants WHERE membership_id IN ($1,$2)`, change.actor.MembershipId, change.target.MembershipId); err != nil {
			return err
		}
		if err := change.exec(`UPDATE organization_members SET role=$2 WHERE membership_id=$1`, change.actor.MembershipId, orgAdmin); err != nil {
			return err
		}
		return change.exec(`UPDATE organization_members SET role=$2 WHERE membership_id=$1`, change.target.MembershipId, orgOwner)
	})
}

func removeAccountOrganizations(ctx context.Context, tx pgx.Tx, user string, now time.Time) error {
	if _, err := tx.Exec(ctx, `SELECT organization_id FROM organizations WHERE organization_id IN
  (SELECT organization_id FROM organization_members WHERE user_id=$1) ORDER BY organization_id FOR UPDATE`, user); err != nil {
		return err
	}
	blocked, err := ownsTeam(ctx, tx, user)
	if err != nil {
		return err
	}
	if blocked {
		return failedPrecondition("transfer or delete owned teams before deleting the account")
	}
	linked, err := personalBillingLinked(ctx, tx, user)
	if err != nil {
		return err
	}
	if linked {
		return failedPrecondition("unlink product billing first")
	}
	if _, err := tx.Exec(ctx, `UPDATE organizations SET delete_time=$2 WHERE personal_user_id=$1 AND delete_time IS NULL`, user, now); err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `DELETE FROM organization_members WHERE user_id=$1`, user)
	return err
}

func personalBillingLinked(ctx context.Context, tx pgx.Tx, user string) (bool, error) {
	var linked bool
	err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM organizations o
		JOIN organization_links l ON l.organization_id = o.organization_id::text
		WHERE o.personal_user_id = $1 AND o.delete_time IS NULL
		AND l.service = ANY($2) AND l.unlink_time IS NULL)`, user, sharedServices).Scan(&linked)
	return linked, err
}

func ownsTeam(ctx context.Context, tx pgx.Tx, user string) (bool, error) {
	var blocked bool
	err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM organizations JOIN organization_members USING (organization_id)
  WHERE user_id=$1 AND role=$2 AND personal_user_id IS NULL AND delete_time IS NULL)`, user, orgOwner).Scan(&blocked)
	return blocked, err
}
