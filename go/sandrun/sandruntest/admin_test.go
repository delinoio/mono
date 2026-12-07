// SPDX-License-Identifier: Apache-2.0

package sandruntest

import (
	"encoding/base64"
	"net/http"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/protos/delino/sandrun/v1/sandrunv1connect"
)

const (
	firstListProfile  = "018f0000-0000-7000-8000-00000000000a"
	secondListProfile = "018f0000-0000-7000-8000-00000000000b"
)

func listTestRequest[T any](msg *T) *connect.Request[T] {
	req := connect.NewRequest(msg)
	req.Header().Set("Authorization", "Bearer "+DefaultAccessToken)
	return req
}

func assertInvalidListFilter(t *testing.T, err error, message string) {
	t.Helper()
	if connect.CodeOf(err) != connect.CodeInvalidArgument || err.Error() != "invalid_argument: "+message {
		t.Errorf("got %v, want invalid_argument: %s", err, message)
	}
}

func TestAddOrganizationReturnsCopy(t *testing.T) {
	t.Parallel()

	s := New()
	t.Cleanup(s.Close)
	ctx := t.Context()
	orgs := sandrunv1connect.NewOrganizationServiceClient(http.DefaultClient, s.URL)
	members := sandrunv1connect.NewMemberServiceClient(http.DefaultClient, s.URL)

	seeded := s.AddOrganization("seeded")
	orgID := seeded.GetOrganizationId()
	seeded.OrganizationId = "mutated-id"
	seeded.Name = "mutated"
	seeded.Settings.MaxDevSessionsPerUser = proto.Int32(7)
	seeded.CallerRole = sandrunv1.Role_ROLE_UNSPECIFIED

	got, err := orgs.GetOrganization(ctx, listTestRequest(&sandrunv1.GetOrganizationRequest{OrganizationId: orgID}))
	if err != nil {
		t.Fatalf("get organization under its original ID: %v", err)
	}
	org := got.Msg.GetOrganization()
	if org.GetOrganizationId() != orgID || org.GetName() != "seeded" ||
		org.GetCallerRole() != sandrunv1.Role_ROLE_OWNER || org.GetSettings().MaxDevSessionsPerUser != nil {
		t.Errorf("organization changed through the returned copy: %v", org)
	}
	if stored := s.Organizations(); len(stored) != 1 || stored[0].GetOrganizationId() != orgID {
		t.Errorf("organizations = %v, want only the seeded organization", stored)
	}
	if _, err := orgs.GetOrganization(ctx, listTestRequest(&sandrunv1.GetOrganizationRequest{OrganizationId: "mutated-id"})); connect.CodeOf(err) != connect.CodeNotFound {
		t.Errorf("get organization under the mutated ID: got %v, want not_found", err)
	}
	list, err := members.ListMembers(ctx, listTestRequest(&sandrunv1.ListMembersRequest{OrganizationId: orgID}))
	if err != nil {
		t.Fatalf("list members under the original ID: %v", err)
	}
	if ms := list.Msg.GetMembers(); len(ms) != 1 || ms[0].GetUserId() != s.UserID || ms[0].GetRole() != sandrunv1.Role_ROLE_OWNER {
		t.Errorf("members = %v, want the server's user as owner", ms)
	}
}

func TestRemoveMemberOwnerLeaveRule(t *testing.T) {
	t.Parallel()

	s := New()
	t.Cleanup(s.Close)
	ctx := t.Context()
	members := sandrunv1connect.NewMemberServiceClient(http.DefaultClient, s.URL)
	orgID := s.AddOrganization("owner-leave").GetOrganizationId()

	s.mu.Lock()
	s.members[orgID] = append(s.members[orgID], &sandrunv1.Member{
		OrganizationId: orgID, UserId: "member-2", Role: sandrunv1.Role_ROLE_MEMBER,
	})
	s.mu.Unlock()

	remove := func(userID string) error {
		_, err := members.RemoveMember(ctx, listTestRequest(&sandrunv1.RemoveMemberRequest{OrganizationId: orgID, UserId: userID}))
		return err
	}
	listIDs := func() []string {
		res, err := members.ListMembers(ctx, listTestRequest(&sandrunv1.ListMembersRequest{OrganizationId: orgID}))
		if err != nil {
			t.Fatalf("list members: %v", err)
		}
		var ids []string
		for _, m := range res.Msg.GetMembers() {
			ids = append(ids, m.GetUserId())
		}
		return ids
	}

	err := remove(DefaultUserID)
	if connect.CodeOf(err) != connect.CodeFailedPrecondition || err.Error() != "failed_precondition: the owner must transfer ownership before leaving" {
		t.Fatalf("owner self-removal: got %v, want failed_precondition owner-leave error", err)
	}
	if got := listIDs(); !slices.Equal(got, []string{DefaultUserID, "member-2"}) {
		t.Fatalf("members after rejected owner leave = %v", got)
	}

	if err := remove("absent"); connect.CodeOf(err) != connect.CodeNotFound {
		t.Fatalf("absent target: got %v, want not_found", err)
	}
	if got := listIDs(); !slices.Equal(got, []string{DefaultUserID, "member-2"}) {
		t.Fatalf("members after absent removal = %v", got)
	}

	if err := remove("member-2"); err != nil {
		t.Fatalf("remove non-owner member: %v", err)
	}
	if got := listIDs(); !slices.Equal(got, []string{DefaultUserID}) {
		t.Fatalf("members after non-owner removal = %v", got)
	}
}

