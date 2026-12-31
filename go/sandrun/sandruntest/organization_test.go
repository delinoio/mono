// SPDX-License-Identifier: Apache-2.0

package sandruntest_test

import (
	"context"
	"net/http"
	"slices"
	"testing"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/fieldmaskpb"

	"github.com/delinoio/mono/go/sandrun"
	"github.com/delinoio/mono/go/sandrun/sandruntest"
	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/protos/delino/sandrun/v1/sandrunv1connect"
)

// fixtureAuth lets tests exercise the historical writers on the fake server
// through the generated bindings. The hosted SDK omits these methods.
func fixtureAuth(server *sandruntest.Server) connect.ClientOption {
	return connect.WithInterceptors(connect.UnaryInterceptorFunc(func(next connect.UnaryFunc) connect.UnaryFunc {
		return func(ctx context.Context, req connect.AnyRequest) (connect.AnyResponse, error) {
			req.Header().Set("Authorization", "Bearer "+server.AccessToken)
			return next(ctx, req)
		}
	}))
}

func TestListOrganizationsContinuation(t *testing.T) {
	t.Parallel()

	for _, tt := range []struct {
		name      string
		count     int
		size      int32
		deleted   []int
		wantPages [][]int
	}{
		{"stable list", 4, 2, nil, [][]int{{2, 3}}},
		{"earlier row deleted", 4, 2, []int{0}, [][]int{{2, 3}}},
		{"cursor row deleted", 3, 1, []int{0}, [][]int{{1}, {2}}},
		{"entire first page deleted", 3, 2, []int{0, 1}, [][]int{{2}}},
		{"all later rows deleted", 4, 2, []int{2, 3}, [][]int{{}}},
		{"all rows deleted", 3, 2, []int{0, 1, 2}, [][]int{{}}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			server := sandruntest.New()
			t.Cleanup(server.Close)
			names := []string{"A", "B", "C", "D"}
			var ids []string
			for _, name := range names[:tt.count] {
				ids = append(ids, server.AddOrganization(name).GetOrganizationId())
			}
			client, err := sandrun.New(sandrun.Options{BaseURL: server.URL, APIKey: server.AccessToken})
			if err != nil {
				t.Fatal(err)
			}
			orgs := client.Organizations()
			expectPage := func(token string, wantIDs []string, wantNext bool) string {
				t.Helper()
				res, err := orgs.ListOrganizations(t.Context(), connect.NewRequest(&sandrunv1.ListOrganizationsRequest{
					PageSize: tt.size, PageToken: token,
				}))
				if err != nil {
					t.Fatalf("list organizations: %v", err)
				}
				var gotIDs []string
				for _, org := range res.Msg.GetOrganizations() {
					gotIDs = append(gotIDs, org.GetOrganizationId())
				}
				if !slices.Equal(gotIDs, wantIDs) {
					t.Errorf("organization IDs = %v, want %v", gotIDs, wantIDs)
				}
				next := res.Msg.GetNextPageToken()
				if (next != "") != wantNext {
					t.Fatalf("next page token = %q, want nonempty = %t", next, wantNext)
				}
				return next
			}

			token := expectPage("", ids[:tt.size], true)
			writers := sandrunv1connect.NewOrganizationServiceClient(http.DefaultClient, server.URL, fixtureAuth(server))
			for _, index := range tt.deleted {
				if _, err := writers.DeleteOrganization(t.Context(), connect.NewRequest(&sandrunv1.DeleteOrganizationRequest{
					OrganizationId: ids[index],
				})); err != nil {
					t.Fatalf("delete organization %s: %v", ids[index], err)
				}
			}
			for i, indexes := range tt.wantPages {
				var wantIDs []string
				for _, index := range indexes {
					wantIDs = append(wantIDs, ids[index])
				}
				token = expectPage(token, wantIDs, i+1 < len(tt.wantPages))
			}
		})
	}
}

