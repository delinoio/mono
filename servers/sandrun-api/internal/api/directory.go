// SPDX-License-Identifier: FSL-1.1-ALv2

package api

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5"

	accounts "github.com/delinoio/mono/protos/delino/accounts/v1"
	pb "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/servers/internal/productaccess"
	"github.com/delinoio/mono/servers/sandrun-api/internal/auth"
	"github.com/delinoio/mono/servers/sandrun-api/internal/authz"
)

type Directory interface {
	Check(context.Context, string, string) (productaccess.Grant, error)
	CheckDelegated(context.Context, string, string, string) (productaccess.Grant, error)
	List(context.Context, string, int32, string) ([]productaccess.Grant, string, error)
	Membership(context.Context, string, string) (productaccess.Membership, error)
	Activate(context.Context, string, string) error
}

func productRole(grant productaccess.Grant) pb.Role {
	if grant.Owner {
		return pb.Role_ROLE_OWNER
	}
	if grant.Role == accounts.ProductRole_PRODUCT_ROLE_ADMIN {
		return pb.Role_ROLE_ADMIN
	}
	return pb.Role_ROLE_MEMBER
}

func (s *Service) productOrganizations(ctx context.Context, principal auth.Principal, request *pb.ListOrganizationsRequest) (*connect.Response[pb.ListOrganizationsResponse], error) {
	if !principal.IsUser() {
		return nil, ErrPermission("select an organization in the calling product")
	}
	grants, token, err := s.Directory.List(ctx, principal.UserID, request.PageSize, request.PageToken)
	if connect.CodeOf(err) == connect.CodeInvalidArgument {
		return nil, ErrInvalidf("invalid organization page")
	}
	if err != nil {
		return nil, ErrUnavailable("organization directory unavailable")
	}
	result := &pb.ListOrganizationsResponse{NextPageToken: token}
	ids := make([]string, 0, len(grants))
	for _, grant := range grants {
		ids = append(ids, grant.OrganizationID)
	}
	rows, err := s.DB.Pool.Query(ctx, `SELECT organization_id::text,max_dev_sessions_per_user,settings_revision FROM organizations WHERE organization_id=ANY($1::uuid[])`, ids)
	if err != nil {
		return nil, s.Internal(ctx, "list organization settings", err)
	}
	defer rows.Close()
	type settings struct {
		limit    *int32
		revision int64
	}
	byID := make(map[string]settings)
	for rows.Next() {
		var id string
		var item settings
		if err := rows.Scan(&id, &item.limit, &item.revision); err != nil {
			return nil, s.Internal(ctx, "read organization settings", err)
		}
		byID[id] = item
	}
	if err := rows.Err(); err != nil {
		return nil, s.Internal(ctx, "list organization settings", err)
	}
	for _, grant := range grants {
		item, ok := byID[grant.OrganizationID]
		if !ok {
			item.revision = initialSettingsRevision
		}
		result.Organizations = append(result.Organizations, organizationProto(grant.OrganizationID, grant.Name, grant.Created, productRole(grant), item.limit, item.revision))
	}
	return connect.NewResponse(result), nil
}

func (s *Service) liveGrant(ctx context.Context, p auth.Principal, org string) (productaccess.Grant, error) {
	var grant productaccess.Grant
	var err error
	if p.Kind == auth.PrincipalDelegated {
		client := p.ClientID
		if p.OriginClientID != "" {
			client = p.OriginClientID
		}
		grant, err = s.Directory.CheckDelegated(ctx, p.UserID, org, client)
	} else {
		grant, err = s.Directory.Check(ctx, p.UserID, org)
	}
	if errors.Is(err, productaccess.ErrDenied) {
		return productaccess.Grant{}, ErrNotFound("organization")
	}
	if err != nil || grant.OrganizationID != org || grant.MembershipID == "" {
		return productaccess.Grant{}, ErrUnavailable("organization directory unavailable")
	}
	return grant, nil
}

