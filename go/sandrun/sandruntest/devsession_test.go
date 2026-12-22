// SPDX-License-Identifier: Apache-2.0

package sandruntest

import (
	"context"
	"errors"
	"fmt"
	"math"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"testing/synctest"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/durationpb"

	"github.com/delinoio/mono/go/uuidv7"
	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/protos/delino/sandrun/v1/sandrunv1connect"
)

func TestCreateDevSessionRunnerProfileID(t *testing.T) {
	t.Parallel()

	const profileID = "018f0000-0000-7000-8000-00000000000a"
	s := New()
	t.Cleanup(s.Close)
	org := s.AddOrganization("profile owner").GetOrganizationId()
	otherOrg := s.AddOrganization("other organization").GetOrganizationId()
	s.AddDevSessionProfile(org, "linux", sandrunv1.GuestOs_GUEST_OS_LINUX, t.TempDir())
	s.mu.Lock()
	s.profiles[0].RunnerProfileId = profileID
	s.mu.Unlock()

	client := sandrunv1connect.NewDevSessionServiceClient(http.DefaultClient, s.URL)
	create := func(t *testing.T, organizationID, id string) (*connect.Response[sandrunv1.CreateDevSessionResponse], error) {
		t.Helper()
		return client.CreateDevSession(t.Context(), listTestRequest(&sandrunv1.CreateDevSessionRequest{
			OrganizationId: organizationID, RunnerProfileId: id, Label: "profile test",
		}))
	}
	for _, tt := range []struct {
		name string
		id   string
	}{
		{"lowercase", profileID},
		{"uppercase", strings.ToUpper(profileID)},
		{"mixed case", "018F0000-0000-7000-8000-00000000000a"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			res, err := create(t, org, tt.id)
			if err != nil {
				t.Fatal(err)
			}
			if got := res.Msg.GetDevSession().GetRunnerProfileId(); got != profileID {
				t.Errorf("runner profile ID = %q, want %q", got, profileID)
			}
		})
	}

	for _, tt := range []struct {
		name, organizationID, id string
		code                     connect.Code
		message                  string
	}{
		{"empty", org, "", connect.CodeInvalidArgument, "invalid runner_profile_id: is required"},
		{"malformed", org, "x", connect.CodeInvalidArgument, "invalid runner_profile_id: must be a UUID v7"},
		{"wrong version", org, "018f0000-0000-4000-8000-00000000000a", connect.CodeInvalidArgument, "invalid runner_profile_id: must be a UUID v7"},
		{"unknown", org, "018f0000-0000-7000-8000-00000000000b", connect.CodeNotFound, "runner profile not found"},
		{"other organization", otherOrg, profileID, connect.CodeNotFound, "runner profile not found"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			before := len(s.Sessions())
			_, err := create(t, tt.organizationID, tt.id)
			var rpcErr *connect.Error
			if !errors.As(err, &rpcErr) || rpcErr.Code() != tt.code || rpcErr.Message() != tt.message {
				t.Errorf("CreateDevSession error = %v, want %v: %s", err, tt.code, tt.message)
			}
			if got := len(s.Sessions()); got != before {
				t.Errorf("session count = %d, want %d", got, before)
			}
		})
	}
}

func TestDevSessionOrganizationID(t *testing.T) {
	t.Parallel()

	// IDs with letters, so that the spellings differ.
	const (
		orgID      = "018f0000-0000-7000-8000-00000000abcd"
		otherOrgID = "018f0000-0000-7000-8000-00000000dcba"
		mixedCase  = "018F0000-0000-7000-8000-00000000aBcD"
		unknownID  = "018f0000-0000-7000-8000-00000000ffff"
	)
	s := New()
	t.Cleanup(s.Close)
	s.AddOrganization("seeded")
	s.AddOrganization("other")
	s.mu.Lock()
	s.orgs[0].OrganizationId, s.orgs[1].OrganizationId = orgID, otherOrgID
	s.mu.Unlock()
	workspace := t.TempDir()
	if err := os.WriteFile(filepath.Join(workspace, "a.txt"), []byte("abc"), 0o600); err != nil {
		t.Fatal(err)
	}
	profile := s.AddDevSessionProfile(orgID, "linux", sandrunv1.GuestOs_GUEST_OS_LINUX, workspace)
	ctx := t.Context()
	client := sandrunv1connect.NewDevSessionServiceClient(http.DefaultClient, s.URL)
	created, err := client.CreateDevSession(ctx, listTestRequest(&sandrunv1.CreateDevSessionRequest{
		OrganizationId: orgID, RunnerProfileId: profile.GetRunnerProfileId(),
	}))
	if err != nil {
		t.Fatal(err)
	}
	sessionID := created.Msg.GetDevSession().GetDevSessionId()
	key, err := sandrunv1connect.NewApiKeyServiceClient(http.DefaultClient, s.URL).CreateApiKey(ctx,
		listTestRequest(&sandrunv1.CreateApiKeyRequest{OrganizationId: orgID, Name: "issued"}))
	if err != nil {
		t.Fatal(err)
	}
	newID := func() string {
		id, err := uuidv7.NewString()
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	command := []string{os.Args[0], "-test.run=^$"}

	// calls holds every DevSessionService RPC on the seeded session.
	calls := func(token, organizationID, execID string) []struct {
		name string
		call func() error
	} {
		return []struct {
			name string
			call func() error
		}{
			{"ListDevSessionProfiles", func() error {
				res, err := client.ListDevSessionProfiles(ctx, authorized(token, &sandrunv1.ListDevSessionProfilesRequest{OrganizationId: organizationID}))
				if err == nil && len(res.Msg.GetProfiles()) != 1 {
					return fmt.Errorf("%d profiles, want the seeded one", len(res.Msg.GetProfiles()))
				}
				return err
			}},
			{"ListDevSessions", func() error {
				res, err := client.ListDevSessions(ctx, authorized(token, &sandrunv1.ListDevSessionsRequest{OrganizationId: organizationID}))
				if err == nil && !slices.ContainsFunc(res.Msg.GetDevSessions(), func(d *sandrunv1.DevSession) bool { return d.GetDevSessionId() == sessionID }) {
					return fmt.Errorf("sessions %v, want the seeded one", res.Msg.GetDevSessions())
				}
				return err
			}},
			{"GetDevSession", func() error {
				_, err := client.GetDevSession(ctx, authorized(token, &sandrunv1.GetDevSessionRequest{OrganizationId: organizationID, DevSessionId: sessionID}))
				return err
			}},
			{"CreateDevSession", func() error {
				_, err := client.CreateDevSession(ctx, authorized(token, &sandrunv1.CreateDevSessionRequest{OrganizationId: organizationID, RunnerProfileId: profile.GetRunnerProfileId()}))
				return err
			}},
			{"ReadDevSessionFile", func() error {
				stream, err := client.ReadDevSessionFile(ctx, authorized(token, &sandrunv1.ReadDevSessionFileRequest{OrganizationId: organizationID, DevSessionId: sessionID, ReadId: newID(), Path: "a.txt"}))
				if err != nil {
					return err
				}
				defer stream.Close()
				for stream.Receive() {
				}
				return stream.Err()
			}},
			{"WriteDevSessionFile", func() error {
				_, err := client.WriteDevSessionFile(ctx, authorized(token, &sandrunv1.WriteDevSessionFileRequest{OrganizationId: organizationID, DevSessionId: sessionID, WriteId: newID(), Path: "b.txt", Data: []byte("b"), Final: true}))
				return err
			}},
			{"ExecDevSession", func() error {
				stream, err := client.ExecDevSession(ctx, authorized(token, &sandrunv1.ExecDevSessionRequest{OrganizationId: organizationID, DevSessionId: sessionID, ExecId: execID, Command: command}))
				if err != nil {
					return err
				}
				defer stream.Close()
				for stream.Receive() {
				}
				return stream.Err()
			}},
			{"AttachDevSessionExec", func() error {
				stream, err := client.AttachDevSessionExec(ctx, authorized(token, &sandrunv1.AttachDevSessionExecRequest{OrganizationId: organizationID, DevSessionId: sessionID, ExecId: execID}))
				if err != nil {
					return err
				}
				defer stream.Close()
				for stream.Receive() {
				}
				return stream.Err()
			}},
			{"DeleteDevSession", func() error {
				// Delete a separate session, so the seeded one stays usable.
				other, err := client.CreateDevSession(ctx, listTestRequest(&sandrunv1.CreateDevSessionRequest{OrganizationId: orgID, RunnerProfileId: profile.GetRunnerProfileId()}))
				if err != nil {
					return fmt.Errorf("create the session to delete: %w", err)
				}
				_, err = client.DeleteDevSession(ctx, authorized(token, &sandrunv1.DeleteDevSessionRequest{OrganizationId: organizationID, DevSessionId: other.Msg.GetDevSession().GetDevSessionId()}))
				return err
			}},
		}
	}

	callers := []struct{ name, token string }{
		{"access token", DefaultAccessToken},
		{"fixture API key", DefaultAPIKey},
		{"issued API key", key.Msg.GetSecret()},
	}
	for _, caller := range callers {
		for _, spelling := range []struct{ name, id string }{
			{"lowercase", orgID},
			{"uppercase", strings.ToUpper(orgID)},
			{"mixed case", mixedCase},
		} {
			t.Run(caller.name+"/"+spelling.name, func(t *testing.T) {
				for _, c := range calls(caller.token, spelling.id, newID()) {
					if err := c.call(); err != nil {
						t.Errorf("%s: %v", c.name, err)
					}
				}
			})
		}
	}
	requests := s.ReadRequests()
	if !slices.ContainsFunc(requests, func(r *sandrunv1.ReadDevSessionFileRequest) bool { return r.GetOrganizationId() == mixedCase }) {
		t.Errorf("read history %v does not keep the organization ID spelling", requests)
	}

	for _, caller := range callers {
		for _, tt := range []struct {
			name, id string
			code     connect.Code
			message  string
		}{
			{"absent", "", connect.CodeInvalidArgument, "invalid organization_id: is required"},
			{"malformed", "x", connect.CodeInvalidArgument, "invalid organization_id: must be a UUID v7"},
			{"wrong version", "018f0000-0000-4000-8000-00000000abcd", connect.CodeInvalidArgument, "invalid organization_id: must be a UUID v7"},
			{"unknown", unknownID, connect.CodeNotFound, "organization not found"},
		} {
			t.Run(caller.name+"/"+tt.name, func(t *testing.T) {
				for _, c := range calls(caller.token, tt.id, newID()) {
					err := c.call()
					var rpcErr *connect.Error
					if !errors.As(err, &rpcErr) || rpcErr.Code() != tt.code || rpcErr.Message() != tt.message {
						t.Errorf("%s error = %v, want %v: %s", c.name, err, tt.code, tt.message)
					}
				}
			})
		}
	}

	// A different organization does not reach the seeded session. The issued
	// key is scoped to one organization.
	for _, caller := range callers {
		t.Run(caller.name+"/other organization", func(t *testing.T) {
			list, err := client.ListDevSessions(ctx, authorized(caller.token, &sandrunv1.ListDevSessionsRequest{OrganizationId: strings.ToUpper(otherOrgID)}))
			_, getErr := client.GetDevSession(ctx, authorized(caller.token, &sandrunv1.GetDevSessionRequest{OrganizationId: otherOrgID, DevSessionId: sessionID}))
			message := "dev session not found"
			if caller.token == key.Msg.GetSecret() {
				message = "organization not found"
				var rpcErr *connect.Error
				if !errors.As(err, &rpcErr) || rpcErr.Code() != connect.CodeNotFound || rpcErr.Message() != message {
					t.Errorf("ListDevSessions error = %v, want not_found: %s", err, message)
				}
			} else if err != nil || len(list.Msg.GetDevSessions()) != 0 {
				t.Errorf("ListDevSessions = %v, %v, want no sessions", list, err)
			}
			var rpcErr *connect.Error
			if !errors.As(getErr, &rpcErr) || rpcErr.Code() != connect.CodeNotFound || rpcErr.Message() != message {
				t.Errorf("GetDevSession error = %v, want not_found: %s", getErr, message)
			}
		})
	}
}

func authorized[T any](token string, msg *T) *connect.Request[T] {
	req := connect.NewRequest(msg)
	req.Header().Set("Authorization", "Bearer "+token)
	return req
}

func TestCreateDevSessionGuestOSEligibility(t *testing.T) {
	t.Parallel()

	for _, tt := range []struct {
		name         string
		guestOS      sandrunv1.GuestOs
		allowWindows bool
		wantRejected bool
	}{
		{name: "Windows", guestOS: sandrunv1.GuestOs_GUEST_OS_WINDOWS, wantRejected: true},
		{name: "Windows with opt-in", guestOS: sandrunv1.GuestOs_GUEST_OS_WINDOWS, allowWindows: true},
		{name: "Linux", guestOS: sandrunv1.GuestOs_GUEST_OS_LINUX},
		{name: "macOS", guestOS: sandrunv1.GuestOs_GUEST_OS_MACOS},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			s := New()
			t.Cleanup(s.Close)
			s.AllowWindowsGuests = tt.allowWindows
			org := s.AddOrganization("eligibility test").GetOrganizationId()
			profile := s.AddDevSessionProfile(org, "legacy", tt.guestOS, t.TempDir())
			client := sandrunv1connect.NewDevSessionServiceClient(http.DefaultClient, s.URL)

			_, err := client.CreateDevSession(t.Context(), listTestRequest(&sandrunv1.CreateDevSessionRequest{
				OrganizationId: org, RunnerProfileId: profile.GetRunnerProfileId(),
			}))
			want := 1
			if tt.wantRejected {
				want = 0
				const message = "runner profile legacy cannot start runners: WINDOWS runner profiles are not supported yet: " +
					"OwnSand Windows guests require NONE networking, but SandRun requires OUTBOUND. " +
					"Edit the profile to use LINUX or MACOS with a matching source, delete it, or choose another profile."
				var rpcErr *connect.Error
				if !errors.As(err, &rpcErr) || rpcErr.Code() != connect.CodeFailedPrecondition || rpcErr.Message() != message {
					t.Errorf("CreateDevSession error = %v, want failed_precondition: %s", err, message)
				}
			} else if err != nil {
				t.Fatalf("CreateDevSession error = %v, want a session", err)
			}

			sessions, err := client.ListDevSessions(t.Context(), listTestRequest(&sandrunv1.ListDevSessionsRequest{
				OrganizationId: org, IncludeEnded: true,
			}))
			if err != nil {
				t.Fatal(err)
			}
			if got := len(sessions.Msg.GetDevSessions()); got != want {
				t.Errorf("listed sessions = %d, want %d", got, want)
			}
			work := sandrunv1connect.NewWorkServiceClient(http.DefaultClient, s.URL)
			requests, err := work.ListRequests(t.Context(), listTestRequest(&sandrunv1.ListRequestsRequest{
				OrganizationId: org, IncludeEnded: true,
			}))
			if err != nil {
				t.Fatal(err)
			}
			if got := len(requests.Msg.GetRequests()); got != want {
				t.Errorf("listed requests = %d, want %d", got, want)
			}
		})
	}
}

