// SPDX-License-Identifier: Apache-2.0

package sandruntest

import (
	"net/http"
	"slices"
	"testing"

	"connectrpc.com/connect"

	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/protos/delino/sandrun/v1/sandrunv1connect"
)

// TestItemRPCsRequireOrganization seeds a profile, a queued request and a
// runner for one organization and calls every item RPC on them. The seeding
// helpers accept any organization ID, so only the RPCs can reject an
// organization that the fake does not have.
func TestItemRPCsRequireOrganization(t *testing.T) {
	t.Parallel()
	const (
		absentOrg = "0193b00c-0000-7000-8000-0000000000b1"
		requestID = "0193b00c-0000-7000-8000-0000000000b2"
		runnerID  = "0193b00c-0000-7000-8000-0000000000b3"
	)
	for _, tc := range []struct {
		name string
		// org returns the organization that owns the seeded items.
		org  func(*Server) string
		want connect.Code
	}{
		{name: "absent", org: func(*Server) string { return absentOrg }, want: connect.CodeNotFound},
		{name: "existing", org: func(s *Server) string { return s.AddOrganization("first").GetOrganizationId() }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := New()
			t.Cleanup(s.Close)
			ctx := t.Context()
			org := tc.org(s)
			profileID := s.AddDevSessionProfile(org, "seeded", sandrunv1.GuestOs_GUEST_OS_LINUX, t.TempDir()).GetRunnerProfileId()
			s.AddRequest(&sandrunv1.Request{OrganizationId: org, RequestId: requestID, State: sandrunv1.RequestState_REQUEST_STATE_QUEUED})
			s.AddRunner(&sandrunv1.Runner{OrganizationId: org, RunnerId: runnerID})
			profiles := sandrunv1connect.NewRunnerProfileServiceClient(http.DefaultClient, s.URL)
			work := sandrunv1connect.NewWorkServiceClient(http.DefaultClient, s.URL)

			check := func(rpc string, err error) {
				t.Helper()
				if tc.want == 0 && err != nil {
					t.Errorf("%s: %v", rpc, err)
				}
				if tc.want != 0 && connect.CodeOf(err) != tc.want {
					t.Errorf("%s: got %v, want %v", rpc, err, tc.want)
				}
			}
			_, err := profiles.GetRunnerProfile(ctx, listTestRequest(&sandrunv1.GetRunnerProfileRequest{OrganizationId: org, RunnerProfileId: profileID}))
			check("GetRunnerProfile", err)
			_, err = work.GetRequest(ctx, listTestRequest(&sandrunv1.GetRequestRequest{OrganizationId: org, RequestId: requestID}))
			check("GetRequest", err)
			_, err = work.GetRunner(ctx, listTestRequest(&sandrunv1.GetRunnerRequest{OrganizationId: org, RunnerId: runnerID}))
			check("GetRunner", err)
			_, err = work.CancelRequest(ctx, listTestRequest(&sandrunv1.CancelRequestRequest{OrganizationId: org, RequestId: requestID}))
			check("CancelRequest", err)
			// Read the state before the deletion, which also ends the queued
			// work of the profile.
			wantState := sandrunv1.RequestState_REQUEST_STATE_CANCELED
			if tc.want != 0 {
				wantState = sandrunv1.RequestState_REQUEST_STATE_QUEUED
			}
			s.mu.Lock()
			state := s.findSeededRequestLocked(org, requestID).GetState()
			s.mu.Unlock()
			if state != wantState {
				t.Errorf("request state after CancelRequest: got %v, want %v", state, wantState)
			}
			_, err = profiles.DeleteRunnerProfile(ctx, listTestRequest(&sandrunv1.DeleteRunnerProfileRequest{OrganizationId: org, RunnerProfileId: profileID}))
			check("DeleteRunnerProfile", err)
			s.mu.Lock()
			stored := slices.ContainsFunc(s.profiles, func(p *sandrunv1.RunnerProfile) bool { return p.GetRunnerProfileId() == profileID })
			s.mu.Unlock()
			if stored != (tc.want != 0) {
				t.Errorf("profile stored after DeleteRunnerProfile: got %t, want %t", stored, tc.want != 0)
			}
		})
	}
}
