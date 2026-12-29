// SPDX-License-Identifier: FSL-1.1-ALv2

package sessions

import (
	"errors"
	"testing"

	"github.com/delinoio/mono/servers/sandcrew-api/internal/db/dbtest"
	"github.com/delinoio/mono/servers/sandcrew-api/internal/membership"
)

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