func TestCreateDevSessionLabelLength(t *testing.T) {
	s := New()
	t.Cleanup(s.Close)
	org := s.AddOrganization("label test").GetOrganizationId()
	profile := s.AddDevSessionProfile(org, "label", sandrunv1.GuestOs_GUEST_OS_LINUX, t.TempDir())
	client := sandrunv1connect.NewDevSessionServiceClient(http.DefaultClient, s.URL)

	for _, tt := range []struct {
		name        string
		label       string
		wantInvalid bool
	}{
		{name: "34 multibyte code points", label: strings.Repeat("한", 34)},
		{name: "100 multibyte code points", label: strings.Repeat("한", 100)},
		{name: "101 multibyte code points", label: strings.Repeat("한", 101), wantInvalid: true},
		{name: "100 ASCII code points", label: strings.Repeat("a", 100)},
		{name: "101 ASCII code points", label: strings.Repeat("a", 101), wantInvalid: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			res, err := client.CreateDevSession(t.Context(), listTestRequest(&sandrunv1.CreateDevSessionRequest{
				OrganizationId: org, RunnerProfileId: profile.GetRunnerProfileId(), Label: tt.label,
			}))
			if tt.wantInvalid {
				if connect.CodeOf(err) != connect.CodeInvalidArgument {
					t.Fatalf("CreateDevSession error = %v, want invalid_argument", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if got := res.Msg.GetDevSession().GetLabel(); got != tt.label {
				t.Errorf("label = %q, want %q", got, tt.label)
			}
		})
	}
}

func TestCreateDevSessionLabelControls(t *testing.T) {
	s := New()
	t.Cleanup(s.Close)
	org := s.AddOrganization("label test").GetOrganizationId()
	profile := s.AddDevSessionProfile(org, "label", sandrunv1.GuestOs_GUEST_OS_LINUX, t.TempDir())
	client := sandrunv1connect.NewDevSessionServiceClient(http.DefaultClient, s.URL)

	for _, tt := range []struct {
		name        string
		label       string
		wantInvalid bool
	}{
		{name: "omitted"},
		{name: "U+0020", label: "a b"},
		{name: "U+007E", label: "a~b"},
		{name: "U+00A0", label: "a\u00A0b"},
		{name: "U+0000", label: "a\x00b", wantInvalid: true},
		{name: "U+001F", label: "a\x1fb", wantInvalid: true},
		{name: "U+007F", label: "a\x7fb", wantInvalid: true},
		{name: "U+0085", label: "a\u0085b", wantInvalid: true},
		{name: "U+009F", label: "a\u009Fb", wantInvalid: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			before := len(s.Sessions())
			req := connect.NewRequest(&sandrunv1.CreateDevSessionRequest{
				OrganizationId: org, RunnerProfileId: profile.GetRunnerProfileId(), Label: tt.label,
			})
			req.Header().Set("Authorization", "Bearer "+s.APIKey)
			res, err := client.CreateDevSession(t.Context(), req)
			sessions := s.Sessions()
			if tt.wantInvalid {
				if connect.CodeOf(err) != connect.CodeInvalidArgument {
					t.Errorf("CreateDevSession error = %v, want invalid_argument", err)
				}
				if len(sessions) != before {
					t.Errorf("session count = %d, want %d", len(sessions), before)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if len(sessions) != before+1 {
				t.Fatalf("session count = %d, want %d", len(sessions), before+1)
			}
			if got := res.Msg.GetDevSession().GetLabel(); got != tt.label {
				t.Errorf("response label = %q, want %q", got, tt.label)
			}
			if got := sessions[before].GetLabel(); got != tt.label {
				t.Errorf("stored label = %q, want %q", got, tt.label)
			}
		})
	}
}

func TestWriteDevSessionFileRejectsInvalidOffsets(t *testing.T) {
	const writeID, fileName = "018f0000-0000-7000-8000-000000000031", "out.txt"
	workspace := t.TempDir()
	s := New()
	t.Cleanup(s.Close)
	org := s.AddOrganization("write test").GetOrganizationId()
	profile := s.AddDevSessionProfile(org, "write", sandrunv1.GuestOs_GUEST_OS_LINUX, workspace)
	client := sandrunv1connect.NewDevSessionServiceClient(http.DefaultClient, s.URL)
	ctx := t.Context()
	session, err := client.CreateDevSession(ctx, listTestRequest(&sandrunv1.CreateDevSessionRequest{
		OrganizationId: org, RunnerProfileId: profile.GetRunnerProfileId(),
	}))
	if err != nil {
		t.Fatal(err)
	}
	sessionID := session.Msg.GetDevSession().GetDevSessionId()
	write := func(offset int64, data string, final bool) (*connect.Response[sandrunv1.WriteDevSessionFileResponse], error) {
		return client.WriteDevSessionFile(ctx, listTestRequest(&sandrunv1.WriteDevSessionFileRequest{
			OrganizationId: org, DevSessionId: sessionID, WriteId: writeID, Path: fileName,
			Offset: offset, Data: []byte(data), Final: final,
		}))
	}
	requireInvalid := func(t *testing.T, offset int64, err error, want string) {
		t.Helper()
		var rpcErr *connect.Error
		if !errors.As(err, &rpcErr) || rpcErr.Code() != connect.CodeInvalidArgument || rpcErr.Message() != want {
			t.Errorf("offset %d: got %v, want InvalidArgument (%s)", offset, err, want)
		}
	}
	checkInvalidOffsets := func(t *testing.T) {
		t.Helper()
		const negative = "invalid offset: must not be negative"
		const overflow = "invalid offset: the chunk end offset exceeds the maximum int64 value"
		for _, chunk := range []struct {
			offset int64
			data   string
			final  bool
			want   string
		}{
			{-1, "x", false, negative},
			{-3, "xyz", true, negative},
			{-5, "0123456789", false, negative},
			{math.MinInt64, "", true, negative},
			{math.MaxInt64, "x", false, overflow},
			{math.MaxInt64 - 1, "xy", true, overflow},
		} {
			_, err := write(chunk.offset, chunk.data, chunk.final)
			requireInvalid(t, chunk.offset, err, chunk.want)
		}
	}
	requireWrite := func(offset int64, data string, final bool) {
		t.Helper()
		res, err := write(offset, data, final)
		if err != nil {
			t.Fatalf("write at offset %d: %v", offset, err)
		}
		if res.Msg.GetFinished() != final || (final && res.Msg.GetSizeBytes() != offset+int64(len(data))) {
			t.Fatalf("unexpected response to write at offset %d: %v", offset, res.Msg)
		}
	}

	t.Run("new write", func(t *testing.T) {
		checkInvalidOffsets(t)
		s.guest.mu.Lock()
		_, exists := s.guest.writes[writeKey{organizationID: org, devSessionID: sessionID, writeID: writeID}]
		s.guest.mu.Unlock()
		if exists {
			t.Error("a rejected request created a pending write")
		}
	})
	requireWrite(0, "abc", false)
	t.Run("pending write", checkInvalidOffsets)
	requireWrite(3, "def", false)
	requireWrite(0, "abc", false)
	requireWrite(6, "ghi", true)
	t.Run("finished write", checkInvalidOffsets)
	requireWrite(6, "ghi", true)

	data, err := os.ReadFile(filepath.Join(workspace, fileName))
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != "abcdefghi" {
		t.Errorf("got file contents %q, want abcdefghi", data)
	}
}

func TestDevSessionRunnerID(t *testing.T) {
	const running = sandrunv1.RequestState_REQUEST_STATE_RUNNING
	for _, tt := range []struct {
		name  string
		state sandrunv1.RequestState
	}{
		{"queued", sandrunv1.RequestState_REQUEST_STATE_QUEUED},
		{"starting", sandrunv1.RequestState_REQUEST_STATE_STARTING},
		{"running", running},
	} {
		t.Run(tt.name, func(t *testing.T) {
			s := New()
			t.Cleanup(s.Close)
			s.NewSessionState = tt.state
			s.PromoteAfterGets = 2
			org := s.AddOrganization("runner ID test").GetOrganizationId()
			profile := s.AddDevSessionProfile(org, "linux", sandrunv1.GuestOs_GUEST_OS_LINUX, t.TempDir())
			client := sandrunv1connect.NewDevSessionServiceClient(http.DefaultClient, s.URL)
			ctx := t.Context()
			created, err := client.CreateDevSession(ctx, listTestRequest(&sandrunv1.CreateDevSessionRequest{
				OrganizationId: org, RunnerProfileId: profile.GetRunnerProfileId(),
			}))
			if err != nil {
				t.Fatal(err)
			}
			session := created.Msg.GetDevSession()
			sessionID := session.GetDevSessionId()
			get := func() *sandrunv1.DevSession {
				t.Helper()
				res, err := client.GetDevSession(ctx, listTestRequest(&sandrunv1.GetDevSessionRequest{
					OrganizationId: org, DevSessionId: sessionID,
				}))
				if err != nil {
					t.Fatal(err)
				}
				return res.Msg.GetDevSession()
			}
			if tt.state != running {
				for _, pending := range []*sandrunv1.DevSession{session, get()} {
					if pending.GetState() != tt.state || pending.GetRunnerId() != "" || pending.GetStartedAt() != nil {
						t.Fatalf("expected pending session in state %v without a runner ID or start time, got %v", tt.state, pending)
					}
				}
				session = get()
			}
			runnerID := session.GetRunnerId()
			if session.GetState() != running || runnerID == "" || session.GetStartedAt() == nil {
				t.Fatalf("expected a running session with a runner ID and start time, got %v", session)
			}
			if got := get().GetRunnerId(); got != runnerID {
				t.Errorf("subsequent get returned runner ID %q, want %q", got, runnerID)
			}
			listed, err := client.ListDevSessions(ctx, listTestRequest(&sandrunv1.ListDevSessionsRequest{OrganizationId: org}))
			if err != nil {
				t.Fatal(err)
			}
			sessions := listed.Msg.GetDevSessions()
			if len(sessions) != 1 || sessions[0].GetDevSessionId() != sessionID {
				t.Fatalf("expected only session %q, got %v", sessionID, sessions)
			}
			if got := sessions[0].GetRunnerId(); got != runnerID {
				t.Errorf("list returned runner ID %q, want %q", got, runnerID)
			}
		})
	}
}

func TestListDevSessionsPagination(t *testing.T) {
	t.Parallel()

	s := New()
	t.Cleanup(s.Close)
	org := s.AddOrganization("pagination test").GetOrganizationId()
	profile := s.AddDevSessionProfile(org, "linux", sandrunv1.GuestOs_GUEST_OS_LINUX, t.TempDir())
	client := sandrunv1connect.NewDevSessionServiceClient(http.DefaultClient, s.URL)

	ids := make([]string, 0, 2)
	for range 2 {
		res, err := client.CreateDevSession(t.Context(), listTestRequest(&sandrunv1.CreateDevSessionRequest{
			OrganizationId: org, RunnerProfileId: profile.GetRunnerProfileId(),
		}))
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, res.Msg.GetDevSession().GetDevSessionId())
	}
	slices.Sort(ids)

	list := func(token string) (*sandrunv1.ListDevSessionsResponse, error) {
		t.Helper()
		res, err := client.ListDevSessions(t.Context(), listTestRequest(&sandrunv1.ListDevSessionsRequest{
			OrganizationId: org, PageSize: 1, PageToken: token,
		}))
		if err != nil {
			return nil, err
		}
		return res.Msg, nil
	}
	assertPage := func(token, wantID string, wantNext bool) string {
		t.Helper()
		res, err := list(token)
		if err != nil {
			t.Fatal(err)
		}
		var gotIDs []string
		for _, row := range res.GetDevSessions() {
			gotIDs = append(gotIDs, row.GetDevSessionId())
		}
		var wantIDs []string
		if wantID != "" {
			wantIDs = []string{wantID}
		}
		next := res.GetNextPageToken()
		if !slices.Equal(gotIDs, wantIDs) || (next != "") != wantNext {
			t.Fatalf("got IDs %v and next token %q, want IDs %v and next token present = %t", gotIDs, next, wantIDs, wantNext)
		}
		return next
	}

	token := assertPage("", ids[0], true)
	// Like sandrun-api, an exactly full final page has a token that leads to
	// an empty page.
	last := assertPage(token, ids[1], true)
	assertPage(last, "", false)

	end := func(id string) {
		t.Helper()
		_, err := client.DeleteDevSession(t.Context(), listTestRequest(&sandrunv1.DeleteDevSessionRequest{
			OrganizationId: org, DevSessionId: id,
		}))
		if err != nil {
			t.Fatal(err)
		}
	}
	end(ids[0])
	assertPage(token, ids[1], true)
	end(ids[1])
	assertPage(token, "", false)
	assertPage("", "", false)

	for _, invalid := range []string{"!", "1", "bm90LWFuLWlk"} {
		_, err := list(invalid)
		assertInvalidListFilter(t, err, "invalid page token")
	}
}

func TestListDevSessionsUnderfilledFinalPage(t *testing.T) {
	t.Parallel()

	s := New()
	t.Cleanup(s.Close)
	org := s.AddOrganization("underfilled page test").GetOrganizationId()
	profile := s.AddDevSessionProfile(org, "linux", sandrunv1.GuestOs_GUEST_OS_LINUX, t.TempDir())
	client := sandrunv1connect.NewDevSessionServiceClient(http.DefaultClient, s.URL)

	ids := make([]string, 0, 3)
	for range 3 {
		res, err := client.CreateDevSession(t.Context(), listTestRequest(&sandrunv1.CreateDevSessionRequest{
			OrganizationId: org, RunnerProfileId: profile.GetRunnerProfileId(),
		}))
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, res.Msg.GetDevSession().GetDevSessionId())
	}
	slices.Sort(ids)

	token := ""
	for i, want := range [][]string{ids[:2], ids[2:]} {
		res, err := client.ListDevSessions(t.Context(), listTestRequest(&sandrunv1.ListDevSessionsRequest{
			OrganizationId: org, PageSize: 2, PageToken: token,
		}))
		if err != nil {
			t.Fatal(err)
		}
		var got []string
		for _, row := range res.Msg.GetDevSessions() {
			got = append(got, row.GetDevSessionId())
		}
		token = res.Msg.GetNextPageToken()
		if !slices.Equal(got, want) || (token != "") != (i == 0) {
			t.Fatalf("page %d: got IDs %v and next token %q, want IDs %v", i+1, got, token, want)
		}
	}
}

func TestListDevSessionsFilters(t *testing.T) {
	const (
		running    = sandrunv1.RequestState_REQUEST_STATE_RUNNING
		ended      = sandrunv1.RequestState_REQUEST_STATE_ENDED
		otherOwner = "user-2"
	)
	s := New()
	t.Cleanup(s.Close)
	org := s.AddOrganization("first").GetOrganizationId()
	other := s.AddOrganization("second").GetOrganizationId()
	s.mu.Lock()
	for _, ds := range []*sandrunv1.DevSession{
		{DevSessionId: "other-org", OrganizationId: other, RunnerProfileId: firstListProfile, OwnerUserId: s.UserID, State: ended},
		{DevSessionId: "second-ended", OrganizationId: org, RunnerProfileId: secondListProfile, OwnerUserId: s.UserID, State: ended},
		{DevSessionId: "other-owner", OrganizationId: org, RunnerProfileId: firstListProfile, OwnerUserId: otherOwner, State: ended},
		{DevSessionId: "first-running", OrganizationId: org, RunnerProfileId: firstListProfile, OwnerUserId: s.UserID, State: running},
		{DevSessionId: "first-ended", OrganizationId: org, RunnerProfileId: firstListProfile, OwnerUserId: s.UserID, State: ended},
		{DevSessionId: "unspecified", OrganizationId: org, RunnerProfileId: firstListProfile, OwnerUserId: s.UserID},
	} {
		s.sessions = append(s.sessions, &devSessionRecord{session: ds})
	}
	s.mu.Unlock()
	client := sandrunv1connect.NewDevSessionServiceClient(http.DefaultClient, s.URL)
	for _, tt := range []struct {
		name string
		req  *sandrunv1.ListDevSessionsRequest
		want []string
		// wantNext is set for a full page, which always has a next token.
		wantNext bool
	}{
		{name: "default open states", req: &sandrunv1.ListDevSessionsRequest{}, want: []string{"first-running"}},
		{name: "profile", req: &sandrunv1.ListDevSessionsRequest{RunnerProfileId: strings.ToUpper(secondListProfile), IncludeEnded: true}, want: []string{"second-ended"}},
		{name: "ended", req: &sandrunv1.ListDevSessionsRequest{States: []sandrunv1.RequestState{ended}}, want: []string{"first-ended", "other-owner", "second-ended"}},
		{name: "ended with include_ended", req: &sandrunv1.ListDevSessionsRequest{States: []sandrunv1.RequestState{ended}, IncludeEnded: true}, want: []string{"first-ended", "other-owner", "second-ended"}},
		{
			name: "explicit false includes both owners",
			req: &sandrunv1.ListDevSessionsRequest{
				States: []sandrunv1.RequestState{ended},
				Owner:  &sandrunv1.ListDevSessionsRequest_OwnedByCaller{OwnedByCaller: false},
			},
			want: []string{"first-ended", "other-owner", "second-ended"},
		},
		{
			name: "caller ownership intersection before pagination",
			req: &sandrunv1.ListDevSessionsRequest{
				RunnerProfileId: firstListProfile,
				States:          []sandrunv1.RequestState{ended},
				Owner:           &sandrunv1.ListDevSessionsRequest_OwnedByCaller{OwnedByCaller: true},
				PageSize:        1,
			},
			want:     []string{"first-ended"},
			wantNext: true,
		},
		{
			name: "explicit owner intersection",
			req: &sandrunv1.ListDevSessionsRequest{
				RunnerProfileId: firstListProfile,
				Owner:           &sandrunv1.ListDevSessionsRequest_OwnerUserId{OwnerUserId: otherOwner},
				IncludeEnded:    true,
			},
			want: []string{"other-owner"},
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			tt.req.OrganizationId = org
			res, err := client.ListDevSessions(t.Context(), listTestRequest(tt.req))
			if err != nil {
				t.Fatal(err)
			}
			var ids []string
			for _, row := range res.Msg.GetDevSessions() {
				ids = append(ids, row.GetDevSessionId())
			}
			if !slices.Equal(ids, tt.want) || (res.Msg.GetNextPageToken() != "") != tt.wantNext {
				t.Errorf("got IDs %v and next token %q, want IDs %v and next token present = %t", ids, res.Msg.GetNextPageToken(), tt.want, tt.wantNext)
			}
		})
	}
	_, err := client.ListDevSessions(t.Context(), listTestRequest(&sandrunv1.ListDevSessionsRequest{OrganizationId: org, RunnerProfileId: " "}))
	if connect.CodeOf(err) != connect.CodeInvalidArgument {
		t.Errorf("whitespace-only profile: got %v, want InvalidArgument", err)
	}
	for _, states := range [][]sandrunv1.RequestState{{99}, {running, 99}} {
		for _, includeEnded := range []bool{false, true} {
			_, err := client.ListDevSessions(t.Context(), listTestRequest(&sandrunv1.ListDevSessionsRequest{OrganizationId: org, States: states, IncludeEnded: includeEnded}))
			assertInvalidListFilter(t, err, "invalid states: must be a defined RequestState value")
		}
	}
	_, err = client.ListDevSessions(t.Context(), listTestRequest(&sandrunv1.ListDevSessionsRequest{
		OrganizationId: org,
		Owner:          &sandrunv1.ListDevSessionsRequest_OwnerUserId{OwnerUserId: ""},
	}))
	assertInvalidListFilter(t, err, "invalid owner_user_id: is empty")
}

