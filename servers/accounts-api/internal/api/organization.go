// SPDX-License-Identifier: FSL-1.1-ALv2

package api

import (
	"context"
	"errors"
	"regexp"
	"strings"
	"time"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5"
	"google.golang.org/protobuf/types/known/timestamppb"

	v1 "github.com/delinoio/mono/protos/delino/accounts/v1"
	"github.com/delinoio/mono/servers/accounts-api/internal/db"
)

type OrganizationHandler struct{ *Service }

const (
	orgOwner      = v1.OrganizationRole_ORGANIZATION_ROLE_OWNER
	orgAdmin      = v1.OrganizationRole_ORGANIZATION_ROLE_ADMIN
	orgMember     = v1.OrganizationRole_ORGANIZATION_ROLE_MEMBER
	productAdmin  = v1.ProductRole_PRODUCT_ROLE_ADMIN
	productMember = v1.ProductRole_PRODUCT_ROLE_MEMBER
)

var teamSlug = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{1,61}[a-z0-9]$`)

func validTeamSlug(slug string) bool {
	switch slug {
	case "callback", "invite", "settings", "products", "api", "assets", "new":
		return false
	}
	return !strings.HasPrefix(slug, "personal-") && teamSlug.MatchString(slug)
}

func organizationWrite[Response any](ctx context.Context, handler *OrganizationHandler, operation string, run func(pgx.Tx, string, *Response) error) (*connect.Response[Response], error) {
	user, err := callerUserID(ctx)
	if err != nil {
		return nil, err
	}
	response := new(Response)
	err = handler.db.InTx(ctx, func(tx pgx.Tx) error {
		deleting, err := lockAndCheckAccountNotDeleting(ctx, tx, user)
		if err != nil {
			return err
		}
		if deleting {
			return failedPrecondition("account deletion is in progress")
		}
		return run(tx, user, response)
	})
	if err != nil {
		return nil, handler.internal(ctx, operation, err)
	}
	return connect.NewResponse(response), nil
}

func (handler *OrganizationHandler) create(ctx context.Context, tx pgx.Tx, user, name, slug string, personal bool) (*v1.Organization, error) {
	id, err := newID()
	if err != nil {
		return nil, err
	}
	var personalUser *string
	if personal {
		personalUser = &user
		slug = "personal-" + id
	}
	now := handler.timestamp()
	result, err := tx.Exec(ctx, `INSERT INTO organizations (organization_id, slug, name, personal_user_id, create_time)
		VALUES ($1,$2,$3,$4,$5) ON CONFLICT (personal_user_id) DO NOTHING`, id, slug, name, personalUser, now)
	if db.IsUniqueViolation(err) {
		return nil, alreadyExists("organization slug is not available")
	}
	if err != nil {
		return nil, err
	}
	if result.RowsAffected() == 0 {
		if err := tx.QueryRow(ctx, `SELECT organization_id::text FROM organizations WHERE personal_user_id=$1`, user).Scan(&id); err != nil {
			return nil, err
		}
	} else {
		membership, err := newID()
		if err != nil {
			return nil, err
		}
		if _, err = tx.Exec(ctx, `INSERT INTO organization_members (membership_id,organization_id,user_id,role) VALUES ($1,$2,$3,$4)`, membership, id, user, orgOwner); err != nil {
			return nil, err
		}
		if err = handler.recordAccountAudit(ctx, tx, user, "organization_created", map[string]string{"organization_id": id}, now); err != nil {
			return nil, err
		}
	}
	return findOrganization(ctx, tx, user, id, "")
}

func (handler *OrganizationHandler) EnsurePersonalOrganization(ctx context.Context, _ *connect.Request[v1.EnsurePersonalOrganizationRequest]) (*connect.Response[v1.EnsurePersonalOrganizationResponse], error) {
	return organizationWrite(ctx, handler, "ensure_personal", func(tx pgx.Tx, user string, out *v1.EnsurePersonalOrganizationResponse) error {
		organization, err := handler.create(ctx, tx, user, "Personal", "", true)
		out.Organization = organization
		return err
	})
}

func (handler *OrganizationHandler) CreateOrganization(ctx context.Context, req *connect.Request[v1.CreateOrganizationRequest]) (*connect.Response[v1.CreateOrganizationResponse], error) {
	name, err := billingAccountName(req.Msg.Name)
	if err != nil {
		return nil, err
	}
	if !validTeamSlug(req.Msg.Slug) {
		return nil, invalidArgument("invalid or reserved organization slug")
	}
	return organizationWrite(ctx, handler, "create_organization", func(tx pgx.Tx, user string, out *v1.CreateOrganizationResponse) error {
		organization, err := handler.create(ctx, tx, user, name, req.Msg.Slug, false)
		out.Organization = organization
		return err
	})
}

const memberFields = `m.membership_id::text, m.user_id, m.role,
	ARRAY(SELECT product FROM organization_grants g WHERE g.membership_id=m.membership_id ORDER BY product),
	ARRAY(SELECT role::integer FROM organization_grants g WHERE g.membership_id=m.membership_id ORDER BY product)`

const organizationSelect = `SELECT o.organization_id::text,o.slug,o.name,o.personal_user_id IS NOT NULL,o.create_time,
	ARRAY(SELECT product FROM organization_products p WHERE p.organization_id=o.organization_id ORDER BY product),
	ARRAY(SELECT activate_time FROM organization_products p WHERE p.organization_id=o.organization_id ORDER BY product),` + memberFields + `
	FROM organizations o JOIN organization_members m USING (organization_id)
	WHERE o.delete_time IS NULL AND m.user_id=$1 `

func scanOrgMember(row pgx.Row, fields ...any) (*v1.OrganizationMember, error) {
	member := new(v1.OrganizationMember)
	var products, roles []int32
	if err := row.Scan(append(fields, &member.MembershipId, &member.UserId, &member.Role, &products, &roles)...); err != nil {
		return nil, err
	}
	for index, product := range products {
		member.Grants = append(member.Grants, &v1.ProductGrant{Product: v1.Product(product), Role: v1.ProductRole(roles[index])})
	}
	return member, nil
}

func scanOrganization(row pgx.Row) (*v1.Organization, error) {
	organization := &v1.Organization{Kind: v1.OrganizationKind_ORGANIZATION_KIND_TEAM}
	var personal bool
	var created time.Time
	var products []int32
	var times []time.Time
	member, err := scanOrgMember(row, &organization.OrganizationId, &organization.Slug, &organization.Name, &personal, &created, &products, &times)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, notFound("organization not found")
	}
	if err != nil {
		return nil, err
	}
	if personal {
		organization.Kind = v1.OrganizationKind_ORGANIZATION_KIND_PERSONAL
	}
	organization.Membership = member
	organization.CreateTime = timestamppb.New(created)
	for index, product := range products {
		organization.Activations = append(organization.Activations, &v1.ProductActivation{Product: v1.Product(product), ActivateTime: timestamppb.New(times[index])})
	}
	return organization, nil
}

func findOrganization(ctx context.Context, query db.Querier, user, id, slug string) (*v1.Organization, error) {
	if slug != "" {
		if strings.ContainsRune(slug, 0) || len(slug) > 63 {
			return nil, invalidArgument("invalid slug")
		}
		return scanOrganization(query.QueryRow(ctx, organizationSelect+`AND o.slug=$2`, user, slug))
	}
	id, err := normalizeID("organization_id", id)
	if err != nil {
		return nil, err
	}
	return scanOrganization(query.QueryRow(ctx, organizationSelect+`AND o.organization_id=$2`, user, id))
}

func (handler *OrganizationHandler) GetOrganization(ctx context.Context, req *connect.Request[v1.GetOrganizationRequest]) (*connect.Response[v1.GetOrganizationResponse], error) {
	user, err := callerUserID(ctx)
	if err != nil {
		return nil, err
	}
	organization, err := findOrganization(ctx, handler.db.Pool, user, req.Msg.GetOrganizationId(), req.Msg.GetSlug())
	if err != nil {
		return nil, handler.internal(ctx, "get_organization", err)
	}
	return connect.NewResponse(&v1.GetOrganizationResponse{Organization: organization}), nil
}

func orgPage(raw, rpc, scope string, size int32) (pageToken, int, error) {
	limit, err := pageSize(size)
	if err != nil {
		return pageToken{}, 0, err
	}
	token, err := decodePageToken(raw, rpc, scope)
	if err != nil {
		return pageToken{}, 0, err
	}
	if token.After != "" {
		if _, err := normalizeID("page_token", token.After); err != nil {
			return pageToken{}, 0, err
		}
	}
	token.RPC, token.Scope = rpc, scope
	return token, limit, nil
}

func (handler *OrganizationHandler) ListOrganizations(ctx context.Context, req *connect.Request[v1.ListOrganizationsRequest]) (*connect.Response[v1.ListOrganizationsResponse], error) {
	user, err := callerUserID(ctx)
	if err != nil {
		return nil, err
	}
	token, limit, err := orgPage(req.Msg.PageToken, "ListOrganizations", user, req.Msg.PageSize)
	if err != nil {
		return nil, err
	}
	rows, err := handler.db.Pool.Query(ctx, organizationSelect+`AND ($2::text='' OR o.organization_id>NULLIF($2,'')::uuid) ORDER BY o.organization_id LIMIT $3`, user, token.After, limit+1)
	if err != nil {
		return nil, handler.internal(ctx, "list_organizations", err)
	}
	items, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (*v1.Organization, error) { return scanOrganization(row) })
	if err != nil {
		return nil, handler.internal(ctx, "scan_organizations", err)
	}
	out := &v1.ListOrganizationsResponse{Organizations: items}
	if len(items) > limit {
		out.Organizations = items[:limit]
		token.After = items[limit-1].OrganizationId
		out.NextPageToken = encodePageToken(token)
	}
	return connect.NewResponse(out), nil
}

func (handler *OrganizationHandler) ListOrganizationMembers(ctx context.Context, req *connect.Request[v1.ListOrganizationMembersRequest]) (*connect.Response[v1.ListOrganizationMembersResponse], error) {
	user, err := callerUserID(ctx)
	if err != nil {
		return nil, err
	}
	id, err := normalizeID("organization_id", req.Msg.OrganizationId)
	if err != nil {
		return nil, err
	}
	token, limit, err := orgPage(req.Msg.PageToken, "ListOrganizationMembers", id+":"+user, req.Msg.PageSize)
	if err != nil {
		return nil, err
	}
	out := new(v1.ListOrganizationMembersResponse)
	err = handler.db.InReadSnapshot(ctx, func(tx pgx.Tx) error {
		if _, err := findOrganization(ctx, tx, user, id, ""); err != nil {
			return err
		}
		rows, err := tx.Query(ctx, `SELECT `+memberFields+` FROM organization_members m WHERE m.organization_id=$1 AND ($2::text='' OR m.membership_id>NULLIF($2,'')::uuid) ORDER BY m.membership_id LIMIT $3`, id, token.After, limit+1)
		if err != nil {
			return err
		}
		items, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (*v1.OrganizationMember, error) { return scanOrgMember(row) })
		if err != nil {
			return err
		}
		if len(items) > limit {
			items = items[:limit]
			token.After = items[limit-1].MembershipId
			out.NextPageToken = encodePageToken(token)
		}
		out.Members = items
		return nil
	})
	if err != nil {
		return nil, handler.internal(ctx, "list_organization_members", err)
	}
	return connect.NewResponse(out), nil
}