// RecheckDirectoryMembership verifies the Accounts grant for a write without
// reusing the admission grant or updating the local projection. Call it just
// before opening the write transaction, so the Accounts call holds no local
// locks. Use RecheckMembershipLocked separately to guard the local rows.
func (s *Service) RecheckDirectoryMembership(ctx context.Context, c Caller, action authz.Action) error {
	if s.Fixture != nil {
		return nil
	}
	grant, err := s.liveGrant(ctx, c.Principal, c.OrganizationID)
	if err != nil {
		return err
	}
	if grant.MembershipID != c.MembershipID {
		return ErrNotFound("organization")
	}
	if !authz.RoleAllowed(productRole(grant), action) {
		return ErrPermission("the caller cannot perform this action")
	}
	return nil
}

// removeProjection removes the local membership projection and runs the
// membership end hooks. When a hook asks for a retry, it rolls back and runs
// the transaction again with the per-attempt state reset. The after-commit
// hooks run once for the committed attempt.
func (s *Service) removeProjection(ctx context.Context, org, user, member string) error {
	for range membershipEndAttempts {
		end := MembershipEnd{OrganizationID: org, UserID: user, MembershipID: member, Reason: MembershipRemoved}
		removed := false
		err := s.DB.InTx(ctx, func(tx pgx.Tx) error {
			if err := LockOrganizationShare(ctx, tx, org); err != nil {
				return err
			}
			result, err := tx.Exec(ctx, `DELETE FROM memberships WHERE organization_id=$1 AND user_id=$2 AND membership_id=$3`, org, user, member)
			if err != nil || result.RowsAffected() == 0 {
				return err
			}
			removed = true
			end.RevokedAPIKeyIDs, err = s.revokeAPIKeysTx(ctx, tx, org, user, end.Actor)
			if err != nil {
				return err
			}
			if _, err = tx.Exec(ctx, `DELETE FROM github_install_states WHERE organization_id=$1 AND user_id=$2`, org, user); err != nil {
				return err
			}
			return s.membershipEndInTx(ctx, tx, end)
		})
		if errors.Is(err, ErrRetryMembershipEnd) {
			continue
		}
		if err != nil {
			return err
		}
		if removed {
			s.membershipEndAfterCommit(ctx, end)
		}
		return nil
	}
	return ErrUnavailable("a dev session is starting; try again")
}

func (s *Service) syncGrant(ctx context.Context, p auth.Principal, grant productaccess.Grant) error {
	org := grant.OrganizationID
	role := productRole(grant)
	if role == pb.Role_ROLE_OWNER {
		role = pb.Role_ROLE_ADMIN
	}
	var member, name string
	var stored int16
	err := s.DB.Pool.QueryRow(ctx, `SELECT m.membership_id::text,m.role,o.name FROM memberships m
		JOIN organizations o USING(organization_id) JOIN ownsand_links l USING(organization_id)
		WHERE organization_id=$1 AND user_id=$2 AND l.ownsand_organization_id=$1 AND l.api_key_key_id='' AND octet_length(l.api_key_ciphertext)=0`, org, p.UserID).Scan(&member, &stored, &name)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return err
	}
	if member == grant.MembershipID && name == grant.Name && (p.Kind == auth.PrincipalDelegated || stored == int16(role)) {
		return nil
	}
	if member != "" && member != grant.MembershipID {
		current, err := s.Directory.Membership(ctx, p.UserID, org)
		if err != nil || current.ID != grant.MembershipID {
			return ErrUnavailable("organization membership changed")
		}
		if err := s.removeProjection(ctx, org, p.UserID, member); err != nil {
			return err
		}
	}
	return s.DB.InTx(ctx, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `INSERT INTO organizations(organization_id,name,create_time) VALUES($1,$2,$3)
            ON CONFLICT(organization_id) DO UPDATE SET name=excluded.name WHERE organizations.name<>excluded.name`, org, grant.Name, grant.Created); err != nil {
			return err
		}
		// Dispatch and cleanup lock the link and compare its revision. Keep
		// that lifecycle without storing a credential for the managed link.
		if _, err := tx.Exec(ctx, `INSERT INTO ownsand_links(organization_id,ownsand_organization_id,ownsand_link_id,state,api_key_key_id,api_key_ciphertext,credential_set_time,create_time,credential_revision)
			VALUES($1,$1,$2,$3,'','',now(),now(),$4) ON CONFLICT(organization_id) DO NOTHING`, org, NewID(), pb.OwnSandLinkState_OWN_SAND_LINK_STATE_ACTIVE, NewID()); err != nil {
			return err
		}
		result, err := tx.Exec(ctx, `INSERT INTO memberships(membership_id,organization_id,user_id,role,join_time) VALUES($1,$2,$3,$4,now())
            ON CONFLICT(organization_id,user_id) DO UPDATE SET role=CASE WHEN $5 THEN memberships.role ELSE excluded.role END
            WHERE memberships.membership_id=excluded.membership_id`, grant.MembershipID, org, p.UserID, int16(role), p.Kind == auth.PrincipalDelegated)
		if err != nil {
			return err
		}
		if result.RowsAffected() != 1 {
			return ErrUnavailable("organization membership changed")
		}
		return nil
	})
}

