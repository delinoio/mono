// SPDX-License-Identifier: Apache-2.0

package sandruntest

import (
	"context"
	"net/http"
	"os"
	"runtime"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/types/known/durationpb"

	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/protos/delino/sandrun/v1/sandrunv1connect"
)

// These tests check that the fake applies the validation and lifetime rules of
// sandrun-api, so that a caller cannot pass against the fake and fail against
// the real server.

func TestCreateOrganizationName(t *testing.T) {
	t.Parallel()

	s := New()
	t.Cleanup(s.Close)
	client := sandrunv1connect.NewOrganizationServiceClient(http.DefaultClient, s.URL)

	for _, tc := range []struct {
		label   string
		name    string
		wantErr string
	}{
		{label: "100 ASCII", name: strings.Repeat("a", 100)},
		{label: "101 ASCII", name: strings.Repeat("a", 101), wantErr: "invalid name: must be at most 100 characters"},
		{label: "100 Hangul", name: strings.Repeat("한", 100)},
		{label: "101 Hangul", name: strings.Repeat("한", 101), wantErr: "invalid name: must be at most 100 characters"},
		{label: "preserve surrounding spaces", name: "  한  "},
		{label: "empty", wantErr: "invalid name: is required"},
		{label: "whitespace only", name: " \t　", wantErr: "invalid name: is required"},
		{label: "C0 control", name: "a\x1fb", wantErr: "invalid name: must not contain control characters"},
		{label: "DEL control", name: "a\x7fb", wantErr: "invalid name: must not contain control characters"},
		{label: "C1 control", name: "a\u0085b", wantErr: "invalid name: must not contain control characters"},
	} {
		t.Run(tc.label, func(t *testing.T) {
			before := len(s.Organizations())
			res, err := client.CreateOrganization(t.Context(), listTestRequest(&sandrunv1.CreateOrganizationRequest{Name: tc.name}))
			if tc.wantErr != "" {
				assertInvalidListFilter(t, err, tc.wantErr)
				if after := len(s.Organizations()); after != before {
					t.Errorf("organizations after rejected creation = %d, want %d", after, before)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if got := res.Msg.GetOrganization().GetName(); got != tc.name {
				t.Errorf("created organization name = %q, want %q", got, tc.name)
			}
			if after := len(s.Organizations()); after != before+1 {
				t.Errorf("organizations after creation = %d, want %d", after, before+1)
			}
		})
	}

	t.Run("invalid UTF-8", func(t *testing.T) {
		// The protobuf codec rejects invalid UTF-8 before it reaches the handler.
		before := len(s.Organizations())
		_, err := (&orgService{s: s}).CreateOrganization(t.Context(), connect.NewRequest(&sandrunv1.CreateOrganizationRequest{Name: "a\xffb"}))
		assertInvalidListFilter(t, err, "invalid name: must be valid UTF-8")
		if after := len(s.Organizations()); after != before {
			t.Errorf("organizations after rejected creation = %d, want %d", after, before)
		}
	})

	t.Run("seeding helper keeps its name", func(t *testing.T) {
		long := strings.Repeat("a", 150)
		if got := s.AddOrganization(long).GetName(); got != long {
			t.Errorf("seeded organization name has %d characters, want %d", len(got), len(long))
		}
	})
}

func TestCreateRunnerProfileRequiredEnums(t *testing.T) {
	t.Parallel()
	s := New()
	t.Cleanup(s.Close)
	org := s.AddOrganization("enums").GetOrganizationId()
	client := sandrunv1connect.NewRunnerProfileServiceClient(http.DefaultClient, s.URL)
	create := func(name string, kind sandrunv1.WorkloadKind, guestOS sandrunv1.GuestOs) (*connect.Response[sandrunv1.CreateRunnerProfileResponse], error) {
		return client.CreateRunnerProfile(t.Context(), listTestRequest(&sandrunv1.CreateRunnerProfileRequest{
			OrganizationId: org,
			Profile:        &sandrunv1.RunnerProfile{Name: name, WorkloadKind: kind, GuestOs: guestOS, WorkspacePath: "/workspace"},
		}))
	}
	profileNames := func(t *testing.T) []string {
		t.Helper()
		res, err := client.ListRunnerProfiles(t.Context(), listTestRequest(&sandrunv1.ListRunnerProfilesRequest{OrganizationId: org}))
		if err != nil {
			t.Fatal(err)
		}
		var names []string
		for _, profile := range res.Msg.GetProfiles() {
			names = append(names, profile.GetName())
		}
		return names
	}

	const (
		dev   = sandrunv1.WorkloadKind_WORKLOAD_KIND_DEV_SESSION
		linux = sandrunv1.GuestOs_GUEST_OS_LINUX
	)
	res, err := create("control", dev, linux)
	if err != nil {
		t.Fatal(err)
	}
	if got := res.Msg.GetProfile().GetPriority(); got != sandrunv1.Priority_PRIORITY_NORMAL {
		t.Errorf("control priority = %v, want NORMAL", got)
	}

	for _, tc := range []struct {
		label   string
		kind    sandrunv1.WorkloadKind
		guestOS sandrunv1.GuestOs
		wantErr string
	}{
		{"retired workload kind", sandrunv1.WorkloadKind_WORKLOAD_KIND_AGENT_SESSION, linux, "invalid workload_kind: must be GITHUB_JOB or DEV_SESSION"},
		{"undefined workload kind", 99, linux, "invalid workload_kind: must be a defined WorkloadKind value"},
		{"negative workload kind", -1, linux, "invalid workload_kind: must be a defined WorkloadKind value"},
		{"undefined guest OS", dev, 99, "invalid guest_os: must be a defined GuestOs value"},
		{"negative guest OS", dev, -1, "invalid guest_os: must be a defined GuestOs value"},
		{"unspecified workload kind", sandrunv1.WorkloadKind_WORKLOAD_KIND_UNSPECIFIED, linux, "name, workload_kind and guest_os are required"},
		{"unspecified guest OS", dev, sandrunv1.GuestOs_GUEST_OS_UNSPECIFIED, "name, workload_kind and guest_os are required"},
	} {
		t.Run(tc.label, func(t *testing.T) {
			_, err := create("rejected", tc.kind, tc.guestOS)
			assertInvalidListFilter(t, err, tc.wantErr)
			if got := profileNames(t); !slices.Equal(got, []string{"control"}) {
				t.Errorf("profiles = %q, want only the control profile", got)
			}
		})
	}
}

func TestCreateRunnerProfileDefaultPriority(t *testing.T) {
	t.Parallel()

	const (
		job     = sandrunv1.WorkloadKind_WORKLOAD_KIND_GITHUB_JOB
		dev     = sandrunv1.WorkloadKind_WORKLOAD_KIND_DEV_SESSION
		high    = sandrunv1.Priority_PRIORITY_HIGH
		normal  = sandrunv1.Priority_PRIORITY_NORMAL
		low     = sandrunv1.Priority_PRIORITY_LOW
		unset   = sandrunv1.Priority_PRIORITY_UNSPECIFIED
		queued  = sandrunv1.RequestState_REQUEST_STATE_QUEUED
		devKind = sandrunv1.WorkloadKind_WORKLOAD_KIND_DEV_SESSION
	)
	s := New()
	t.Cleanup(s.Close)
	s.NewSessionState = queued
	org := s.AddOrganization("priority").GetOrganizationId()
	profiles := sandrunv1connect.NewRunnerProfileServiceClient(http.DefaultClient, s.URL)
	devClient := sandrunv1connect.NewDevSessionServiceClient(http.DefaultClient, s.URL)
	work := sandrunv1connect.NewWorkServiceClient(http.DefaultClient, s.URL)
	create := func(t *testing.T, name string, kind sandrunv1.WorkloadKind, priority sandrunv1.Priority) *sandrunv1.RunnerProfile {
		t.Helper()
		res, err := profiles.CreateRunnerProfile(t.Context(), listTestRequest(&sandrunv1.CreateRunnerProfileRequest{
			OrganizationId: org,
			Profile: &sandrunv1.RunnerProfile{
				Name: name, WorkloadKind: kind, GuestOs: sandrunv1.GuestOs_GUEST_OS_LINUX,
				Priority: priority, WorkspacePath: t.TempDir(),
			},
		}))
		if err != nil {
			t.Fatal(err)
		}
		return res.Msg.GetProfile()
	}

	for _, tc := range []struct {
		name     string
		kind     sandrunv1.WorkloadKind
		priority sandrunv1.Priority
		want     sandrunv1.Priority
	}{
		{"github-job-default", job, unset, high},
		{"dev-session-default", dev, unset, normal},
		{"explicit-low-github-job", job, low, low},
		{"explicit-high-dev-session", dev, high, high},
		{"explicit-normal-github-job", job, normal, normal},
	} {
		t.Run(tc.name, func(t *testing.T) {
			created := create(t, tc.name, tc.kind, tc.priority)
			if got := created.GetPriority(); got != tc.want {
				t.Errorf("created priority = %v, want %v", got, tc.want)
			}
			got, err := profiles.GetRunnerProfile(t.Context(), listTestRequest(&sandrunv1.GetRunnerProfileRequest{
				OrganizationId: org, RunnerProfileId: created.GetRunnerProfileId(),
			}))
			if err != nil {
				t.Fatal(err)
			}
			if got.Msg.GetProfile().GetPriority() != tc.want {
				t.Errorf("fetched priority = %v, want %v", got.Msg.GetProfile().GetPriority(), tc.want)
			}
		})
	}

	t.Run("dev sessions project the profile priority", func(t *testing.T) {
		// Create the NORMAL (default) session first so that queue time alone would
		// list it first. Only the priority puts the HIGH session ahead.
		sessions := map[sandrunv1.Priority]string{}
		for _, p := range []struct {
			name     string
			priority sandrunv1.Priority
		}{{"projected-default", unset}, {"projected-high", high}} {
			profile := create(t, p.name, devKind, p.priority)
			res, err := devClient.CreateDevSession(t.Context(), listTestRequest(&sandrunv1.CreateDevSessionRequest{
				OrganizationId: org, RunnerProfileId: profile.GetRunnerProfileId(),
			}))
			if err != nil {
				t.Fatal(err)
			}
			sessions[profile.GetPriority()] = res.Msg.GetDevSession().GetDevSessionId()
		}
		for priority, id := range sessions {
			got, err := work.GetRequest(t.Context(), listTestRequest(&sandrunv1.GetRequestRequest{OrganizationId: org, RequestId: id}))
			if err != nil {
				t.Fatal(err)
			}
			if got.Msg.GetRequest().GetPriority() != priority {
				t.Errorf("work request priority = %v, want %v", got.Msg.GetRequest().GetPriority(), priority)
			}
		}
		list, err := work.ListRequests(t.Context(), listTestRequest(&sandrunv1.ListRequestsRequest{OrganizationId: org}))
		if err != nil {
			t.Fatal(err)
		}
		var order []string
		for _, r := range list.Msg.GetRequests() {
			order = append(order, r.GetRequestId())
		}
		if want := []string{sessions[high], sessions[normal]}; !slices.Equal(order, want) {
			t.Errorf("ListRequests order = %v, want HIGH first: %v", order, want)
		}
	})
}

func TestApiKeysRequireOrganization(t *testing.T) {
	t.Parallel()

	s := New()
	t.Cleanup(s.Close)
	orgs := sandrunv1connect.NewOrganizationServiceClient(http.DefaultClient, s.URL)
	keys := sandrunv1connect.NewApiKeyServiceClient(http.DefaultClient, s.URL)
	first := s.AddOrganization("first").GetOrganizationId()
	second := s.AddOrganization("second").GetOrganizationId()
	empty := s.AddOrganization("empty").GetOrganizationId()
	create := func(org string) string {
		t.Helper()
		res, err := keys.CreateApiKey(t.Context(), listTestRequest(&sandrunv1.CreateApiKeyRequest{OrganizationId: org, Name: "key"}))
		if err != nil {
			t.Fatal(err)
		}
		return res.Msg.GetApiKey().GetApiKeyId()
	}
	list := func(org string) ([]*sandrunv1.ApiKey, error) {
		res, err := keys.ListApiKeys(t.Context(), listTestRequest(&sandrunv1.ListApiKeysRequest{OrganizationId: org}))
		if err != nil {
			return nil, err
		}
		return res.Msg.GetApiKeys(), nil
	}
	revoke := func(org, id string) error {
		_, err := keys.RevokeApiKey(t.Context(), listTestRequest(&sandrunv1.RevokeApiKeyRequest{OrganizationId: org, ApiKeyId: id}))
		return err
	}
	firstKey, secondKey := create(first), create(second)
	unknown := s.newID()

	if got, err := list(empty); err != nil || len(got) != 0 {
		t.Errorf("list for an organization without keys = %v, %v, want no keys and no error", got, err)
	}
	if _, err := list(unknown); connect.CodeOf(err) != connect.CodeNotFound {
		t.Errorf("list for an unknown organization: %v, want not_found", err)
	}
	if err := revoke(unknown, firstKey); connect.CodeOf(err) != connect.CodeNotFound {
		t.Errorf("revoke for an unknown organization: %v, want not_found", err)
	}

	if _, err := orgs.DeleteOrganization(t.Context(), listTestRequest(&sandrunv1.DeleteOrganizationRequest{OrganizationId: first})); err != nil {
		t.Fatal(err)
	}
	if _, err := list(first); connect.CodeOf(err) != connect.CodeNotFound {
		t.Errorf("list for a deleted organization: %v, want not_found", err)
	}
	if err := revoke(first, firstKey); connect.CodeOf(err) != connect.CodeNotFound {
		t.Errorf("revoke of a deleted organization's key: %v, want not_found", err)
	}
	s.mu.Lock()
	var stored []string
	for _, k := range s.apiKeys {
		stored = append(stored, k.GetApiKeyId())
	}
	s.mu.Unlock()
	if !slices.Equal(stored, []string{secondKey}) {
		t.Errorf("stored API keys = %v, want only the other organization's %v", stored, secondKey)
	}
	if got, err := list(second); err != nil || len(got) != 1 || got[0].GetApiKeyId() != secondKey {
		t.Errorf("list for the other organization = %v, %v, want its key", got, err)
	}
	if err := revoke(second, secondKey); err != nil {
		t.Errorf("revoke of the other organization's key: %v", err)
	}
}

func TestDevSessionIDNormalization(t *testing.T) {
	t.Parallel()

	s := New()
	t.Cleanup(s.Close)
	client, ds := createExecTestSession(t, t.Context(), s, t.TempDir())
	// Use an ID with hex letters so that upper and mixed case differ from the stored form.
	const id = "018f0000-0000-7000-8abc-00000000d0ef"
	s.mu.Lock()
	s.sessions[0].session.DevSessionId = id
	s.mu.Unlock()
	org := ds.GetOrganizationId()
	otherOrg := s.AddOrganization("other").GetOrganizationId()
	variants := []string{strings.ToUpper(id), "018F0000-0000-7000-8aBc-00000000d0Ef"}

	t.Run("get resolves the canonical session", func(t *testing.T) {
		for i, variant := range variants {
			res, err := client.GetDevSession(t.Context(), listTestRequest(&sandrunv1.GetDevSessionRequest{OrganizationId: org, DevSessionId: variant}))
			if err != nil {
				t.Fatal(err)
			}
			if got := res.Msg.GetDevSession().GetDevSessionId(); got != id {
				t.Errorf("get %q returned session %q, want %q", variant, got, id)
			}
			s.mu.Lock()
			gets, keys := s.sessionGets[id], len(s.sessionGets)
			s.mu.Unlock()
			if gets != i+1 || keys != 1 {
				t.Errorf("poll counters after get %q = %d under the canonical ID and %d keys, want %d and 1", variant, gets, keys, i+1)
			}
		}
	})

	t.Run("malformed IDs", func(t *testing.T) {
		const required, invalid = "invalid dev_session_id: is required", "invalid dev_session_id: must be a UUID v7"
		for _, tc := range []struct{ name, id, want string }{
			{"empty", "", required},
			{"not a UUID", "not-a-uuid", invalid},
			{"wrong version", "018f0000-0000-4000-8000-00000000000a", invalid},
			{"wrong variant", "018f0000-0000-7000-0000-00000000000a", invalid},
		} {
			t.Run(tc.name, func(t *testing.T) {
				_, err := client.GetDevSession(t.Context(), listTestRequest(&sandrunv1.GetDevSessionRequest{OrganizationId: org, DevSessionId: tc.id}))
				assertInvalidListFilter(t, err, tc.want)
				_, err = client.DeleteDevSession(t.Context(), listTestRequest(&sandrunv1.DeleteDevSessionRequest{OrganizationId: org, DevSessionId: tc.id}))
				assertInvalidListFilter(t, err, tc.want)
				exec, err := client.ExecDevSession(t.Context(), listTestRequest(&sandrunv1.ExecDevSessionRequest{
					OrganizationId: org, DevSessionId: tc.id, ExecId: streamTestExecID, Command: []string{"unused"},
				}))
				requireExecStreamError(t, exec, err, connect.CodeInvalidArgument, tc.want)
			})
		}
	})

	t.Run("valid unknown ID and other organization stay not found", func(t *testing.T) {
		for _, tc := range []struct{ org, id string }{
			{org, s.newID()},
			{otherOrg, strings.ToUpper(id)},
		} {
			_, err := client.GetDevSession(t.Context(), listTestRequest(&sandrunv1.GetDevSessionRequest{OrganizationId: tc.org, DevSessionId: tc.id}))
			if connect.CodeOf(err) != connect.CodeNotFound {
				t.Errorf("get %q in %q: %v, want not_found", tc.id, tc.org, err)
			}
			_, err = client.DeleteDevSession(t.Context(), listTestRequest(&sandrunv1.DeleteDevSessionRequest{OrganizationId: tc.org, DevSessionId: tc.id}))
			if connect.CodeOf(err) != connect.CodeNotFound {
				t.Errorf("delete %q in %q: %v, want not_found", tc.id, tc.org, err)
			}
		}
	})

	t.Run("running session operations", func(t *testing.T) {
		if runtime.GOOS == "windows" {
			t.Skip("the fake guest runs POSIX sh commands")
		}
		upper := strings.ToUpper(id)
		exec, err := client.ExecDevSession(t.Context(), listTestRequest(&sandrunv1.ExecDevSessionRequest{
			OrganizationId: org, DevSessionId: upper, ExecId: streamTestExecID, Command: []string{"sh", "-c", "printf abc"},
		}))
		events := receiveExecEvents(t, exec, err)
		requireStarted(t, events, 0)
		s.mu.Lock()
		var scopes []string
		for scope := range s.sessionExecs {
			scopes = append(scopes, scope)
		}
		s.mu.Unlock()
		if !slices.Equal(scopes, []string{id}) {
			t.Errorf("exec scopes = %v, want only the canonical ID %q", scopes, id)
		}
		attach, err := client.AttachDevSessionExec(t.Context(), listTestRequest(&sandrunv1.AttachDevSessionExecRequest{
			OrganizationId: org, DevSessionId: variants[1], ExecId: streamTestExecID,
		}))
		requireStarted(t, receiveExecEvents(t, attach, err), 0)
	})

	t.Run("delete resolves the canonical session", func(t *testing.T) {
		res, err := client.DeleteDevSession(t.Context(), listTestRequest(&sandrunv1.DeleteDevSessionRequest{OrganizationId: org, DevSessionId: strings.ToUpper(id)}))
		if err != nil {
			t.Fatal(err)
		}
		if got := res.Msg.GetDevSession(); got.GetDevSessionId() != id || got.GetState() != sandrunv1.RequestState_REQUEST_STATE_ENDED {
			t.Errorf("deleted session = %v, want %q ended", got, id)
		}
		exec, err := client.ExecDevSession(t.Context(), listTestRequest(&sandrunv1.ExecDevSessionRequest{
			OrganizationId: org, DevSessionId: strings.ToUpper(id), ExecId: "018f0000-0000-7000-8000-00000000000b", Command: []string{"unused"},
		}))
		requireExecStreamError(t, exec, err, connect.CodeFailedPrecondition, "the dev session is not running")
	})
}

func TestRemoveMemberTargetValidation(t *testing.T) {
	t.Parallel()

	s := New()
	t.Cleanup(s.Close)
	members := sandrunv1connect.NewMemberServiceClient(http.DefaultClient, s.URL)
	orgID := s.AddOrganization("members").GetOrganizationId()
	s.AddMember(orgID, "member-2", sandrunv1.Role_ROLE_MEMBER)
	// A stored member whose ID has a NUL must not make the rejection depend on a lookup.
	s.AddMember(orgID, "nul\x00member", sandrunv1.Role_ROLE_MEMBER)
	stored := func() []string {
		t.Helper()
		res, err := members.ListMembers(t.Context(), listTestRequest(&sandrunv1.ListMembersRequest{OrganizationId: orgID}))
		if err != nil {
			t.Fatal(err)
		}
		var ids []string
		for _, m := range res.Msg.GetMembers() {
			ids = append(ids, m.GetUserId())
		}
		return ids
	}
	remove := func(userID string) error {
		_, err := members.RemoveMember(t.Context(), listTestRequest(&sandrunv1.RemoveMemberRequest{OrganizationId: orgID, UserId: userID}))
		return err
	}
	want := []string{DefaultUserID, "member-2", "nul\x00member"}

	for _, tc := range []struct{ name, userID, wantErr string }{
		{"empty", "", "invalid user_id: is required"},
		{"NUL", "nul\x00member", "invalid user_id: must not contain NUL"},
		{"leading NUL", "\x00", "invalid user_id: must not contain NUL"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			assertInvalidListFilter(t, remove(tc.userID), tc.wantErr)
			if got := stored(); !slices.Equal(got, want) {
				t.Errorf("members after rejected removal = %q, want %q", got, want)
			}
		})
	}
	if err := remove("absent"); connect.CodeOf(err) != connect.CodeNotFound {
		t.Errorf("valid absent target: %v, want not_found", err)
	}
	if err := remove("member-2"); err != nil {
		t.Fatalf("valid member: %v", err)
	}
	if got, want := stored(), []string{DefaultUserID, "nul\x00member"}; !slices.Equal(got, want) {
		t.Errorf("members after removal = %q, want %q", got, want)
	}
	_, err := members.RemoveMember(t.Context(), listTestRequest(&sandrunv1.RemoveMemberRequest{OrganizationId: s.newID(), UserId: ""}))
	if connect.CodeOf(err) != connect.CodeNotFound {
		t.Errorf("unknown organization with an empty target: %v, want not_found", err)
	}
}

func TestListDevSessionsOwnerNUL(t *testing.T) {
	t.Parallel()

	s := New()
	t.Cleanup(s.Close)
	_, ds := createExecTestSession(t, t.Context(), s, t.TempDir())
	org := ds.GetOrganizationId()
	client := sandrunv1connect.NewDevSessionServiceClient(http.DefaultClient, s.URL)
	list := func(owner *sandrunv1.ListDevSessionsRequest) ([]*sandrunv1.DevSession, error) {
		owner.OrganizationId = org
		res, err := client.ListDevSessions(t.Context(), listTestRequest(owner))
		if err != nil {
			return nil, err
		}
		return res.Msg.GetDevSessions(), nil
	}

	for _, tc := range []struct{ name, owner, want string }{
		{"empty", "", "invalid owner_user_id: is empty"},
		{"trailing NUL", s.UserID + "\x00", "invalid owner_user_id: must not contain NUL"},
		{"NUL only", "\x00", "invalid owner_user_id: must not contain NUL"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := list(&sandrunv1.ListDevSessionsRequest{Owner: &sandrunv1.ListDevSessionsRequest_OwnerUserId{OwnerUserId: tc.owner}})
			assertInvalidListFilter(t, err, tc.want)
		})
	}
	for _, tc := range []struct {
		name string
		req  *sandrunv1.ListDevSessionsRequest
		want int
	}{
		{"omitted owner", &sandrunv1.ListDevSessionsRequest{}, 1},
		{"valid owner", &sandrunv1.ListDevSessionsRequest{Owner: &sandrunv1.ListDevSessionsRequest_OwnerUserId{OwnerUserId: s.UserID}}, 1},
		{"other valid owner", &sandrunv1.ListDevSessionsRequest{Owner: &sandrunv1.ListDevSessionsRequest_OwnerUserId{OwnerUserId: "someone-else"}}, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := list(tc.req)
			if err != nil || len(got) != tc.want {
				t.Errorf("list = %d sessions, %v, want %d sessions", len(got), err, tc.want)
			}
		})
	}
}

