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

func (handler *OrganizationHandler) productOrganization(ctx context.Context, id string, product v1.Product) (string, error) {
	if err := checkProduct(product); err != nil {
		return "", err
	}
	caller, ok := auth.CallerFrom(ctx)
	if !ok || caller.Kind != auth.TokenKindMachineToMachine || caller.Token.ClientID == "" || handler.productClients[caller.Token.ClientID] != product {
		return "", permissionDenied("product not assigned to this client")
	}
	return normalizeID("organization_id", id)
}

const productAccessQuery = `SELECT m.membership_id::text, CASE WHEN m.role=$3 THEN $4::smallint ELSE g.role END
 FROM organization_members m JOIN organizations o USING (organization_id)
 LEFT JOIN organization_grants g ON g.membership_id=m.membership_id AND g.product=$2
 WHERE m.organization_id=$1 AND o.delete_time IS NULL AND (m.role=$3 OR g.role IS NOT NULL) `

func (handler *OrganizationHandler) CheckProductAccess(ctx context.Context, req *connect.Request[v1.CheckProductAccessRequest]) (*connect.Response[v1.CheckProductAccessResponse], error) {
	id, err := handler.productOrganization(ctx, req.Msg.OrganizationId, req.Msg.Product)
	if err != nil {
		return nil, err
	}
	user, err := userIDField(req.Msg.UserId)
	if err != nil {
		return nil, err
	}
	out := new(v1.CheckProductAccessResponse)
	err = handler.db.Pool.QueryRow(ctx, productAccessQuery+`AND m.user_id=$5`, id, req.Msg.Product, orgOwner, productAdmin, user).Scan(&out.MembershipId, &out.Role)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, notFound("product access not found")
	}
	if err != nil {
		return nil, handler.internal(ctx, "check_product_access", err)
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
	err = handler.db.InTx(ctx, func(tx pgx.Tx) error {
		if err := lockOrganization(ctx, tx, id); err != nil {
			return err
		}
		var role v1.ProductRole
		err := tx.QueryRow(ctx, productAccessQuery+`AND m.membership_id=$5`, id, product, orgOwner, productAdmin, member).Scan(&member, &role)
		if errors.Is(err, pgx.ErrNoRows) {
			return notFound("product access not found")
		}
		if err != nil {
			return err
		}
		if _, err = tx.Exec(ctx, `INSERT INTO organization_products (organization_id,product,activated_by,activate_time) VALUES ($1,$2,$3,$4)
   ON CONFLICT (organization_id,product) DO NOTHING`, id, product, member, handler.timestamp()); err != nil {
			return err
		}
		return tx.QueryRow(ctx, `SELECT activate_time FROM organization_products WHERE organization_id=$1 AND product=$2`, id, product).Scan(&activated)
	})
	if err != nil {
		return nil, handler.internal(ctx, "record_product_activation", err)
	}
	return connect.NewResponse(&v1.RecordProductActivationResponse{Activation: &v1.ProductActivation{Product: product, ActivateTime: timestamppb.New(activated)}}), nil
}
