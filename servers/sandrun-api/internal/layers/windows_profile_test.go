// SPDX-License-Identifier: FSL-1.1-ALv2

package layers_test

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/types/known/fieldmaskpb"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/servers/sandrun-api/internal/agent"
	"github.com/delinoio/mono/servers/sandrun-api/internal/agent/cursor/cursorfake"
	"github.com/delinoio/mono/servers/sandrun-api/internal/api"
	"github.com/delinoio/mono/servers/sandrun-api/internal/devsession"
	"github.com/delinoio/mono/servers/sandrun-api/internal/ownsandclient"
	"github.com/delinoio/mono/servers/sandrun-api/internal/ownsandclient/ownsandfake"
)

const (
	windowsUnsupportedMessage = "WINDOWS runner profiles are not supported yet"
	// unsupportedDiagnostic is the dispatcher log event for a queued request
	// that ended because its profile's guest OS is unsupported.
	unsupportedDiagnostic = "dispatch_profile_guest_os_unsupported"
)

// decodedLogRecords returns every JSON log record in logs whose msg is msg and
// whose string fields equal the key/value pairs in fields. It decodes each
// record, so a field value can match only the field it names and never text of
// another field or record.
func decodedLogRecords(t *testing.T, logs, msg string, fields ...string) []map[string]any {
	t.Helper()
	if len(fields)%2 != 0 {
		t.Fatalf("decodedLogRecords fields must be key/value pairs, got %d values", len(fields))
	}
	var records []map[string]any
	for line := range strings.SplitSeq(logs, "\n") {
		if !strings.Contains(line, msg) {
			continue
		}
		var record map[string]any
		if err := json.Unmarshal([]byte(line), &record); err != nil {
			t.Fatalf("log line is not JSON: %v: %s", err, line)
		}
		if record["msg"] != msg {
			continue
		}
		match := true
		for i := 0; i < len(fields); i += 2 {
			if record[fields[i]] != fields[i+1] {
				match = false
				break
			}
		}
		if match {
			records = append(records, record)
		}
	}
	return records
}

// A WINDOWS profile is rejected on create without an OwnSand link, for both
// source types, so the check does not depend on a template lookup.
func TestRunnerProfileRejectsWindowsWithoutLink(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	admin := w.env.User(w.org.Admin).Profile
	for name, source := range map[string]*sandrunv1.RunnerProfile{
		"base image": {Source: &sandrunv1.RunnerProfile_BaseImage{BaseImage: sandrunv1.GuestOs_GUEST_OS_WINDOWS}},
		"template":   {Source: &sandrunv1.RunnerProfile_OwnsandTemplateId{OwnsandTemplateId: api.NewID()}},
	} {
		p := linuxDevProfile()
		p.GuestOs, p.Source, p.WorkspacePath = sandrunv1.GuestOs_GUEST_OS_WINDOWS, source.Source, `C:\work`
		_, err := admin.CreateRunnerProfile(context.Background(), connect.NewRequest(&sandrunv1.CreateRunnerProfileRequest{OrganizationId: w.org.ID, Profile: p}))
		wantCode(t, name, err, connect.CodeInvalidArgument)
		if !strings.Contains(err.Error(), windowsUnsupportedMessage) || !strings.Contains(err.Error(), "OUTBOUND") {
			t.Errorf("%s: error does not name the Windows outbound requirement: %v", name, err)
		}
	}
	list, err := admin.ListRunnerProfiles(context.Background(), connect.NewRequest(&sandrunv1.ListRunnerProfilesRequest{OrganizationId: w.org.ID}))
	if err != nil || len(list.Msg.GetProfiles()) != 0 {
		t.Fatalf("rejected creates saved profiles: %v (%v)", list, err)
	}
}

