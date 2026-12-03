// SPDX-License-Identifier: FSL-1.1-ALv2

package api_test

import (
	"context"
	"testing"
	"time"

	"connectrpc.com/connect"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/servers/ownsand-api/internal/testenv"
)

// TestOrganizationCreateTimeMatchesAcrossRPCs checks that CreateOrganization
// returns the stored create_time. The column keeps microseconds, so a clock
// reading with sub-microsecond nanoseconds must not make the create response
// differ from GetOrganization and ListOrganizations.
func TestOrganizationCreateTimeMatchesAcrossRPCs(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	ctx := context.Background()
	// The clock starts on a millisecond; this leaves 567 ns of sub-microsecond time.
	env.Clock.Advance(1234567 * time.Nanosecond)
	if env.Clock.Now().Nanosecond()%int(time.Microsecond) == 0 {
		t.Fatal("fixture clock has no sub-microsecond part")
	}
	alice := env.User("alice")
	created, err := alice.Organization.CreateOrganization(ctx, connect.NewRequest(&ownsandv1.CreateOrganizationRequest{Name: "Acme"}))
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	org := created.Msg.GetOrganization()
	got, err := alice.Organization.GetOrganization(ctx, connect.NewRequest(&ownsandv1.GetOrganizationRequest{OrganizationId: org.GetOrganizationId()}))
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	listed, err := alice.Organization.ListOrganizations(ctx, connect.NewRequest(&ownsandv1.ListOrganizationsRequest{}))
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if len(listed.Msg.GetOrganizations()) != 1 {
		t.Fatalf("listed %d organizations, want 1", len(listed.Msg.GetOrganizations()))
	}
	want := org.GetCreateTime().AsTime()
	if g := got.Msg.GetOrganization().GetCreateTime().AsTime(); !g.Equal(want) {
		t.Fatalf("get create_time = %v, create returned %v", g, want)
	}
	if l := listed.Msg.GetOrganizations()[0].GetCreateTime().AsTime(); !l.Equal(want) {
		t.Fatalf("list create_time = %v, create returned %v", l, want)
	}
}