const streamTestExecID = "018f0000-0000-7000-8000-00000000000a"

func TestCloseDuringExecStart(t *testing.T) {
	workspace := t.TempDir()
	synctest.Test(t, func(t *testing.T) {
		ds := &sandrunv1.DevSession{
			OrganizationId: "org",
			DevSessionId:   "session",
			State:          sandrunv1.RequestState_REQUEST_STATE_RUNNING,
			WorkspacePath:  workspace,
		}
		s := &Server{
			sessions:     []*devSessionRecord{{session: ds}},
			sessionExecs: make(map[string]*sessionExecs),
		}
		g := newGuest(s)
		defer g.cancel()

		admitted, resume := make(chan struct{}), make(chan struct{})
		release := sync.OnceFunc(func() { close(resume) })
		defer release()
		g.afterExecAdmitted = func() {
			close(admitted)
			<-resume
		}

		started := make(chan error, 1)
		go func() {
			_, err := g.start(ds, &sandrunv1.ExecDevSessionRequest{
				ExecId:           streamTestExecID,
				Command:          []string{"unused"},
				WorkingDirectory: "missing",
			}, streamTestExecID)
			started <- err
		}()
		select {
		case <-admitted:
		case err := <-started:
			t.Fatalf("start returned before the admission hook: %v", err)
		}
		p := g.execs[streamTestExecID]
		if p == nil {
			t.Fatalf("exec %s was not registered", streamTestExecID)
		}
		if p.final != nil {
			t.Fatalf("paused exec already has a terminal event: %v", p.final)
		}

		closed := make(chan *sandrunv1.DevSessionExecEvent, 1)
		go func() {
			g.close()
			p.mu.Lock()
			defer p.mu.Unlock()
			closed <- p.final
		}()
		<-g.ctx.Done()
		synctest.Wait()
		select {
		case <-closed:
			t.Fatal("guest close returned while exec startup was paused")
		default:
		}

		release()
		final := <-closed
		want := sandrunv1.ExecFailureReason_EXEC_FAILURE_REASON_WORKING_DIRECTORY_INVALID
		if final.GetFailed().GetReason() != want {
			t.Fatalf("terminal event when guest close returned = %v, want failure %v", final, want)
		}
		if err := <-started; err != nil {
			t.Fatalf("start returned an error: %v", err)
		}
	})
}

