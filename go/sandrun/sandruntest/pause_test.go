// SPDX-License-Identifier: Apache-2.0

package sandruntest

import (
	"net/http"
	"testing"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/types/known/durationpb"

	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/protos/delino/sandrun/v1/sandrunv1connect"
)

// TestPauseAndResumeDevSession covers the state rules, the owner rule and the
// timestamps of a pause and a resume.
func TestPauseAndResumeDevSession(t *testing.T) {
	t.Parallel()
	const (
		queued       = sandrunv1.RequestState_REQUEST_STATE_QUEUED
		running      = sandrunv1.RequestState_REQUEST_STATE_RUNNING
		pausing      = sandrunv1.RequestState_REQUEST_STATE_PAUSING
		paused       = sandrunv1.RequestState_REQUEST_STATE_PAUSED
		resumeQueued = sandrunv1.RequestState_REQUEST_STATE_RESUME_QUEUED
		resuming     = sandrunv1.RequestState_REQUEST_STATE_RESUMING
		ended        = sandrunv1.RequestState_REQUEST_STATE_ENDED
	)
	s := New()
	t.Cleanup(s.Close)
	s.PauseSettleAfterGets = 2
	org := s.AddOrganization("org").GetOrganizationId()
	prof := s.AddDevSessionProfile(org, "linux", sandrunv1.GuestOs_GUEST_OS_LINUX, t.TempDir())
	client := sandrunv1connect.NewDevSessionServiceClient(http.DefaultClient, s.URL)
	created, err := client.CreateDevSession(t.Context(), listTestRequest(&sandrunv1.CreateDevSessionRequest{OrganizationId: org, RunnerProfileId: prof.GetRunnerProfileId()}))
	if err != nil {
		t.Fatal(err)
	}
	id := created.Msg.GetDevSession().GetDevSessionId()
	if got := created.Msg.GetDevSession().GetDeviceState(); got != sandrunv1.DeviceState_DEVICE_STATE_ONLINE {
		t.Fatalf("device state of a running session = %v", got)
	}
	pause := func() (*sandrunv1.DevSession, error) {
		res, err := client.PauseDevSession(t.Context(), listTestRequest(&sandrunv1.PauseDevSessionRequest{OrganizationId: org, DevSessionId: id}))
		if err != nil {
			return nil, err
		}
		return res.Msg.GetDevSession(), nil
	}
	resume := func() (*sandrunv1.DevSession, error) {
		res, err := client.ResumeDevSession(t.Context(), listTestRequest(&sandrunv1.ResumeDevSessionRequest{OrganizationId: org, DevSessionId: id}))
		if err != nil {
			return nil, err
		}
		return res.Msg.GetDevSession(), nil
	}
	get := func() (*sandrunv1.DevSession, error) {
		res, err := client.GetDevSession(t.Context(), listTestRequest(&sandrunv1.GetDevSessionRequest{OrganizationId: org, DevSessionId: id}))
		if err != nil {
			return nil, err
		}
		return res.Msg.GetDevSession(), nil
	}
	want := func(what string, call func() (*sandrunv1.DevSession, error), state sandrunv1.RequestState) *sandrunv1.DevSession {
		t.Helper()
		got, err := call()
		if err != nil || got.GetState() != state {
			t.Fatalf("%s: %v (%v), want %v", what, got, err, state)
		}
		return got
	}
	reject := func(what string, call func() (*sandrunv1.DevSession, error), code connect.Code) {
		t.Helper()
		if _, err := call(); connect.CodeOf(err) != code {
			t.Fatalf("%s: %v, want %v", what, err, code)
		}
	}

	want("resume of a running session", resume, running)
	want("pause", pause, pausing)
	want("repeated pause", pause, pausing)
	reject("resume while PAUSING", resume, connect.CodeFailedPrecondition)
	if got := want("first poll", get, pausing); got.GetPausedAt() != nil {
		t.Fatalf("paused_at before the pause ended: %v", got)
	}
	if got := want("second poll", get, paused); got.GetPausedAt() == nil || got.GetResumeQueuedAt() != nil {
		t.Fatalf("paused session: %v", got)
	}
	want("pause of a paused session", pause, paused)

	// The paused session is active in the lists and accepts no command.
	list, err := client.ListDevSessions(t.Context(), listTestRequest(&sandrunv1.ListDevSessionsRequest{OrganizationId: org}))
	if err != nil || len(list.Msg.GetDevSessions()) != 1 || list.Msg.GetDevSessions()[0].GetState() != paused {
		t.Fatalf("listed sessions %v (%v)", list, err)
	}
	stream, err := client.ExecDevSession(t.Context(), listTestRequest(&sandrunv1.ExecDevSessionRequest{OrganizationId: org, DevSessionId: id, ExecId: s.newID(), Command: []string{"true"}}))
	requireExecStreamError(t, stream, err, connect.CodeFailedPrecondition, "the dev session is not running")

	if got := want("resume", resume, resumeQueued); got.GetResumeQueuedAt() == nil || got.GetPausedAt() == nil {
		t.Fatalf("queued resume: %v", got)
	}
	want("repeated resume", resume, resumeQueued)
	reject("pause while RESUME_QUEUED", pause, connect.CodeFailedPrecondition)
	s.SetSessionState(id, resuming)
	want("resume while RESUMING", resume, resuming)
	want("first poll", get, resuming)
	if got := want("second poll", get, running); got.GetResumeQueuedAt() != nil || got.GetPausedAt() == nil {
		t.Fatalf("resumed session: %v", got)
	}

	// Without settling, only SetSessionState moves the session.
	s.PauseSettleAfterGets = -1
	want("pause", pause, pausing)
	want("first poll", get, pausing)
	want("second poll", get, pausing)
	s.SetSessionState(id, paused)
	s.SetSessionDeviceState(id, sandrunv1.DeviceState_DEVICE_STATE_OFFLINE)
	if got := want("poll", get, paused); got.GetDeviceState() != sandrunv1.DeviceState_DEVICE_STATE_OFFLINE {
		t.Fatalf("device state: %v", got)
	}

	owner := s.UserID
	s.UserID = "another-user"
	reject("pause of another user", pause, connect.CodePermissionDenied)
	reject("resume of another user", resume, connect.CodePermissionDenied)
	s.UserID = owner
	s.SetSessionState(id, queued)
	reject("pause of a queued session", pause, connect.CodeFailedPrecondition)
	reject("resume of a queued session", resume, connect.CodeFailedPrecondition)

	s.SetSessionState(id, paused)
	deleted, err := client.DeleteDevSession(t.Context(), listTestRequest(&sandrunv1.DeleteDevSessionRequest{OrganizationId: org, DevSessionId: id}))
	if got := deleted.Msg.GetDevSession(); err != nil || got.GetState() != ended || got.GetEndReason() != sandrunv1.RequestEndReason_REQUEST_END_REASON_SESSION_DELETED || got.GetDeviceState() != 0 {
		t.Fatalf("deleted session %v (%v)", got, err)
	}
	reject("pause of an ended session", pause, connect.CodeFailedPrecondition)
}