func TestExecWorkingDirectoryValidation(t *testing.T) {
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	command := []string{executable, "-test.run=^$"}
	const invalidPath = "invalid path: must be valid UTF-8 without NUL"

	t.Run("NUL is rejected before admission", func(t *testing.T) {
		s := New()
		t.Cleanup(s.Close)
		var hookCalls atomic.Int32
		s.BeforeExec = func(*sandrunv1.ExecDevSessionRequest) { hookCalls.Add(1) }
		ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
		defer cancel()
		workspace := t.TempDir()
		client, ds := createExecTestSession(t, ctx, s, workspace)
		req := &sandrunv1.ExecDevSessionRequest{
			OrganizationId:   ds.GetOrganizationId(),
			DevSessionId:     ds.GetDevSessionId(),
			ExecId:           s.newID(),
			Command:          command,
			WorkingDirectory: "a\x00b",
		}
		stream, err := client.ExecDevSession(ctx, listTestRequest(req))
		requireExecStreamError(t, stream, err, connect.CodeInvalidArgument, invalidPath)
		if hooks, history := hookCalls.Load(), len(s.ExecRequests()); hooks != 0 || history != 0 {
			t.Fatalf("rejected exec left %d hook calls and %d history entries, want zero", hooks, history)
		}

		// The rejected request must leave the exec ID available.
		req.WorkingDirectory = workspace
		stream, err = client.ExecDevSession(ctx, listTestRequest(req))
		events := receiveExecEvents(t, stream, err)
		if len(events) == 0 || !hasExplicitZeroExitCode(events[len(events)-1]) {
			t.Fatalf("retry with a valid working directory ended with %v, want exit code 0", events)
		}
		if hooks, history := hookCalls.Load(), len(s.ExecRequests()); hooks != 1 || history != 1 {
			t.Errorf("retry left %d hook calls and %d history entries, want one each", hooks, history)
		}
	})

	t.Run("NUL is checked before the timeout", func(t *testing.T) {
		s := New()
		t.Cleanup(s.Close)
		ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
		defer cancel()
		client, ds := createExecTestSession(t, ctx, s, t.TempDir())
		stream, err := client.ExecDevSession(ctx, listTestRequest(&sandrunv1.ExecDevSessionRequest{
			OrganizationId:   ds.GetOrganizationId(),
			DevSessionId:     ds.GetDevSessionId(),
			ExecId:           s.newID(),
			Command:          command,
			WorkingDirectory: "a\x00b",
			Timeout:          &durationpb.Duration{},
		}))
		requireExecStreamError(t, stream, err, connect.CodeInvalidArgument, invalidPath)
	})

	t.Run("empty and valid directories run", func(t *testing.T) {
		workspace := t.TempDir()
		for _, dir := range []string{"", workspace} {
			s := New()
			t.Cleanup(s.Close)
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			client, ds := createExecTestSession(t, ctx, s, workspace)
			stream, err := client.ExecDevSession(ctx, listTestRequest(&sandrunv1.ExecDevSessionRequest{
				OrganizationId:   ds.GetOrganizationId(),
				DevSessionId:     ds.GetDevSessionId(),
				ExecId:           s.newID(),
				Command:          command,
				WorkingDirectory: dir,
			}))
			events := receiveExecEvents(t, stream, err)
			if len(events) == 0 || !hasExplicitZeroExitCode(events[len(events)-1]) {
				t.Errorf("working directory %q ended with %v, want exit code 0", dir, events)
			}
		}
	})

	t.Run("missing directory still starts and fails", func(t *testing.T) {
		s := New()
		t.Cleanup(s.Close)
		ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
		defer cancel()
		client, ds := createExecTestSession(t, ctx, s, t.TempDir())
		stream, err := client.ExecDevSession(ctx, listTestRequest(&sandrunv1.ExecDevSessionRequest{
			OrganizationId:   ds.GetOrganizationId(),
			DevSessionId:     ds.GetDevSessionId(),
			ExecId:           s.newID(),
			Command:          command,
			WorkingDirectory: "missing",
		}))
		events := receiveExecEvents(t, stream, err)
		if len(events) != 2 || events[0].GetStarted() == nil ||
			events[1].GetFailed().GetReason() != sandrunv1.ExecFailureReason_EXEC_FAILURE_REASON_WORKING_DIRECTORY_INVALID {
			t.Fatalf("missing working directory sent %v, want Started then Failed with WORKING_DIRECTORY_INVALID", events)
		}
	})
}
