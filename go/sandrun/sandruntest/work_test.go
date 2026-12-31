// SPDX-License-Identifier: Apache-2.0

package sandruntest

import (
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/protos/delino/sandrun/v1/sandrunv1connect"
)

func TestCancelRequestExpectedStartAttempts(t *testing.T) {
	t.Parallel()
	s := New()
	t.Cleanup(s.Close)
	org := s.AddOrganization("first").GetOrganizationId()
	work := sandrunv1connect.NewWorkServiceClient(http.DefaultClient, s.URL)
	ctx := t.Context()
	add := func(id string, attempts int32) {
		s.AddRequest(&sandrunv1.Request{OrganizationId: org, RequestId: id, State: sandrunv1.RequestState_REQUEST_STATE_QUEUED, StartAttempts: attempts})
	}
	cancel := func(id string, expected *int32) (*connect.Response[sandrunv1.CancelRequestResponse], error) {
		return work.CancelRequest(ctx, listTestRequest(&sandrunv1.CancelRequestRequest{OrganizationId: org, RequestId: id, ExpectedStartAttempts: expected}))
	}
	zero, one := int32(0), int32(1)

	stale := "0193b00c-0000-7000-8000-0000000000a1"
	add(stale, 1)
	if _, err := cancel(stale, &zero); connect.CodeOf(err) != connect.CodeFailedPrecondition {
		t.Fatalf("stale cancel: got %v, want failed_precondition", err)
	}
	got, err := work.GetRequest(ctx, listTestRequest(&sandrunv1.GetRequestRequest{OrganizationId: org, RequestId: stale}))
	if err != nil || got.Msg.GetRequest().GetState() != sandrunv1.RequestState_REQUEST_STATE_QUEUED {
		t.Fatalf("request after stale cancel: got %v, %v, want queued", got, err)
	}
	if res, err := cancel(stale, &one); err != nil || res.Msg.GetRequest().GetState() != sandrunv1.RequestState_REQUEST_STATE_CANCELED {
		t.Fatalf("matching cancel: got %v, %v", res, err)
	}

	fresh := "0193b00c-0000-7000-8000-0000000000a2"
	add(fresh, 0)
	if res, err := cancel(fresh, &zero); err != nil || res.Msg.GetRequest().GetState() != sandrunv1.RequestState_REQUEST_STATE_CANCELED {
		t.Fatalf("cancel with matching 0: got %v, %v", res, err)
	}

	omitted := "0193b00c-0000-7000-8000-0000000000a3"
	add(omitted, 2)
	if res, err := cancel(omitted, nil); err != nil || res.Msg.GetRequest().GetState() != sandrunv1.RequestState_REQUEST_STATE_CANCELED {
		t.Fatalf("cancel without count: got %v, %v", res, err)
	}
}