func TestDeleteOrganizationClearsMembers(t *testing.T) {
	t.Parallel()

	s := New()
	t.Cleanup(s.Close)
	ctx := t.Context()
	orgs := sandrunv1connect.NewOrganizationServiceClient(http.DefaultClient, s.URL)
	members := sandrunv1connect.NewMemberServiceClient(http.DefaultClient, s.URL)
	target := s.AddOrganization("target").GetOrganizationId()
	control := s.AddOrganization("control").GetOrganizationId()
	for _, orgID := range []string{target, control} {
		if !s.AddMember(orgID, "member-"+orgID, sandrunv1.Role_ROLE_MEMBER) {
			t.Fatalf("add member to %s before deletion: got false, want true", orgID)
		}
	}
	if _, err := orgs.DeleteOrganization(ctx, listTestRequest(&sandrunv1.DeleteOrganizationRequest{OrganizationId: target})); err != nil {
		t.Fatalf("delete organization: %v", err)
	}

	if s.AddMember(target, "late-member", sandrunv1.Role_ROLE_MEMBER) {
		t.Error("AddMember to the deleted organization: got true, want false")
	}
	s.mu.Lock()
	_, targetMembersStored := s.members[target]
	s.mu.Unlock()
	if targetMembersStored {
		t.Error("deleted organization still has a membership entry")
	}
	if _, err := orgs.GetOrganization(ctx, listTestRequest(&sandrunv1.GetOrganizationRequest{OrganizationId: target})); connect.CodeOf(err) != connect.CodeNotFound {
		t.Errorf("get deleted organization: got %v, want not_found", err)
	}
	if _, err := members.ListMembers(ctx, listTestRequest(&sandrunv1.ListMembersRequest{OrganizationId: target})); connect.CodeOf(err) != connect.CodeNotFound {
		t.Errorf("list members of deleted organization: got %v, want not_found", err)
	}

	listUsers := func() []string {
		t.Helper()
		res, err := members.ListMembers(ctx, listTestRequest(&sandrunv1.ListMembersRequest{OrganizationId: control}))
		if err != nil {
			t.Fatalf("list control members: %v", err)
		}
		var users []string
		for _, m := range res.Msg.GetMembers() {
			users = append(users, m.GetUserId())
		}
		return users
	}
	if got, want := listUsers(), []string{s.UserID, "member-" + control}; !slices.Equal(got, want) {
		t.Errorf("control members after deletion = %v, want %v", got, want)
	}
	if !s.AddMember(control, "another-member", sandrunv1.Role_ROLE_MEMBER) {
		t.Error("AddMember to the control organization: got false, want true")
	}
	if got, want := listUsers(), []string{s.UserID, "member-" + control, "another-member"}; !slices.Equal(got, want) {
		t.Errorf("control members after adding = %v, want %v", got, want)
	}
}

func TestDeleteOrganizationRemovesProfilesAndOwnSandLink(t *testing.T) {
	t.Parallel()

	s := New()
	t.Cleanup(s.Close)
	ctx := t.Context()
	orgs := sandrunv1connect.NewOrganizationServiceClient(http.DefaultClient, s.URL)
	profiles := sandrunv1connect.NewRunnerProfileServiceClient(http.DefaultClient, s.URL)
	links := sandrunv1connect.NewOwnSandLinkServiceClient(http.DefaultClient, s.URL)
	addFixtures := func(name, key string) (string, *sandrunv1.RunnerProfile, *sandrunv1.OwnSandLink) {
		t.Helper()
		orgID := s.AddOrganization(name).GetOrganizationId()
		profile := s.AddDevSessionProfile(orgID, name, sandrunv1.GuestOs_GUEST_OS_LINUX, t.TempDir())
		res, err := links.SetOwnSandLink(ctx, listTestRequest(&sandrunv1.SetOwnSandLinkRequest{
			OrganizationId: orgID, OwnsandOrganizationId: s.newID(), OwnsandApiKey: key,
		}))
		if err != nil {
			t.Fatalf("set OwnSand link for %s: %v", name, err)
		}
		return orgID, profile, res.Msg.GetLink()
	}
	target, targetProfile, targetLink := addFixtures("target", "target-fixture-key")
	control, controlProfile, controlLink := addFixtures("control", "control-fixture-key")
	if link, key := s.OwnSandLink(target); !proto.Equal(link, targetLink) || key != "target-fixture-key" {
		t.Fatal("target OwnSand link or key missing before deletion")
	}
	if _, err := orgs.DeleteOrganization(ctx, listTestRequest(&sandrunv1.DeleteOrganizationRequest{OrganizationId: target})); err != nil {
		t.Fatalf("delete organization: %v", err)
	}

	if _, err := profiles.GetRunnerProfile(ctx, listTestRequest(&sandrunv1.GetRunnerProfileRequest{
		OrganizationId: target, RunnerProfileId: targetProfile.GetRunnerProfileId(),
	})); connect.CodeOf(err) != connect.CodeNotFound {
		t.Errorf("get target runner profile: got %v, want not_found", err)
	}
	if _, err := profiles.ListRunnerProfiles(ctx, listTestRequest(&sandrunv1.ListRunnerProfilesRequest{
		OrganizationId: target,
	})); connect.CodeOf(err) != connect.CodeNotFound {
		t.Errorf("list target runner profiles: got %v, want not_found", err)
	}
	if link, key := s.OwnSandLink(target); link != nil || key != "" {
		t.Error("target OwnSand link or key still visible after deletion")
	}
	s.mu.Lock()
	_, targetKeyStored := s.linkKeys[target]
	s.mu.Unlock()
	if targetKeyStored {
		t.Error("target OwnSand key still stored after deletion")
	}

	gotProfile, err := profiles.GetRunnerProfile(ctx, listTestRequest(&sandrunv1.GetRunnerProfileRequest{
		OrganizationId: control, RunnerProfileId: controlProfile.GetRunnerProfileId(),
	}))
	if err != nil || !proto.Equal(gotProfile.Msg.GetProfile(), controlProfile) {
		t.Errorf("get control runner profile: got %v, %v, want original profile", gotProfile, err)
	}
	gotList, err := profiles.ListRunnerProfiles(ctx, listTestRequest(&sandrunv1.ListRunnerProfilesRequest{
		OrganizationId: control,
	}))
	if err != nil {
		t.Fatalf("list control runner profiles: %v", err)
	}
	if list := gotList.Msg.GetProfiles(); len(list) != 1 || !proto.Equal(list[0], controlProfile) {
		t.Errorf("control runner profiles = %v, want only the original profile", list)
	}
	if link, key := s.OwnSandLink(control); !proto.Equal(link, controlLink) || key != "control-fixture-key" {
		t.Error("control OwnSand link or key changed after deletion")
	}
}

func TestRemoveOwnSandLinkRemovesOnlyItsKey(t *testing.T) {
	t.Parallel()

	s := New()
	t.Cleanup(s.Close)
	ctx := t.Context()
	links := sandrunv1connect.NewOwnSandLinkServiceClient(http.DefaultClient, s.URL)
	target := s.AddOrganization("target").GetOrganizationId()
	control := s.AddOrganization("control").GetOrganizationId()
	set := func(orgID, key string) *sandrunv1.OwnSandLink {
		t.Helper()
		res, err := links.SetOwnSandLink(ctx, listTestRequest(&sandrunv1.SetOwnSandLinkRequest{
			OrganizationId: orgID, OwnsandOrganizationId: s.newID(), OwnsandApiKey: key,
		}))
		if err != nil {
			t.Fatalf("set OwnSand link for %s: %v", orgID, err)
		}
		return res.Msg.GetLink()
	}
	storedKey := func(orgID string) (string, bool) {
		s.mu.Lock()
		defer s.mu.Unlock()
		key, ok := s.linkKeys[orgID]
		return key, ok
	}
	targetLink := set(target, "target-fixture-key")
	set(control, "control-fixture-key")
	if key, ok := storedKey(target); !ok || key != "target-fixture-key" {
		t.Fatalf("target key after set = %q, %t, want the fixture key", key, ok)
	}

	staleID := s.newID()
	if _, err := links.RemoveOwnSandLink(ctx, listTestRequest(&sandrunv1.RemoveOwnSandLinkRequest{
		OrganizationId: target, ExpectedOwnsandLinkId: &staleID,
	})); connect.CodeOf(err) != connect.CodeFailedPrecondition {
		t.Fatalf("remove with a stale link ID: got %v, want failed_precondition", err)
	}
	if link, key := s.OwnSandLink(target); !proto.Equal(link, targetLink) || key != "target-fixture-key" {
		t.Error("target link or key changed after a rejected removal")
	}
	if _, ok := storedKey(target); !ok {
		t.Error("target key removed by a rejected removal")
	}

	if _, err := links.RemoveOwnSandLink(ctx, listTestRequest(&sandrunv1.RemoveOwnSandLinkRequest{
		OrganizationId: target, ExpectedOwnsandLinkId: &targetLink.OwnsandLinkId,
	})); err != nil {
		t.Fatalf("remove target link: %v", err)
	}
	if key, ok := storedKey(target); ok {
		t.Errorf("target key %q still stored after link removal", key)
	}
	if key, ok := storedKey(control); !ok || key != "control-fixture-key" {
		t.Errorf("control key after target removal = %q, %t, want the fixture key", key, ok)
	}
}

