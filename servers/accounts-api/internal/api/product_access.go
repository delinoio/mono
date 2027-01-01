// SPDX-License-Identifier: FSL-1.1-ALv2

package api

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5"
	"google.golang.org/protobuf/types/known/timestamppb"

	v1 "github.com/delinoio/mono/protos/delino/accounts/v1"
	"github.com/delinoio/mono/servers/accounts-api/internal/auth"
)

func checkProduct(product v1.Product) error {
	if _, ok := v1.Product_name[int32(product)]; !ok || product == 0 {
		return invalidArgument("unknown product")
	}
	return nil
}

func (handler *OrganizationHandler) SetProductAccess(ctx context.Context, req *connect.Request[v1.SetProductAccessRequest]) (*connect.Response[v1.SetProductAccessResponse], error) {
	grant := req.Msg.Grant
	if err := checkProduct(grant.GetProduct()); err != nil {
		return nil, err
	}
	if grant.Role != productMember && grant.Role != productAdmin {
		return nil, invalidArgument("invalid product role")
	}
	return changeOrganization(ctx, handler, req.Msg, "product_granted", func(change orgChange, _ *v1.SetProductAccessResponse) error {
		if change.actor.Role != orgOwner {
			return permissionDenied("owner required")
		}
		change.details["product"] = grant.Product.String()
		change.details["role"] = grant.Role.String()
		return change.exec(`INSERT INTO organization_grants (membership_id,product,role) VALUES ($1,$2,$3)
   ON CONFLICT (membership_id,product) DO UPDATE SET role=EXCLUDED.role`, change.target.MembershipId, grant.Product, grant.Role)
	})
}

func (handler *OrganizationHandler) RevokeProductAccess(ctx context.Context, req *connect.Request[v1.RevokeProductAccessRequest]) (*connect.Response[v1.RevokeProductAccessResponse], error) {
	if err := checkProduct(req.Msg.Product); err != nil {
		return nil, err
	}
	return changeOrganization(ctx, handler, req.Msg, "product_revoked", func(change orgChange, _ *v1.RevokeProductAccessResponse) error {
		if change.actor.Role != orgOwner {
			return permissionDenied("owner required")
		}
		change.details["product"] = req.Msg.Product.String()
		return change.exec(`DELETE FROM organization_grants WHERE membership_id=$1 AND product=$2`, change.target.MembershipId, req.Msg.Product)
	})
}

func machineClientID(ctx context.Context) string {
	caller, ok := auth.CallerFrom(ctx)
	if !ok || caller.Kind != auth.TokenKindMachineToMachine {
		return ""
	}
	return caller.Token.ClientID
}

func (handler *OrganizationHandler) logProductAccessDenied(ctx context.Context, clientID string, product v1.Product) {
	handler.logger.WarnContext(ctx, "product_access_denied",
		slog.String("client_id", clientID), slog.String("product", product.String()))
}

func (handler *OrganizationHandler) requireProduct(ctx context.Context, product v1.Product) error {
	if err := checkProduct(product); err != nil {
		return err
	}
	clientID := machineClientID(ctx)
	if clientID == "" || handler.productClients[clientID] != product {
		handler.logProductAccessDenied(ctx, clientID, product)
		return permissionDenied("product not assigned to this client")
	}
	return nil
}

func (handler *OrganizationHandler) productOrganization(ctx context.Context, id string, product v1.Product) (string, error) {
	if err := handler.requireProduct(ctx, product); err != nil {
		return "", err
	}
	return normalizeID("organization_id", id)
}

const productAccessFrom = `
 FROM organization_members m JOIN organizations o USING (organization_id)
 LEFT JOIN organization_grants g ON g.membership_id=m.membership_id AND g.product=$2
 WHERE o.delete_time IS NULL AND (m.role=$3 OR g.role IS NOT NULL) `

const productAccessFields = `m.membership_id::text, CASE WHEN m.role=$3 THEN $4::smallint ELSE g.role END`