// A WINDOWS profile that an earlier release saved stays visible and can be
// repaired or deleted, but it cannot route work, keep warm runners, or be
// chosen for a dev session, and its queued work ends without an OwnSand
// create.
func TestLegacyWindowsProfileCannotRouteWork(t *testing.T) {
	t.Parallel()
	w := newWorkWorld(t, devsession.Timing{})
	ctx := context.Background()
	admin := w.env.User(w.org.Admin).Profile
	member := w.env.User(w.org.Member)
	// Record every create attempt with its profile label, base image and
	// network mode before any request is queued, so the whole test window is
	// covered: before the rewrite, after the terminal failure and during the
	// observation windows.
	var mu sync.Mutex
	var attempts []createAttempt
	w.fake.SetCreateRequestHook(func(_ context.Context, req *ownsandv1.CreateSandboxRequest) error {
		mu.Lock()
		defer mu.Unlock()
		attempts = append(attempts, createAttempt{
			profileID: req.GetLabels()[ownsandclient.LabelRunnerProfileID],
			baseImage: req.GetSource().GetBaseImage(),
			mode:      req.GetNetwork().GetMode(),
		})
		return nil
	})
	attemptsOf := func(profileID string) []createAttempt {
		mu.Lock()
		defer mu.Unlock()
		return slices.DeleteFunc(slices.Clone(attempts), func(a createAttempt) bool { return a.profileID != profileID })
	}
	// windowsAttempts returns the create attempts that ask for the WINDOWS base
	// image for one of the rewritten profiles. Linux attempts, such as the one
	// before the rewrite, do not count.
	var rewritten []string
	windowsAttempts := func() []createAttempt {
		var windows []createAttempt
		for _, id := range rewritten {
			windows = append(windows, slices.DeleteFunc(attemptsOf(id), func(a createAttempt) bool {
				return a.baseImage != ownsandv1.BaseImage_BASE_IMAGE_WINDOWS
			})...)
		}
		return windows
	}
	noWindowsAttempt := func() bool { return len(windowsAttempts()) == 0 }
	requireNoWindowsAttempt := func(when string) {
		t.Helper()
		if got := windowsAttempts(); len(got) != 0 {
			t.Fatalf("%s: OwnSand create attempts for a rewritten WINDOWS profile = %+v, want none", when, got)
		}
	}

	// Queue a session while OwnSand reports no free capacity, so the request
	// stays QUEUED on a profile that a later step rewrites to WINDOWS.
	w.fake.Update(w.osOrg, func(o *ownsandfake.Org) {
		o.CreateError = connect.NewWireError(connect.CodeUnavailable, errors.New("no free capacity"))
	})
	profileID := w.createProfile(t, devProfileProto("legacy-windows", 0, 0))
	rewritten = append(rewritten, profileID)
	queued := w.createSession(t, member, profileID)
	eventually(t, "the dispatcher tries the Linux profile", func() bool { return len(attemptsOf(profileID)) > 0 })
	if got := w.session(t, queued.GetDevSessionId()); got.GetState() != sandrunv1.RequestState_REQUEST_STATE_QUEUED {
		t.Fatalf("session before the rewrite: %v", got)
	}

	// Rewrite the profile like one saved before WINDOWS was rejected.
	makeLegacyWindows := func(id string, warm int32) {
		t.Helper()
		if _, err := w.env.DB.Pool.Exec(ctx, "UPDATE runner_profiles SET guest_os = $2, base_image = $2, workspace_path = $3, warm_count = $4 WHERE runner_profile_id = $1",
			id, int16(sandrunv1.GuestOs_GUEST_OS_WINDOWS), `C:\work`, warm); err != nil {
			t.Fatal(err)
		}
	}
	makeLegacyWindows(profileID, 0)

	// The queued request ends with a failure and OwnSand gets no more create calls.
	failed := w.waitState(t, queued.GetDevSessionId(), sandrunv1.RequestState_REQUEST_STATE_FAILED)
	if failed.GetEndReason() != sandrunv1.RequestEndReason_REQUEST_END_REASON_RUNNER_START_FAILED {
		t.Fatalf("queued Windows session ended with %v", failed.GetEndReason())
	}
	// The dispatcher logs the diagnostic after it commits the failure, so the
	// request can read FAILED before the record exists. Wait for one decoded
	// record that carries both the event and this request ID.
	eventually(t, "the "+unsupportedDiagnostic+" record of request "+queued.GetDevSessionId(), func() bool {
		return len(decodedLogRecords(t, w.env.Logs.String(), unsupportedDiagnostic, "request_id", queued.GetDevSessionId())) > 0
	})
	requireNoWindowsAttempt("after the queued request failed")
	w.fake.Update(w.osOrg, func(o *ownsandfake.Org) { o.CreateError = nil })
	stays(t, "no OwnSand create with the WINDOWS base image for the legacy Windows profile", noWindowsAttempt)

	// A dev session cannot choose it.
	_, err := member.DevSession.CreateDevSession(ctx, connect.NewRequest(&sandrunv1.CreateDevSessionRequest{OrganizationId: w.org.ID, RunnerProfileId: profileID}))
	wantCode(t, "dev session on a legacy Windows profile", err, connect.CodeFailedPrecondition)
	if !strings.Contains(err.Error(), windowsUnsupportedMessage) || !strings.Contains(err.Error(), "legacy-windows") || !strings.Contains(err.Error(), "LINUX or MACOS") {
		t.Fatalf("dev session error is not actionable: %v", err)
	}
	var requests int
	if err := w.env.DB.Pool.QueryRow(ctx, "SELECT count(*) FROM requests WHERE organization_id = $1", w.org.ID).Scan(&requests); err != nil || requests != 1 {
		t.Fatalf("the rejected dev session created a request: %d (%v)", requests, err)
	}

	// The profile stays visible, and a warm count creates no warm runner.
	got, err := admin.GetRunnerProfile(ctx, connect.NewRequest(&sandrunv1.GetRunnerProfileRequest{OrganizationId: w.org.ID, RunnerProfileId: profileID}))
	if err != nil || got.Msg.GetProfile().GetGuestOs() != sandrunv1.GuestOs_GUEST_OS_WINDOWS {
		t.Fatalf("legacy profile is not visible: %v (%v)", got, err)
	}
	warmID := w.createProfile(t, devProfileProto("legacy-warm", 0, 0))
	rewritten = append(rewritten, warmID)
	makeLegacyWindows(warmID, 1)
	stays(t, "no warm runner create for the legacy Windows profile", func() bool { return len(attemptsOf(warmID)) == 0 && noWindowsAttempt() })

	// Changing only another field keeps the rejection, because the saved
	// profile would still be WINDOWS.
	_, err = admin.UpdateRunnerProfile(ctx, connect.NewRequest(&sandrunv1.UpdateRunnerProfileRequest{
		OrganizationId: w.org.ID, RunnerProfileId: warmID, Profile: &sandrunv1.RunnerProfile{WarmCount: 2},
		UpdateMask: &fieldmaskpb.FieldMask{Paths: []string{"warm_count"}},
	}))
	wantCode(t, "update that keeps WINDOWS", err, connect.CodeInvalidArgument)

	// An administrator can repair one profile and delete the other.
	repaired, err := admin.UpdateRunnerProfile(ctx, connect.NewRequest(&sandrunv1.UpdateRunnerProfileRequest{
		OrganizationId: w.org.ID, RunnerProfileId: warmID,
		Profile: &sandrunv1.RunnerProfile{GuestOs: sandrunv1.GuestOs_GUEST_OS_LINUX, WorkspacePath: "/work",
			Source: &sandrunv1.RunnerProfile_BaseImage{BaseImage: sandrunv1.GuestOs_GUEST_OS_LINUX}},
		UpdateMask: &fieldmaskpb.FieldMask{Paths: []string{"guest_os", "base_image", "workspace_path"}},
	}))
	if err != nil || repaired.Msg.GetProfile().GetGuestOs() != sandrunv1.GuestOs_GUEST_OS_LINUX {
		t.Fatalf("repair legacy Windows profile: %v (%v)", repaired, err)
	}
	eventually(t, "the repaired profile keeps a warm runner", func() bool { return len(attemptsOf(warmID)) == 1 })
	if got := attemptsOf(warmID)[0].baseImage; got != ownsandv1.BaseImage_BASE_IMAGE_LINUX {
		t.Fatalf("warm runner of the repaired profile used base image %v, want LINUX", got)
	}
	if _, err := admin.DeleteRunnerProfile(ctx, connect.NewRequest(&sandrunv1.DeleteRunnerProfileRequest{OrganizationId: w.org.ID, RunnerProfileId: profileID})); err != nil {
		t.Fatalf("delete legacy Windows profile: %v", err)
	}
	requireNoWindowsAttempt("at the end of the test")
	// Linux profiles keep sending OUTBOUND sandbox requests.
	mu.Lock()
	defer mu.Unlock()
	for _, a := range attempts {
		if a.mode != ownsandv1.NetworkMode_NETWORK_MODE_OUTBOUND {
			t.Fatalf("create attempts = %+v, want only OUTBOUND network modes", attempts)
		}
	}
}