type checkedGrantKey struct{}

func (s *Service) prepareRequest(ctx context.Context, msg any) (context.Context, error) {
	target, ok := msg.(interface{ GetOrganizationId() string })
	if !ok {
		return ctx, nil
	}
	org, err := NormalizeID("organization_id", target.GetOrganizationId())
	if err != nil {
		return ctx, err
	}
	caller, err := principal(ctx)
	if err != nil {
		return ctx, err
	}
	grant, err := s.admit(ctx, caller, org)
	if err != nil {
		return ctx, err
	}
	return context.WithValue(ctx, checkedGrantKey{}, grant), nil
}

func (s *Service) CheckSessionDispatch(ctx context.Context, org, user, request string) error {
	var member string
	caller := auth.Principal{Kind: auth.PrincipalUser, UserID: user}
	if err := s.DB.Pool.QueryRow(ctx, `SELECT session_membership_id::text,session_client,session_origin FROM requests WHERE request_id=$1 AND organization_id=$2 AND owner_user_id=$3`, request, org, user).Scan(&member, &caller.ClientID, &caller.OriginClientID); err != nil {
		return err
	}
	if caller.ClientID != "" {
		caller.Kind = auth.PrincipalDelegated
	}
	grant, err := s.liveGrant(ctx, caller, org)
	if err != nil {
		return err
	}
	if grant.MembershipID != member {
		return ErrNotFound("organization")
	}
	return nil
}

func (s *Service) WatchGrant(ctx context.Context, caller Caller) (context.Context, context.CancelFunc) {
	child, cancel := context.WithCancel(ctx)
	if s.Directory != nil {
		go func() {
			ticker := time.NewTicker(15 * time.Second)
			defer ticker.Stop()
			for {
				select {
				case <-child.Done():
					return
				case <-ticker.C:
					grant, err := s.liveGrant(child, caller.Principal, caller.OrganizationID)
					if err != nil || grant.MembershipID != caller.MembershipID {
						cancel()
						return
					}
				}
			}
		}()
	}
	return child, cancel
}

func (s *Service) admit(ctx context.Context, p auth.Principal, org string) (productaccess.Grant, error) {
	if p.IsAPIKey() && p.OrganizationID != org {
		return productaccess.Grant{}, ErrNotFound("organization")
	}
	grant, err := s.liveGrant(ctx, p, org)
	if err != nil {
		return grant, err
	}
	if p.IsAPIKey() && grant.MembershipID != p.KeyMembershipID {
		return productaccess.Grant{}, ErrUnauthenticated("expired membership")
	}
	if err := s.syncGrant(ctx, p, grant); err != nil {
		return productaccess.Grant{}, s.Internal(ctx, "refresh organization membership", err)
	}
	return grant, nil
}

