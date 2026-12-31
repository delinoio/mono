// SPDX-License-Identifier: FSL-1.1-ALv2

package api

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"connectrpc.com/connect"

	v1 "github.com/delinoio/mono/protos/delino/sandflow/v1"
	run "github.com/delinoio/mono/protos/delino/sandrun/v1"
	rpc "github.com/delinoio/mono/protos/delino/sandrun/v1/sandrunv1connect"
)

type profileFixture struct {
	rpc.UnimplementedDevSessionServiceHandler
	t            *testing.T
	organization string
}

func (f profileFixture) Token(context.Context) (string, error) { return "machine", nil }

func (f profileFixture) check(h http.Header) {
	if h.Get("Authorization") != "Bearer machine" || h.Get("Delino-Acting-User") != "owner" {
		f.t.Error("missing delegated identity")
	}
}

func (f profileFixture) ListDevSessionProfiles(_ context.Context, r *connect.Request[run.ListDevSessionProfilesRequest]) (*connect.Response[run.ListDevSessionProfilesResponse], error) {
	f.check(r.Header())
	if r.Msg.OrganizationId != f.organization || r.Msg.PageToken != "page" {
		f.t.Error("wrong profile filter")
	}
	return connect.NewResponse(&run.ListDevSessionProfilesResponse{
		Profiles: []*run.DevSessionProfile{
			{RunnerProfileId: "linux", GuestOs: run.GuestOs_GUEST_OS_LINUX},
			{RunnerProfileId: "macos", GuestOs: run.GuestOs_GUEST_OS_MACOS},
		}, NextPageToken: "more",
	}), nil
}

func TestProfilesUseActingUserAndFilterLinux(t *testing.T) {
	t.Parallel()
	f := profileFixture{t: t, organization: actor.OrganizationID}
	mux := http.NewServeMux()

	mux.Handle(rpc.NewDevSessionServiceHandler(f))
	upstream := httptest.NewServer(mux)
	defer upstream.Close()
	c := client(t, &Service{Profiles: NewProfiles(upstream.URL, f)})
	if _, err := c.ListRunnerProfiles(t.Context(), request(&v1.ListRunnerProfilesRequest{})); connect.CodeOf(err) != connect.CodePermissionDenied {
		t.Fatalf("missing execution organization: %v", err)
	}
	profiles, err := c.ListRunnerProfiles(t.Context(), request(&v1.ListRunnerProfilesRequest{OrganizationId: f.organization, PageToken: "page"}))
	if err != nil || len(profiles.Msg.Profiles) != 1 || profiles.Msg.Profiles[0].RunnerProfileId != "linux" || profiles.Msg.NextPageToken != "more" {
		t.Fatalf("profiles: %v", err)
	}
}