// createAttempt is one CreateSandbox request as the OwnSand fake received it.
type createAttempt struct {
	profileID string
	baseImage ownsandv1.BaseImage
	mode      ownsandv1.NetworkMode
}

// Agent admission skips a saved WINDOWS profile: with no other profile the
// vendor demand is not admitted, and with another profile the demand goes to
// that profile even though the WINDOWS profile is older.
func TestLegacyWindowsProfileSkippedByAgentAdmission(t *testing.T) {
	t.Parallel()
	fake := cursorfake.New(t, cursorKey, "sandrun-pool")
	w := startCursorWorld(t, sandrunv1.GuestOs_GUEST_OS_LINUX, agent.Timing{}, fake)
	eventually(t, "the Cursor stream", func() bool { return fake.Streams() == 1 })
	if _, err := w.env.DB.Pool.Exec(t.Context(), "UPDATE runner_profiles SET guest_os = $2, base_image = $2 WHERE runner_profile_id = $1",
		w.profileID, int16(sandrunv1.GuestOs_GUEST_OS_WINDOWS)); err != nil {
		t.Fatal(err)
	}

	const unadmitted = "cursor-windows-only"
	fake.AddRequest(unadmitted, true)
	// Wait until the engine has processed this demand and ignored it for lack
	// of an eligible profile, so the checks below see the settled outcome and
	// not a state that is only early.
	eventually(t, "the agent_demand_ignored record (cause no_profile) of vendor request "+unadmitted, func() bool {
		return len(decodedLogRecords(t, w.env.Logs.String(), "agent_demand_ignored", "cause", "no_profile", "vendor_request_id", unadmitted)) > 0
	})
	// The fake keeps every claim attempt, so a claim that SandRun made and
	// released between two samples of the tables still fails the test.
	if _, claims, _ := fake.WatchCalls(); slices.Contains(claims, unadmitted) {
		t.Fatalf("the Cursor fake received claim attempts %v, want none for %s", claims, unadmitted)
	}
	var requests, claims int
	if err := w.env.DB.Pool.QueryRow(t.Context(), `SELECT (SELECT count(*) FROM requests WHERE organization_id = $1),
		(SELECT count(*) FROM agent_claims WHERE organization_id = $1)`, w.org.ID).Scan(&requests, &claims); err != nil {
		t.Fatal(err)
	}
	if requests != 0 || claims != 0 {
		t.Fatalf("WINDOWS-only demand left %d requests and %d agent claims, want none", requests, claims)
	}
	if _, held := fake.Claim(unadmitted); held {
		t.Fatalf("the Cursor fake still holds a claim of %s", unadmitted)
	}

	linuxID := w.createProfile(t, agentProfileProto("cursor-linux", w.integrationID, sandrunv1.GuestOs_GUEST_OS_LINUX, time.Hour))
	const admitted = "cursor-with-linux"
	fake.AddRequest(admitted, true)
	req := w.requestBySource(t, admitted)
	if req.GetRunnerProfileId() != linuxID {
		t.Fatalf("demand went to profile %s, want the Linux profile %s", req.GetRunnerProfileId(), linuxID)
	}
}