func TestListRequestsFilters(t *testing.T) {
	t.Parallel()
	const (
		job     = sandrunv1.WorkloadKind_WORKLOAD_KIND_GITHUB_JOB
		dev     = sandrunv1.WorkloadKind_WORKLOAD_KIND_DEV_SESSION
		normal  = sandrunv1.Priority_PRIORITY_NORMAL
		queued  = sandrunv1.RequestState_REQUEST_STATE_QUEUED
		start   = sandrunv1.RequestState_REQUEST_STATE_STARTING
		running = sandrunv1.RequestState_REQUEST_STATE_RUNNING
		ended   = sandrunv1.RequestState_REQUEST_STATE_ENDED
	)
	s := New()
	t.Cleanup(s.Close)
	org := s.AddOrganization("first").GetOrganizationId()
	other := s.AddOrganization("second").GetOrganizationId()
	earlier := timestamppb.New(time.Unix(100, 0))
	later := timestamppb.New(time.Unix(200, 0))
	for _, r := range []*sandrunv1.Request{
		{RequestId: "other-org", OrganizationId: other, RunnerProfileId: firstListProfile, Kind: job, State: ended},
		{RequestId: "second-job", OrganizationId: org, RunnerProfileId: secondListProfile, Kind: job, State: running, Priority: normal, QueuedAt: earlier},
		{RequestId: "first-dev", OrganizationId: org, RunnerProfileId: firstListProfile, Kind: dev, State: start, Priority: normal, QueuedAt: later},
		{RequestId: "second-dev", OrganizationId: org, RunnerProfileId: secondListProfile, Kind: dev, State: queued, Priority: normal, QueuedAt: later},
		{RequestId: "first-job", OrganizationId: org, RunnerProfileId: firstListProfile, Kind: job, State: ended, EndedAt: later},
		{RequestId: "unspecified", OrganizationId: org, RunnerProfileId: secondListProfile, Kind: dev},
	} {
		s.AddRequest(r)
	}
	client := sandrunv1connect.NewWorkServiceClient(http.DefaultClient, s.URL)
	for _, tt := range []struct {
		name string
		req  *sandrunv1.ListRequestsRequest
		want []string
	}{
		{"default open states", &sandrunv1.ListRequestsRequest{}, []string{"second-job", "first-dev", "second-dev"}},
		{"profile", &sandrunv1.ListRequestsRequest{RunnerProfileId: strings.ToUpper(firstListProfile), IncludeEnded: true}, []string{"first-dev", "first-job"}},
		{"kind", &sandrunv1.ListRequestsRequest{Kind: job, IncludeEnded: true}, []string{"second-job", "first-job"}},
		{"ended", &sandrunv1.ListRequestsRequest{States: []sandrunv1.RequestState{ended}}, []string{"first-job"}},
		{"ended with include_ended", &sandrunv1.ListRequestsRequest{States: []sandrunv1.RequestState{ended}, IncludeEnded: true}, []string{"first-job"}},
		{"defined zero state", &sandrunv1.ListRequestsRequest{States: []sandrunv1.RequestState{sandrunv1.RequestState_REQUEST_STATE_UNSPECIFIED}}, []string{"unspecified"}},
		{"intersection before pagination", &sandrunv1.ListRequestsRequest{RunnerProfileId: firstListProfile, Kind: job, IncludeEnded: true, PageSize: 1}, []string{"first-job"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			tt.req.OrganizationId = org
			res, err := client.ListRequests(t.Context(), listTestRequest(tt.req))
			if err != nil {
				t.Fatal(err)
			}
			var ids []string
			for _, row := range res.Msg.GetRequests() {
				ids = append(ids, row.GetRequestId())
			}
			if !slices.Equal(ids, tt.want) || res.Msg.GetNextPageToken() != "" {
				t.Errorf("got IDs %v and next token %q, want IDs %v and no next token", ids, res.Msg.GetNextPageToken(), tt.want)
			}
		})
	}
	_, err := client.ListRequests(t.Context(), listTestRequest(&sandrunv1.ListRequestsRequest{OrganizationId: org, RunnerProfileId: "invalid"}))
	if connect.CodeOf(err) != connect.CodeInvalidArgument {
		t.Errorf("invalid profile: got %v, want InvalidArgument", err)
	}
	_, err = client.ListRequests(t.Context(), listTestRequest(&sandrunv1.ListRequestsRequest{OrganizationId: org, Kind: 99}))
	assertInvalidListFilter(t, err, "invalid kind: must be a defined WorkloadKind value")
	for _, states := range [][]sandrunv1.RequestState{{99}, {running, 99}} {
		for _, includeEnded := range []bool{false, true} {
			_, err := client.ListRequests(t.Context(), listTestRequest(&sandrunv1.ListRequestsRequest{OrganizationId: org, States: states, IncludeEnded: includeEnded}))
			assertInvalidListFilter(t, err, "invalid states: must be a defined RequestState value")
		}
	}
}