func (handler *OrganizationHandler) ListProductOrganizations(ctx context.Context, req *connect.Request[v1.ListProductOrganizationsRequest]) (*connect.Response[v1.ListProductOrganizationsResponse], error) {
	product := req.Msg.Product
	if err := handler.requireProduct(ctx, product); err != nil {
		return nil, err
	}
	user, err := userIDField(req.Msg.UserId)
	if err != nil {
		return nil, err
	}
	token, limit, err := orgPage(req.Msg.PageToken, "ListProductOrganizations", product.String()+":"+user, req.Msg.PageSize)
	if err != nil {
		return nil, err
	}
	rows, err := handler.db.Pool.Query(ctx, `SELECT o.organization_id::text,o.name,o.create_time,m.role=$3,`+productAccessFields+productAccessFrom+`
 AND m.user_id=$1 AND ($5::text='' OR m.organization_id>NULLIF($5,'')::uuid) ORDER BY m.organization_id LIMIT $6`, user, product, orgOwner, productAdmin, token.After, limit+1)
	if err != nil {
		return nil, handler.internal(ctx, "list_product_organizations", err)
	}
	items, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (*v1.ProductOrganization, error) {
		item := new(v1.ProductOrganization)
		var created time.Time
		if err := row.Scan(&item.OrganizationId, &item.Name, &created, &item.Owner, &item.MembershipId, &item.Role); err != nil {
			return nil, err
		}
		item.CreateTime = timestamppb.New(created)
		return item, nil
	})
	if err != nil {
		return nil, handler.internal(ctx, "scan_product_organizations", err)
	}
	out := &v1.ListProductOrganizationsResponse{Organizations: items}
	if len(items) > limit {
		out.Organizations = items[:limit]
		token.After = items[limit-1].OrganizationId
		out.NextPageToken = encodePageToken(token)
	}
	return connect.NewResponse(out), nil
}

func (handler *OrganizationHandler) GetMembershipState(ctx context.Context, req *connect.Request[v1.GetMembershipStateRequest]) (*connect.Response[v1.GetMembershipStateResponse], error) {
	id, err := handler.productOrganization(ctx, req.Msg.OrganizationId, req.Msg.Product)
	if err != nil {
		return nil, err
	}
	user, err := userIDField(req.Msg.UserId)
	if err != nil {
		return nil, err
	}
	var deleted bool
	var member string
	err = handler.db.Pool.QueryRow(ctx, `SELECT o.delete_time IS NOT NULL, COALESCE(m.membership_id::text,'')
 FROM organizations o LEFT JOIN organization_members m ON m.organization_id=o.organization_id AND m.user_id=$2
 WHERE o.organization_id=$1`, id, user).Scan(&deleted, &member)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, notFound("organization not found")
	}
	if err != nil {
		return nil, handler.internal(ctx, "get_membership_state", err)
	}
	out := &v1.GetMembershipStateResponse{State: v1.MembershipState_MEMBERSHIP_STATE_ABSENT}
	if deleted {
		out.State = v1.MembershipState_MEMBERSHIP_STATE_ORGANIZATION_DELETED
	} else if member != "" {
		out.State = v1.MembershipState_MEMBERSHIP_STATE_CURRENT
		out.MembershipId = member
	}
	return connect.NewResponse(out), nil
}

func delegationAllowed(source, target v1.Product) bool {
	switch target {
	case v1.Product_PRODUCT_SANDRUN:
		return source == v1.Product_PRODUCT_SANDCREW || source == v1.Product_PRODUCT_SANDFLOW
	case v1.Product_PRODUCT_SANDCREW:
		return source == v1.Product_PRODUCT_SANDFLOW
	default:
		return false
	}
}