func TestCloseReapsRunningExec(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the fake guest runs POSIX sh commands")
	}
	s := New()
	t.Cleanup(s.Close)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	client, ds := createExecTestSession(t, ctx, s, t.TempDir())
	stream, err := client.ExecDevSession(ctx, listTestRequest(&sandrunv1.ExecDevSessionRequest{
		OrganizationId: ds.GetOrganizationId(), DevSessionId: ds.GetDevSessionId(),
		ExecId: streamTestExecID, Command: []string{"sh", "-c", "echo $$; exec sleep 30"},
	}))
	if err != nil {
		t.Fatal(err)
	}
	defer stream.Close()
	process := readRunningExecProcess(t, stream)

	s.Close()
	if err := process.Signal(syscall.Signal(0)); !errors.Is(err, os.ErrProcessDone) {
		t.Fatalf("signal after Close returned %v, want os.ErrProcessDone", err)
	}
}

func readRunningExecProcess(t *testing.T, stream *connect.ServerStreamForClient[sandrunv1.ExecDevSessionResponse]) *os.Process {
	t.Helper()
	var stdout strings.Builder
	for stream.Receive() {
		stdout.Write(stream.Msg().GetEvent().GetStdout().GetData())
		if strings.HasSuffix(stdout.String(), "\n") {
			break
		}
	}
	pid, err := strconv.Atoi(strings.TrimSpace(stdout.String()))
	if err != nil || pid <= 0 {
		t.Fatalf("expected a process ID, got %q (stream error: %v)", stdout.String(), stream.Err())
	}
	process, err := os.FindProcess(pid)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = process.Release() })
	if err := process.Signal(syscall.Signal(0)); err != nil {
		t.Fatalf("exec process %d was not running: %v", pid, err)
	}
	return process
}

func startLongRunningExec(t *testing.T, ctx context.Context, s *Server, client sandrunv1connect.DevSessionServiceClient, session *sandrunv1.DevSession) (*connect.ServerStreamForClient[sandrunv1.ExecDevSessionResponse], *os.Process) {
	t.Helper()
	stream, err := client.ExecDevSession(ctx, listTestRequest(&sandrunv1.ExecDevSessionRequest{
		OrganizationId: session.GetOrganizationId(), DevSessionId: session.GetDevSessionId(),
		ExecId: s.newID(), Command: []string{"sh", "-c", "echo $$; exec sleep 30"},
		Timeout: durationpb.New(time.Minute),
	}))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = stream.Close() })
	return stream, readRunningExecProcess(t, stream)
}

func TestDeleteOrganizationReapsRunningExecs(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("the test inspects POSIX process state")
	}
	s := New()
	t.Cleanup(s.Close)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	client, first := createExecTestSession(t, ctx, s, t.TempDir())
	orgID := first.GetOrganizationId()
	second, err := client.CreateDevSession(ctx, listTestRequest(&sandrunv1.CreateDevSessionRequest{
		OrganizationId: orgID, RunnerProfileId: first.GetRunnerProfileId(),
	}))
	if err != nil {
		t.Fatal(err)
	}
	_, control := createExecTestSession(t, ctx, s, t.TempDir())
	firstStream, firstProcess := startLongRunningExec(t, ctx, s, client, first)
	secondStream, secondProcess := startLongRunningExec(t, ctx, s, client, second.Msg.GetDevSession())
	_, controlProcess := startLongRunningExec(t, ctx, s, client, control)
	orgs := sandrunv1connect.NewOrganizationServiceClient(http.DefaultClient, s.URL)
	_, err = orgs.DeleteOrganization(ctx, listTestRequest(&sandrunv1.DeleteOrganizationRequest{OrganizationId: orgID}))
	if err != nil {
		t.Fatal(err)
	}
	for _, process := range []*os.Process{firstProcess, secondProcess} {
		if err := process.Signal(syscall.Signal(0)); !errors.Is(err, os.ErrProcessDone) {
			t.Errorf("signal to target process %d after deletion returned %v, want os.ErrProcessDone", process.Pid, err)
		}
	}
	if err := controlProcess.Signal(syscall.Signal(0)); err != nil {
		t.Errorf("control process stopped: %v", err)
	}
	if t.Failed() {
		t.FailNow()
	}
	for _, stream := range []*connect.ServerStreamForClient[sandrunv1.ExecDevSessionResponse]{firstStream, secondStream} {
		events := receiveExecEvents(t, stream, nil)
		if len(events) != 1 || events[0].GetExited() == nil || events[0].GetExited().GetTimedOut() {
			t.Fatalf("delete should deliver an exit without timeout, got %v", events)
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.sessionExecs[first.GetDevSessionId()]; ok {
		t.Error("first session's exec scope remains after deletion")
	}
	if _, ok := s.sessionExecs[second.Msg.GetDevSession().GetDevSessionId()]; ok {
		t.Error("second session's exec scope remains after deletion")
	}
	if _, ok := s.sessionExecs[control.GetDevSessionId()]; !ok {
		t.Error("control session's exec scope was removed")
	}
}

func TestDeleteOrganizationRemovesSessionsAndRejectsExec(t *testing.T) {
	t.Parallel()
	s := New()
	t.Cleanup(s.Close)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	entered, resume := make(chan struct{}), make(chan struct{})
	var hookCalls atomic.Int32
	s.BeforeExec = func(*sandrunv1.ExecDevSessionRequest) {
		if hookCalls.Add(1) == 1 {
			close(entered)
		}
		select {
		case <-resume:
		case <-ctx.Done():
		}
	}
	s.PromoteAfterGets = 2
	client, running := createExecTestSession(t, ctx, s, t.TempDir())
	orgID := running.GetOrganizationId()
	s.NewSessionState = sandrunv1.RequestState_REQUEST_STATE_QUEUED
	queued, err := client.CreateDevSession(ctx, listTestRequest(&sandrunv1.CreateDevSessionRequest{
		OrganizationId: orgID, RunnerProfileId: running.GetRunnerProfileId(),
	}))
	if err != nil {
		t.Fatal(err)
	}
	queuedID := queued.Msg.GetDevSession().GetDevSessionId()
	get := func(id string) (*connect.Response[sandrunv1.GetDevSessionResponse], error) {
		return client.GetDevSession(ctx, listTestRequest(&sandrunv1.GetDevSessionRequest{
			OrganizationId: orgID, DevSessionId: id,
		}))
	}
	poll, err := get(queuedID)
	if err != nil || poll.Msg.GetDevSession().GetState() != sandrunv1.RequestState_REQUEST_STATE_QUEUED {
		t.Fatalf("first poll = %v, %v, want queued", poll, err)
	}
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	run := func() error {
		stream, err := client.ExecDevSession(ctx, listTestRequest(&sandrunv1.ExecDevSessionRequest{
			OrganizationId: orgID, DevSessionId: running.GetDevSessionId(),
			ExecId: s.newID(), Command: []string{executable, "-test.run=^$"},
		}))
		if err != nil {
			return err
		}
		defer stream.Close()
		for stream.Receive() {
		}
		return stream.Err()
	}
	result := make(chan error, 1)
	go func() { result <- run() }()
	select {
	case <-entered:
	case <-ctx.Done():
		t.Fatal("exec did not reach BeforeExec")
	}
	orgs := sandrunv1connect.NewOrganizationServiceClient(http.DefaultClient, s.URL)
	remove := func() error {
		_, err := orgs.DeleteOrganization(ctx, listTestRequest(&sandrunv1.DeleteOrganizationRequest{OrganizationId: orgID}))
		return err
	}
	if err := remove(); err != nil {
		t.Fatal(err)
	}
	close(resume)
	if err := <-result; connect.CodeOf(err) != connect.CodeNotFound {
		t.Errorf("exec resumed after deletion returned %v, want not_found", err)
	}
	if err := run(); connect.CodeOf(err) != connect.CodeNotFound {
		t.Errorf("new exec after deletion returned %v, want not_found", err)
	}
	if hookCalls.Load() != 1 || len(s.ExecRequests()) != 0 {
		t.Errorf("exec hook calls = %d, admitted requests = %d, want 1 and 0", hookCalls.Load(), len(s.ExecRequests()))
	}
	for _, id := range []string{running.GetDevSessionId(), queuedID} {
		if _, err := get(id); connect.CodeOf(err) != connect.CodeNotFound {
			t.Errorf("get %s after deletion returned %v, want not_found", id, err)
		}
	}
	if err := remove(); connect.CodeOf(err) != connect.CodeNotFound {
		t.Errorf("deleting the missing organization returned %v, want not_found", err)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.sessionGets[queuedID]; ok {
		t.Error("queued session's poll counter remains after deletion")
	}
}

func TestDeleteOrganizationWaitsDuringDevSessionDeletion(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		ds := &sandrunv1.DevSession{
			OrganizationId: "018f0000-0000-7000-8000-0000000000d0", DevSessionId: "018f0000-0000-7000-8000-0000000000d1", State: sandrunv1.RequestState_REQUEST_STATE_RUNNING,
		}
		s := &Server{
			orgs:         []*sandrunv1.Organization{{OrganizationId: ds.GetOrganizationId()}},
			sessions:     []*devSessionRecord{{session: ds}},
			sessionExecs: make(map[string]*sessionExecs),
		}
		s.guest = newGuest(s)
		defer s.guest.cancel()
		_, execs, err := s.guest.admitExec(ds, &sandrunv1.ExecDevSessionRequest{ExecId: streamTestExecID}, streamTestExecID)
		if err != nil {
			t.Fatal(err)
		}
		finish := sync.OnceFunc(func() {
			execs.wg.Done()
			s.guest.wg.Done()
		})
		defer finish()

		sessionDeleted := make(chan error, 1)
		go func() {
			_, err := (&devSessionService{s: s}).DeleteDevSession(t.Context(), connect.NewRequest(&sandrunv1.DeleteDevSessionRequest{
				OrganizationId: ds.GetOrganizationId(), DevSessionId: ds.GetDevSessionId(),
			}))
			sessionDeleted <- err
		}()
		synctest.Wait()
		if execs.ctx.Err() != context.Canceled {
			t.Fatal("session deletion did not cancel its admitted exec")
		}
		orgDeleted := make(chan error, 1)
		go func() {
			_, err := (&orgService{s: s}).DeleteOrganization(t.Context(), connect.NewRequest(&sandrunv1.DeleteOrganizationRequest{
				OrganizationId: ds.GetOrganizationId(),
			}))
			orgDeleted <- err
		}()
		synctest.Wait()
		select {
		case err := <-orgDeleted:
			t.Fatalf("organization deletion returned before exec completed: %v", err)
		default:
		}
		if sessions := s.Sessions(); len(sessions) != 0 {
			t.Fatalf("sessions visible while organization deletion waits: %v", sessions)
		}

		finish()
		if err := <-sessionDeleted; err != nil {
			t.Error(err)
		}
		if err := <-orgDeleted; err != nil {
			t.Error(err)
		}
		if len(s.sessionExecs) != 0 {
			t.Error("completed exec scope remains after both deletions")
		}
	})
}

