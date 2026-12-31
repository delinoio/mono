// SPDX-License-Identifier: FSL-1.1-ALv2

package membership

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"

	accounts "github.com/delinoio/mono/protos/delino/accounts/v1"
	pb "github.com/delinoio/mono/protos/delino/sandcrew/v1"
	"github.com/delinoio/mono/servers/internal/productaccess"
	"github.com/delinoio/mono/servers/sandcrew-api/internal/db"
)

type Directory struct {
	Client *productaccess.Client
	DB     *db.DB
}

func Role(grant productaccess.Grant) pb.Role {
	if grant.Owner {
		return pb.Role_ROLE_OWNER
	}
	if grant.Role == accounts.ProductRole_PRODUCT_ROLE_ADMIN {
		return pb.Role_ROLE_ADMIN
	}
	return pb.Role_ROLE_MEMBER
}

func (directory *Directory) Require(ctx context.Context, user, org, delegate, expected string, access Access) (string, error) {
	grant, err := directory.RequireGrant(ctx, user, org, delegate, expected, access)
	return grant.MembershipID, err
}

func (directory *Directory) RequireGrant(ctx context.Context, user, org, delegate, expected string, access Access) (productaccess.Grant, error) {
	var grant productaccess.Grant
	var err error
	if delegate != "" {
		grant, err = directory.Client.CheckDelegated(ctx, user, org, delegate)
	} else {
		grant, err = directory.Client.Check(ctx, user, org)
	}
	if errors.Is(err, productaccess.ErrDenied) {
		return productaccess.Grant{}, ErrNotMember
	}
	if err != nil {
		return productaccess.Grant{}, ErrUnavailable
	}
	if expected != "" && grant.MembershipID != expected {
		return productaccess.Grant{}, ErrNotMember
	}
	if access == Manager && Role(grant) == pb.Role_ROLE_MEMBER {
		return productaccess.Grant{}, errRole
	}
	if expected == "" {
		// Never attach private rows from before the cutover to a new grant.
		// A retired intent is cleanup work and cannot be adopted.
		if _, err = directory.DB.Pool.Exec(ctx, `INSERT INTO directory_members(organization_id,user_id,membership_id)
   SELECT $1,$2,$3 WHERE NOT EXISTS (SELECT 1 FROM directory_members WHERE organization_id=$1 AND user_id=$2)
    AND NOT EXISTS (SELECT 1 FROM sessions WHERE organization_id=$1 AND owner_user_id=$2)
    AND NOT EXISTS (SELECT 1 FROM session_creation_intents WHERE organization_id=$1 AND owner_user_id=$2 AND NOT retired)
    AND NOT EXISTS (SELECT 1 FROM vendor_credentials WHERE organization_id=$1 AND owner_user_id=$2)
    AND NOT EXISTS (SELECT 1 FROM session_secrets WHERE organization_id=$1 AND owner_user_id=$2)
   ON CONFLICT DO NOTHING`, org, user, grant.MembershipID); err != nil {
			return productaccess.Grant{}, err
		}
	}
	var matches bool
	if err = directory.DB.Pool.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM directory_members WHERE organization_id=$1 AND user_id=$2 AND membership_id=$3 AND NOT retiring)`, org, user, grant.MembershipID).Scan(&matches); err != nil {
		return productaccess.Grant{}, err
	}
	if !matches {
		return productaccess.Grant{}, ErrNotMember
	}
	return grant, nil
}

func Lock(ctx context.Context, tx pgx.Tx, member string) error {
	if member == "" {
		return ErrNotMember
	}
	tag, err := tx.Exec(ctx, `SELECT 1 FROM directory_members WHERE membership_id=$1 AND NOT retiring FOR SHARE`, member)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotMember
	}
	return nil
}

func QueueActivation(ctx context.Context, tx pgx.Tx, member string) error {
	if member == "" {
		return ErrNotMember
	}
	_, err := tx.Exec(ctx, `INSERT INTO directory_activations(membership_id) VALUES ($1) ON CONFLICT DO NOTHING`, member)
	return err
}

func (directory *Directory) Activate(ctx context.Context) error {
	rows, err := directory.DB.Pool.Query(ctx, `UPDATE directory_activations a SET attempted_at=now() FROM directory_members m
 WHERE m.membership_id=a.membership_id AND a.membership_id IN (SELECT membership_id FROM directory_activations ORDER BY attempted_at,membership_id LIMIT 50)
 RETURNING m.organization_id::text,m.membership_id::text`)
	if err != nil {
		return err
	}
	type pending struct{ Org, Member string }
	batch, err := pgx.CollectRows(rows, pgx.RowToStructByPos[pending])
	if err != nil {
		return err
	}
	for _, item := range batch {
		if err := directory.Client.Activate(ctx, item.Org, item.Member); err != nil && !errors.Is(err, productaccess.ErrDenied) {
			return err
		}
		if _, err := directory.DB.Pool.Exec(ctx, `DELETE FROM directory_activations WHERE membership_id=$1`, item.Member); err != nil {
			return err
		}
	}
	return nil
}