func TestDeleteOrganizationRemovesAgentIntegrations(t *testing.T) {
	t.Parallel()

	s := New()
	t.Cleanup(s.Close)
	ctx := t.Context()
	orgs := sandrunv1connect.NewOrganizationServiceClient(http.DefaultClient, s.URL)
	integrations := sandrunv1connect.NewAgentIntegrationServiceClient(http.DefaultClient, s.URL)
	target := s.AddOrganization("target").GetOrganizationId()
	control := s.AddOrganization("control").GetOrganizationId()
	for _, orgID := range []string{target, control} {
		if _, err := integrations.CreateAgentIntegration(ctx, listTestRequest(&sandrunv1.CreateAgentIntegrationRequest{
			OrganizationId: orgID, Name: "integration-" + orgID,
		})); err != nil {
			t.Fatalf("create integration for %s: %v", orgID, err)
		}
	}
	if _, err := orgs.DeleteOrganization(ctx, listTestRequest(&sandrunv1.DeleteOrganizationRequest{OrganizationId: target})); err != nil {
		t.Fatalf("delete organization: %v", err)
	}

	for name, orgID := range map[string]string{"deleted": target, "never seeded": s.newID()} {
		if _, err := integrations.ListAgentIntegrations(ctx, listTestRequest(&sandrunv1.ListAgentIntegrationsRequest{
			OrganizationId: orgID,
		})); connect.CodeOf(err) != connect.CodeNotFound {
			t.Errorf("list integrations of %s organization: got %v, want not_found", name, err)
		}
	}
	res, err := integrations.ListAgentIntegrations(ctx, listTestRequest(&sandrunv1.ListAgentIntegrationsRequest{
		OrganizationId: control,
	}))
	if err != nil {
		t.Fatalf("list control integrations: %v", err)
	}
	if list := res.Msg.GetIntegrations(); len(list) != 1 || list[0].GetOrganizationId() != control {
		t.Errorf("control integrations = %v, want exactly its own", list)
	}
	stored, reqs := s.Integrations()
	if len(stored) != 1 || stored[0].GetOrganizationId() != control {
		t.Errorf("stored integrations = %v, want only the control organization's", stored)
	}
	if len(reqs) != 2 {
		t.Errorf("integration request history length = %d, want 2", len(reqs))
	}
}

func TestDeleteOrganizationRemovesSeededWork(t *testing.T) {
	t.Parallel()

	s := New()
	t.Cleanup(s.Close)
	ctx := t.Context()
	orgs := sandrunv1connect.NewOrganizationServiceClient(http.DefaultClient, s.URL)
	work := sandrunv1connect.NewWorkServiceClient(http.DefaultClient, s.URL)
	dev := sandrunv1connect.NewDevSessionServiceClient(http.DefaultClient, s.URL)
	target := s.AddOrganization("target").GetOrganizationId()
	control := s.AddOrganization("control").GetOrganizationId()
	queued := sandrunv1.RequestState_REQUEST_STATE_QUEUED
	seed := func(orgID string) (requestID, runnerID string) {
		requestID, runnerID = s.newID(), s.newID()
		s.AddRequest(&sandrunv1.Request{OrganizationId: orgID, RequestId: requestID, State: queued})
		s.AddRunner(&sandrunv1.Runner{
			OrganizationId: orgID, RunnerId: runnerID, State: sandrunv1.RunnerState_RUNNER_STATE_WARM,
		})
		return requestID, runnerID
	}
	targetRequest, targetRunner := seed(target)
	controlRequest, controlRunner := seed(control)

	// A dev session that shares the seeded request's ID shadows the seed until it is deleted.
	profile := s.AddDevSessionProfile(target, "dev", sandrunv1.GuestOs_GUEST_OS_LINUX, t.TempDir())
	created, err := dev.CreateDevSession(ctx, listTestRequest(&sandrunv1.CreateDevSessionRequest{
		OrganizationId: target, RunnerProfileId: profile.GetRunnerProfileId(),
	}))
	if err != nil {
		t.Fatalf("create dev session: %v", err)
	}
	shadowID := created.Msg.GetDevSession().GetDevSessionId()
	s.AddRequest(&sandrunv1.Request{OrganizationId: target, RequestId: shadowID, State: queued})

	if _, err := orgs.DeleteOrganization(ctx, listTestRequest(&sandrunv1.DeleteOrganizationRequest{OrganizationId: target})); err != nil {
		t.Fatalf("delete organization: %v", err)
	}

	for _, id := range []string{targetRequest, shadowID} {
		if _, err := work.GetRequest(ctx, listTestRequest(&sandrunv1.GetRequestRequest{OrganizationId: target, RequestId: id})); connect.CodeOf(err) != connect.CodeNotFound {
			t.Errorf("get deleted request %s: got %v, want not_found", id, err)
		}
		if _, err := work.CancelRequest(ctx, listTestRequest(&sandrunv1.CancelRequestRequest{OrganizationId: target, RequestId: id})); connect.CodeOf(err) != connect.CodeNotFound {
			t.Errorf("cancel deleted request %s: got %v, want not_found", id, err)
		}
	}
	if _, err := work.GetRunner(ctx, listTestRequest(&sandrunv1.GetRunnerRequest{OrganizationId: target, RunnerId: targetRunner})); connect.CodeOf(err) != connect.CodeNotFound {
		t.Errorf("get deleted runner: got %v, want not_found", err)
	}
	if _, err := work.ListRequests(ctx, listTestRequest(&sandrunv1.ListRequestsRequest{OrganizationId: target})); connect.CodeOf(err) != connect.CodeNotFound {
		t.Errorf("list deleted organization requests: got %v, want not_found", err)
	}
	if _, err := work.ListRunners(ctx, listTestRequest(&sandrunv1.ListRunnersRequest{OrganizationId: target})); connect.CodeOf(err) != connect.CodeNotFound {
		t.Errorf("list deleted organization runners: got %v, want not_found", err)
	}

	got, err := work.GetRequest(ctx, listTestRequest(&sandrunv1.GetRequestRequest{OrganizationId: control, RequestId: controlRequest}))
	if err != nil || got.Msg.GetRequest().GetRequestId() != controlRequest {
		t.Errorf("get control request: got %v, %v, want the seeded request", got, err)
	}
	runner, err := work.GetRunner(ctx, listTestRequest(&sandrunv1.GetRunnerRequest{OrganizationId: control, RunnerId: controlRunner}))
	if err != nil || runner.Msg.GetRunner().GetRunnerId() != controlRunner {
		t.Errorf("get control runner: got %v, %v, want the seeded runner", runner, err)
	}
	canceled, err := work.CancelRequest(ctx, listTestRequest(&sandrunv1.CancelRequestRequest{OrganizationId: control, RequestId: controlRequest}))
	if err != nil || canceled.Msg.GetRequest().GetState() != sandrunv1.RequestState_REQUEST_STATE_CANCELED {
		t.Errorf("cancel control request: got %v, %v, want canceled", canceled, err)
	}
}

