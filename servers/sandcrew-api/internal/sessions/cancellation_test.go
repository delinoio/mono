// SPDX-License-Identifier: FSL-1.1-ALv2

package sessions

import (
	"context"
	"errors"
	"testing"

	"connectrpc.com/connect"

	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/servers/sandcrew-api/internal/db/dbtest"
	"github.com/delinoio/mono/servers/sandcrew-api/internal/membership"
	"github.com/delinoio/mono/servers/sandcrew-api/internal/sandrun"
)

type cancellationMembership struct {
	sandrun.API
	code connect.Code
}

func (m cancellationMembership) GetOrganization(context.Context, string, string) (*sandrunv1.Organization, error) {
	if m.code != 0 {
		return nil, connect.NewError(m.code, errors.New("test membership lookup"))
	}
	return &sandrunv1.Organization{CallerRole: sandrunv1.Role_ROLE_MEMBER}, nil
}

func TestDelegatedCancellationRequiresCurrentSandRunMembership(t *testing.T) {
	database := dbtest.New(t)
	org := dbtest.ID(t)
	for _, tc := range []struct {
		name  string
		code  connect.Code
		count int
	}{
		{name: "current", count: 1},
		{name: "departed", code: connect.CodeNotFound},
		{name: "unavailable", code: connect.CodeUnavailable},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			requestID := dbtest.ID(t)
			service := &Service{DB: database, SandRun: cancellationMembership{code: tc.code}}
			_, err := service.CancelCreation(ctx, org, "user", "delegate", requestID, "")
			if tc.code == 0 && err != nil || tc.code != 0 && connect.CodeOf(err) != tc.code {
				t.Errorf("cancellation with %s membership: %v", tc.name, err)
			}
			var count int
			if err := database.Pool.QueryRow(ctx, `SELECT count(*) FROM delegated_cancellations WHERE client_request_id=$1`, requestID).Scan(&count); err != nil || count != tc.count {
				t.Fatalf("cancellations = %d, want %d, err=%v", count, tc.count, err)
			}
		})
	}
}

func TestDelegatedCancellationRequiresActiveDirectoryBinding(t *testing.T) {
	database := dbtest.New(t)
	ctx := t.Context()
	service := &Service{DB: database}
	org, member, requestID := dbtest.ID(t), dbtest.ID(t), dbtest.ID(t)
	if _, err := database.Pool.Exec(ctx, `INSERT INTO directory_members(organization_id,user_id,membership_id,retiring) VALUES ($1,'user',$2,true)`, org, member); err != nil {
		t.Fatal(err)
	}
	if _, err := service.CancelCreation(ctx, org, "user", "delegate", requestID, member); !errors.Is(err, membership.ErrNotMember) {
		t.Fatalf("cancellation with a retiring binding: %v", err)
	}
	var count int
	if err := database.Pool.QueryRow(ctx, `SELECT count(*) FROM delegated_cancellations`).Scan(&count); err != nil || count != 0 {
		t.Fatalf("cancellations after retirement = %d, want 0, err=%v", count, err)
	}
	replacement := dbtest.ID(t)
	if _, err := database.Pool.Exec(ctx, `UPDATE directory_members SET membership_id=$2,retiring=false WHERE membership_id=$1`, member, replacement); err != nil {
		t.Fatal(err)
	}
	if _, err := service.CancelCreation(ctx, org, "user", "delegate", requestID, replacement); err != nil {
		t.Fatal(err)
	}
	if err := database.Pool.QueryRow(ctx, `SELECT count(*) FROM delegated_cancellations`).Scan(&count); err != nil || count != 1 {
		t.Fatalf("cancellations with an active binding = %d, want 1, err=%v", count, err)
	}
}