func TestDeleteDevSessionReapsRunningExecs(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the test inspects POSIX process state")
	}
	s := New()
	t.Cleanup(s.Close)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	client, ds := createExecTestSession(t, ctx, s, t.TempDir())
	other, err := client.CreateDevSession(ctx, listTestRequest(&sandrunv1.CreateDevSessionRequest{
		OrganizationId: ds.GetOrganizationId(), RunnerProfileId: ds.GetRunnerProfileId(),
	}))
	if err != nil {
		t.Fatal(err)
	}
	first, firstProcess := startLongRunningExec(t, ctx, s, client, ds)
	second, secondProcess := startLongRunningExec(t, ctx, s, client, ds)
	_, otherProcess := startLongRunningExec(t, ctx, s, client, other.Msg.GetDevSession())
	type deletion struct {
		session *sandrunv1.DevSession
		alive   [2]error
		err     error
	}
	deleted := make(chan deletion, 2)
	for range cap(deleted) {
		go func() {
			res, err := client.DeleteDevSession(ctx, listTestRequest(&sandrunv1.DeleteDevSessionRequest{
				OrganizationId: ds.GetOrganizationId(), DevSessionId: ds.GetDevSessionId(),
			}))
			check := deletion{err: err}
			if err == nil {
				check.session = res.Msg.GetDevSession()
				check.alive = [2]error{firstProcess.Signal(syscall.Signal(0)), secondProcess.Signal(syscall.Signal(0))}
			}
			deleted <- check
		}()
	}
	var previous *sandrunv1.DevSession
	for range cap(deleted) {
		check := <-deleted
		if check.err != nil {
			t.Error(check.err)
			continue
		}
		if check.session.GetState() != sandrunv1.RequestState_REQUEST_STATE_ENDED ||
			check.session.GetEndReason() != sandrunv1.RequestEndReason_REQUEST_END_REASON_SESSION_DELETED ||
			check.session.GetEndedAt() == nil {
			t.Errorf("unexpected deleted session: %v", check.session)
		}
		for _, err := range check.alive {
			if !errors.Is(err, os.ErrProcessDone) {
				t.Errorf("signal after delete returned %v, want os.ErrProcessDone", err)
			}
		}
		if previous != nil && !proto.Equal(check.session, previous) {
			t.Errorf("repeated delete returned %v, want %v", check.session, previous)
		}
		previous = check.session
	}
	if err := otherProcess.Signal(syscall.Signal(0)); err != nil {
		t.Errorf("exec in the other session stopped: %v", err)
	}
	for _, stream := range []*connect.ServerStreamForClient[sandrunv1.ExecDevSessionResponse]{first, second} {
		events := receiveExecEvents(t, stream, nil)
		if len(events) != 1 || events[0].GetExited() == nil || events[0].GetExited().GetTimedOut() {
			t.Fatalf("delete should deliver an exit without timeout, got %v", events)
		}
	}

	stream, err := client.ExecDevSession(ctx, listTestRequest(&sandrunv1.ExecDevSessionRequest{
		OrganizationId: ds.GetOrganizationId(), DevSessionId: other.Msg.GetDevSession().GetDevSessionId(),
		ExecId: s.newID(), Command: []string{"sleep", "30"}, Timeout: durationpb.New(500 * time.Millisecond),
	}))
	events := receiveExecEvents(t, stream, err)
	if len(events) != 2 || !events[1].GetExited().GetTimedOut() {
		t.Fatalf("request timeout should deliver a timed-out exit, got %v", events)
	}
}

func TestDeleteDevSessionRejectsExecPausedBeforeAdmission(t *testing.T) {
	s := New()
	t.Cleanup(s.Close)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	entered, resume := make(chan struct{}), make(chan struct{})
	s.BeforeExec = func(*sandrunv1.ExecDevSessionRequest) {
		close(entered)
		select {
		case <-resume:
		case <-ctx.Done():
		}
	}
	client, ds := createExecTestSession(t, ctx, s, t.TempDir())
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	result := make(chan error, 1)
	go func() {
		stream, err := client.ExecDevSession(ctx, listTestRequest(&sandrunv1.ExecDevSessionRequest{
			OrganizationId: ds.GetOrganizationId(), DevSessionId: ds.GetDevSessionId(),
			ExecId: s.newID(), Command: []string{executable, "-test.run=^$"},
		}))
		if err == nil {
			defer stream.Close()
			for stream.Receive() {
			}
			err = stream.Err()
		}
		result <- err
	}()
	select {
	case <-entered:
	case <-ctx.Done():
		t.Fatal("exec did not reach BeforeExec")
	}
	_, err = client.DeleteDevSession(ctx, listTestRequest(&sandrunv1.DeleteDevSessionRequest{
		OrganizationId: ds.GetOrganizationId(), DevSessionId: ds.GetDevSessionId(),
	}))
	if err != nil {
		t.Fatal(err)
	}
	close(resume)
	if err := <-result; connect.CodeOf(err) != connect.CodeFailedPrecondition {
		t.Errorf("exec after deletion returned %v, want failed_precondition", err)
	}
	if admitted := s.ExecRequests(); len(admitted) != 0 {
		t.Errorf("deleted session admitted exec requests: %v", admitted)
	}
}

func TestDeleteQueuedDevSessionIsIdempotent(t *testing.T) {
	s := New()
	t.Cleanup(s.Close)
	s.NewSessionState = sandrunv1.RequestState_REQUEST_STATE_QUEUED
	client, ds := createExecTestSession(t, t.Context(), s, t.TempDir())
	remove := func() *sandrunv1.DevSession {
		t.Helper()
		res, err := client.DeleteDevSession(t.Context(), listTestRequest(&sandrunv1.DeleteDevSessionRequest{
			OrganizationId: ds.GetOrganizationId(), DevSessionId: ds.GetDevSessionId(),
		}))
		if err != nil {
			t.Fatal(err)
		}
		return res.Msg.GetDevSession()
	}
	deleted := remove()
	if deleted.GetState() != sandrunv1.RequestState_REQUEST_STATE_CANCELED ||
		deleted.GetEndReason() != sandrunv1.RequestEndReason_REQUEST_END_REASON_CANCELED_BY_USER ||
		deleted.GetEndedAt() == nil {
		t.Fatalf("unexpected deleted queued session: %v", deleted)
	}
	if again := remove(); !proto.Equal(again, deleted) {
		t.Errorf("repeated delete returned %v, want %v", again, deleted)
	}
}

func TestExecRejectedAfterClose(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the fake guest runs POSIX sh commands")
	}
	s := New()
	workspace := t.TempDir()
	s.Close()
	ds := &sandrunv1.DevSession{WorkspacePath: workspace}
	p, err := s.guest.start(ds, &sandrunv1.ExecDevSessionRequest{
		ExecId: streamTestExecID, Command: []string{"sh", "-c", "touch started"},
	}, streamTestExecID)
	if p != nil || connect.CodeOf(err) != connect.CodeFailedPrecondition || len(s.ExecRequests()) != 0 {
		t.Fatalf("start after Close returned (%v, %v), with %d admitted execs", p, err, len(s.ExecRequests()))
	}
	if _, err := os.Stat(filepath.Join(workspace, "started")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("stat process marker after Close returned %v, want os.ErrNotExist", err)
	}
}

func TestRelativeGuestPathsUseNativeResolution(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("POSIX path resolution")
	}
	workspace := t.TempDir()
	front, other := filepath.Join(workspace, "front"), filepath.Join(workspace, "other")
	for _, dir := range []string{front, filepath.Join(other, "nested")} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink("../other/nested", filepath.Join(front, "link")); err != nil {
		t.Fatal(err)
	}
	frontFile, otherFile := filepath.Join(front, "file"), filepath.Join(other, "file")
	writeFixtureFile(t, frontFile, "front")
	writeFixtureFile(t, otherFile, "other")

	s := New()
	t.Cleanup(s.Close)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	client, ds := createExecTestSession(t, ctx, s, workspace)
	org, session := ds.GetOrganizationId(), ds.GetDevSessionId()
	const relativeDir = "front/link/.."
	const relativeFile = relativeDir + "/file"

	t.Run("read", func(t *testing.T) {
		readID := s.newID()
		for _, tc := range []struct{ id, path, want string }{
			{readID, relativeFile, "other"},
			{s.newID(), "front/file", "front"},
			{s.newID(), otherFile, "other"},
		} {
			stream, err := client.ReadDevSessionFile(ctx, listTestRequest(&sandrunv1.ReadDevSessionFileRequest{
				OrganizationId: org, DevSessionId: session, ReadId: tc.id, Path: tc.path,
			}))
			if err != nil {
				t.Fatal(err)
			}
			defer stream.Close()
			var data strings.Builder
			for stream.Receive() {
				data.Write(stream.Msg().GetChunk().GetData())
			}
			if err := stream.Err(); err != nil {
				t.Fatal(err)
			}
			if data.String() != tc.want {
				t.Errorf("read %q = %q, want %q", tc.path, data.String(), tc.want)
			}
		}
		stream, err := client.ReadDevSessionFile(ctx, listTestRequest(&sandrunv1.ReadDevSessionFileRequest{
			OrganizationId: org, DevSessionId: session, ReadId: readID, Path: otherFile,
		}))
		if err == nil {
			defer stream.Close()
			if stream.Receive() {
				t.Fatalf("read with a different path spelling returned an event: %v", stream.Msg())
			}
			err = stream.Err()
		}
		if connect.CodeOf(err) != connect.CodeFailedPrecondition {
			t.Fatalf("read with a different path spelling returned %v, want failed_precondition", err)
		}
	})

	t.Run("write", func(t *testing.T) {
		writeID := s.newID()
		for _, tc := range []struct{ id, path, data, front, other string }{
			{writeID, relativeFile, "updated other", "front", "updated other"},
			{s.newID(), "front/file", "updated front", "updated front", "updated other"},
			{s.newID(), otherFile, "absolute write", "updated front", "absolute write"},
		} {
			res, err := client.WriteDevSessionFile(ctx, listTestRequest(&sandrunv1.WriteDevSessionFileRequest{
				OrganizationId: org, DevSessionId: session, WriteId: tc.id, Path: tc.path,
				Data: []byte(tc.data), Final: true, Mode: 0o600,
			}))
			if err != nil || !res.Msg.GetFinished() {
				t.Fatalf("write %q returned %v, %v", tc.path, res, err)
			}
			requireFixtureFile(t, frontFile, tc.front, 0o600)
			requireFixtureFile(t, otherFile, tc.other, 0o600)
		}
		_, err := client.WriteDevSessionFile(ctx, listTestRequest(&sandrunv1.WriteDevSessionFileRequest{
			OrganizationId: org, DevSessionId: session, WriteId: writeID, Path: otherFile,
			Data: []byte("updated other"), Final: true, Mode: 0o600,
		}))
		if connect.CodeOf(err) != connect.CodeInvalidArgument {
			t.Fatalf("write with a different path spelling returned %v, want invalid_argument", err)
		}
		requireFixtureFile(t, otherFile, "absolute write", 0o600)
	})

	t.Run("exec", func(t *testing.T) {
		for _, tc := range []struct{ dir, want string }{
			{relativeDir, other},
			{"front", front},
			{other, other},
			{"", workspace},
		} {
			stream, err := client.ExecDevSession(ctx, listTestRequest(&sandrunv1.ExecDevSessionRequest{
				OrganizationId: org, DevSessionId: session, ExecId: s.newID(),
				Command: []string{"sh", "-c", "pwd -P"}, WorkingDirectory: tc.dir,
			}))
			events := receiveExecEvents(t, stream, err)
			if len(events) == 0 || !hasExplicitZeroExitCode(events[len(events)-1]) {
				t.Fatalf("exec in %q returned %v, want a zero exit code", tc.dir, events)
			}
			var stdout strings.Builder
			for _, event := range events {
				stdout.Write(event.GetStdout().GetData())
			}
			want, err := filepath.EvalSymlinks(tc.want)
			if err != nil {
				t.Fatal(err)
			}
			if got := strings.TrimSuffix(stdout.String(), "\n"); got != want {
				t.Errorf("exec in %q reported %q, want %q", tc.dir, got, want)
			}
		}
	})
}

