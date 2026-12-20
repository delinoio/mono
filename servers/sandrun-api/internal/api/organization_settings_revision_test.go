// SPDX-License-Identifier: FSL-1.1-ALv2

package api_test

import (
	"context"
	"testing"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/fieldmaskpb"

	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/servers/sandrun-api/internal/testenv"
)

// TestOrganizationSettingsRevision checks that every organization read and
// save reports the settings revision, that a value change advances it by one
// in the save, and that a save which changes no value keeps it.
func TestOrganizationSettingsRevision(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	ctx := context.Background()
	org := env.NewOrg("alice")
	mask := &fieldmaskpb.FieldMask{Paths: []string{"max_dev_sessions_per_user"}}
	save := func(limit *int32) *sandrunv1.Organization {
		t.Helper()
		resp, err := env.User(org.Owner).Organization.UpdateOrganizationSettings(ctx, connect.NewRequest(&sandrunv1.UpdateOrganizationSettingsRequest{
			OrganizationId: org.ID, Settings: &sandrunv1.OrganizationSettings{MaxDevSessionsPerUser: limit}, UpdateMask: mask}))
		if err != nil {
			t.Fatalf("save %v: %v", limit, err)
		}
		return resp.Msg.GetOrganization()
	}
	get := func() *sandrunv1.Organization {
		t.Helper()
		resp, err := env.User(org.Member).Organization.GetOrganization(ctx, connect.NewRequest(&sandrunv1.GetOrganizationRequest{OrganizationId: org.ID}))
		if err != nil {
			t.Fatal(err)
		}
		return resp.Msg.GetOrganization()
	}
	listed := func() int64 {
		t.Helper()
		resp, err := env.User(org.Member).Organization.ListOrganizations(ctx, connect.NewRequest(&sandrunv1.ListOrganizationsRequest{}))
		if err != nil {
			t.Fatal(err)
		}
		for _, o := range resp.Msg.GetOrganizations() {
			if o.GetOrganizationId() == org.ID {
				return o.GetSettingsRevision()
			}
		}
		t.Fatalf("organization %s is not listed", org.ID)
		return 0
	}
	check := func(what string, got *sandrunv1.Organization, want int64) {
		t.Helper()
		if got.GetSettingsRevision() != want {
			t.Errorf("%s: settings revision = %d, want %d", what, got.GetSettingsRevision(), want)
		}
	}

	check("initial get", get(), 1)
	if got := listed(); got != 1 {
		t.Errorf("initial list: settings revision = %d, want 1", got)
	}
	check("first change", save(proto.Int32(5)), 2)
	// A save of the stored value is a no-op: it advances nothing.
	check("same value", save(proto.Int32(5)), 2)
	check("second change", save(proto.Int32(4)), 3)
	check("clear", save(nil), 4)
	check("repeated clear", save(nil), 4)
	check("get after saves", get(), 4)
	if got := listed(); got != 4 {
		t.Errorf("list after saves: settings revision = %d, want 4", got)
	}
}
