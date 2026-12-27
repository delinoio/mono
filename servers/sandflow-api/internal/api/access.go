// SPDX-License-Identifier: FSL-1.1-ALv2

package api

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5"

	"github.com/delinoio/mono/servers/internal/productaccess"
)

type Directory interface {
	Check(context.Context, string, string) (productaccess.Grant, error)
	Activate(context.Context, string, string) error
}

type grantKey struct{}

func grantFor(ctx context.Context) productaccess.Grant {
	grant, _ := ctx.Value(grantKey{}).(productaccess.Grant)
	return grant
}

func membership(ctx context.Context) *string {
	grant := grantFor(ctx)
	if grant.MembershipID == "" {
		return nil
	}
	return &grant.MembershipID
}

func (s *Service) authorize(ctx context.Context, user string, ids []string) (productaccess.Grant, error) {
	if s.Access == nil && len(ids) == 0 {
		return productaccess.Grant{}, nil
	}
	if s.Access == nil || len(ids) != 1 || !validID(ids[0]) {
		return productaccess.Grant{}, rpcError(connect.CodePermissionDenied, "current organization required")
	}
	grant, err := s.Access.Check(ctx, user, ids[0])
	if errors.Is(err, productaccess.ErrDenied) {
		return productaccess.Grant{}, rpcError(connect.CodePermissionDenied, "SandFlow access required")
	}
	if err != nil || !validID(grant.MembershipID) || grant.OrganizationID != ids[0] {
		return productaccess.Grant{}, rpcError(connect.CodeUnavailable, "organization directory unavailable")
	}
	return grant, nil
}

func (s *Service) ActivateProducts(ctx context.Context) {
	for ctx.Err() == nil {
		attempt, cancel := context.WithTimeout(ctx, 15*time.Second)
		err := s.activate(attempt)
		cancel()
		if err == nil {
			continue
		}
		if !errors.Is(err, pgx.ErrNoRows) && ctx.Err() == nil {
			slog.WarnContext(ctx, "sandflow_activation_failed")
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(time.Second):
		}
	}
}

func (s *Service) activate(ctx context.Context) error {
	var org, member string
	err := s.DB.Pool.QueryRow(ctx, `UPDATE pending_activations SET retry_at=now()+interval '30 seconds'
 WHERE membership_id=(SELECT membership_id FROM pending_activations WHERE retry_at<=now()
 ORDER BY retry_at LIMIT 1 FOR UPDATE SKIP LOCKED) RETURNING organization_id::text, membership_id::text`).Scan(&org, &member)
	if err != nil {
		return err
	}
	if err = s.Access.Activate(ctx, org, member); err != nil && !errors.Is(err, productaccess.ErrDenied) {
		return err
	}
	_, err = s.DB.Pool.Exec(ctx, "DELETE FROM pending_activations WHERE membership_id=$1", member)
	return err
}