func (s *Service) QueueActivation(ctx context.Context, tx pgx.Tx, caller Caller) error {
	if s.Directory == nil || !caller.Principal.IsUser() {
		return nil
	}
	_, err := tx.Exec(ctx, `INSERT INTO sandrun_activations(organization_id,membership_id) VALUES($1,$2) ON CONFLICT DO NOTHING`, caller.OrganizationID, caller.MembershipID)
	return err
}

type directorySyncStep string

const (
	directorySyncStepActivate        directorySyncStep = "activate"
	directorySyncStepReconcileMember directorySyncStep = "reconcile_member"
)

// directorySyncClaim names the row that a directory sync step claimed. The
// fields stay empty when the step found no due row.
type directorySyncClaim struct {
	organizationID string
	membershipID   string
}

func (s *Service) activate(ctx context.Context) (directorySyncClaim, error) {
	var claim directorySyncClaim
	err := s.DB.Pool.QueryRow(ctx, `UPDATE sandrun_activations SET retry_at=now()+interval '30 seconds' WHERE membership_id=(SELECT membership_id FROM sandrun_activations WHERE retry_at<=now() ORDER BY retry_at LIMIT 1 FOR UPDATE SKIP LOCKED) RETURNING organization_id::text,membership_id::text`).Scan(&claim.organizationID, &claim.membershipID)
	if err != nil {
		return claim, err
	}
	if err = s.Directory.Activate(ctx, claim.organizationID, claim.membershipID); err != nil && !errors.Is(err, productaccess.ErrDenied) {
		return claim, err
	}
	_, err = s.DB.Pool.Exec(ctx, `DELETE FROM sandrun_activations WHERE membership_id=$1`, claim.membershipID)
	return claim, err
}

func (s *Service) reconcileMember(ctx context.Context) (directorySyncClaim, error) {
	var claim directorySyncClaim
	var user string
	err := s.DB.Pool.QueryRow(ctx, `UPDATE memberships SET check_after=now()+interval '1 minute' WHERE membership_id=(SELECT membership_id FROM memberships WHERE check_after<=now() ORDER BY check_after LIMIT 1 FOR UPDATE SKIP LOCKED) RETURNING organization_id::text,user_id,membership_id::text`).Scan(&claim.organizationID, &user, &claim.membershipID)
	if err != nil {
		return claim, err
	}
	current, err := s.Directory.Membership(ctx, user, claim.organizationID)
	if err != nil || current.ID == claim.membershipID {
		return claim, err
	}
	return claim, s.removeProjection(ctx, claim.organizationID, user, claim.membershipID)
}

func (s *Service) DirectoryWorker(ctx context.Context) error {
	steps := []struct {
		name directorySyncStep
		run  func(context.Context) (directorySyncClaim, error)
	}{
		{name: directorySyncStepActivate, run: s.activate},
		{name: directorySyncStepReconcileMember, run: s.reconcileMember},
	}
	for ctx.Err() == nil {
		idle := true
		for _, step := range steps {
			attempt, cancel := context.WithTimeout(ctx, 10*time.Second)
			claim, err := step.run(attempt)
			cancel()
			if err == nil {
				idle = false
			} else if !errors.Is(err, pgx.ErrNoRows) && ctx.Err() == nil {
				attrs := []any{slog.String("step", string(step.name)), slog.Any("error", err)}
				if claim.organizationID != "" {
					attrs = append(attrs, slog.String("organization_id", claim.organizationID), slog.String("membership_id", claim.membershipID))
				}
				s.Logger.WarnContext(ctx, "sandrun_directory_sync_failed", attrs...)
			}
		}
		if idle {
			select {
			case <-ctx.Done():
				return nil
			case <-time.After(time.Second):
			}
		}
	}
	return nil
}