func requireDevSessionWorkRequest(t *testing.T, got *sandrunv1.Request, ds *sandrunv1.DevSession, priority sandrunv1.Priority) {
	t.Helper()
	want := &sandrunv1.Request{
		RequestId:       ds.GetDevSessionId(),
		OrganizationId:  ds.GetOrganizationId(),
		RunnerProfileId: ds.GetRunnerProfileId(),
		OwnerUserId:     ds.GetOwnerUserId(),
		Kind:            sandrunv1.WorkloadKind_WORKLOAD_KIND_DEV_SESSION,
		Priority:        priority,
		State:           ds.GetState(),
		EndReason:       ds.GetEndReason(),
		QueuedAt:        ds.GetQueuedAt(),
		StartedAt:       ds.GetStartedAt(),
		EndedAt:         ds.GetEndedAt(),
		RunnerId:        ds.GetRunnerId(),
	}
	if !proto.Equal(got, want) {
		t.Fatalf("work request = %v, want %v", got, want)
	}
}

func TestWorkRequestCancelsQueuedDevSession(t *testing.T) {
	t.Parallel()
	const (
		queued = sandrunv1.RequestState_REQUEST_STATE_QUEUED
		job    = sandrunv1.WorkloadKind_WORKLOAD_KIND_GITHUB_JOB
		high   = sandrunv1.Priority_PRIORITY_HIGH
	)
	s := New()
	t.Cleanup(s.Close)
	s.NewSessionState = queued
	org := s.AddOrganization("session owner").GetOrganizationId()
	other := s.AddOrganization("other").GetOrganizationId()
	profiles := sandrunv1connect.NewRunnerProfileServiceClient(http.DefaultClient, s.URL)
	dev := sandrunv1connect.NewDevSessionServiceClient(http.DefaultClient, s.URL)
	work := sandrunv1connect.NewWorkServiceClient(http.DefaultClient, s.URL)
	profile, err := profiles.CreateRunnerProfile(t.Context(), listTestRequest(&sandrunv1.CreateRunnerProfileRequest{
		OrganizationId: org,
		Profile: &sandrunv1.RunnerProfile{
			Name: "development", WorkloadKind: sandrunv1.WorkloadKind_WORKLOAD_KIND_DEV_SESSION,
			GuestOs: sandrunv1.GuestOs_GUEST_OS_LINUX, Priority: high, WorkspacePath: t.TempDir(),
		},
	}))
	if err != nil {
		t.Fatal(err)
	}
	profileID := profile.Msg.GetProfile().GetRunnerProfileId()
	created, err := dev.CreateDevSession(t.Context(), listTestRequest(&sandrunv1.CreateDevSessionRequest{
		OrganizationId: org, RunnerProfileId: profileID,
	}))
	if err != nil {
		t.Fatal(err)
	}
	ds := created.Msg.GetDevSession()
	id := ds.GetDevSessionId()
	if ds.GetState() != queued || ds.GetQueuedAt() == nil {
		t.Fatalf("unexpected queued session: %v", ds)
	}
	getWork := func(orgID string) (*sandrunv1.Request, error) {
		res, err := work.GetRequest(t.Context(), listTestRequest(&sandrunv1.GetRequestRequest{OrganizationId: orgID, RequestId: id}))
		if err != nil {
			return nil, err
		}
		return res.Msg.GetRequest(), nil
	}
	cancel := func(orgID string) (*sandrunv1.Request, error) {
		res, err := work.CancelRequest(t.Context(), listTestRequest(&sandrunv1.CancelRequestRequest{OrganizationId: orgID, RequestId: id}))
		if err != nil {
			return nil, err
		}
		return res.Msg.GetRequest(), nil
	}

	r, err := getWork(org)
	if err != nil {
		t.Fatal(err)
	}
	requireDevSessionWorkRequest(t, r, ds, high)

	// A later profile change must not change the saved priority of the session.
	s.mu.Lock()
	s.profiles[0].Priority = sandrunv1.Priority_PRIORITY_LOW
	s.mu.Unlock()
	seed := &sandrunv1.Request{RequestId: id, OrganizationId: org, Kind: job, State: queued}
	s.AddRequest(seed)
	r, err = getWork(org)
	if err != nil {
		t.Fatal(err)
	}
	requireDevSessionWorkRequest(t, r, ds, high)

	list, err := work.ListRequests(t.Context(), listTestRequest(&sandrunv1.ListRequestsRequest{
		OrganizationId: org, RunnerProfileId: profileID, Kind: sandrunv1.WorkloadKind_WORKLOAD_KIND_DEV_SESSION,
		States: []sandrunv1.RequestState{queued}, PageSize: 1,
	}))
	if err != nil {
		t.Fatal(err)
	}
	if rows := list.Msg.GetRequests(); len(rows) != 1 || !proto.Equal(rows[0], r) || list.Msg.GetNextPageToken() != "" {
		t.Fatalf("filtered work list = %v, want one projected request", list.Msg)
	}

	if _, err := getWork(other); connect.CodeOf(err) != connect.CodeNotFound {
		t.Errorf("cross-organization lookup = %v, want not_found", err)
	}
	if _, err := cancel(other); connect.CodeOf(err) != connect.CodeNotFound {
		t.Errorf("cross-organization cancellation = %v, want not_found", err)
	}
	// An identical ID in another organization still refers to its own seed.
	seed.OrganizationId = other
	s.AddRequest(seed)
	standalone, err := getWork(other)
	if err != nil || !proto.Equal(standalone, seed) {
		t.Fatalf("standalone work lookup = %v, %v, want %v", standalone, err, seed)
	}
	standalone, err = cancel(other)
	if err != nil || standalone.GetState() != sandrunv1.RequestState_REQUEST_STATE_CANCELED ||
		standalone.GetEndReason() != sandrunv1.RequestEndReason_REQUEST_END_REASON_CANCELED_BY_USER || standalone.GetEndedAt() == nil {
		t.Fatalf("standalone work cancellation = %v, %v", standalone, err)
	}

	canceled, err := cancel(org)
	if err != nil {
		t.Fatal(err)
	}
	if canceled.GetState() != sandrunv1.RequestState_REQUEST_STATE_CANCELED ||
		canceled.GetEndReason() != sandrunv1.RequestEndReason_REQUEST_END_REASON_CANCELED_BY_USER || canceled.GetEndedAt() == nil {
		t.Fatalf("unexpected canceled request: %v", canceled)
	}
	session, err := dev.GetDevSession(t.Context(), listTestRequest(&sandrunv1.GetDevSessionRequest{OrganizationId: org, DevSessionId: id}))
	if err != nil {
		t.Fatal(err)
	}
	requireDevSessionWorkRequest(t, canceled, session.Msg.GetDevSession(), high)
	if _, err := cancel(org); connect.CodeOf(err) != connect.CodeFailedPrecondition {
		t.Errorf("repeat cancellation = %v, want failed_precondition", err)
	}
	if current, err := getWork(org); err != nil || !proto.Equal(current, canceled) {
		t.Errorf("work request after repeat cancellation = %v, %v, want %v", current, err, canceled)
	}
	for _, includeEnded := range []bool{false, true} {
		list, err := work.ListRequests(t.Context(), listTestRequest(&sandrunv1.ListRequestsRequest{OrganizationId: org, IncludeEnded: includeEnded}))
		if err != nil {
			t.Fatal(err)
		}
		rows := list.Msg.GetRequests()
		if (!includeEnded && len(rows) != 0) || (includeEnded && (len(rows) != 1 || !proto.Equal(rows[0], canceled))) {
			t.Errorf("work list with include_ended=%t = %v", includeEnded, list.Msg)
		}
	}
}