func TestCancelRequestExpectedStartAttempts(t *testing.T) {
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

func TestListRunnerProfilesFilters(t *testing.T) {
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

func TestListRequestsFilters(t *testing.T) {
	const (
		job     = sandrunv1.WorkloadKind_WORKLOAD_KIND_GITHUB_JOB
		agent   = sandrunv1.WorkloadKind_WORKLOAD_KIND_AGENT_SESSION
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
		{RequestId: "first-agent", OrganizationId: org, RunnerProfileId: firstListProfile, Kind: agent, State: start, Priority: normal, QueuedAt: later},
		{RequestId: "second-agent", OrganizationId: org, RunnerProfileId: secondListProfile, Kind: agent, State: queued, Priority: normal, QueuedAt: later},
		{RequestId: "first-job", OrganizationId: org, RunnerProfileId: firstListProfile, Kind: job, State: ended, EndedAt: later},
		{RequestId: "unspecified", OrganizationId: org, RunnerProfileId: secondListProfile, Kind: agent},
	} {
		s.AddRequest(r)
	}
	client := sandrunv1connect.NewWorkServiceClient(http.DefaultClient, s.URL)
	for _, tt := range []struct {
		name string
		req  *sandrunv1.ListRequestsRequest
		want []string
	}{
		{"default open states", &sandrunv1.ListRequestsRequest{}, []string{"second-job", "first-agent", "second-agent"}},
		{"profile", &sandrunv1.ListRequestsRequest{RunnerProfileId: strings.ToUpper(firstListProfile), IncludeEnded: true}, []string{"first-agent", "first-job"}},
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

func TestListRequestsOrderAcrossPages(t *testing.T) {
	t.Parallel()
	const (
		queued   = sandrunv1.RequestState_REQUEST_STATE_QUEUED
		starting = sandrunv1.RequestState_REQUEST_STATE_STARTING
		running  = sandrunv1.RequestState_REQUEST_STATE_RUNNING
		ended    = sandrunv1.RequestState_REQUEST_STATE_ENDED
		canceled = sandrunv1.RequestState_REQUEST_STATE_CANCELED
		expired  = sandrunv1.RequestState_REQUEST_STATE_EXPIRED
		failed   = sandrunv1.RequestState_REQUEST_STATE_FAILED
		high     = sandrunv1.Priority_PRIORITY_HIGH
		normal   = sandrunv1.Priority_PRIORITY_NORMAL
	)
	s := New()
	t.Cleanup(s.Close)
	org := s.AddOrganization("queue").GetOrganizationId()
	earlier := timestamppb.New(time.Unix(100, 0))
	later := timestamppb.New(time.Unix(100, 1))
	// Seed in reverse of the production query order.
	for _, r := range []*sandrunv1.Request{
		{RequestId: "ended-old", State: ended, EndedAt: earlier},
		{RequestId: "ended-b", State: canceled, EndedAt: later},
		{RequestId: "ended-a", State: expired, EndedAt: later},
		{RequestId: "no-end", State: failed},
		{RequestId: "unknown-b", State: 99, Priority: high, QueuedAt: earlier},
		{RequestId: "unknown-a", State: sandrunv1.RequestState_REQUEST_STATE_UNSPECIFIED},
		{RequestId: "normal", State: queued, Priority: normal, QueuedAt: earlier},
		{RequestId: "no-queue", State: queued, Priority: high},
		{RequestId: "high-later", State: running, Priority: high, QueuedAt: later},
		{RequestId: "high-b", State: starting, Priority: high, QueuedAt: earlier},
		{RequestId: "high-a", State: queued, Priority: high, QueuedAt: earlier},
	} {
		r.OrganizationId = org
		r.RunnerProfileId = firstListProfile
		r.Kind = sandrunv1.WorkloadKind_WORKLOAD_KIND_GITHUB_JOB
		s.AddRequest(r)
	}

	client := sandrunv1connect.NewWorkServiceClient(http.DefaultClient, s.URL)
	want := []string{
		"high-a", "high-b", "high-later", "no-queue", "normal",
		"unknown-a", "unknown-b", "no-end", "ended-a", "ended-b", "ended-old",
	}
	var token string
	for i, id := range want {
		res, err := client.ListRequests(t.Context(), listTestRequest(&sandrunv1.ListRequestsRequest{
			OrganizationId: org,
			IncludeEnded:   true,
			PageSize:       1,
			PageToken:      token,
		}))
		if err != nil {
			t.Fatalf("page %d: %v", i+1, err)
		}
		rows := res.Msg.GetRequests()
		if len(rows) != 1 || rows[0].GetRequestId() != id {
			t.Fatalf("page %d: got %v, want request %q", i+1, rows, id)
		}
		token = res.Msg.GetNextPageToken()
		if (token == "") != (i == len(want)-1) {
			t.Fatalf("page %d returned unexpected next token %q", i+1, token)
		}
	}
}

func TestListRequestsActiveCursorPagesTimestampsOutsideInt64Nanos(t *testing.T) {
	t.Parallel()
	const (
		queued = sandrunv1.RequestState_REQUEST_STATE_QUEUED
		high   = sandrunv1.Priority_PRIORITY_HIGH
	)
	// A Unix nanosecond count overflows int64 before 1678 and after 2262.
	utc := func(year int) *timestamppb.Timestamp {
		return timestamppb.New(time.Date(year, time.March, 4, 5, 6, 7, 8, time.UTC))
	}
	tests := []struct {
		name string
		rows []*sandrunv1.Request
		want []string
	}{
		{
			name: "equal priority requests queued in 2500",
			rows: []*sandrunv1.Request{
				{RequestId: "b", Priority: high, QueuedAt: utc(2500)},
				{RequestId: "a", Priority: high, QueuedAt: utc(2500)},
			},
			want: []string{"a", "b"},
		},
		{
			name: "equal priority requests queued in 1500",
			rows: []*sandrunv1.Request{
				{RequestId: "b", Priority: high, QueuedAt: utc(1500)},
				{RequestId: "a", Priority: high, QueuedAt: utc(1500)},
			},
			want: []string{"a", "b"},
		},
		{
			name: "times across the int64 nanosecond range sort by time",
			rows: []*sandrunv1.Request{
				{RequestId: "2500", Priority: high, QueuedAt: utc(2500)},
				{RequestId: "2026", Priority: high, QueuedAt: utc(2026)},
				{RequestId: "1500", Priority: high, QueuedAt: utc(1500)},
				{RequestId: "2300", Priority: high, QueuedAt: utc(2300)},
				{RequestId: "none", Priority: high},
			},
			want: []string{"1500", "2026", "2300", "2500", "none"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			s := New()
			t.Cleanup(s.Close)
			org := s.AddOrganization("far dates").GetOrganizationId()
			for _, r := range tt.rows {
				r.OrganizationId = org
				r.State = queued
				r.RunnerProfileId = firstListProfile
				r.Kind = sandrunv1.WorkloadKind_WORKLOAD_KIND_GITHUB_JOB
				s.AddRequest(r)
			}
			client := sandrunv1connect.NewWorkServiceClient(http.DefaultClient, s.URL)
			var got []string
			token := ""
			for page := range len(tt.want) + 1 {
				res, err := client.ListRequests(t.Context(), listTestRequest(&sandrunv1.ListRequestsRequest{
					OrganizationId: org, PageSize: 1, PageToken: token,
				}))
				if err != nil {
					t.Fatalf("page %d: %v", page+1, err)
				}
				for _, r := range res.Msg.GetRequests() {
					got = append(got, r.GetRequestId())
				}
				token = res.Msg.GetNextPageToken()
				if token == "" {
					break
				}
			}
			if !slices.Equal(got, tt.want) || token != "" {
				t.Fatalf("got %v and final token %q, want %v and no token", got, token, tt.want)
			}
		})
	}
}

func TestListRequestsActiveCursorPreservesCommasInRequestIDs(t *testing.T) {
	t.Parallel()
	const queued = sandrunv1.RequestState_REQUEST_STATE_QUEUED
	s := New()
	t.Cleanup(s.Close)
	org := s.AddOrganization("commas").GetOrganizationId()
	at := timestamppb.New(time.Unix(100, 0))
	// Equal priority and queue time, so the request ID orders the rows.
	want := []string{"a,1", "b,,2", "c,3,4"}
	for _, id := range slices.Backward(want) {
		s.AddRequest(&sandrunv1.Request{
			OrganizationId:  org,
			RunnerProfileId: firstListProfile,
			Kind:            sandrunv1.WorkloadKind_WORKLOAD_KIND_GITHUB_JOB,
			RequestId:       id,
			State:           queued,
			Priority:        sandrunv1.Priority_PRIORITY_HIGH,
			QueuedAt:        at,
		})
	}
	client := sandrunv1connect.NewWorkServiceClient(http.DefaultClient, s.URL)
	var got []string
	token := ""
	for page := range len(want) {
		res, err := client.ListRequests(t.Context(), listTestRequest(&sandrunv1.ListRequestsRequest{
			OrganizationId: org, PageSize: 1, PageToken: token,
		}))
		if err != nil {
			t.Fatalf("page %d: %v", page+1, err)
		}
		for _, r := range res.Msg.GetRequests() {
			got = append(got, r.GetRequestId())
		}
		token = res.Msg.GetNextPageToken()
	}
	if !slices.Equal(got, want) || token != "" {
		t.Fatalf("paged IDs = %q with final token %q, want %q and no token", got, token, want)
	}
}

func TestListRequestsActiveCursorSurvivesEndedRows(t *testing.T) {
	t.Parallel()
	const (
		queued   = sandrunv1.RequestState_REQUEST_STATE_QUEUED
		running  = sandrunv1.RequestState_REQUEST_STATE_RUNNING
		high     = sandrunv1.Priority_PRIORITY_HIGH
		normal   = sandrunv1.Priority_PRIORITY_NORMAL
		pageSize = 1
	)
	at := timestamppb.New(time.Unix(100, 0))
	// The seeded rows list in this order: a, b, c (equal priority and time,
	// so the request ID breaks the tie), d (lower priority) and e (no queue time).
	// The subtest for a boundary without a queue time adds f, which also has none.
	seed := func(t *testing.T) (*Server, string, sandrunv1connect.WorkServiceClient) {
		t.Helper()
		s := New()
		t.Cleanup(s.Close)
		org := s.AddOrganization("cursor").GetOrganizationId()
		for _, r := range []*sandrunv1.Request{
			{RequestId: "e", State: queued, Priority: normal},
			{RequestId: "d", State: queued, Priority: normal, QueuedAt: at},
			{RequestId: "c", State: queued, Priority: high, QueuedAt: at},
			{RequestId: "b", State: queued, Priority: high, QueuedAt: at},
			{RequestId: "a", State: queued, Priority: high, QueuedAt: at},
		} {
			r.OrganizationId = org
			r.RunnerProfileId = firstListProfile
			r.Kind = sandrunv1.WorkloadKind_WORKLOAD_KIND_GITHUB_JOB
			s.AddRequest(r)
		}
		return s, org, sandrunv1connect.NewWorkServiceClient(http.DefaultClient, s.URL)
	}
	next := func(t *testing.T, client sandrunv1connect.WorkServiceClient, org, token string, states ...sandrunv1.RequestState) (string, string) {
		t.Helper()
		res, err := client.ListRequests(t.Context(), listTestRequest(&sandrunv1.ListRequestsRequest{
			OrganizationId: org, States: states, PageSize: pageSize, PageToken: token,
		}))
		if err != nil {
			t.Fatal(err)
		}
		rows := res.Msg.GetRequests()
		if len(rows) != 1 {
			t.Fatalf("got %d rows, want 1: %v", len(rows), rows)
		}
		return rows[0].GetRequestId(), res.Msg.GetNextPageToken()
	}
	cancel := func(t *testing.T, client sandrunv1connect.WorkServiceClient, org, id string) {
		t.Helper()
		if _, err := client.CancelRequest(t.Context(), listTestRequest(&sandrunv1.CancelRequestRequest{OrganizationId: org, RequestId: id})); err != nil {
			t.Fatal(err)
		}
	}

	t.Run("unchanged list has no duplicates", func(t *testing.T) {
		t.Parallel()
		_, org, client := seed(t)
		var got []string
		token := ""
		for range 5 {
			var id string
			id, token = next(t, client, org, token)
			got = append(got, id)
		}
		if want := []string{"a", "b", "c", "d", "e"}; !slices.Equal(got, want) || token != "" {
			t.Fatalf("got %v and final token %q, want %v and no token", got, token, want)
		}
	})
	t.Run("first row ends between pages", func(t *testing.T) {
		t.Parallel()
		_, org, client := seed(t)
		id, token := next(t, client, org, "")
		if id != "a" || token == "" {
			t.Fatalf("page 1: got %q and token %q", id, token)
		}
		cancel(t, client, org, "a")
		if id, token = next(t, client, org, token); id != "b" || token == "" {
			t.Fatalf("page 2: got %q and token %q, want b", id, token)
		}
	})
	t.Run("equal priority and time tie-break by ID after the boundary ends", func(t *testing.T) {
		t.Parallel()
		_, org, client := seed(t)
		_, token := next(t, client, org, "")
		_, token = next(t, client, org, token) // b
		cancel(t, client, org, "b")
		cancel(t, client, org, "a")
		if id, _ := next(t, client, org, token); id != "c" {
			t.Fatalf("got %q, want c", id)
		}
	})
	t.Run("every earlier row ends and the boundary has no queue time", func(t *testing.T) {
		t.Parallel()
		s, org, client := seed(t)
		// f has no queue time either and sorts after e by request ID, so the
		// token issued for e is the one that encodes a missing queue time.
		s.AddRequest(&sandrunv1.Request{
			OrganizationId: org, RequestId: "f", State: queued, Priority: normal,
			RunnerProfileId: firstListProfile, Kind: sandrunv1.WorkloadKind_WORKLOAD_KIND_GITHUB_JOB,
		})
		var id, token string
		for range 5 { // a, b, c, d, e
			id, token = next(t, client, org, token)
		}
		if id != "e" || token == "" {
			t.Fatalf("boundary page: got %q and token %q, want e and a token", id, token)
		}
		if got, final := next(t, client, org, token); got != "f" || final != "" {
			t.Fatalf("while e is active: got %q and token %q, want f and no token", got, final)
		}
		for _, id := range []string{"a", "b", "c", "d", "e"} {
			cancel(t, client, org, id)
		}
		if got, final := next(t, client, org, token); got != "f" || final != "" {
			t.Fatalf("after canceling a through e: got %q and token %q, want f and no token", got, final)
		}
	})
	t.Run("a new request that sorts before the boundary is not returned again", func(t *testing.T) {
		t.Parallel()
		s, org, client := seed(t)
		_, token := next(t, client, org, "")
		s.AddRequest(&sandrunv1.Request{
			OrganizationId: org, RequestId: "0", State: queued, Priority: high, QueuedAt: at,
			RunnerProfileId: firstListProfile, Kind: sandrunv1.WorkloadKind_WORKLOAD_KIND_GITHUB_JOB,
		})
		if id, _ := next(t, client, org, token); id != "b" {
			t.Fatalf("got %q, want b", id)
		}
	})
	t.Run("explicit open states use the sort-key token", func(t *testing.T) {
		t.Parallel()
		_, org, client := seed(t)
		_, token := next(t, client, org, "", queued, running)
		cancel(t, client, org, "a")
		if id, _ := next(t, client, org, token, queued, running); id != "b" {
			t.Fatalf("got %q, want b", id)
		}
	})
	t.Run("malformed tokens are invalid", func(t *testing.T) {
		t.Parallel()
		_, org, client := seed(t)
		for _, token := range []string{
			"!", "x", "-1",
			base64.RawURLEncoding.EncodeToString([]byte("q2:1,2")),
			base64.RawURLEncoding.EncodeToString([]byte("q2:x,,a")),
			base64.RawURLEncoding.EncodeToString([]byte("q2:1,x,a")),
			base64.RawURLEncoding.EncodeToString([]byte("q2:1,100,a")),
			base64.RawURLEncoding.EncodeToString([]byte("q2:1,x:0,a")),
			base64.RawURLEncoding.EncodeToString([]byte("q2:1,100:x,a")),
			base64.RawURLEncoding.EncodeToString([]byte("q2:1,100:1000000000,a")),
			base64.RawURLEncoding.EncodeToString([]byte("q2:1,100:-1,a")),
			base64.RawURLEncoding.EncodeToString([]byte("q2:1,99999999999999:0,a")),
			base64.RawURLEncoding.EncodeToString([]byte("q2:1,100:0,")),
			base64.RawURLEncoding.EncodeToString([]byte("q2:1,,")),
			// The earlier unix-nanosecond payload shape is no longer accepted.
			base64.RawURLEncoding.EncodeToString([]byte("q1:1,100000000000,a")),
		} {
			_, err := client.ListRequests(t.Context(), listTestRequest(&sandrunv1.ListRequestsRequest{OrganizationId: org, PageToken: token}))
			assertInvalidListFilter(t, err, "invalid page token")
		}
	})
	t.Run("sort-key tokens are invalid for listings that include ended rows", func(t *testing.T) {
		t.Parallel()
		_, org, client := seed(t)
		_, token := next(t, client, org, "")
		_, err := client.ListRequests(t.Context(), listTestRequest(&sandrunv1.ListRequestsRequest{
			OrganizationId: org, IncludeEnded: true, PageToken: token,
		}))
		assertInvalidListFilter(t, err, "invalid page token")
	})
	t.Run("numeric offset tokens still work", func(t *testing.T) {
		t.Parallel()
		_, org, client := seed(t)
		if id, _ := next(t, client, org, "2"); id != "c" {
			t.Fatalf("got %q, want c", id)
		}
	})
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

func TestCreateApiKeyName(t *testing.T) {
	t.Parallel()
	s := New()
	t.Cleanup(s.Close)
	org := s.AddOrganization("test").GetOrganizationId()
	client := sandrunv1connect.NewApiKeyServiceClient(http.DefaultClient, s.URL)

	for _, tc := range []struct {
		label   string
		name    string
		wantErr string
	}{
		{label: "64 ASCII", name: strings.Repeat("a", 64)},
		{label: "65 ASCII", name: strings.Repeat("a", 65), wantErr: "invalid name: must be at most 64 characters"},
		{label: "64 Hangul", name: strings.Repeat("한", 64)},
		{label: "65 Hangul", name: strings.Repeat("한", 65), wantErr: "invalid name: must be at most 64 characters"},
		{label: "preserve surrounding spaces", name: "  한  "},
		{label: "empty", wantErr: "invalid name: is required"},
		{label: "whitespace only", name: " \t\u3000", wantErr: "invalid name: is required"},
		{label: "C0 control", name: "a\x1fb", wantErr: "invalid name: must not contain control characters"},
		{label: "DEL control", name: "a\x7fb", wantErr: "invalid name: must not contain control characters"},
		{label: "C1 control", name: "a\u0085b", wantErr: "invalid name: must not contain control characters"},
	} {
		t.Run(tc.label, func(t *testing.T) {
			res, err := client.CreateApiKey(t.Context(), listTestRequest(&sandrunv1.CreateApiKeyRequest{
				OrganizationId: org, Name: tc.name,
			}))
			if tc.wantErr != "" {
				assertInvalidListFilter(t, err, tc.wantErr)
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if got := res.Msg.GetApiKey().GetName(); got != tc.name {
				t.Errorf("created key name = %q, want %q", got, tc.name)
			}
		})
	}

	t.Run("invalid UTF-8", func(t *testing.T) {
		// The protobuf codec rejects invalid UTF-8 before it reaches the handler.
		service := &apiKeyService{s: s}
		_, err := service.CreateApiKey(t.Context(), connect.NewRequest(&sandrunv1.CreateApiKeyRequest{
			OrganizationId: org, Name: "a\xffb",
		}))
		assertInvalidListFilter(t, err, "invalid name: must be valid UTF-8")
	})
}

func TestCreateApiKeyExpiry(t *testing.T) {
	s := New()
	t.Cleanup(s.Close)
	org := s.AddOrganization("test").GetOrganizationId()
	client := sandrunv1connect.NewApiKeyServiceClient(http.DefaultClient, s.URL)
	create := func(t *testing.T, expiresAt *timestamppb.Timestamp) (*connect.Response[sandrunv1.CreateApiKeyResponse], error) {
		t.Helper()
		return client.CreateApiKey(t.Context(), listTestRequest(&sandrunv1.CreateApiKeyRequest{
			OrganizationId: org, Name: "test key", ExpiresAt: expiresAt,
		}))
	}
	list := func(t *testing.T) *sandrunv1.ListApiKeysResponse {
		t.Helper()
		res, err := client.ListApiKeys(t.Context(), listTestRequest(&sandrunv1.ListApiKeysRequest{OrganizationId: org}))
		if err != nil {
			t.Fatal(err)
		}
		return res.Msg
	}

	// The server stores the expiry with microsecond precision, so a response and a
	// list carry the truncated value. An aligned or omitted expiry stays as sent.
	future := timestamppb.New(time.Now().Add(time.Hour).Truncate(time.Microsecond))
	unaligned := timestamppb.New(time.Now().Add(time.Hour).Truncate(time.Microsecond).Add(789 * time.Nanosecond))
	for _, tt := range []struct{ sent, want *timestamppb.Timestamp }{
		{nil, nil}, {future, future}, {unaligned, timestamppb.New(unaligned.AsTime().Truncate(time.Microsecond))},
	} {
		res, err := create(t, tt.sent)
		if err != nil {
			t.Fatal(err)
		}
		if got := res.Msg.GetApiKey().GetExpiresAt(); !proto.Equal(got, tt.want) {
			t.Errorf("created key expiry = %v, want %v", got, tt.want)
		}
	}
	before := list(t)
	if got := len(before.GetApiKeys()); got != 3 {
		t.Fatalf("listed %d keys after successful creation, want 3", got)
	}
	if got, want := before.GetApiKeys()[2].GetExpiresAt().AsTime(), unaligned.AsTime().Truncate(time.Microsecond); !got.Equal(want) {
		t.Errorf("listed key expiry = %v, want the truncated %v", got, want)
	}
	for _, tt := range []struct {
		name      string
		expiresAt *timestamppb.Timestamp
	}{
		{"past", timestamppb.New(time.Now().Add(-time.Hour))},
		{"now", timestamppb.Now()},
		{"invalid nanoseconds", &timestamppb.Timestamp{Seconds: future.GetSeconds(), Nanos: 1_000_000_000}},
		{"out-of-range seconds", timestamppb.New(time.Date(10000, 1, 1, 0, 0, 0, 0, time.UTC))},
	} {
		t.Run(tt.name, func(t *testing.T) {
			_, err := create(t, tt.expiresAt)
			if connect.CodeOf(err) != connect.CodeInvalidArgument {
				t.Errorf("create key: %v, want invalid_argument", err)
			}
			if after := list(t); !proto.Equal(after, before) {
				t.Errorf("keys after rejected creation = %v, want %v", after, before)
			}
		})
	}
}

func TestCreateApiKeyExpiryAtIssuance(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const org = "org-1"
		s := &Server{orgs: []*sandrunv1.Organization{{OrganizationId: org}}}
		service := &apiKeyService{s: s}
		now := time.Now()
		req := connect.NewRequest(&sandrunv1.CreateApiKeyRequest{
			OrganizationId: org, Name: "test key", ExpiresAt: timestamppb.New(now),
		})
		_, err := service.CreateApiKey(t.Context(), req)
		if connect.CodeOf(err) != connect.CodeInvalidArgument || len(s.apiKeys) != 0 {
			t.Fatalf("create with expiry equal to issuance time: got %v and %d keys, want invalid_argument and no keys", err, len(s.apiKeys))
		}

		// The expiry is compared after truncation to microseconds, so an expiry
		// less than a microsecond after issuance normalizes to issuance time.
		req.Msg.ExpiresAt = timestamppb.New(now.Add(time.Nanosecond))
		_, err = service.CreateApiKey(t.Context(), req)
		if connect.CodeOf(err) != connect.CodeInvalidArgument || len(s.apiKeys) != 0 {
			t.Fatalf("create with expiry that truncates to issuance time: got %v and %d keys, want invalid_argument and no keys", err, len(s.apiKeys))
		}

		req.Msg.ExpiresAt = timestamppb.New(now.Add(time.Microsecond + time.Nanosecond))
		res, err := service.CreateApiKey(t.Context(), req)
		if err != nil {
			t.Fatal(err)
		}
		if got := res.Msg.GetApiKey().GetCreatedAt(); !proto.Equal(got, timestamppb.New(now)) {
			t.Errorf("created_at = %v, want %v", got, now)
		}
		if got, want := res.Msg.GetApiKey().GetExpiresAt(), timestamppb.New(now.Add(time.Microsecond)); !proto.Equal(got, want) {
			t.Errorf("expires_at = %v, want %v", got, want)
		}
	})
}

func TestExpiredApiKeyAuthentication(t *testing.T) {
	s := New()
	t.Cleanup(s.Close)
	org := s.AddOrganization("test").GetOrganizationId()
	admin := sandrunv1connect.NewApiKeyServiceClient(http.DefaultClient, s.URL)
	key, err := admin.CreateApiKey(t.Context(), listTestRequest(&sandrunv1.CreateApiKeyRequest{
		OrganizationId: org, Name: "test key", ExpiresAt: timestamppb.New(time.Now().Add(time.Hour)),
	}))
	if err != nil {
		t.Fatal(err)
	}
	client := sandrunv1connect.NewDevSessionServiceClient(http.DefaultClient, s.URL)
	list := func() error {
		req := connect.NewRequest(&sandrunv1.ListDevSessionsRequest{OrganizationId: org})
		req.Header().Set("Authorization", "Bearer "+key.Msg.GetSecret())
		_, err := client.ListDevSessions(t.Context(), req)
		return err
	}
	if err := list(); err != nil {
		t.Fatalf("list with unexpired key: %v", err)
	}

	s.mu.Lock()
	s.apiKeys[0].ExpiresAt = timestamppb.New(time.Now().Add(-time.Hour))
	s.mu.Unlock()

	if err := list(); connect.CodeOf(err) != connect.CodeUnauthenticated {
		t.Fatalf("list with expired key: %v, want unauthenticated", err)
	}
}

func TestListApiKeysExpiryBoundary(t *testing.T) {
	const (
		active  = sandrunv1.ApiKeyState_API_KEY_STATE_ACTIVE
		expired = sandrunv1.ApiKeyState_API_KEY_STATE_EXPIRED
	)
	synctest.Test(t, func(t *testing.T) {
		start := time.Now()
		expires := start.Add(time.Nanosecond)
		key := &sandrunv1.ApiKey{
			ApiKeyId: "key-1", OrganizationId: "org-1", Name: "test key",
			DisplayPrefix: "sandrun_abcd", State: active,
			CreatedAt: timestamppb.New(start), ExpiresAt: timestamppb.New(expires),
		}
		stored := proto.CloneOf(key)
		service := &apiKeyService{s: &Server{orgs: []*sandrunv1.Organization{{OrganizationId: key.GetOrganizationId()}}, apiKeys: []*sandrunv1.ApiKey{key}}}
		req := connect.NewRequest(&sandrunv1.ListApiKeysRequest{OrganizationId: key.GetOrganizationId()})
		for _, tt := range []struct {
			offset time.Duration
			state  sandrunv1.ApiKeyState
		}{
			{-time.Nanosecond, active},
			{0, expired},
			{time.Nanosecond, expired},
		} {
			time.Sleep(time.Until(expires.Add(tt.offset)))
			res, err := service.ListApiKeys(t.Context(), req)
			if err != nil {
				t.Fatal(err)
			}
			keys := res.Msg.GetApiKeys()
			if len(keys) != 1 {
				t.Fatalf("at expiry %+v: got %d keys, want 1", tt.offset, len(keys))
			}
			want := proto.CloneOf(stored)
			want.State = tt.state
			if keys[0] == key || !proto.Equal(keys[0], want) {
				t.Errorf("at expiry %+v: got %v, want a clone equal to %v", tt.offset, keys[0], want)
			}
			if !proto.Equal(key, stored) {
				t.Errorf("at expiry %+v: stored key changed to %v", tt.offset, key)
			}
		}
	})
}

func TestRevokeApiKeyPreservesTimestamp(t *testing.T) {
	const revoked = sandrunv1.ApiKeyState_API_KEY_STATE_REVOKED
	req := connect.NewRequest(&sandrunv1.RevokeApiKeyRequest{OrganizationId: "org-1", ApiKeyId: "key-1"})
	t.Run("first revoke", func(t *testing.T) {
		key := &sandrunv1.ApiKey{
			OrganizationId: req.Msg.GetOrganizationId(), ApiKeyId: req.Msg.GetApiKeyId(),
			State: sandrunv1.ApiKeyState_API_KEY_STATE_ACTIVE,
		}
		service := &apiKeyService{s: &Server{orgs: []*sandrunv1.Organization{{OrganizationId: key.GetOrganizationId()}}, apiKeys: []*sandrunv1.ApiKey{key}}}

		res, err := service.RevokeApiKey(t.Context(), req)
		if err != nil {
			t.Fatal(err)
		}
		if got := res.Msg.GetApiKey(); got.GetState() != revoked || got.GetRevokedAt() == nil {
			t.Fatalf("got key %v, want REVOKED with a timestamp", got)
		}
	})

	t.Run("retry and list", func(t *testing.T) {
		key := &sandrunv1.ApiKey{
			OrganizationId: req.Msg.GetOrganizationId(), ApiKeyId: req.Msg.GetApiKeyId(),
			State: revoked, RevokedAt: timestamppb.New(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)),
		}
		want := proto.CloneOf(key)
		service := &apiKeyService{s: &Server{orgs: []*sandrunv1.Organization{{OrganizationId: key.GetOrganizationId()}}, apiKeys: []*sandrunv1.ApiKey{key}}}

		res, err := service.RevokeApiKey(t.Context(), req)
		if err != nil {
			t.Fatal(err)
		}
		if got := res.Msg.GetApiKey(); !proto.Equal(got, want) {
			t.Errorf("retry returned %v, want %v", got, want)
		}

		list, err := service.ListApiKeys(t.Context(), connect.NewRequest(&sandrunv1.ListApiKeysRequest{
			OrganizationId: req.Msg.GetOrganizationId(),
		}))
		if err != nil {
			t.Fatal(err)
		}
		if keys := list.Msg.GetApiKeys(); len(keys) != 1 || !proto.Equal(keys[0], want) {
			t.Errorf("list returned %v, want only %v", keys, want)
		}

		for _, missing := range []*sandrunv1.RevokeApiKeyRequest{
			{OrganizationId: req.Msg.GetOrganizationId(), ApiKeyId: "unknown"},
			{OrganizationId: "org-2", ApiKeyId: req.Msg.GetApiKeyId()},
		} {
			_, err := service.RevokeApiKey(t.Context(), connect.NewRequest(missing))
			if connect.CodeOf(err) != connect.CodeNotFound {
				t.Errorf("revoke %v returned %v, want NotFound", missing, err)
			}
		}
	})
}

func TestIntegrationsRequestHistoryIsCloned(t *testing.T) {
	t.Parallel()

	s := New()
	t.Cleanup(s.Close)
	if _, reqs := s.Integrations(); len(reqs) != 0 {
		t.Fatalf("empty request history = %v, want none", reqs)
	}
	first := &sandrunv1.CreateAgentIntegrationRequest{OrganizationId: "org-1", Name: "first"}
	second := &sandrunv1.CreateAgentIntegrationRequest{OrganizationId: "org-1", Name: "second"}
	s.mu.Lock()
	s.integrationReqs = append(s.integrationReqs, proto.CloneOf(first), proto.CloneOf(second))
	s.mu.Unlock()

	_, got := s.Integrations()
	got[0].Name = "mutated"
	got[1].OrganizationId = "mutated"
	_, again := s.Integrations()
	if len(again) != 2 || !proto.Equal(again[0], first) || !proto.Equal(again[1], second) {
		t.Errorf("request history after mutation = %v, want %v then %v", again, first, second)
	}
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
