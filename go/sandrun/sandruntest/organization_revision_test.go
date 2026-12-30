// SPDX-License-Identifier: Apache-2.0

package sandruntest_test

import (
	"net/http"
	"testing"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/fieldmaskpb"

	"github.com/delinoio/mono/go/sandrun"
	"github.com/delinoio/mono/go/sandrun/sandruntest"
	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/protos/delino/sandrun/v1/sandrunv1connect"
)

func TestOrganizationSettingsRevision(t *testing.T) {
	t.Parallel()

	for _, tt := range []struct {
		name string
		add  func(t *testing.T, server *sandruntest.Server) *sandrunv1.Organization
	}{
		{"seed helper", func(_ *testing.T, server *sandruntest.Server) *sandrunv1.Organization {
			return server.AddOrganization("seeded")
		}},
		{"create RPC", func(t *testing.T, server *sandruntest.Server) *sandrunv1.Organization {
			client := sandrunv1connect.NewOrganizationServiceClient(http.DefaultClient, server.URL, fixtureAuth(server))
			res, err := client.CreateOrganization(t.Context(), connect.NewRequest(&sandrunv1.CreateOrganizationRequest{Name: "created"}))
			if err != nil {
				t.Fatalf("create organization: %v", err)
			}
			return res.Msg.GetOrganization()
		}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			server := sandruntest.New()
			t.Cleanup(server.Close)
			client, err := sandrun.New(sandrun.Options{BaseURL: server.URL, APIKey: server.AccessToken})
			if err != nil {
				t.Fatal(err)
			}
			orgs := client.Organizations()

			check := func(what string, org *sandrunv1.Organization, limit *int32, revision int64) {
				t.Helper()
				want := &sandrunv1.OrganizationSettings{MaxDevSessionsPerUser: limit}
				if !proto.Equal(org.GetSettings(), want) {
					t.Errorf("%s: settings = %v, want %v", what, org.GetSettings(), want)
				}
				if got := org.GetSettingsRevision(); got != revision {
					t.Errorf("%s: settings revision = %d, want %d", what, got, revision)
				}
			}
			added := tt.add(t, server)
			id := added.GetOrganizationId()
			check("added", added, nil, 1)
			checkReads := func(what string, limit *int32, revision int64) {
				t.Helper()
				got, err := orgs.GetOrganization(t.Context(), connect.NewRequest(&sandrunv1.GetOrganizationRequest{OrganizationId: id}))
				if err != nil {
					t.Fatalf("%s: get organization: %v", what, err)
				}
				check(what+": get", got.Msg.GetOrganization(), limit, revision)
				list, err := orgs.ListOrganizations(t.Context(), connect.NewRequest(&sandrunv1.ListOrganizationsRequest{}))
				if err != nil {
					t.Fatalf("%s: list organizations: %v", what, err)
				}
				if len(list.Msg.GetOrganizations()) != 1 {
					t.Fatalf("%s: listed organizations = %v, want one", what, list.Msg.GetOrganizations())
				}
				check(what+": list", list.Msg.GetOrganizations()[0], limit, revision)
			}
			update := func(limit *int32, mask string) (*connect.Response[sandrunv1.UpdateOrganizationSettingsResponse], error) {
				return orgs.UpdateOrganizationSettings(t.Context(), connect.NewRequest(&sandrunv1.UpdateOrganizationSettingsRequest{
					OrganizationId: id,
					Settings:       &sandrunv1.OrganizationSettings{MaxDevSessionsPerUser: limit},
					UpdateMask:     &fieldmaskpb.FieldMask{Paths: []string{mask}},
				}))
			}
			const path = "max_dev_sessions_per_user"
			checkReads("new", nil, 1)

			// The steps run in order against one organization.
			for _, step := range []struct {
				name     string
				limit    *int32
				revision int64
			}{
				{"clear unset", nil, 1},
				{"set", proto.Int32(3), 2},
				{"set the same value", proto.Int32(3), 2},
				{"clear", nil, 3},
				{"clear again", nil, 3},
				{"set again", proto.Int32(3), 4},
				{"set a different value", proto.Int32(5), 5},
			} {
				res, err := update(step.limit, path)
				if err != nil {
					t.Fatalf("%s: update settings: %v", step.name, err)
				}
				check(step.name+": update", res.Msg.GetOrganization(), step.limit, step.revision)
				checkReads(step.name, step.limit, step.revision)
			}

			for _, rejected := range []struct {
				name  string
				limit *int32
				mask  string
			}{
				{"invalid limit", proto.Int32(0), path},
				{"invalid mask", proto.Int32(7), "unknown"},
			} {
				if _, err := update(rejected.limit, rejected.mask); connect.CodeOf(err) != connect.CodeInvalidArgument {
					t.Fatalf("%s: update settings error = %v, want InvalidArgument", rejected.name, err)
				}
				checkReads(rejected.name, proto.Int32(5), 5)
			}
		})
	}
}
