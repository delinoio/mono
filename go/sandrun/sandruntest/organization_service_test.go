// SPDX-License-Identifier: Apache-2.0

package sandruntest

import (
	"maps"
	"net/http"
	"slices"
	"testing"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"

	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/protos/delino/sandrun/v1/sandrunv1connect"
)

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

func TestRemoveMemberKeepsOwner(t *testing.T) {
	t.Parallel()

	s := New()
	t.Cleanup(s.Close)
	orgID := s.AddOrganization("owner-removal").GetOrganizationId()
	if !s.AddMember(orgID, "admin-2", sandrunv1.Role_ROLE_ADMIN) {
		t.Fatal("add admin: got false, want true")
	}
	s.UserID = "admin-2"
	members := sandrunv1connect.NewMemberServiceClient(http.DefaultClient, s.URL)

	_, err := members.RemoveMember(t.Context(), listTestRequest(&sandrunv1.RemoveMemberRequest{OrganizationId: orgID, UserId: DefaultUserID}))
	if connect.CodeOf(err) != connect.CodePermissionDenied || err.Error() != "permission_denied: the owner cannot be removed" {
		t.Fatalf("owner removal by an admin: got %v, want permission_denied owner error", err)
	}
	res, err := members.ListMembers(t.Context(), listTestRequest(&sandrunv1.ListMembersRequest{OrganizationId: orgID}))
	if err != nil {
		t.Fatalf("list members: %v", err)
	}
	roles := map[string]sandrunv1.Role{}
	for _, m := range res.Msg.GetMembers() {
		roles[m.GetUserId()] = m.GetRole()
	}
	want := map[string]sandrunv1.Role{DefaultUserID: sandrunv1.Role_ROLE_OWNER, "admin-2": sandrunv1.Role_ROLE_ADMIN}
	if !maps.Equal(roles, want) {
		t.Errorf("members after rejected owner removal = %v, want %v", roles, want)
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