func TestWorkRequestFollowsDevSessionPromotionAndDeletion(t *testing.T) {
	t.Parallel()
	s := New()
	t.Cleanup(s.Close)
	s.NewSessionState = sandrunv1.RequestState_REQUEST_STATE_QUEUED
	s.PromoteAfterGets = 1
	dev, ds := createExecTestSession(t, t.Context(), s, t.TempDir())
	work := sandrunv1connect.NewWorkServiceClient(http.DefaultClient, s.URL)
	org, id := ds.GetOrganizationId(), ds.GetDevSessionId()
	getWork := func() *sandrunv1.Request {
		t.Helper()
		res, err := work.GetRequest(t.Context(), listTestRequest(&sandrunv1.GetRequestRequest{OrganizationId: org, RequestId: id}))
		if err != nil {
			t.Fatal(err)
		}
		return res.Msg.GetRequest()
	}

	promoted, err := dev.GetDevSession(t.Context(), listTestRequest(&sandrunv1.GetDevSessionRequest{OrganizationId: org, DevSessionId: id}))
	if err != nil {
		t.Fatal(err)
	}
	running := promoted.Msg.GetDevSession()
	if running.GetState() != sandrunv1.RequestState_REQUEST_STATE_RUNNING || running.GetRunnerId() == "" || running.GetStartedAt() == nil {
		t.Fatalf("unexpected promoted session: %v", running)
	}
	const priority = sandrunv1.Priority_PRIORITY_NORMAL
	requireDevSessionWorkRequest(t, getWork(), running, priority)

	_, err = work.CancelRequest(t.Context(), listTestRequest(&sandrunv1.CancelRequestRequest{OrganizationId: org, RequestId: id}))
	if connect.CodeOf(err) != connect.CodeFailedPrecondition {
		t.Errorf("running cancellation = %v, want failed_precondition", err)
	}
	requireDevSessionWorkRequest(t, getWork(), running, priority)

	deleted, err := dev.DeleteDevSession(t.Context(), listTestRequest(&sandrunv1.DeleteDevSessionRequest{OrganizationId: org, DevSessionId: id}))
	if err != nil {
		t.Fatal(err)
	}
	ended := deleted.Msg.GetDevSession()
	if ended.GetState() != sandrunv1.RequestState_REQUEST_STATE_ENDED ||
		ended.GetEndReason() != sandrunv1.RequestEndReason_REQUEST_END_REASON_SESSION_DELETED || ended.GetEndedAt() == nil {
		t.Fatalf("unexpected deleted session: %v", ended)
	}
	requireDevSessionWorkRequest(t, getWork(), ended, priority)
}

