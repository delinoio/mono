// SPDX-License-Identifier: FSL-1.1-ALv2

package api

import (
	"context"
	"errors"
	"strings"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5"

	accounts "github.com/delinoio/mono/protos/delino/accounts/v1"
	pb "github.com/delinoio/mono/protos/delino/ownsand/v1"
	rpc "github.com/delinoio/mono/protos/delino/ownsand/v1/ownsandv1connect"
	"github.com/delinoio/mono/servers/internal/productaccess"
	"github.com/delinoio/mono/servers/ownsand-api/internal/auth"
	"github.com/delinoio/mono/servers/ownsand-api/internal/authz"
	"github.com/delinoio/mono/servers/ownsand-api/internal/db"
)

type Directory interface {
	Check(context.Context, string, string) (productaccess.Grant, error)
	CheckService(context.Context, string, string) error
	List(context.Context, string, int32, string) ([]productaccess.Grant, string, error)
	Membership(context.Context, string, string) (productaccess.Membership, error)
	Activate(context.Context, string, string) error
}

func sharedRole(g productaccess.Grant) pb.Role {
	if g.Owner {
		return pb.Role_ROLE_OWNER
	}
	if g.Role == accounts.ProductRole_PRODUCT_ROLE_ADMIN {
		return pb.Role_ROLE_ADMIN
	}
	return pb.Role_ROLE_MEMBER
}

func (s *Service) listShared(ctx context.Context, user string, req *pb.ListOrganizationsRequest) (*connect.Response[pb.ListOrganizationsResponse], error) {
	grants, next, err := s.Directory.List(ctx, user, req.PageSize, req.PageToken)
	if connect.CodeOf(err) == connect.CodeInvalidArgument {
		return nil, errInvalidf("invalid organization page")
	}
	if err != nil {
		return nil, errUnavailable("organization directory unavailable")
	}
	out := &pb.ListOrganizationsResponse{NextPageToken: next}
	for _, g := range grants {
		out.Organizations = append(out.Organizations, organizationProto(g.OrganizationID, g.Name, g.Created, sharedRole(g)))
	}
	return connect.NewResponse(out), nil
}

func managedProcedure(procedure string) bool {
	switch procedure {
	case rpc.DeviceServiceListDevicesProcedure, rpc.SnapshotServiceListTemplatesProcedure, rpc.SnapshotServiceGetSnapshotProcedure,
		rpc.SandboxServiceCreateSandboxProcedure, rpc.SandboxServiceGetSandboxProcedure, rpc.SandboxServiceGetSandboxByCreateRequestProcedure,
		rpc.SandboxServiceListSandboxesProcedure, rpc.SandboxServicePauseSandboxProcedure, rpc.SandboxServiceResumeSandboxProcedure, rpc.SandboxServiceDeleteSandboxProcedure,
		rpc.DataPathServiceAuthorizeRelayProcedure, rpc.RelayServiceExecProcedure, rpc.RelayServiceAttachExecProcedure, rpc.RelayServiceReadFileProcedure, rpc.RelayServiceWriteFileProcedure:
		return true
	}
	return false
}

func (a *Authenticator) managed(ctx context.Context, procedure, org, header string) (auth.Principal, error) {
	s := a.Service
	v, ok := a.Logto.(interface {
		ValidateManaged(context.Context, string, string) error
	})
	raw, bearer := strings.CutPrefix(header, "Bearer ")
	const rejected = "invalid service credential"
	if s == nil || s.Directory == nil || s.SandRunClientID == "" || !ok || !bearer {
		return auth.Principal{}, errUnauthenticated(rejected)
	}
	if err := v.ValidateManaged(ctx, raw, s.SandRunClientID); err != nil {
		return auth.Principal{}, tokenError(err, rejected)
	}
	if !managedProcedure(procedure) {
		return auth.Principal{}, errPermission("unsupported managed operation")
	}
	id, err := normalizeID("organization_id", org)
	if err != nil {
		return auth.Principal{}, err
	}
	// Agent messages already support an organization-scoped API principal.
	// The machine has no API key row and never receives a user membership.
	return auth.Principal{Kind: pb.PrincipalKind_PRINCIPAL_KIND_API_KEY, ID: id, OrganizationID: id, ManagedClient: s.SandRunClientID}, nil
}

type grantKey struct{}

func sharedGrant(ctx context.Context) productaccess.Grant {
	g, _ := ctx.Value(grantKey{}).(productaccess.Grant)
	return g
}

func (s *Service) prepareShared(ctx context.Context, req connect.AnyRequest) (context.Context, error) {
	procedure := req.Spec().Procedure
	switch procedure {
	case rpc.BillingServiceLinkBillingAccountProcedure, rpc.BillingServiceUnlinkBillingAccountProcedure, rpc.BillingServiceListLinkableBillingAccountsProcedure:
		return ctx, errPrecondition("manage organization billing in Delino Accounts")
	}
	p, ok := auth.PrincipalFrom(ctx)
	if !ok || !p.IsUser() {
		return ctx, nil
	}
	msg := req.Any()
	if lookup, ok := msg.(*pb.GetSandboxByCreateRequestRequest); ok {
		msg = lookup.GetCreateRequest()
	}
	target, ok := msg.(interface{ GetOrganizationId() string })
	if !ok {
		return ctx, nil
	}
	org, err := normalizeID("organization_id", target.GetOrganizationId())
	if err != nil {
		return ctx, err
	}
	g, err := s.liveGrant(ctx, p.ID, org)
	if err != nil {
		return ctx, err
	}
	created, err := s.syncGrant(ctx, p.ID, g)
	if err != nil {
		return ctx, s.internal(ctx, "project organization", err)
	}
	// The status handler already refreshes after authorizing the caller.
	if created && procedure != rpc.BillingServiceGetBillingStatusProcedure {
		s.Billing.RefreshDirectoryLink(ctx, org)
	}
	return context.WithValue(ctx, grantKey{}, g), nil
}