func TestCloseAfterExecStartFailure(t *testing.T) {
	workspace := t.TempDir()
	s := New()
	t.Cleanup(s.srv.Close)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	client, ds := createExecTestSession(t, ctx, s, workspace)
	for _, tc := range []struct {
		dir    string
		reason sandrunv1.ExecFailureReason
	}{
		{dir: "missing", reason: sandrunv1.ExecFailureReason_EXEC_FAILURE_REASON_WORKING_DIRECTORY_INVALID},
		{reason: sandrunv1.ExecFailureReason_EXEC_FAILURE_REASON_PROGRAM_NOT_FOUND},
	} {
		execID := s.newID()
		stream, err := client.ExecDevSession(ctx, listTestRequest(&sandrunv1.ExecDevSessionRequest{
			OrganizationId: ds.GetOrganizationId(), DevSessionId: ds.GetDevSessionId(), ExecId: execID,
			Command: []string{filepath.Join(workspace, "missing-program")}, WorkingDirectory: tc.dir,
		}))
		events := receiveExecEvents(t, stream, err)
		if len(events) != 2 || events[0].GetStarted().GetExecId() != execID || events[1].GetFailed().GetReason() != tc.reason {
			t.Fatalf("exec in %q returned %v, want Started (%s) and Failed (%s)", tc.dir, events, execID, tc.reason)
		}
	}
	closed := make(chan struct{})
	go func() {
		s.Close()
		close(closed)
	}()
	select {
	case <-closed:
	case <-ctx.Done():
		t.Fatal("Close did not return after exec start failures")
	}
}

func TestExecRequestPath(t *testing.T) {
	const tool = "sandruntest-path-tool"
	t.Chdir(t.TempDir())
	requestDir, inheritedDir := t.TempDir(), t.TempDir()
	binary, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	image, err := os.ReadFile(binary)
	if err != nil {
		t.Fatal(err)
	}
	install := func(dir, name string) string {
		t.Helper()
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, image, 0o755); err != nil {
			t.Fatal(err)
		}
		return path
	}
	pathKey, suffix := "PATH", ""
	if runtime.GOOS == "windows" {
		pathKey, suffix = "Path", ".exe"
		t.Setenv("PATHEXT", ".EXE")
	}
	requestTool := install(requestDir, tool+suffix)
	requestOnlyTool := install(requestDir, tool+"-request-only"+suffix)
	inheritedTool := install(inheritedDir, tool+suffix)
	t.Setenv("PATH", inheritedDir)

	s := New()
	t.Cleanup(s.Close)
	client, ds := createExecTestSession(t, t.Context(), s, t.TempDir())
	execEvents := func(t *testing.T, name string, env map[string]string) []*sandrunv1.DevSessionExecEvent {
		t.Helper()
		stream, err := client.ExecDevSession(t.Context(), listTestRequest(&sandrunv1.ExecDevSessionRequest{
			OrganizationId: ds.GetOrganizationId(), DevSessionId: ds.GetDevSessionId(), ExecId: s.newID(),
			Command: []string{name, "-test.run=^TestExecRequestPathProcess$"},
			Env:     env,
		}))
		return receiveExecEvents(t, stream, err)
	}
	run := func(t *testing.T, name string, env map[string]string, wantPath string) (childPath, childPathExt string) {
		t.Helper()
		events := execEvents(t, name, env)
		if len(events) == 0 {
			t.Fatal("exec returned no events")
		}
		final := events[len(events)-1]
		if wantPath == "" {
			want := sandrunv1.ExecFailureReason_EXEC_FAILURE_REASON_PROGRAM_NOT_FOUND
			if final.GetFailed().GetReason() != want {
				t.Fatalf("got %v, want %v", final, want)
			}
			return "", ""
		}
		if !hasExplicitZeroExitCode(final) {
			t.Fatalf("got %v, want Exited with explicit exit code 0", final)
		}
		var stdout strings.Builder
		for _, event := range events {
			stdout.Write(event.GetStdout().GetData())
		}
		fields := strings.SplitN(stdout.String(), "\n", 4)
		if len(fields) != 4 {
			t.Fatalf("got incomplete child output %q", stdout.String())
		}
		gotPath, argv0 := fields[0], fields[1]
		if argv0 != name {
			t.Errorf("got argv[0] %q, want %q", argv0, name)
		}
		gotFile, err := os.Stat(gotPath)
		if err != nil {
			t.Fatal(err)
		}
		wantFile, err := os.Stat(wantPath)
		if err != nil {
			t.Fatal(err)
		}
		if !os.SameFile(gotFile, wantFile) {
			t.Errorf("ran %q, want %q", gotPath, wantPath)
		}
		return fields[2], fields[3]
	}

	t.Run("request-only executable", func(t *testing.T) {
		run(t, tool+"-request-only", map[string]string{pathKey: requestDir}, requestOnlyTool)
	})
	t.Run("request takes precedence", func(t *testing.T) {
		run(t, tool, map[string]string{pathKey: requestDir}, requestTool)
	})
	t.Run("PATH omitted", func(t *testing.T) {
		run(t, tool, nil, inheritedTool)
	})
	t.Run("PATH empty", func(t *testing.T) {
		run(t, tool, map[string]string{pathKey: ""}, "")
	})
	t.Run("explicit path", func(t *testing.T) {
		run(t, inheritedTool, map[string]string{pathKey: requestDir}, inheritedTool)
	})
	if runtime.GOOS == "windows" {
		t.Run("request PATH aliases", func(t *testing.T) {
			otherDir := t.TempDir()
			otherTool := install(otherDir, tool+suffix)
			childPath, _ := run(t, tool, map[string]string{
				"PATH": requestDir, "Path": otherDir, "PATHEXT": ".EXE",
			}, otherTool)
			if childPath != otherDir {
				t.Errorf("child PATH = %q, want %q", childPath, otherDir)
			}
		})
		t.Run("winning PATH alias is empty", func(t *testing.T) {
			run(t, tool, map[string]string{"PATH": requestDir, "Path": "", "PATHEXT": ".EXE"}, "")
		})
		comTool := install(requestDir, tool+".com")
		t.Run("request PATHEXT order", func(t *testing.T) {
			run(t, tool, map[string]string{pathKey: requestDir, "PathExt": ".COM;.EXE"}, comTool)
		})
		t.Run("request PATHEXT only", func(t *testing.T) {
			// Neither request PATH nor PATH alias is set, so the inherited
			// process PATH must be searched with the request PATHEXT.
			inheritedCom := install(inheritedDir, tool+".com")
			run(t, tool, map[string]string{"PathExt": ".COM;.EXE"}, inheritedCom)
			run(t, tool, map[string]string{"PathExt": ".EXE;.COM"}, inheritedTool)
		})
		t.Run("request PATHEXT without extensions", func(t *testing.T) {
			// The process PATHEXT is .EXE, so a second lookup by os/exec
			// would reject the selected file or replace it with a sibling.
			const name = tool + "-extensionless"
			dir := t.TempDir()
			extensionless := install(dir, name)
			env := map[string]string{pathKey: dir, "PATHEXT": ";"}
			t.Run("without sibling", func(t *testing.T) {
				run(t, name, env, extensionless)
			})
			sibling := install(dir, name+suffix)
			t.Run("with sibling", func(t *testing.T) {
				run(t, name, env, extensionless)
			})
			t.Run("request PATHEXT selects the sibling", func(t *testing.T) {
				run(t, name, map[string]string{pathKey: dir, "PATHEXT": ".EXE"}, sibling)
			})
		})
		t.Run("request PATHEXT aliases", func(t *testing.T) {
			const wantPathExt = ".COM;.EXE"
			_, childPathExt := run(t, tool, map[string]string{
				"PATH": requestDir, "PATHEXT": ".EXE;.COM", "PathExt": wantPathExt,
			}, comTool)
			if childPathExt != wantPathExt {
				t.Errorf("child PATHEXT = %q, want %q", childPathExt, wantPathExt)
			}
		})
		// failsWithErrDot asserts that the fake rejects the lookup as exec.ErrDot,
		// which it reports as an OTHER failure without child output.
		failsWithErrDot := func(t *testing.T, env map[string]string) {
			t.Helper()
			events := execEvents(t, tool, env)
			want := sandrunv1.ExecFailureReason_EXEC_FAILURE_REASON_OTHER
			if len(events) != 2 || events[0].GetStarted() == nil || events[1].GetFailed().GetReason() != want {
				t.Fatalf("got %v, want Started and Failed (%s) without child output", events, want)
			}
		}
		// unsetNoCurrentDir makes the opt-out absent from the inherited
		// environment whatever the host sets; t.Setenv restores it afterwards.
		unsetNoCurrentDir := func(t *testing.T) {
			t.Helper()
			t.Setenv(noCurrentDirectoryEnvKey, "")
			if err := os.Unsetenv(noCurrentDirectoryEnvKey); err != nil {
				t.Fatal(err)
			}
		}
		t.Run("implicit current directory", func(t *testing.T) {
			unsetNoCurrentDir(t)
			t.Chdir(requestDir)
			t.Run("same absolute executable", func(t *testing.T) {
				run(t, tool, map[string]string{"Path": requestDir, "PATHEXT": ".EXE"}, requestTool)
			})
			t.Run("same relative then absolute executable", func(t *testing.T) {
				run(t, tool, map[string]string{"Path": ".;" + requestDir, "PATHEXT": ".EXE"}, requestTool)
			})
			for _, tc := range []struct {
				name string
				path string
			}{
				{name: "empty PATH"},
				{name: "relative only", path: "."},
				{name: "different file first", path: inheritedDir + ";" + requestDir},
			} {
				t.Run(tc.name, func(t *testing.T) {
					const pathExt = ".EXE"
					if path, err := lookupRequestProgram(tool, tc.path, pathExt, false); !errors.Is(err, exec.ErrDot) {
						t.Fatalf("lookup returned (%q, %v), want exec.ErrDot", path, err)
					}
					failsWithErrDot(t, map[string]string{"Path": tc.path, "PATHEXT": pathExt})
				})
			}
		})
		t.Run("current directory opt-out", func(t *testing.T) {
			// The process directory holds a different file than the request
			// PATH, so only the opt-out decides which one a bare name selects.
			processDir := t.TempDir()
			install(processDir, tool+suffix)
			t.Chdir(processDir)
			const pathExt = ".EXE"
			t.Run("absent setting keeps ErrDot", func(t *testing.T) {
				unsetNoCurrentDir(t)
				if path, err := lookupRequestProgram(tool, requestDir, pathExt, false); !errors.Is(err, exec.ErrDot) {
					t.Fatalf("lookup returned (%q, %v), want exec.ErrDot", path, err)
				}
				failsWithErrDot(t, map[string]string{"Path": requestDir, "PATHEXT": pathExt})
			})
			t.Run("lookup skips the process directory", func(t *testing.T) {
				path, err := lookupRequestProgram(tool, requestDir, pathExt, true)
				if err != nil || path != filepath.Join(requestDir, tool+suffix) {
					t.Fatalf("lookup returned (%q, %v), want the request PATH match", path, err)
				}
			})
			t.Run("empty entry is skipped", func(t *testing.T) {
				t.Setenv(noCurrentDirectoryEnvKey, "")
				run(t, tool, map[string]string{"Path": ";" + requestDir, "PATHEXT": pathExt}, requestTool)
			})
			t.Run("only empty entries find nothing", func(t *testing.T) {
				t.Setenv(noCurrentDirectoryEnvKey, "")
				run(t, tool, map[string]string{"Path": ";", "PATHEXT": pathExt}, "")
			})
			t.Run("empty entry without the setting keeps ErrDot", func(t *testing.T) {
				unsetNoCurrentDir(t)
				failsWithErrDot(t, map[string]string{"Path": ";" + requestDir, "PATHEXT": pathExt})
			})
			t.Run("request setting with a value", func(t *testing.T) {
				unsetNoCurrentDir(t)
				run(t, tool, map[string]string{"Path": requestDir, "PATHEXT": pathExt, "NoDefaultCurrentDirectoryInExePath": "1"}, requestTool)
			})
			t.Run("request setting with an empty value", func(t *testing.T) {
				unsetNoCurrentDir(t)
				run(t, tool, map[string]string{"Path": requestDir, "PATHEXT": pathExt, "NoDefaultCurrentDirectoryInExePath": ""}, requestTool)
			})
			t.Run("request setting name is case-insensitive", func(t *testing.T) {
				unsetNoCurrentDir(t)
				run(t, tool, map[string]string{"Path": requestDir, "PATHEXT": pathExt, "nodefaultcurrentdirectoryinexepath": ""}, requestTool)
			})
			t.Run("inherited setting", func(t *testing.T) {
				t.Setenv(noCurrentDirectoryEnvKey, "")
				run(t, tool, map[string]string{"Path": requestDir, "PATHEXT": pathExt}, requestTool)
			})
			t.Run("inherited setting with PATHEXT only", func(t *testing.T) {
				// The inherited process PATH is searched with the request PATHEXT.
				t.Setenv(noCurrentDirectoryEnvKey, "")
				run(t, tool, map[string]string{"PathExt": pathExt}, inheritedTool)
			})
			t.Run("PATHEXT only without the setting keeps ErrDot", func(t *testing.T) {
				unsetNoCurrentDir(t)
				failsWithErrDot(t, map[string]string{"PathExt": pathExt})
			})
			t.Run("explicit relative entry keeps relative match", func(t *testing.T) {
				// The setting only disables the implicit probe. An explicit
				// "." entry still selects the process directory file, which
				// differs from the later absolute match.
				t.Setenv(noCurrentDirectoryEnvKey, "")
				failsWithErrDot(t, map[string]string{"Path": ".;" + requestDir, "PATHEXT": pathExt})
			})
		})
	} else {
		t.Run("PATH is case-sensitive", func(t *testing.T) {
			run(t, tool, map[string]string{"PATH": requestDir, "Path": inheritedDir}, requestTool)
			run(t, tool, map[string]string{"Path": requestDir}, inheritedTool)
		})
	}
}