func TestListRunnersFilters(t *testing.T) {
	t.Parallel()
	const (
		busy     = sandrunv1.RunnerState_RUNNER_STATE_BUSY
		deleting = sandrunv1.RunnerState_RUNNER_STATE_DELETING
		failed   = sandrunv1.RunnerState_RUNNER_STATE_FAILED
	)
	s := New()
	t.Cleanup(s.Close)
	org := s.AddOrganization("first").GetOrganizationId()
	other := s.AddOrganization("second").GetOrganizationId()
	for _, r := range []*sandrunv1.Runner{
		{RunnerId: "other-org", OrganizationId: other, RunnerProfileId: firstListProfile, State: failed},
		{RunnerId: "second-failed", OrganizationId: org, RunnerProfileId: secondListProfile, State: failed},
		{RunnerId: "first-busy", OrganizationId: org, RunnerProfileId: firstListProfile, State: busy},
		{RunnerId: "second-deleting", OrganizationId: org, RunnerProfileId: secondListProfile, State: deleting},
		{RunnerId: "first-failed", OrganizationId: org, RunnerProfileId: firstListProfile, State: failed},
		{RunnerId: "unspecified", OrganizationId: org, RunnerProfileId: secondListProfile},
	} {
		s.AddRunner(r)
	}
	client := sandrunv1connect.NewWorkServiceClient(http.DefaultClient, s.URL)
	for _, tt := range []struct {
		name string
		req  *sandrunv1.ListRunnersRequest
		want []string
	}{
		{"default open states", &sandrunv1.ListRunnersRequest{}, []string{"first-busy", "second-deleting"}},
		{"profile", &sandrunv1.ListRunnersRequest{RunnerProfileId: strings.ToUpper(firstListProfile), IncludeEnded: true}, []string{"first-busy", "first-failed"}},
		{"failed", &sandrunv1.ListRunnersRequest{States: []sandrunv1.RunnerState{failed}}, []string{"first-failed", "second-failed"}},
		{"failed with include_ended", &sandrunv1.ListRunnersRequest{States: []sandrunv1.RunnerState{failed}, IncludeEnded: true}, []string{"first-failed", "second-failed"}},
		{"defined zero state", &sandrunv1.ListRunnersRequest{States: []sandrunv1.RunnerState{sandrunv1.RunnerState_RUNNER_STATE_UNSPECIFIED}}, []string{"unspecified"}},
		{"intersection before pagination", &sandrunv1.ListRunnersRequest{RunnerProfileId: firstListProfile, States: []sandrunv1.RunnerState{failed}, PageSize: 1}, []string{"first-failed"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			tt.req.OrganizationId = org
			res, err := client.ListRunners(t.Context(), listTestRequest(tt.req))
			if err != nil {
				t.Fatal(err)
			}
			var ids []string
			for _, row := range res.Msg.GetRunners() {
				ids = append(ids, row.GetRunnerId())
			}
			if !slices.Equal(ids, tt.want) || res.Msg.GetNextPageToken() != "" {
				t.Errorf("got IDs %v and next token %q, want IDs %v and no next token", ids, res.Msg.GetNextPageToken(), tt.want)
			}
		})
	}
	_, err := client.ListRunners(t.Context(), listTestRequest(&sandrunv1.ListRunnersRequest{OrganizationId: org, RunnerProfileId: "018f0000-0000-4000-8000-00000000000a"}))
	if connect.CodeOf(err) != connect.CodeInvalidArgument {
		t.Errorf("UUID with wrong version: got %v, want InvalidArgument", err)
	}
	for _, states := range [][]sandrunv1.RunnerState{{99}, {busy, 99}} {
		for _, includeEnded := range []bool{false, true} {
			_, err := client.ListRunners(t.Context(), listTestRequest(&sandrunv1.ListRunnersRequest{OrganizationId: org, States: states, IncludeEnded: includeEnded}))
			assertInvalidListFilter(t, err, "invalid states: must be a defined RunnerState value")
		}
	}
}

