// SPDX-License-Identifier: Apache-2.0

package sandruntest

import (
	"net/http"
	"slices"
	"testing"

	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/protos/delino/sandrun/v1/sandrunv1connect"
)

func TestListRunnerProfilesFilters(t *testing.T) {
	t.Parallel()
	s := New()
	t.Cleanup(s.Close)
	org := s.AddOrganization("first").GetOrganizationId()
	profile := s.AddDevSessionProfile(org, "dev", sandrunv1.GuestOs_GUEST_OS_LINUX, t.TempDir())
	client := sandrunv1connect.NewRunnerProfileServiceClient(http.DefaultClient, s.URL)

	for _, tt := range []struct {
		kind sandrunv1.WorkloadKind
		want []string
	}{
		{sandrunv1.WorkloadKind_WORKLOAD_KIND_UNSPECIFIED, []string{profile.GetRunnerProfileId()}},
		{sandrunv1.WorkloadKind_WORKLOAD_KIND_DEV_SESSION, []string{profile.GetRunnerProfileId()}},
		{sandrunv1.WorkloadKind_WORKLOAD_KIND_GITHUB_JOB, nil},
	} {
		t.Run(tt.kind.String(), func(t *testing.T) {
			res, err := client.ListRunnerProfiles(t.Context(), listTestRequest(&sandrunv1.ListRunnerProfilesRequest{OrganizationId: org, WorkloadKind: tt.kind}))
			if err != nil {
				t.Fatal(err)
			}
			var ids []string
			for _, row := range res.Msg.GetProfiles() {
				ids = append(ids, row.GetRunnerProfileId())
			}
			if !slices.Equal(ids, tt.want) {
				t.Errorf("got profile IDs %v, want %v", ids, tt.want)
			}
		})
	}
	_, err := client.ListRunnerProfiles(t.Context(), listTestRequest(&sandrunv1.ListRunnerProfilesRequest{OrganizationId: org, WorkloadKind: 99}))
	assertInvalidListFilter(t, err, "invalid workload_kind: must be a defined WorkloadKind value")
}

func TestDeleteRunnerProfileCancelsQueuedWork(t *testing.T) {
	t.Parallel()
	s := New()
	t.Cleanup(s.Close)
	s.NewSessionState = sandrunv1.RequestState_REQUEST_STATE_QUEUED
	s.PromoteAfterGets = 1
	ctx := t.Context()
	profiles := sandrunv1connect.NewRunnerProfileServiceClient(http.DefaultClient, s.URL)
	work := sandrunv1connect.NewWorkServiceClient(http.DefaultClient, s.URL)
	dev := sandrunv1connect.NewDevSessionServiceClient(http.DefaultClient, s.URL)
	org := s.AddOrganization("target").GetOrganizationId()
	doomed := s.AddDevSessionProfile(org, "doomed", sandrunv1.GuestOs_GUEST_OS_LINUX, t.TempDir()).GetRunnerProfileId()
	kept := s.AddDevSessionProfile(org, "kept", sandrunv1.GuestOs_GUEST_OS_LINUX, t.TempDir()).GetRunnerProfileId()
	create := func(profileID string) string {
		t.Helper()
		res, err := dev.CreateDevSession(ctx, listTestRequest(&sandrunv1.CreateDevSessionRequest{OrganizationId: org, RunnerProfileId: profileID}))
		if err != nil {
			t.Fatalf("create dev session: %v", err)
		}
		return res.Msg.GetDevSession().GetDevSessionId()
	}
	doomedSession, keptSession := create(doomed), create(kept)
	queued := sandrunv1.RequestState_REQUEST_STATE_QUEUED
	seed := func(profileID string, state sandrunv1.RequestState) string {
		id := s.newID()
		s.AddRequest(&sandrunv1.Request{OrganizationId: org, RequestId: id, RunnerProfileId: profileID, State: state})
		return id
	}
	doomedRequest := seed(doomed, queued)
	keptRequest := seed(kept, queued)
	runningRequest := seed(doomed, sandrunv1.RequestState_REQUEST_STATE_RUNNING)

	if _, err := profiles.DeleteRunnerProfile(ctx, listTestRequest(&sandrunv1.DeleteRunnerProfileRequest{OrganizationId: org, RunnerProfileId: doomed})); err != nil {
		t.Fatal(err)
	}

	canceled := sandrunv1.RequestState_REQUEST_STATE_CANCELED
	reason := sandrunv1.RequestEndReason_REQUEST_END_REASON_PROFILE_DELETED
	for _, id := range []string{doomedSession, doomedRequest} {
		res, err := work.GetRequest(ctx, listTestRequest(&sandrunv1.GetRequestRequest{OrganizationId: org, RequestId: id}))
		if err != nil {
			t.Fatal(err)
		}
		r := res.Msg.GetRequest()
		if r.GetState() != canceled || r.GetEndReason() != reason || r.GetEndedAt() == nil {
			t.Errorf("request %s = %v, want canceled by profile deletion", id, r)
		}
	}
	// The list view shows the session as ended by the profile deletion.
	list, err := dev.ListDevSessions(ctx, listTestRequest(&sandrunv1.ListDevSessionsRequest{OrganizationId: org, RunnerProfileId: doomed, IncludeEnded: true}))
	if err != nil || len(list.Msg.GetDevSessions()) != 1 {
		t.Fatalf("list sessions = %v, %v", list, err)
	}
	if x := list.Msg.GetDevSessions()[0]; x.GetState() != canceled || x.GetEndReason() != reason || x.GetEndedAt() == nil {
		t.Errorf("listed session = %v", x)
	}
	// Other profiles' queued work and work that already started are untouched.
	for id, want := range map[string]sandrunv1.RequestState{keptSession: queued, keptRequest: queued, runningRequest: sandrunv1.RequestState_REQUEST_STATE_RUNNING} {
		res, err := work.GetRequest(ctx, listTestRequest(&sandrunv1.GetRequestRequest{OrganizationId: org, RequestId: id}))
		if err != nil {
			t.Fatal(err)
		}
		if res.Msg.GetRequest().GetState() != want || res.Msg.GetRequest().GetEndedAt() != nil {
			t.Errorf("request %s = %v, want state %v", id, res.Msg.GetRequest(), want)
		}
	}

	// Promote-after-delete boundary: the deleted profile's session stays canceled
	// after a poll reaches PromoteAfterGets, while the other profile's session is promoted.
	gone, err := dev.GetDevSession(ctx, listTestRequest(&sandrunv1.GetDevSessionRequest{OrganizationId: org, DevSessionId: doomedSession}))
	if err != nil {
		t.Fatal(err)
	}
	if x := gone.Msg.GetDevSession(); x.GetState() != canceled || x.GetRunnerId() != "" || x.GetStartedAt() != nil {
		t.Errorf("deleted profile's session was promoted: %v", x)
	}
	promoted, err := dev.GetDevSession(ctx, listTestRequest(&sandrunv1.GetDevSessionRequest{OrganizationId: org, DevSessionId: keptSession}))
	if err != nil {
		t.Fatal(err)
	}
	if x := promoted.Msg.GetDevSession(); x.GetState() != sandrunv1.RequestState_REQUEST_STATE_RUNNING {
		t.Errorf("other profile's session = %v, want running", x)
	}
}