// TestResumePriority gives a resume the current priority of its runner profile,
// and the priority of the creation after the profile was deleted.
func TestResumePriority(t *testing.T) {
	t.Parallel()
	const (
		high = sandrunv1.Priority_PRIORITY_HIGH
		low  = sandrunv1.Priority_PRIORITY_LOW
	)
	s := New()
	t.Cleanup(s.Close)
	org := s.AddOrganization("org").GetOrganizationId()
	s.AddDevSessionProfile(org, "linux", sandrunv1.GuestOs_GUEST_OS_LINUX, t.TempDir())
	setPriority := func(p sandrunv1.Priority) {
		s.mu.Lock()
		defer s.mu.Unlock()
		s.profiles[0].Priority = p
	}
	setPriority(high)
	client := sandrunv1connect.NewDevSessionServiceClient(http.DefaultClient, s.URL)
	created, err := client.CreateDevSession(t.Context(), listTestRequest(&sandrunv1.CreateDevSessionRequest{OrganizationId: org, RunnerProfileId: s.profiles[0].GetRunnerProfileId()}))
	if err != nil {
		t.Fatal(err)
	}
	id := created.Msg.GetDevSession().GetDevSessionId()
	work := sandrunv1connect.NewWorkServiceClient(http.DefaultClient, s.URL)
	resume := func(what string, want sandrunv1.Priority) {
		t.Helper()
		s.SetSessionState(id, sandrunv1.RequestState_REQUEST_STATE_PAUSED)
		if _, err := client.ResumeDevSession(t.Context(), listTestRequest(&sandrunv1.ResumeDevSessionRequest{OrganizationId: org, DevSessionId: id})); err != nil {
			t.Fatal(err)
		}
		got, err := work.GetRequest(t.Context(), listTestRequest(&sandrunv1.GetRequestRequest{OrganizationId: org, RequestId: id}))
		if err != nil || got.Msg.GetRequest().GetPriority() != want {
			t.Fatalf("%s: %v (%v), want %v", what, got, err, want)
		}
	}
	setPriority(low)
	resume("resume with the profile", low)
	s.mu.Lock()
	s.profiles = nil
	s.mu.Unlock()
	resume("resume without the profile", high)
}

// TestDevSessionProfileWithoutMaxTTL keeps an absent max_ttl absent.
func TestDevSessionProfileWithoutMaxTTL(t *testing.T) {
	t.Parallel()
	s := New()
	t.Cleanup(s.Close)
	org := s.AddOrganization("org").GetOrganizationId()
	profiles := sandrunv1connect.NewRunnerProfileServiceClient(http.DefaultClient, s.URL)
	created, err := profiles.CreateRunnerProfile(t.Context(), listTestRequest(&sandrunv1.CreateRunnerProfileRequest{OrganizationId: org, Profile: &sandrunv1.RunnerProfile{
		Name: "unlimited", WorkloadKind: sandrunv1.WorkloadKind_WORKLOAD_KIND_DEV_SESSION, GuestOs: sandrunv1.GuestOs_GUEST_OS_LINUX, IdleTtl: durationpb.New(3600e9),
	}}))
	if err != nil || created.Msg.GetProfile().GetMaxTtl() != nil {
		t.Fatalf("created %v (%v)", created, err)
	}
	list, err := sandrunv1connect.NewDevSessionServiceClient(http.DefaultClient, s.URL).ListDevSessionProfiles(t.Context(), listTestRequest(&sandrunv1.ListDevSessionProfilesRequest{OrganizationId: org}))
	if err != nil || len(list.Msg.GetProfiles()) != 1 || list.Msg.GetProfiles()[0].GetMaxTtl() != nil {
		t.Fatalf("listed %v (%v)", list, err)
	}
}