func TestListOrganizationsRejectsLegacyOffset(t *testing.T) {
	t.Parallel()

	server := sandruntest.New()
	t.Cleanup(server.Close)
	server.AddOrganization("A")
	server.AddOrganization("B")
	client, err := sandrun.New(sandrun.Options{BaseURL: server.URL, APIKey: server.AccessToken})
	if err != nil {
		t.Fatal(err)
	}
	_, err = client.Organizations().ListOrganizations(t.Context(), connect.NewRequest(&sandrunv1.ListOrganizationsRequest{
		PageSize: 1, PageToken: "1",
	}))
	if connect.CodeOf(err) != connect.CodeInvalidArgument {
		t.Fatalf("legacy offset error = %v, want InvalidArgument", err)
	}
}

func TestUpdateOrganizationSettings(t *testing.T) {
	t.Parallel()
	limitMask := &fieldmaskpb.FieldMask{Paths: []string{"max_dev_sessions_per_user"}}
	positive := &sandrunv1.OrganizationSettings{MaxDevSessionsPerUser: proto.Int32(2)}
	higher := &sandrunv1.OrganizationSettings{MaxDevSessionsPerUser: proto.Int32(3)}
	empty := &sandrunv1.OrganizationSettings{}
	for _, tt := range []struct {
		name     string
		mask     *fieldmaskpb.FieldMask
		settings *sandrunv1.OrganizationSettings
		want     *sandrunv1.OrganizationSettings
		invalid  bool
	}{
		{"positive limit", limitMask, higher, higher, false},
		{"omitted settings", limitMask, nil, empty, false},
		{"empty settings", limitMask, empty, empty, false},
		{"zero limit", limitMask, &sandrunv1.OrganizationSettings{MaxDevSessionsPerUser: proto.Int32(0)}, positive, true},
		{"negative limit", limitMask, &sandrunv1.OrganizationSettings{MaxDevSessionsPerUser: proto.Int32(-1)}, positive, true},
		{"omitted mask", nil, nil, positive, true},
		{"empty mask", &fieldmaskpb.FieldMask{}, nil, positive, true},
		{"unknown path", &fieldmaskpb.FieldMask{Paths: []string{"unknown"}}, nil, positive, true},
		{"unknown path after supported path", &fieldmaskpb.FieldMask{Paths: []string{"max_dev_sessions_per_user", "unknown"}}, higher, positive, true},
		{"unknown path before supported path", &fieldmaskpb.FieldMask{Paths: []string{"unknown", "max_dev_sessions_per_user"}}, nil, positive, true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			server := sandruntest.New()
			t.Cleanup(server.Close)
			orgID := server.AddOrganization("test").GetOrganizationId()
			client, err := sandrun.New(sandrun.Options{BaseURL: server.URL, APIKey: server.AccessToken})
			if err != nil {
				t.Fatal(err)
			}
			update := func(mask *fieldmaskpb.FieldMask, settings *sandrunv1.OrganizationSettings) (*connect.Response[sandrunv1.UpdateOrganizationSettingsResponse], error) {
				return client.Organizations().UpdateOrganizationSettings(t.Context(), connect.NewRequest(&sandrunv1.UpdateOrganizationSettingsRequest{
					OrganizationId: orgID,
					UpdateMask:     mask,
					Settings:       settings,
				}))
			}
			seed, err := update(limitMask, positive)
			if err != nil {
				t.Fatalf("set positive limit: %v", err)
			}
			if got := seed.Msg.GetOrganization().GetSettings(); !proto.Equal(got, positive) {
				t.Fatalf("set limit response settings = %v, want %v", got, positive)
			}
			if got := server.Organizations()[0].GetSettings(); !proto.Equal(got, positive) {
				t.Fatalf("settings after setting limit = %v, want %v", got, positive)
			}

			res, err := update(tt.mask, tt.settings)
			if tt.invalid {
				if connect.CodeOf(err) != connect.CodeInvalidArgument {
					t.Fatalf("update settings error = %v, want InvalidArgument", err)
				}
			} else {
				if err != nil {
					t.Fatalf("update settings: %v", err)
				}
				org := res.Msg.GetOrganization()
				if org.GetOrganizationId() != orgID || !proto.Equal(org.GetSettings(), tt.want) {
					t.Errorf("update response = %v, want organization %s with settings %v", org, orgID, tt.want)
				}
			}
			if got := server.Organizations()[0].GetSettings(); !proto.Equal(got, tt.want) {
				t.Errorf("stored settings = %v, want %v", got, tt.want)
			}
		})
	}
}