func accessError(err error) error {
	if errors.Is(err, productaccess.ErrDenied) {
		return &directoryAccessError{response: errNotFound("organization"), failure: err}
	}
	if err != nil {
		return directoryUnavailable(err)
	}
	return nil
}

func directoryUnavailable(err error) error {
	return &directoryAccessError{response: errUnavailable("organization directory unavailable"), failure: err}
}

func (s *Service) liveGrant(ctx context.Context, user, org string) (productaccess.Grant, error) {
	g, err := s.Directory.Check(ctx, user, org)
	if err != nil {
		return productaccess.Grant{}, accessError(err)
	}
	if g.OrganizationID != org || g.MembershipID == "" {
		return productaccess.Grant{}, errUnavailable("invalid organization grant")
	}
	return g, nil
}

func (s *Service) checkKey(ctx context.Context, p auth.Principal, org string) error {
	if p.OrganizationID != org {
		return errNotFound("organization")
	}
	if p.ManagedClient != "" {
		if p.ManagedClient != s.SandRunClientID {
			return errPermission("unknown service")
		}
		return accessError(s.Directory.CheckService(ctx, org, p.ManagedClient))
	}
	if p.KeyMembership != "" {
		g, err := s.liveGrant(ctx, p.KeyCreator, org)
		if err != nil {
			return err
		}
		if g.MembershipID != p.KeyMembership {
			return errUnauthenticated("expired membership")
		}
		return nil
	}
	// The organization owns this key. The creator may have left.
	m, err := s.Directory.Membership(ctx, p.KeyCreator, org)
	if err != nil {
		return directoryUnavailable(err)
	}
	if m.OrganizationDeleted {
		return errNotFound("organization")
	}
	return nil
}

func (s *Service) checkIssuer(ctx context.Context, org, user string, action authz.Action) error {
	if s.Fixture != nil {
		return nil
	}
	live, err := s.liveGrant(ctx, user, org)
	if err != nil {
		return err
	}
	if sharedGrant(ctx).MembershipID != live.MembershipID || !authz.RoleAllowed(sharedRole(live), action) {
		return errPermission("credential issuer changed")
	}
	return nil
}

// Hold the organization lock before checking the issuer's local membership.
// Cleanup either observes the committed credential or removes the membership first.
func (s *Service) lockIssuer(ctx context.Context, tx pgx.Tx, org, user string, action authz.Action, liveErr error) error {
	if s.Fixture != nil {
		return nil
	}
	role, err := readDirectoryMembershipRole(ctx, tx, org, user, sharedGrant(ctx).MembershipID, true)
	if errors.Is(err, pgx.ErrNoRows) {
		return errNotFound("organization")
	}
	if err != nil {
		return err
	}
	if liveErr != nil {
		return liveErr
	}
	if !authz.RoleAllowed(role, action) {
		return errPermission("credential issuer changed")
	}
	return nil
}

func readDirectoryMembershipRole(ctx context.Context, q db.Querier, org, user, member string, lock bool) (pb.Role, error) {
	query := `SELECT role FROM memberships WHERE organization_id=$1 AND user_id=$2 AND membership_id=$3`
	if lock {
		query += " FOR SHARE"
	}
	var role pb.Role
	err := q.QueryRow(ctx, query, org, user, member).Scan(&role)
	return role, err
}

func (s *Service) authorizeShared(ctx context.Context, q db.Querier, p auth.Principal, org string, action authz.Action, snapshot *auth.MembershipSnapshot) (auth.Principal, pb.Role, error) {
	if p.IsAPIKey() {
		if !authz.APIKeyAllowed(action) {
			return p, 0, errPermission("API keys cannot perform this action")
		}
		return p, 0, s.checkKey(ctx, p, org)
	}
	if !p.IsUser() {
		return p, 0, errPermission("user required")
	}
	g := sharedGrant(ctx)
	// Recheck relay admissions, session registration and locked billing
	// decisions even when the request already checked a grant.
	if g.OrganizationID != org || snapshot != nil || action == authz.ActionManageBilling {
		live, err := s.liveGrant(ctx, p.ID, org)
		if err != nil {
			return p, 0, err
		}
		if g.MembershipID != "" && g.MembershipID != live.MembershipID {
			return p, 0, errNotFound("organization")
		}
		g = live
	}
	role := sharedRole(g)
	if !authz.RoleAllowed(role, action) {
		return p, role, errPermission("the caller's role does not allow this action")
	}
	if snapshot != nil {
		err := q.QueryRow(ctx, `SELECT membership_id::text,(SELECT COALESCE(max(delivery_id),0) FROM control_events)
			FROM memberships WHERE organization_id=$1 AND user_id=$2 AND membership_id=$3`, org, p.ID, g.MembershipID).Scan(&snapshot.ID, &snapshot.DeliveryID)
		if errors.Is(err, pgx.ErrNoRows) {
			return p, 0, errNotFound("organization")
		}
		if err != nil {
			return p, 0, s.internal(ctx, "read shared membership", err)
		}
	}
	return p, role, nil
}
