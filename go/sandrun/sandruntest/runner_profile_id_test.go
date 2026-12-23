// SPDX-License-Identifier: Apache-2.0

package sandruntest

import (
	"errors"
	"net/http"
	"strings"
	"testing"

	"connectrpc.com/connect"

	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/protos/delino/sandrun/v1/sandrunv1connect"
)

// spellRunnerProfileID returns the letter case spellings of id that
// sandrun-api treats as the same ID.
func spellRunnerProfileID(id string) map[string]string {
	half := len(id) / 2
	return map[string]string{
		"lowercase": strings.ToLower(id),
		"uppercase": strings.ToUpper(id),
		"mixed":     strings.ToUpper(id[:half]) + id[half:],
	}
}

func TestRunnerProfileIDSpellings(t *testing.T) {
	t.Parallel()
	s := New()
	t.Cleanup(s.Close)
	s.NewSessionState = sandrunv1.RequestState_REQUEST_STATE_QUEUED
	ctx := t.Context()
	profiles := sandrunv1connect.NewRunnerProfileServiceClient(http.DefaultClient, s.URL)
	work := sandrunv1connect.NewWorkServiceClient(http.DefaultClient, s.URL)
	dev := sandrunv1connect.NewDevSessionServiceClient(http.DefaultClient, s.URL)
	org := s.AddOrganization("target").GetOrganizationId()

	for _, spelling := range []string{"lowercase", "uppercase", "mixed"} {
		t.Run(spelling, func(t *testing.T) {
			want := s.AddDevSessionProfile(org, spelling, sandrunv1.GuestOs_GUEST_OS_LINUX, t.TempDir()).GetRunnerProfileId()
			id := spellRunnerProfileID(want)[spelling]
			got, err := profiles.GetRunnerProfile(ctx, listTestRequest(&sandrunv1.GetRunnerProfileRequest{OrganizationId: org, RunnerProfileId: id}))
			if err != nil {
				t.Fatalf("get %q: %v", id, err)
			}
			if got.Msg.GetProfile().GetRunnerProfileId() != want {
				t.Errorf("get %q returned ID %q, want %q", id, got.Msg.GetProfile().GetRunnerProfileId(), want)
			}

			session, err := dev.CreateDevSession(ctx, listTestRequest(&sandrunv1.CreateDevSessionRequest{OrganizationId: org, RunnerProfileId: want}))
			if err != nil {
				t.Fatalf("create dev session: %v", err)
			}
			requestID := s.newID()
			s.AddRequest(&sandrunv1.Request{OrganizationId: org, RequestId: requestID, RunnerProfileId: want, State: sandrunv1.RequestState_REQUEST_STATE_QUEUED})

			if _, err := profiles.DeleteRunnerProfile(ctx, listTestRequest(&sandrunv1.DeleteRunnerProfileRequest{OrganizationId: org, RunnerProfileId: id})); err != nil {
				t.Fatalf("delete %q: %v", id, err)
			}
			_, err = profiles.GetRunnerProfile(ctx, listTestRequest(&sandrunv1.GetRunnerProfileRequest{OrganizationId: org, RunnerProfileId: want}))
			if connect.CodeOf(err) != connect.CodeNotFound {
				t.Errorf("get after delete = %v, want not_found", err)
			}
			for _, rid := range []string{session.Msg.GetDevSession().GetDevSessionId(), requestID} {
				res, err := work.GetRequest(ctx, listTestRequest(&sandrunv1.GetRequestRequest{OrganizationId: org, RequestId: rid}))
				if err != nil {
					t.Fatalf("get request: %v", err)
				}
				r := res.Msg.GetRequest()
				if r.GetState() != sandrunv1.RequestState_REQUEST_STATE_CANCELED || r.GetEndReason() != sandrunv1.RequestEndReason_REQUEST_END_REASON_PROFILE_DELETED {
					t.Errorf("request %s = %v/%v, want CANCELED/PROFILE_DELETED", rid, r.GetState(), r.GetEndReason())
				}
			}
		})
	}
}

func TestRunnerProfileIDRejected(t *testing.T) {
	t.Parallel()
	s := New()
	t.Cleanup(s.Close)
	ctx := t.Context()
	profiles := sandrunv1connect.NewRunnerProfileServiceClient(http.DefaultClient, s.URL)
	org := s.AddOrganization("target").GetOrganizationId()
	other := s.AddOrganization("other").GetOrganizationId()
	existing := s.AddDevSessionProfile(org, "dev", sandrunv1.GuestOs_GUEST_OS_LINUX, t.TempDir()).GetRunnerProfileId()
	foreign := s.AddDevSessionProfile(other, "dev", sandrunv1.GuestOs_GUEST_OS_LINUX, t.TempDir()).GetRunnerProfileId()

	for _, tt := range []struct {
		name, org, id string
		code          connect.Code
		message       string
	}{
		{"empty", org, "", connect.CodeInvalidArgument, "invalid runner_profile_id: is required"},
		{"malformed", org, "x", connect.CodeInvalidArgument, "invalid runner_profile_id: must be a UUID v7"},
		{"UUID v4", org, "3f2b6c1e-9a4d-4e7b-8c21-5d6f7a8b9c0d", connect.CodeInvalidArgument, "invalid runner_profile_id: must be a UUID v7"},
		{"unknown", org, s.newID(), connect.CodeNotFound, "runner profile not found"},
		{"foreign", org, strings.ToUpper(foreign), connect.CodeNotFound, "runner profile not found"},
		{"organization first", s.newID(), "x", connect.CodeNotFound, "organization not found"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			check := func(method string, err error) {
				t.Helper()
				var connectErr *connect.Error
				if !errors.As(err, &connectErr) || connectErr.Code() != tt.code || connectErr.Message() != tt.message {
					t.Errorf("%s = %v, want %v: %s", method, err, tt.code, tt.message)
				}
			}
			_, err := profiles.GetRunnerProfile(ctx, listTestRequest(&sandrunv1.GetRunnerProfileRequest{OrganizationId: tt.org, RunnerProfileId: tt.id}))
			check("GetRunnerProfile", err)
			_, err = profiles.DeleteRunnerProfile(ctx, listTestRequest(&sandrunv1.DeleteRunnerProfileRequest{OrganizationId: tt.org, RunnerProfileId: tt.id}))
			check("DeleteRunnerProfile", err)
		})
	}
	for orgID, id := range map[string]string{org: existing, other: foreign} {
		if _, err := profiles.GetRunnerProfile(ctx, listTestRequest(&sandrunv1.GetRunnerProfileRequest{OrganizationId: orgID, RunnerProfileId: id})); err != nil {
			t.Errorf("profile %s after rejected calls: %v", id, err)
		}
	}
}