func (handler *OrganizationHandler) CheckProductAccess(ctx context.Context, req *connect.Request[v1.CheckProductAccessRequest]) (*connect.Response[v1.CheckProductAccessResponse], error) {
	id, err := handler.productOrganization(ctx, req.Msg.OrganizationId, req.Msg.Product)
	if err != nil {
		return nil, err
	}
	// Jobs, warm runners and cleanup have no acting user. Return only proof
	// of a live organization, never a user's membership or product grant.
	if req.Msg.UserId == "" && req.Msg.DelegatingClientId != "" {
		if req.Msg.Product != v1.Product_PRODUCT_OWNSAND || handler.productClients[req.Msg.DelegatingClientId] != v1.Product_PRODUCT_SANDRUN {
			handler.logProductAccessDenied(ctx, machineClientID(ctx), req.Msg.Product)
			return nil, permissionDenied("unsupported service delegation")
		}
		var created time.Time
		err := handler.db.Pool.QueryRow(ctx, `SELECT create_time FROM organizations WHERE organization_id=$1 AND delete_time IS NULL`, id).Scan(&created)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, notFound("organization not found")
		}
		if err != nil {
			return nil, handler.internal(ctx, "check_service_access", err)
		}
		return connect.NewResponse(&v1.CheckProductAccessResponse{CreateTime: timestamppb.New(created)}), nil
	}
	user, err := userIDField(req.Msg.UserId)
	if err != nil {
		return nil, err
	}
	out := new(v1.CheckProductAccessResponse)
	product := req.Msg.Product
	if client := req.Msg.DelegatingClientId; client != "" {
		source := handler.productClients[client]
		if !delegationAllowed(source, product) {
			handler.logProductAccessDenied(ctx, machineClientID(ctx), product)
			return nil, permissionDenied("unsupported delegation")
		}
		product = source
	}
	var created time.Time
	err = handler.db.Pool.QueryRow(ctx, `SELECT o.name,o.create_time,m.role=$3,`+productAccessFields+productAccessFrom+`AND m.organization_id=$1 AND m.user_id=$5`, id, product, orgOwner, productAdmin, user).Scan(&out.Name, &created, &out.Owner, &out.MembershipId, &out.Role)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, notFound("product access not found")
	}
	if err != nil {
		return nil, handler.internal(ctx, "check_product_access", err)
	}
	out.CreateTime = timestamppb.New(created)
	if req.Msg.DelegatingClientId != "" {
		out.Owner = false
		out.Role = v1.ProductRole_PRODUCT_ROLE_MEMBER
	}
	return connect.NewResponse(out), nil
}

func (handler *OrganizationHandler) RecordProductActivation(ctx context.Context, req *connect.Request[v1.RecordProductActivationRequest]) (*connect.Response[v1.RecordProductActivationResponse], error) {
	product := req.Msg.Product
	id, err := handler.productOrganization(ctx, req.Msg.OrganizationId, product)
	if err != nil {
		return nil, err
	}
	member, err := normalizeID("membership_id", req.Msg.MembershipId)
	if err != nil {
		return nil, err
	}
	var activated time.Time
	var inserted bool
	err = handler.db.InTx(ctx, func(tx pgx.Tx) error {
		if err := lockOrganization(ctx, tx, id); err != nil {
			return err
		}
		var role v1.ProductRole
		err := tx.QueryRow(ctx, `SELECT `+productAccessFields+productAccessFrom+`AND m.organization_id=$1 AND m.membership_id=$5`, id, product, orgOwner, productAdmin, member).Scan(&member, &role)
		if errors.Is(err, pgx.ErrNoRows) {
			return notFound("product access not found")
		}
		if err != nil {
			return err
		}
		tag, err := tx.Exec(ctx, `INSERT INTO organization_products (organization_id,product,activated_by,activate_time) VALUES ($1,$2,$3,$4)
   ON CONFLICT (organization_id,product) DO NOTHING`, id, product, member, handler.timestamp())
		if err != nil {
			return err
		}
		inserted = tag.RowsAffected() > 0
		return tx.QueryRow(ctx, `SELECT activate_time FROM organization_products WHERE organization_id=$1 AND product=$2`, id, product).Scan(&activated)
	})
	if err != nil {
		return nil, handler.internal(ctx, "record_product_activation", err)
	}
	if inserted {
		handler.logger.InfoContext(ctx, "product_activation_recorded",
			slog.String("client_id", machineClientID(ctx)),
			slog.String("product", product.String()),
			slog.String("organization_id", id),
			slog.String("membership_id", member))
	}
	return connect.NewResponse(&v1.RecordProductActivationResponse{Activation: &v1.ProductActivation{Product: product, ActivateTime: timestamppb.New(activated)}}), nil
}