func TestNoCurrentDirectoryLookup(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		env  []string
		want bool
	}{
		{name: "empty environment"},
		{name: "other variables", env: []string{"PATH=x", "=C:=C:\\", "NoDefaultCurrentDirectoryInExePathX=1"}},
		{name: "exact name", env: []string{"PATH=x", "NoDefaultCurrentDirectoryInExePath=1"}, want: true},
		{name: "empty value", env: []string{"NoDefaultCurrentDirectoryInExePath="}, want: true},
		{name: "folded name", env: []string{"nodefaultcurrentdirectoryinexepath=1"}, want: true},
		{name: "name without value separator", env: []string{"NoDefaultCurrentDirectoryInExePath"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := noCurrentDirectoryLookup(tc.env); got != tc.want {
				t.Errorf("noCurrentDirectoryLookup(%q) = %t, want %t", tc.env, got, tc.want)
			}
		})
	}
}

func TestExecRequestPathProcess(t *testing.T) {
	if !strings.HasPrefix(filepath.Base(os.Args[0]), "sandruntest-path-tool") {
		return
	}
	path, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	fmt.Printf("%s\n%s\n%s\n%s", path, os.Args[0], os.Getenv("PATH"), os.Getenv("PATHEXT"))
	os.Exit(0)
}

func TestExecDevSessionValidation(t *testing.T) {
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	validCommand := []string{executable, "-test.run=^$"}
	const invalidTimeout = "invalid timeout: must be greater than zero"
	for _, tc := range []struct {
		name      string
		command   []string
		timeout   *durationpb.Duration
		wantError string
	}{
		{name: "empty program", command: []string{""}, wantError: "invalid command: the program is required"},
		{name: "empty command", wantError: "exec_id and command are required"},
		{name: "empty trailing argument", command: []string{executable, "-test.run=^$", ""}},
		{name: "zero timeout", command: validCommand, timeout: &durationpb.Duration{}, wantError: invalidTimeout},
		{name: "negative timeout", command: validCommand, timeout: durationpb.New(-time.Second), wantError: invalidTimeout},
		{name: "malformed timeout", command: validCommand, timeout: &durationpb.Duration{Seconds: 1, Nanos: -1}, wantError: invalidTimeout},
		{name: "positive timeout", command: validCommand, timeout: durationpb.New(5 * time.Second)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := New()
			t.Cleanup(s.Close)
			var hookCalls atomic.Int32
			s.BeforeExec = func(*sandrunv1.ExecDevSessionRequest) { hookCalls.Add(1) }
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			client, ds := createExecTestSession(t, ctx, s, t.TempDir())
			req := &sandrunv1.ExecDevSessionRequest{
				OrganizationId: ds.GetOrganizationId(),
				DevSessionId:   ds.GetDevSessionId(),
				ExecId:         s.newID(),
				Command:        tc.command,
				Timeout:        tc.timeout,
			}
			if tc.wantError != "" {
				stream, err := client.ExecDevSession(ctx, listTestRequest(req))
				requireExecStreamError(t, stream, err, connect.CodeInvalidArgument, tc.wantError)
				if hooks, history := hookCalls.Load(), len(s.ExecRequests()); hooks != 0 || history != 0 {
					t.Fatalf("rejected exec left %d hook calls and %d history entries, want zero", hooks, history)
				}

				attach, err := client.AttachDevSessionExec(ctx, listTestRequest(&sandrunv1.AttachDevSessionExecRequest{
					OrganizationId: req.GetOrganizationId(),
					DevSessionId:   req.GetDevSessionId(),
					ExecId:         req.GetExecId(),
				}))
				if err == nil {
					defer attach.Close()
					if attach.Receive() {
						t.Fatalf("attach to rejected exec sent an event: %v", attach.Msg().GetEvent())
					}
					err = attach.Err()
				}
				if connect.CodeOf(err) != connect.CodeNotFound {
					t.Fatalf("attach to rejected exec returned %v, want not_found", err)
				}
				req.Command = validCommand
				req.Timeout = nil
			}

			stream, err := client.ExecDevSession(ctx, listTestRequest(req))
			events := receiveExecEvents(t, stream, err)
			if len(events) == 0 {
				t.Fatal("accepted exec sent no events")
			}
			final := events[len(events)-1]
			if !hasExplicitZeroExitCode(final) || final.GetExited().GetTimedOut() {
				t.Fatalf("accepted exec ended with %v, want exit code 0 without timeout", final)
			}
			if hooks, history := hookCalls.Load(), s.ExecRequests(); hooks != 1 || len(history) != 1 || !proto.Equal(history[0], req) {
				t.Errorf("accepted exec left %d hook calls and history %v, want one call and the accepted request", hooks, history)
			}
		})
	}
}

func TestDevSessionExecInvalidIDs(t *testing.T) {
	s := New()
	t.Cleanup(s.Close)
	var hookCalls atomic.Int32
	s.BeforeExec = func(*sandrunv1.ExecDevSessionRequest) { hookCalls.Add(1) }
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	client, ds := createExecTestSession(t, ctx, s, t.TempDir())
	const invalidExecID = "invalid exec_id: must be a UUID v7"
	for _, tc := range []struct {
		name string
		id   string
	}{
		{name: "empty"},
		{name: "malformed", id: "invalid-id"},
		{name: "wrong version", id: "018f0000-0000-4000-8000-00000000000a"},
		{name: "wrong variant", id: "018f0000-0000-7000-0000-00000000000a"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			exec, err := client.ExecDevSession(ctx, listTestRequest(&sandrunv1.ExecDevSessionRequest{
				OrganizationId: ds.GetOrganizationId(), DevSessionId: ds.GetDevSessionId(),
				ExecId: tc.id, Command: []string{"unused"},
			}))
			requireExecStreamError(t, exec, err, connect.CodeInvalidArgument, invalidExecID)

			attach, err := client.AttachDevSessionExec(ctx, listTestRequest(&sandrunv1.AttachDevSessionExecRequest{
				OrganizationId: ds.GetOrganizationId(), DevSessionId: ds.GetDevSessionId(), ExecId: tc.id,
			}))
			requireExecStreamError(t, attach, err, connect.CodeInvalidArgument, invalidExecID)
		})
	}
	if hooks, history := hookCalls.Load(), len(s.ExecRequests()); hooks != 0 || history != 0 {
		t.Fatalf("rejected execs left %d hook calls and %d history entries, want zero", hooks, history)
	}
}

func TestExecDevSessionTimeoutStartsAfterProcessStart(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the test runs the POSIX sleep command")
	}
	s := New()
	t.Cleanup(s.Close)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	client, ds := createExecTestSession(t, ctx, s, t.TempDir())
	// The seam records whether the child exists when the timer arms. A timer
	// armed before the start sees no process, whatever the scheduling is.
	var armed atomic.Int32
	var processAtArm atomic.Bool
	s.guest.armExecTimeout = func(cmd *exec.Cmd, timeout time.Duration, fire func()) func() bool {
		armed.Add(1)
		processAtArm.Store(cmd.Process != nil && cmd.Process.Pid > 0 && cmd.ProcessState == nil)
		return time.AfterFunc(timeout, fire).Stop
	}
	// The timeout ends before any process start can finish. It must stop
	// the started command and must not fail the start.
	stream, err := client.ExecDevSession(ctx, listTestRequest(&sandrunv1.ExecDevSessionRequest{
		OrganizationId: ds.GetOrganizationId(), DevSessionId: ds.GetDevSessionId(),
		ExecId: s.newID(), Command: []string{"sleep", "30"}, Timeout: durationpb.New(time.Nanosecond),
	}))
	events := receiveExecEvents(t, stream, err)
	if len(events) != 2 || events[0].GetStarted() == nil || !events[1].GetExited().GetTimedOut() {
		t.Fatalf("a timeout shorter than the process start should deliver started and a timed-out exit, got %v", events)
	}
	if n := armed.Load(); n != 1 || !processAtArm.Load() {
		t.Fatalf("timeout armed %d times, process existed at arming = %t; want one arming after the process start", n, processAtArm.Load())
	}
}

func TestExecStreamEventLimit(t *testing.T) {
	const outputSize = 2*chunkLimit + 1
	for _, limit := range []int{0, 1, 2} {
		t.Run(fmt.Sprint(limit), func(t *testing.T) {
			exec, attach := newExecStreams(t, limit, 0)
			events := exec(fmt.Sprintf("printf '%%0%dd' 0; exit 3", outputSize))
			requireStarted(t, events, limit)
			if limit == 1 {
				requireStarted(t, attach(0), limit)
				return
			}
			if len(events) < 2 || events[1].GetStdout() == nil {
				t.Fatal("the first event after Started must be stdout")
			}

			var output strings.Builder
			for {
				for i, ev := range events[1:] {
					switch {
					case ev.GetStdout() != nil:
						chunk := ev.GetStdout()
						if chunk.GetOffset() != int64(output.Len()) || len(chunk.GetData()) == 0 {
							t.Fatalf("stdout chunk at offset %d has %d bytes, want nonempty data at %d",
								chunk.GetOffset(), len(chunk.GetData()), output.Len())
						}
						output.Write(chunk.GetData())
					case ev.GetExited() != nil:
						if i != len(events)-2 || ev.GetExited().GetExitCode() != 3 {
							t.Fatalf("expected exit code 3 as the last event, got %v", ev)
						}
						if output.String() != strings.Repeat("0", outputSize) {
							t.Fatalf("incorrect stdout, got %d bytes and want %d zeros", output.Len(), outputSize)
						}
						return
					default:
						t.Fatalf("unexpected event %v", ev)
					}
				}
				if limit == 0 {
					t.Fatal("the unlimited stream ended before Exited")
				}
				events = attach(int64(output.Len()))
				requireStarted(t, events, limit)
			}
		})
	}
}

