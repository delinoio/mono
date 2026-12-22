// SPDX-License-Identifier: Apache-2.0

package sandruntest

import (
	"net/http"
	"slices"
	"strconv"
	"testing"

	"connectrpc.com/connect"

	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/protos/delino/sandrun/v1/sandrunv1connect"
)

func TestProfileListsResumeAfterLastReturnedID(t *testing.T) {
	t.Parallel()

	type listPage func(t *testing.T, s *Server, org string, size int32, token string) ([]string, string, error)
	lists := map[string]listPage{
		"ListRunnerProfiles": func(t *testing.T, s *Server, org string, size int32, token string) ([]string, string, error) {
			t.Helper()
			client := sandrunv1connect.NewRunnerProfileServiceClient(http.DefaultClient, s.URL)
			res, err := client.ListRunnerProfiles(t.Context(), listTestRequest(&sandrunv1.ListRunnerProfilesRequest{
				OrganizationId: org, WorkloadKind: sandrunv1.WorkloadKind_WORKLOAD_KIND_DEV_SESSION, PageSize: size, PageToken: token,
			}))
			if err != nil {
				return nil, "", err
			}
			var ids []string
			for _, p := range res.Msg.GetProfiles() {
				ids = append(ids, p.GetRunnerProfileId())
			}
			return ids, res.Msg.GetNextPageToken(), nil
		},
		"ListDevSessionProfiles": func(t *testing.T, s *Server, org string, size int32, token string) ([]string, string, error) {
			t.Helper()
			client := sandrunv1connect.NewDevSessionServiceClient(http.DefaultClient, s.URL)
			res, err := client.ListDevSessionProfiles(t.Context(), listTestRequest(&sandrunv1.ListDevSessionProfilesRequest{
				OrganizationId: org, PageSize: size, PageToken: token,
			}))
			if err != nil {
				return nil, "", err
			}
			var ids []string
			for _, p := range res.Msg.GetProfiles() {
				ids = append(ids, p.GetRunnerProfileId())
			}
			return ids, res.Msg.GetNextPageToken(), nil
		},
	}

	for name, list := range lists {
		for _, deleteFirst := range []bool{false, true} {
			t.Run(name+"/delete="+strconv.FormatBool(deleteFirst), func(t *testing.T) {
				t.Parallel()
				s := New()
				t.Cleanup(s.Close)
				org := s.AddOrganization("first").GetOrganizationId()
				other := s.AddOrganization("other").GetOrganizationId()
				var want []string
				for _, profileName := range []string{"a", "b", "c"} {
					want = append(want, s.AddDevSessionProfile(org, profileName, sandrunv1.GuestOs_GUEST_OS_LINUX, t.TempDir()).GetRunnerProfileId())
				}
				s.AddDevSessionProfile(other, "other", sandrunv1.GuestOs_GUEST_OS_LINUX, t.TempDir())
				slices.Sort(want)
				// The stored order must not decide the page order.
				s.mu.Lock()
				slices.Reverse(s.profiles)
				s.mu.Unlock()

				got, token, err := list(t, s, org, 1, "")
				if err != nil {
					t.Fatal(err)
				}
				if !slices.Equal(got, want[:1]) || token == "" {
					t.Fatalf("first page = %v, token %q, want %v and a token", got, token, want[:1])
				}
				if deleteFirst {
					profiles := sandrunv1connect.NewRunnerProfileServiceClient(http.DefaultClient, s.URL)
					if _, err := profiles.DeleteRunnerProfile(t.Context(), listTestRequest(&sandrunv1.DeleteRunnerProfileRequest{OrganizationId: org, RunnerProfileId: want[0]})); err != nil {
						t.Fatal(err)
					}
				}
				for _, id := range want[1:] {
					got, token, err = list(t, s, org, 1, token)
					if err != nil {
						t.Fatal(err)
					}
					if !slices.Equal(got, []string{id}) {
						t.Fatalf("next page = %v, want %v", got, []string{id})
					}
				}
				if token != "" {
					t.Errorf("last page token = %q, want none", token)
				}
				if _, _, err := list(t, s, org, 1, "1"); connect.CodeOf(err) != connect.CodeInvalidArgument {
					t.Errorf("numeric token: got %v, want invalid_argument", err)
				}
			})
		}
	}
}