func TestListRunnersRunnerIDOrderAcrossPages(t *testing.T) {
	t.Parallel()
	s := New()
	t.Cleanup(s.Close)
	org := s.AddOrganization("first").GetOrganizationId()
	for _, id := range []string{"runner-c", "runner-a", "runner-b"} {
		s.AddRunner(&sandrunv1.Runner{RunnerId: id, OrganizationId: org, State: sandrunv1.RunnerState_RUNNER_STATE_BUSY})
	}
	client := sandrunv1connect.NewWorkServiceClient(http.DefaultClient, s.URL)
	var ids []string
	token := ""
	for range 3 {
		res, err := client.ListRunners(t.Context(), listTestRequest(&sandrunv1.ListRunnersRequest{OrganizationId: org, PageSize: 1, PageToken: token}))
		if err != nil {
			t.Fatal(err)
		}
		if len(res.Msg.GetRunners()) != 1 {
			t.Fatalf("got %d runners on a page, want 1", len(res.Msg.GetRunners()))
		}
		ids = append(ids, res.Msg.GetRunners()[0].GetRunnerId())
		token = res.Msg.GetNextPageToken()
	}
	if want := []string{"runner-a", "runner-b", "runner-c"}; !slices.Equal(ids, want) || token != "" {
		t.Errorf("got IDs %v and next token %q, want IDs %v and no next token", ids, token, want)
	}
}