func TestAttachDevSessionExecOffsets(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the fake guest runs POSIX sh commands")
	}
	s := New()
	t.Cleanup(s.Close)
	var hookRequest atomic.Pointer[sandrunv1.ExecDevSessionRequest]
	s.BeforeExec = func(req *sandrunv1.ExecDevSessionRequest) { hookRequest.Store(req) }
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	client, ds := createExecTestSession(t, ctx, s, t.TempDir())
	request := &sandrunv1.ExecDevSessionRequest{
		OrganizationId: ds.GetOrganizationId(), DevSessionId: ds.GetDevSessionId(),
		ExecId:  "018F0000-0000-7000-8000-00000000000a",
		Command: []string{"sh", "-c", "printf abc; printf xyz >&2"},
	}
	exec, err := client.ExecDevSession(ctx, listTestRequest(request))
	events := receiveExecEvents(t, exec, err)
	requireStarted(t, events, 0)
	if !hasExplicitZeroExitCode(events[len(events)-1]) {
		t.Fatalf("expected the initial stream to end with exit code 0, got %v", events)
	}

	if got := hookRequest.Load(); !proto.Equal(got, request) {
		t.Fatalf("BeforeExec received %v, want %v", got, request)
	}

	attach := func(execID string, stdout, stderr int64) (*connect.ServerStreamForClient[sandrunv1.AttachDevSessionExecResponse], error) {
		return client.AttachDevSessionExec(ctx, listTestRequest(&sandrunv1.AttachDevSessionExecRequest{
			OrganizationId: ds.GetOrganizationId(), DevSessionId: ds.GetDevSessionId(), ExecId: execID,
			StdoutOffset: stdout, StderrOffset: stderr,
		}))
	}
	for _, tc := range []struct {
		name           string
		stdout, stderr int64
	}{
		{name: "negative stdout", stdout: -1},
		{name: "negative stderr", stderr: -1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			stream, err := attach(streamTestExecID, tc.stdout, tc.stderr)
			requireExecStreamError(t, stream, err, connect.CodeInvalidArgument, "invalid offsets: must not be negative")
		})
	}

	for _, tc := range []struct {
		execID       string
		stderrOffset int64
		wantStderr   string
	}{
		{execID: streamTestExecID, stderrOffset: 1, wantStderr: "yz"},
		{execID: strings.ToUpper(streamTestExecID), stderrOffset: 2, wantStderr: "z"},
	} {
		replay, err := attach(tc.execID, 1, tc.stderrOffset)
		events = receiveExecEvents(t, replay, err)
		requireStarted(t, events, 4)
		stdout, stderr := events[1].GetStdout(), events[2].GetStderr()
		if stdout.GetOffset() != 1 || string(stdout.GetData()) != "bc" ||
			stderr.GetOffset() != tc.stderrOffset || string(stderr.GetData()) != tc.wantStderr || !hasExplicitZeroExitCode(events[3]) {
			t.Fatalf("attach %s: expected stdout bc at offset 1, stderr %s at offset %d, and exit code 0, got %v",
				tc.execID, tc.wantStderr, tc.stderrOffset, events)
		}
	}

	duplicate := proto.CloneOf(request)
	duplicate.ExecId = strings.ToUpper(streamTestExecID)
	exec, err = client.ExecDevSession(ctx, listTestRequest(duplicate))
	requireExecStreamError(t, exec, err, connect.CodeAlreadyExists, "the exec_id is in use")
	if history := s.ExecRequests(); len(history) != 1 || !proto.Equal(history[0], request) {
		t.Fatalf("exec history = %v, want only the original request %v", history, request)
	}
}

func requireExecStreamError[T any](t *testing.T, stream *connect.ServerStreamForClient[T], err error, code connect.Code, message string) {
	t.Helper()
	if err == nil {
		defer stream.Close()
		if stream.Receive() {
			t.Fatalf("rejected request sent an event: %v", stream.Msg())
		}
		err = stream.Err()
	}
	var connectErr *connect.Error
	if !errors.As(err, &connectErr) || connectErr.Code() != code || connectErr.Message() != message {
		t.Fatalf("stream error = %v, want %v with message %q", err, code, message)
	}
}

func TestExecStreamEventLimitCountsTruncation(t *testing.T) {
	const limit = 2
	exec, attach := newExecStreams(t, limit, 4)
	requireStarted(t, exec("printf 0123456789"), limit)

	// Wait for Exited at the end of stdout so the retained range is stable.
	events := attach(10)
	requireStarted(t, events, limit)
	if events[1].GetExited() == nil {
		t.Fatalf("expected Exited, got %v", events[1])
	}

	events = attach(0)
	requireStarted(t, events, limit)
	truncated := events[1].GetOutputTruncated()
	if truncated == nil || truncated.GetStdoutOffset() != 6 || truncated.GetStderrOffset() != 0 {
		t.Fatalf("expected OutputTruncated with offsets (6, 0), got %v", events[1])
	}

	events = attach(truncated.GetStdoutOffset())
	requireStarted(t, events, limit)
	chunk := events[1].GetStdout()
	if chunk.GetOffset() != 6 || string(chunk.GetData()) != "6789" {
		t.Fatalf("expected retained stdout at offset 6, got %v", events[1])
	}
	events = attach(chunk.GetOffset() + int64(len(chunk.GetData())))
	requireStarted(t, events, limit)
	if !hasExplicitZeroExitCode(events[1]) {
		t.Fatalf("expected Exited with explicit exit code 0, got %v", events[1])
	}
}

func hasExplicitZeroExitCode(event *sandrunv1.DevSessionExecEvent) bool {
	status, ok := event.GetExited().GetStatus().(*sandrunv1.DevSessionExecExited_ExitCode)
	return ok && status != nil && status.ExitCode == 0
}

func TestHasExplicitZeroExitCode(t *testing.T) {
	for _, tc := range []struct {
		name   string
		exited *sandrunv1.DevSessionExecExited
		want   bool
	}{
		{name: "missing Exited"},
		{name: "unset status", exited: &sandrunv1.DevSessionExecExited{}},
		{name: "signal", exited: &sandrunv1.DevSessionExecExited{
			Status: &sandrunv1.DevSessionExecExited_Signal{Signal: 15},
		}},
		{name: "nonzero code", exited: &sandrunv1.DevSessionExecExited{
			Status: &sandrunv1.DevSessionExecExited_ExitCode{ExitCode: 7},
		}},
		{name: "explicit zero", exited: &sandrunv1.DevSessionExecExited{
			Status: &sandrunv1.DevSessionExecExited_ExitCode{ExitCode: 0},
		}, want: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			event := &sandrunv1.DevSessionExecEvent{}
			if tc.exited != nil {
				event.Event = &sandrunv1.DevSessionExecEvent_Exited{Exited: tc.exited}
			}
			if got := hasExplicitZeroExitCode(event); got != tc.want {
				t.Errorf("hasExplicitZeroExitCode(%v) = %t, want %t", event, got, tc.want)
			}
		})
	}
}

func requireStarted(t *testing.T, events []*sandrunv1.DevSessionExecEvent, limit int) {
	t.Helper()
	if limit > 0 && len(events) != limit {
		t.Fatalf("received %d events, want %d", len(events), limit)
	}
	if len(events) == 0 || events[0].GetStarted().GetExecId() != streamTestExecID {
		t.Fatal("expected Started with the exec ID as the first event")
	}
}

func newExecStreams(t *testing.T, limit, keep int) (
	func(string) []*sandrunv1.DevSessionExecEvent,
	func(int64) []*sandrunv1.DevSessionExecEvent,
) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("the fake guest runs POSIX sh commands")
	}
	workspace := t.TempDir()
	s := New()
	t.Cleanup(s.Close)
	s.ExecStreamEventLimit = limit
	s.OutputKeepBytes = keep
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	t.Cleanup(cancel)
	client, ds := createExecTestSession(t, ctx, s, workspace)
	return func(command string) []*sandrunv1.DevSessionExecEvent {
			t.Helper()
			stream, err := client.ExecDevSession(ctx, listTestRequest(&sandrunv1.ExecDevSessionRequest{
				OrganizationId: ds.GetOrganizationId(), DevSessionId: ds.GetDevSessionId(), ExecId: streamTestExecID,
				Command: []string{"sh", "-c", command},
			}))
			return receiveExecEvents(t, stream, err)
		}, func(offset int64) []*sandrunv1.DevSessionExecEvent {
			t.Helper()
			stream, err := client.AttachDevSessionExec(ctx, listTestRequest(&sandrunv1.AttachDevSessionExecRequest{
				OrganizationId: ds.GetOrganizationId(), DevSessionId: ds.GetDevSessionId(), ExecId: streamTestExecID, StdoutOffset: offset,
			}))
			return receiveExecEvents(t, stream, err)
		}
}

func createExecTestSession(t *testing.T, ctx context.Context, s *Server, workspace string) (sandrunv1connect.DevSessionServiceClient, *sandrunv1.DevSession) {
	t.Helper()
	org := s.AddOrganization("exec test").GetOrganizationId()
	profile := s.AddDevSessionProfile(org, "exec", sandrunv1.GuestOs_GUEST_OS_LINUX, workspace)
	client := sandrunv1connect.NewDevSessionServiceClient(http.DefaultClient, s.URL)
	session, err := client.CreateDevSession(ctx, listTestRequest(&sandrunv1.CreateDevSessionRequest{
		OrganizationId: org, RunnerProfileId: profile.GetRunnerProfileId(),
	}))
	if err != nil {
		t.Fatal(err)
	}
	return client, session.Msg.GetDevSession()
}

func receiveExecEvents[T any, P interface {
	*T
	GetEvent() *sandrunv1.DevSessionExecEvent
}](t *testing.T, stream *connect.ServerStreamForClient[T], err error) []*sandrunv1.DevSessionExecEvent {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
	defer stream.Close()
	var events []*sandrunv1.DevSessionExecEvent
	for stream.Receive() {
		events = append(events, P(stream.Msg()).GetEvent())
	}
	if err := stream.Err(); err != nil {
		t.Fatalf("stream failed: %v", err)
	}
	return events
}

func TestExecRequestsHistoryIsCloned(t *testing.T) {
	t.Parallel()

	s := New()
	t.Cleanup(s.Close)
	if got := s.ExecRequests(); len(got) != 0 {
		t.Fatalf("empty exec history = %v, want none", got)
	}
	first := &sandrunv1.ExecDevSessionRequest{ExecId: "exec-1", Env: map[string]string{"KEY": "value"}}
	second := &sandrunv1.ExecDevSessionRequest{ExecId: "exec-2"}
	s.guest.mu.Lock()
	s.guest.requests = append(s.guest.requests, proto.CloneOf(first), proto.CloneOf(second))
	s.guest.mu.Unlock()

	got := s.ExecRequests()
	got[0].ExecId = "mutated"
	got[0].Env["KEY"] = "mutated"
	got[1].ExecId = "mutated"
	again := s.ExecRequests()
	if len(again) != 2 || !proto.Equal(again[0], first) || !proto.Equal(again[1], second) {
		t.Errorf("exec history after mutation = %v, want %v then %v", again, first, second)
	}
}

func TestReadRequestsHistoryIsCloned(t *testing.T) {
	t.Parallel()

	s := New()
	t.Cleanup(s.Close)
	if got := s.ReadRequests(); len(got) != 0 {
		t.Fatalf("empty read history = %v, want none", got)
	}
	first := &sandrunv1.ReadDevSessionFileRequest{DevSessionId: "session-1", Path: "a.txt"}
	second := &sandrunv1.ReadDevSessionFileRequest{DevSessionId: "session-2", Path: "b.txt"}
	s.guest.mu.Lock()
	s.guest.reads = append(s.guest.reads, proto.CloneOf(first), proto.CloneOf(second))
	s.guest.mu.Unlock()

	got := s.ReadRequests()
	got[0].Path = "mutated"
	got[1].DevSessionId = "mutated"
	again := s.ReadRequests()
	if len(again) != 2 || !proto.Equal(again[0], first) || !proto.Equal(again[1], second) {
		t.Errorf("read history after mutation = %v, want %v then %v", again, first, second)
	}
}
