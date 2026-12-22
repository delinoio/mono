// SPDX-License-Identifier: FSL-1.1-ALv2

package api_test

import (
	"testing"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/fieldmaskpb"

	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/servers/sandrun-api/internal/testenv"
)

// TestOrganizationCreateTimeIsStableAcrossRPCs creates an organization while
// the clock has a sub-microsecond remainder. PostgreSQL stores timestamptz at
// microsecond precision, so every RPC must report the stored value, including
// the CreateOrganization response. The expected instant comes from the fixture
// clock, not from a response, so an omission or a wrong value that all
// responses share still fails.
func TestOrganizationCreateTimeIsStableAcrossRPCs(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	ctx := t.Context()
	// 123ns is below the microsecond precision of the database column.
	env.Clock.Advance(123 * time.Nanosecond)
	want := env.Clock.Now().UTC().Truncate(time.Microsecond)
	alice := env.User("alice")

	created, err := alice.Organization.CreateOrganization(ctx, connect.NewRequest(&sandrunv1.CreateOrganizationRequest{Name: "Acme"}))
	if err != nil {
		t.Fatal(err)
	}
	id := created.Msg.GetOrganization().GetOrganizationId()
	got, err := alice.Organization.GetOrganization(ctx, connect.NewRequest(&sandrunv1.GetOrganizationRequest{OrganizationId: id}))
	if err != nil {
		t.Fatal(err)
	}
	listed, err := alice.Organization.ListOrganizations(ctx, connect.NewRequest(&sandrunv1.ListOrganizationsRequest{}))
	if err != nil {
		t.Fatal(err)
	}
	if len(listed.Msg.GetOrganizations()) != 1 {
		t.Fatalf("listed %d organizations, want 1", len(listed.Msg.GetOrganizations()))
	}
	updated, err := alice.Organization.UpdateOrganizationSettings(ctx, connect.NewRequest(&sandrunv1.UpdateOrganizationSettingsRequest{
		OrganizationId: id,
		Settings:       &sandrunv1.OrganizationSettings{MaxDevSessionsPerUser: proto.Int32(2)},
		UpdateMask:     &fieldmaskpb.FieldMask{Paths: []string{"max_dev_sessions_per_user"}},
	}))
	if err != nil {
		t.Fatal(err)
	}
	for name, org := range map[string]*sandrunv1.Organization{
		"CreateOrganization":         created.Msg.GetOrganization(),
		"GetOrganization":            got.Msg.GetOrganization(),
		"ListOrganizations":          listed.Msg.GetOrganizations()[0],
		"UpdateOrganizationSettings": updated.Msg.GetOrganization(),
	} {
		// AsTime maps a nil timestamp to the Unix epoch, so check presence first.
		ts := org.GetCreateTime()
		if ts == nil {
			t.Errorf("%s create_time is not set, want %s", name, want.Format(time.RFC3339Nano))
			continue
		}
		if !ts.AsTime().Equal(want) {
			t.Errorf("%s create_time = %s, want %s", name, ts.AsTime().Format(time.RFC3339Nano), want.Format(time.RFC3339Nano))
		}
	}
}
