// SPDX-License-Identifier: FSL-1.1-ALv2

package layers_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"math"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5"
	"go.opentelemetry.io/otel/attribute"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/fieldmaskpb"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/delinoio/mono/go/ownsand"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/protos/delino/sandrun/v1/sandrunv1connect"
	"github.com/delinoio/mono/servers/sandrun-api/internal/api"
	"github.com/delinoio/mono/servers/sandrun-api/internal/app"
	"github.com/delinoio/mono/servers/sandrun-api/internal/devsession"
	"github.com/delinoio/mono/servers/sandrun-api/internal/layers"
	"github.com/delinoio/mono/servers/sandrun-api/internal/ownsandclient"
	"github.com/delinoio/mono/servers/sandrun-api/internal/ownsandclient/ownsandfake"
	"github.com/delinoio/mono/servers/sandrun-api/internal/secrets"
	"github.com/delinoio/mono/servers/sandrun-api/internal/testenv"
	"github.com/delinoio/mono/servers/sandrun-api/internal/work"
)

// TestDevSessionQueueAndDeletion: a session waits in the queue while the
// device pool is full and starts when capacity is free; the session owner
// (with a personal API key), an owner and a non-owner administrator delete
// sessions, a member cannot delete another user's session. The audit events
// name the exact session, owner, actor and API key of every creation and
// deletion.
func TestDevSessionQueueAndDeletion(t *testing.T) {
	t.Parallel()
	w := newWorkWorld(t, devsession.Timing{})
	ctx := context.Background()
	w.fake.Update(w.osOrg, func(o *ownsandfake.Org) { o.MaxSandboxes = 1 })
	var mu sync.Mutex
	var commands [][]string
	w.fake.SetExec(func(ctx context.Context, sandboxID string, p ownsand.ExecParams) (*ownsand.ExecResult, error) {
		mu.Lock()
		commands = append(commands, p.Command)
		mu.Unlock()
		code := int64(0)
		return &ownsand.ExecResult{ExecID: p.ExecID, Kind: ownsand.ExecResultExited, ExitCode: &code}, nil
	}, nil)
	profileID := w.createProfile(t, devProfileProto("linux-dev", 0, 0))
	memberKeyID, memberKey := w.env.NewAPIKey(w.org.ID, w.org.Member)
	memberByKey := w.env.Bearer(memberKey)

	s1 := w.createSession(t, memberByKey, profileID)
	createdAt := w.env.Clock.Now()
	if got := keyLastUsed(t, w.env, memberKeyID); got == nil || !got.Equal(createdAt) {
		t.Fatalf("last use after session creation = %v, want %v", got, createdAt)
	}
	if s1.GetState() != sandrunv1.RequestState_REQUEST_STATE_QUEUED || s1.GetOwnerUserId() != w.org.Member || s1.GetWorkspacePath() != "/home/dev/work" ||
		s1.GetGuestOs() != sandrunv1.GuestOs_GUEST_OS_LINUX || s1.GetRunnerProfileName() != "linux-dev" {
		t.Fatalf("created %v", s1)
	}
	s1 = w.waitState(t, s1.GetDevSessionId(), sandrunv1.RequestState_REQUEST_STATE_RUNNING)
	r1 := w.runner(t, s1.GetRunnerId())
	if r1.GetState() != sandrunv1.RunnerState_RUNNER_STATE_BUSY || r1.GetOwnsandSandboxId() == "" || s1.GetStartedAt() == nil || s1.GetOwnsandDeviceId() == "" {
		t.Fatalf("runner %v session %v", r1, s1)
	}
	sb := w.fake.Sandboxes(w.osOrg)[0]
	if sb.GetLabels()["sandrun.runner-id"] != r1.GetRunnerId() || sb.GetLabels()["sandrun.organization-id"] != w.org.ID || sb.GetLabels()["sandrun.runner-profile-id"] != profileID ||
		sb.GetResources().GetVcpuCount() != 2 || sb.GetIdleTtl().AsDuration() != time.Hour {
		t.Fatalf("sandbox %v", sb)
	}
	mu.Lock()
	// Compare the argv element by element: a joined string would also accept
	// a single "mkdir -p" element in place of separate "mkdir" and "-p".
	if len(commands) != 1 || !slices.Equal(commands[0], []string{"mkdir", "-p", "--", "/home/dev/work"}) {
		t.Fatalf("prepare commands %q, want exactly one call with argv %q", commands, []string{"mkdir", "-p", "--", "/home/dev/work"})
	}
	mu.Unlock()

	// The pool is full: the admin's session waits.
	s2 := w.createSession(t, w.env.User(w.org.Admin), profileID)
	staysCtx(t, "queued session", func(ctx context.Context) (bool, error) {
		session, err := w.sessionCtx(ctx, s2.GetDevSessionId())
		return session.GetState() == sandrunv1.RequestState_REQUEST_STATE_QUEUED, err
	})
	if n := len(w.fake.Sandboxes(w.osOrg)); n != 1 {
		t.Fatalf("%d sandboxes", n)
	}

	// A member cannot delete the admin's session; the owner deletes theirs
	// with the personal API key.
	w.env.Clock.Advance(time.Minute)
	_, err := memberByKey.DevSession.DeleteDevSession(ctx, connect.NewRequest(&sandrunv1.DeleteDevSessionRequest{OrganizationId: w.org.ID, DevSessionId: s2.GetDevSessionId()}))
	wantCode(t, "member deletes another session", err, connect.CodePermissionDenied)
	if got := keyLastUsed(t, w.env, memberKeyID); got == nil || !got.Equal(createdAt) {
		t.Fatalf("last use after denied deletion = %v, want %v", got, createdAt)
	}
	del, err := memberByKey.DevSession.DeleteDevSession(ctx, connect.NewRequest(&sandrunv1.DeleteDevSessionRequest{OrganizationId: w.org.ID, DevSessionId: s1.GetDevSessionId()}))
	if err != nil || del.Msg.GetDevSession().GetState() != sandrunv1.RequestState_REQUEST_STATE_ENDED ||
		del.Msg.GetDevSession().GetEndReason() != sandrunv1.RequestEndReason_REQUEST_END_REASON_SESSION_DELETED {
		t.Fatalf("delete: %v %v", del, err)
	}
	if got := keyLastUsed(t, w.env, memberKeyID); got == nil || !got.Equal(w.env.Clock.Now()) {
		t.Fatalf("last use after authorized deletion = %v, want %v", got, w.env.Clock.Now())
	}
	if r := w.runner(t, r1.GetRunnerId()); r.GetState() != sandrunv1.RunnerState_RUNNER_STATE_DELETED || r.GetEndReason() != sandrunv1.RunnerEndReason_RUNNER_END_REASON_DELETED_BY_USER {
		t.Fatalf("deleted runner %v", r)
	}
	if w.fake.Sandboxes(w.osOrg)[0].GetState() != ownsandv1.SandboxState_SANDBOX_STATE_DELETED {
		t.Fatal("the sandbox was not deleted")
	}
	// Capacity is free: the queued session starts.
	s2 = w.waitState(t, s2.GetDevSessionId(), sandrunv1.RequestState_REQUEST_STATE_RUNNING)
	// An owner deletes the admin's session.
	del, err = w.env.User(w.org.Owner).DevSession.DeleteDevSession(ctx, connect.NewRequest(&sandrunv1.DeleteDevSessionRequest{OrganizationId: w.org.ID, DevSessionId: s2.GetDevSessionId()}))
	if err != nil || del.Msg.GetDevSession().GetEndReason() != sandrunv1.RequestEndReason_REQUEST_END_REASON_SESSION_DELETED {
		t.Fatalf("owner deletes: %v %v", del, err)
	}
	// A non-owner administrator deletes a member's running session. The
	// capacity is free again, so the member's session starts.
	if got := w.roleOf(t, w.org.Admin); got != sandrunv1.Role_ROLE_ADMIN {
		t.Fatalf("role of %s = %v, want ADMIN (not OWNER)", w.org.Admin, got)
	}
	s4 := w.createSession(t, w.env.User(w.org.Member), profileID)
	s4 = w.waitState(t, s4.GetDevSessionId(), sandrunv1.RequestState_REQUEST_STATE_RUNNING)
	if s4.GetOwnerUserId() != w.org.Member {
		t.Fatalf("fourth session owner = %q, want %q", s4.GetOwnerUserId(), w.org.Member)
	}
	r4 := w.runner(t, s4.GetRunnerId())
	del, err = w.env.User(w.org.Admin).DevSession.DeleteDevSession(ctx, connect.NewRequest(&sandrunv1.DeleteDevSessionRequest{OrganizationId: w.org.ID, DevSessionId: s4.GetDevSessionId()}))
	if err != nil {
		t.Fatalf("administrator deletes the member's session: %v", err)
	}
	if st := del.Msg.GetDevSession(); st.GetState() != sandrunv1.RequestState_REQUEST_STATE_ENDED ||
		st.GetEndReason() != sandrunv1.RequestEndReason_REQUEST_END_REASON_SESSION_DELETED || st.GetOwnerUserId() != w.org.Member {
		t.Fatalf("administrator deletion = %v / %v owner %q, want ENDED / SESSION_DELETED owner %q", st.GetState(), st.GetEndReason(), st.GetOwnerUserId(), w.org.Member)
	}
	if r := w.runner(t, r4.GetRunnerId()); r.GetState() != sandrunv1.RunnerState_RUNNER_STATE_DELETED || r.GetEndReason() != sandrunv1.RunnerEndReason_RUNNER_END_REASON_DELETED_BY_USER {
		t.Fatalf("runner after administrator deletion %v", r)
	}
	// Keep the third session queued even if the dispatcher picks it up immediately.
	w.fake.Update(w.osOrg, func(o *ownsandfake.Org) {
		o.CreateError = connect.NewWireError(connect.CodeUnavailable, errors.New("full"))
	})
	sandboxCount := len(w.fake.Sandboxes(w.osOrg))
	s3 := w.createSession(t, memberByKey, profileID)
	if state := w.session(t, s3.GetDevSessionId()).GetState(); state != sandrunv1.RequestState_REQUEST_STATE_QUEUED {
		t.Fatalf("third session state = %v, want QUEUED", state)
	}
	del, err = memberByKey.DevSession.DeleteDevSession(ctx, connect.NewRequest(&sandrunv1.DeleteDevSessionRequest{OrganizationId: w.org.ID, DevSessionId: s3.GetDevSessionId()}))
	if err != nil {
		t.Fatal(err)
	}
	if st := del.Msg.GetDevSession(); st.GetState() != sandrunv1.RequestState_REQUEST_STATE_CANCELED ||
		st.GetEndReason() != sandrunv1.RequestEndReason_REQUEST_END_REASON_CANCELED_BY_USER {
		t.Fatalf("third session deletion = %v / %v, want CANCELED / CANCELED_BY_USER", st.GetState(), st.GetEndReason())
	}
	if got := len(w.fake.Sandboxes(w.osOrg)); got != sandboxCount {
		t.Fatalf("sandbox count after canceling third session = %d, want %d", got, sandboxCount)
	}
	// Audit: every creation and deletion names the exact session, its owner,
	// the actor and the actor API key. The events are compared as a set
	// because the fixture clock does not order events of one instant.
	type auditRow struct {
		action                 sandrunv1.AuditAction
		sessionID, owner, user string
		apiKeyID               string
	}
	rows, err := w.env.DB.Pool.Query(ctx, "SELECT action, target_id, subject_user_id, actor_user_id, COALESCE(actor_api_key_id::text, '') FROM audit_events WHERE organization_id = $1 AND action IN ($2, $3)",
		w.org.ID, int16(sandrunv1.AuditAction_AUDIT_ACTION_DEV_SESSION_CREATED), int16(sandrunv1.AuditAction_AUDIT_ACTION_DEV_SESSION_DELETED))
	if err != nil {
		t.Fatalf("query audit events: %v", err)
	}
	gotAudit, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (auditRow, error) {
		var r auditRow
		var action int16
		err := row.Scan(&action, &r.sessionID, &r.owner, &r.user, &r.apiKeyID)
		r.action = sandrunv1.AuditAction(action)
		return r, err
	})
	if err != nil {
		t.Fatalf("read audit events: %v", err)
	}
	created, deleted := sandrunv1.AuditAction_AUDIT_ACTION_DEV_SESSION_CREATED, sandrunv1.AuditAction_AUDIT_ACTION_DEV_SESSION_DELETED
	wantAudit := []auditRow{
		{created, s1.GetDevSessionId(), w.org.Member, w.org.Member, memberKeyID},
		{created, s2.GetDevSessionId(), w.org.Admin, w.org.Admin, ""},
		{created, s4.GetDevSessionId(), w.org.Member, w.org.Member, ""},
		{created, s3.GetDevSessionId(), w.org.Member, w.org.Member, memberKeyID},
		{deleted, s1.GetDevSessionId(), w.org.Member, w.org.Member, memberKeyID},
		{deleted, s2.GetDevSessionId(), w.org.Admin, w.org.Owner, ""},
		{deleted, s4.GetDevSessionId(), w.org.Member, w.org.Admin, ""},
		{deleted, s3.GetDevSessionId(), w.org.Member, w.org.Member, memberKeyID},
	}
	compareAuditRows := func(a, b auditRow) int {
		return strings.Compare(fmt.Sprintf("%d/%s/%s/%s/%s", a.action, a.sessionID, a.owner, a.user, a.apiKeyID), fmt.Sprintf("%d/%s/%s/%s/%s", b.action, b.sessionID, b.owner, b.user, b.apiKeyID))
	}
	slices.SortFunc(gotAudit, compareAuditRows)
	slices.SortFunc(wantAudit, compareAuditRows)
	if !slices.Equal(gotAudit, wantAudit) {
		t.Fatalf("audit events (action, session, owner, actor, key) = %v, want %v", gotAudit, wantAudit)
	}
	// Listing: by owner and with ended sessions.
	list, err := w.env.User(w.org.Member).DevSession.ListDevSessions(ctx, connect.NewRequest(&sandrunv1.ListDevSessionsRequest{OrganizationId: w.org.ID,
		Owner: &sandrunv1.ListDevSessionsRequest_OwnedByCaller{OwnedByCaller: true}, IncludeEnded: true}))
	if err != nil || len(list.Msg.GetDevSessions()) != 3 {
		t.Fatalf("own sessions %v %v, want s1, s3 and s4", list, err)
	}
	ended, err := memberByKey.DevSession.ListDevSessions(ctx, connect.NewRequest(&sandrunv1.ListDevSessionsRequest{OrganizationId: w.org.ID,
		States: []sandrunv1.RequestState{sandrunv1.RequestState_REQUEST_STATE_ENDED}}))
	if err != nil {
		t.Fatal(err)
	}
	// s3 is CANCELED, not ENDED: it is the control that fails the assertion
	// when the state filter stops excluding it.
	var gotEnded []string
	for _, session := range ended.Msg.GetDevSessions() {
		if session.GetState() != sandrunv1.RequestState_REQUEST_STATE_ENDED {
			t.Fatalf("ended listing has session %s in state %v, want ENDED", session.GetDevSessionId(), session.GetState())
		}
		gotEnded = append(gotEnded, session.GetDevSessionId())
	}
	wantEnded := []string{s1.GetDevSessionId(), s2.GetDevSessionId(), s4.GetDevSessionId()}
	slices.Sort(gotEnded)
	slices.Sort(wantEnded)
	if !slices.Equal(gotEnded, wantEnded) {
		t.Fatalf("ended sessions = %v, want exactly s1, s2 and s4 %v (s3 %s is CANCELED)", gotEnded, wantEnded, s3.GetDevSessionId())
	}
	unspecified, err := memberByKey.DevSession.ListDevSessions(ctx, connect.NewRequest(&sandrunv1.ListDevSessionsRequest{OrganizationId: w.org.ID,
		States: []sandrunv1.RequestState{sandrunv1.RequestState_REQUEST_STATE_UNSPECIFIED}, IncludeEnded: true}))
	if err != nil || len(unspecified.Msg.GetDevSessions()) != 0 {
		t.Fatalf("sessions with unspecified state %v %v", unspecified, err)
	}
	open, err := w.env.User(w.org.Member).DevSession.ListDevSessions(ctx, connect.NewRequest(&sandrunv1.ListDevSessionsRequest{OrganizationId: w.org.ID}))
	if err != nil {
		t.Fatalf("list open sessions: %v", err)
	}
	if len(open.Msg.GetDevSessions()) != 0 {
		t.Fatalf("open sessions %v", open)
	}
	profiles, err := memberByKey.DevSession.ListDevSessionProfiles(ctx, connect.NewRequest(&sandrunv1.ListDevSessionProfilesRequest{OrganizationId: w.org.ID}))
	if err != nil || len(profiles.Msg.GetProfiles()) != 1 || profiles.Msg.GetProfiles()[0].GetWorkspacePath() != "/home/dev/work" {
		t.Fatalf("profiles %v %v", profiles, err)
	}
}

func TestDevSessionListOwnerFilters(t *testing.T) {
	t.Parallel()
	w := newWorkWorld(t, devsession.Timing{})
	ctx := t.Context()
	member := w.env.User(w.org.Member)
	profileID := w.createProfile(t, devProfileProto("linux-dev", 0, 0))
	memberSession := w.createSession(t, member, profileID).GetDevSessionId()
	adminSession := w.createSession(t, w.env.User(w.org.Admin), profileID).GetDevSessionId()

	for _, tc := range []struct {
		name    string
		request *sandrunv1.ListDevSessionsRequest
		wantIDs []string
		wantErr string
	}{
		{
			name:    "NUL in explicit owner",
			request: &sandrunv1.ListDevSessionsRequest{Owner: &sandrunv1.ListDevSessionsRequest_OwnerUserId{OwnerUserId: w.org.Member + "\x00"}},
			wantErr: "invalid owner_user_id: must not contain NUL",
		},
		{
			name:    "empty explicit owner",
			request: &sandrunv1.ListDevSessionsRequest{Owner: &sandrunv1.ListDevSessionsRequest_OwnerUserId{}},
			wantErr: "invalid owner_user_id: is empty",
		},
		{
			name:    "explicit opaque owner",
			request: &sandrunv1.ListDevSessionsRequest{Owner: &sandrunv1.ListDevSessionsRequest_OwnerUserId{OwnerUserId: w.org.Admin}},
			wantIDs: []string{adminSession},
		},
		{
			name:    "owned by caller",
			request: &sandrunv1.ListDevSessionsRequest{Owner: &sandrunv1.ListDevSessionsRequest_OwnedByCaller{OwnedByCaller: true}},
			wantIDs: []string{memberSession},
		},
		{
			name:    "no owner filter",
			request: &sandrunv1.ListDevSessionsRequest{},
			wantIDs: []string{memberSession, adminSession},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tc.request.OrganizationId = w.org.ID
			tc.request.IncludeEnded = true
			resp, err := member.DevSession.ListDevSessions(ctx, connect.NewRequest(tc.request))
			if tc.wantErr != "" {
				wantCode(t, tc.name, err, connect.CodeInvalidArgument)
				if got := err.(*connect.Error).Message(); got != tc.wantErr {
					t.Fatalf("error message = %q, want %q", got, tc.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			var gotIDs []string
			for _, session := range resp.Msg.GetDevSessions() {
				gotIDs = append(gotIDs, session.GetDevSessionId())
			}
			slices.Sort(gotIDs)
			slices.Sort(tc.wantIDs)
			if !slices.Equal(gotIDs, tc.wantIDs) {
				t.Fatalf("session IDs = %v, want %v", gotIDs, tc.wantIDs)
			}
		})
	}
}

func keyLastUsed(t *testing.T, env *testenv.Env, keyID string) *time.Time {
	t.Helper()
	var used *time.Time
	if err := env.DB.Pool.QueryRow(t.Context(), "SELECT last_used_time FROM api_keys WHERE api_key_id = $1", keyID).Scan(&used); err != nil {
		t.Fatal(err)
	}
	return used
}

func TestDevSessionAPIKeyUseWriteFailure(t *testing.T) {
	t.Parallel()
	w := newWorkWorld(t, devsession.Timing{})
	profileID := w.createProfile(t, devProfileProto("linux-dev", 0, 0))
	keyID, key := w.env.NewAPIKey(w.org.ID, w.org.Member)
	_, err := w.env.DB.Pool.Exec(t.Context(), `CREATE FUNCTION fail_last_use() RETURNS trigger LANGUAGE plpgsql AS $$
		BEGIN RAISE EXCEPTION 'test last use write failure'; END; $$;
		CREATE TRIGGER fail_last_use BEFORE UPDATE OF last_used_time ON api_keys
		FOR EACH ROW EXECUTE FUNCTION fail_last_use();`)
	if err != nil {
		t.Fatal(err)
	}

	session := w.createSession(t, w.env.Bearer(key), profileID)
	if got := w.session(t, session.GetDevSessionId()).GetOwnerUserId(); got != w.org.Member {
		t.Fatalf("persisted session owner = %q, want %q", got, w.org.Member)
	}
	if got := keyLastUsed(t, w.env, keyID); got != nil {
		t.Fatalf("last use after a failed write = %v, want nil", got)
	}
	if !strings.Contains(w.env.Logs.String(), "api_key_last_use_write_failed") {
		t.Fatal("missing last use write failure log")
	}

	if _, err := w.env.DB.Pool.Exec(t.Context(), "DROP TRIGGER fail_last_use ON api_keys"); err != nil {
		t.Fatal(err)
	}
	w.env.Clock.Advance(time.Second)
	want := w.env.Clock.Now()
	if _, err := w.env.Bearer(key).DevSession.ListDevSessions(t.Context(), connect.NewRequest(&sandrunv1.ListDevSessionsRequest{
		OrganizationId: w.org.ID,
	})); err != nil {
		t.Fatal(err)
	}
	if got := keyLastUsed(t, w.env, keyID); got == nil || !got.Equal(want) {
		t.Fatalf("last use after recovery = %v, want %v", got, want)
	}
}

func TestDevSessionPerUserLimit(t *testing.T) {
	t.Parallel()
	w := newWorkWorld(t, devsession.Timing{})
	ctx := context.Background()
	profileID := w.createProfile(t, devProfileProto("linux-dev", 0, 0))
	if _, err := w.env.User(w.org.Admin).Organization.UpdateOrganizationSettings(ctx, connect.NewRequest(&sandrunv1.UpdateOrganizationSettingsRequest{
		OrganizationId: w.org.ID, Settings: &sandrunv1.OrganizationSettings{MaxDevSessionsPerUser: proto.Int32(1)},
		UpdateMask: &fieldmaskpb.FieldMask{Paths: []string{"max_dev_sessions_per_user"}}})); err != nil {
		t.Fatal(err)
	}
	member := w.env.User(w.org.Member)
	s1 := w.createSession(t, member, profileID)
	_, err := member.DevSession.CreateDevSession(ctx, connect.NewRequest(&sandrunv1.CreateDevSessionRequest{OrganizationId: w.org.ID, RunnerProfileId: profileID}))
	wantCode(t, "second session", err, connect.CodeResourceExhausted)
	// Other users have their own count.
	w.createSession(t, w.env.User(w.org.Admin), profileID)
	if _, err := member.DevSession.DeleteDevSession(ctx, connect.NewRequest(&sandrunv1.DeleteDevSessionRequest{OrganizationId: w.org.ID, DevSessionId: s1.GetDevSessionId()})); err != nil {
		t.Fatal(err)
	}
	w.createSession(t, member, profileID)
	for name, req := range map[string]*sandrunv1.CreateDevSessionRequest{
		"long label":   {OrganizationId: w.org.ID, RunnerProfileId: profileID, Label: strings.Repeat("l", 101)},
		"bad profile":  {OrganizationId: w.org.ID, RunnerProfileId: "x"},
		"control char": {OrganizationId: w.org.ID, RunnerProfileId: profileID, Label: "a\x01"},
	} {
		_, err := w.env.User(w.org.Owner).DevSession.CreateDevSession(ctx, connect.NewRequest(req))
		wantCode(t, name, err, connect.CodeInvalidArgument)
	}
	_, err = w.env.User(w.org.Owner).DevSession.CreateDevSession(ctx, connect.NewRequest(&sandrunv1.CreateDevSessionRequest{OrganizationId: w.org.ID, RunnerProfileId: api.NewID()}))
	wantCode(t, "unknown profile", err, connect.CodeNotFound)
	gh := devProfileProto("linux-ci", 0, 0)
	gh.WorkloadKind, gh.WorkspacePath = sandrunv1.WorkloadKind_WORKLOAD_KIND_GITHUB_JOB, ""
	ghID := w.createProfile(t, gh)
	_, err = w.env.User(w.org.Owner).DevSession.CreateDevSession(ctx, connect.NewRequest(&sandrunv1.CreateDevSessionRequest{OrganizationId: w.org.ID, RunnerProfileId: ghID}))
	wantCode(t, "GITHUB_JOB profile", err, connect.CodeInvalidArgument)
}

// TestDevSessionEnds covers the end reasons of the runner lifecycle.
func TestDevSessionEnds(t *testing.T) {
	t.Parallel()
	// The lifecycle includes a Windows runner, so WINDOWS profiles may route work.
	w := newWindowsWorkWorld(t, devsession.Timing{})
	profileID := w.createProfile(t, devProfileProto("linux-dev", 0, 0))
	member := w.env.User(w.org.Member)
	sandboxOf := func(s *sandrunv1.DevSession) string { return w.runner(t, s.GetRunnerId()).GetOwnsandSandboxId() }

	// An OwnSand TTL ends the session normally.
	s := w.createSession(t, member, profileID)
	s = w.waitState(t, s.GetDevSessionId(), sandrunv1.RequestState_REQUEST_STATE_RUNNING)
	w.fake.EndSandbox(w.osOrg, sandboxOf(s), ownsandv1.SandboxEndReason_SANDBOX_END_REASON_IDLE_TTL_EXPIRED, ownsandv1.SandboxState_SANDBOX_STATE_DELETED)
	s = w.waitState(t, s.GetDevSessionId(), sandrunv1.RequestState_REQUEST_STATE_ENDED)
	r := w.runner(t, s.GetRunnerId())
	if s.GetEndReason() != sandrunv1.RequestEndReason_REQUEST_END_REASON_SESSION_TTL_EXPIRED || r.GetState() != sandrunv1.RunnerState_RUNNER_STATE_DELETED ||
		r.GetEndReason() != sandrunv1.RunnerEndReason_RUNNER_END_REASON_SANDBOX_ENDED || r.GetOwnsandEndReason() != "IDLE_TTL_EXPIRED" {
		t.Fatalf("ttl end %v %v", s, r)
	}

	// Another OwnSand end loses the runner.
	s = w.createSession(t, member, profileID)
	s = w.waitState(t, s.GetDevSessionId(), sandrunv1.RequestState_REQUEST_STATE_RUNNING)
	w.fake.EndSandbox(w.osOrg, sandboxOf(s), ownsandv1.SandboxEndReason_SANDBOX_END_REASON_LOST_ON_DEVICE, ownsandv1.SandboxState_SANDBOX_STATE_FAILED)
	s = w.waitState(t, s.GetDevSessionId(), sandrunv1.RequestState_REQUEST_STATE_FAILED)
	if s.GetEndReason() != sandrunv1.RequestEndReason_REQUEST_END_REASON_RUNNER_LOST || w.runner(t, s.GetRunnerId()).GetState() != sandrunv1.RunnerState_RUNNER_STATE_FAILED {
		t.Fatalf("lost %v", s)
	}

	// No device can run the profile.
	w.fake.Update(w.osOrg, func(o *ownsandfake.Org) {
		o.CreateError = connect.NewWireError(connect.CodeFailedPrecondition, errors.New("no eligible device"))
	})
	s = w.createSession(t, member, profileID)
	s = w.waitState(t, s.GetDevSessionId(), sandrunv1.RequestState_REQUEST_STATE_FAILED)
	if s.GetEndReason() != sandrunv1.RequestEndReason_REQUEST_END_REASON_NO_ELIGIBLE_DEVICE {
		t.Fatalf("no device %v", s)
	}
	w.fake.Update(w.osOrg, func(o *ownsandfake.Org) { o.CreateError = nil })

	// Workspace preparation fails on a Windows runner. Each failure deletes
	// the sandbox and returns the session to the queue; the third one fails it.
	windowsProfile := devProfileProto("windows-dev", 0, 0)
	windowsProfile.GuestOs = sandrunv1.GuestOs_GUEST_OS_WINDOWS
	w.useFakeWindowsTemplate(windowsProfile)
	windowsProfile.WorkspacePath = `C:\work`
	windowsProfileID := w.createProfile(t, windowsProfile)
	preparing := make(chan struct{}, 1)
	failPreparation := make(chan struct{})
	w.fake.SetExec(func(ctx context.Context, sandboxID string, p ownsand.ExecParams) (*ownsand.ExecResult, error) {
		select {
		case preparing <- struct{}{}:
		default:
		}
		select {
		case <-failPreparation:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
		code := int64(1)
		return &ownsand.ExecResult{ExecID: p.ExecID, Kind: ownsand.ExecResultExited, ExitCode: &code}, nil
	}, nil)
	before := make(map[string]struct{})
	for _, sb := range w.fake.Sandboxes(w.osOrg) {
		before[sb.GetSandboxId()] = struct{}{}
	}
	s = w.createSession(t, member, windowsProfileID)
	if s.GetQueuedAt() == nil {
		t.Fatal("created Windows dev session has no queue timestamp")
	}
	originalQueueTime := s.GetQueuedAt().AsTime()
	w.waitState(t, s.GetDevSessionId(), sandrunv1.RequestState_REQUEST_STATE_STARTING)
	// The session is STARTING while its runner is still CREATING. Advance the
	// clock only after preparation began: the test start timeout is one
	// minute, so a CREATING runner would fail with sandbox_start_timeout
	// instead of prepare_failed.
	select {
	case <-preparing:
	case <-time.After(15 * time.Second):
		t.Fatal("timed out waiting for the first workspace preparation")
	}
	// Hold off the next sandbox so the first requeue stays observable.
	w.fake.Update(w.osOrg, func(o *ownsandfake.Org) {
		o.CreateError = connect.NewWireError(connect.CodeUnavailable, errors.New("full"))
	})
	w.env.Clock.Advance(time.Minute)
	close(failPreparation)
	queued := w.waitState(t, s.GetDevSessionId(), sandrunv1.RequestState_REQUEST_STATE_QUEUED)
	if got := queued.GetQueuedAt().AsTime(); !got.Equal(originalQueueTime) {
		t.Fatalf("queue timestamp after first failed start = %v, want %v", got, originalQueueTime)
	}
	if got := workRequest(t, w, s.GetDevSessionId()).GetStartAttempts(); got != 1 {
		t.Fatalf("start attempts while requeued = %d, want 1", got)
	}
	w.fake.Update(w.osOrg, func(o *ownsandfake.Org) { o.CreateError = nil })

	s = w.waitState(t, s.GetDevSessionId(), sandrunv1.RequestState_REQUEST_STATE_FAILED)
	req := workRequest(t, w, s.GetDevSessionId())
	if s.GetEndReason() != sandrunv1.RequestEndReason_REQUEST_END_REASON_RUNNER_START_FAILED || req.GetStartAttempts() != 3 ||
		s.GetStartedAt() != nil || req.GetStartedAt() != nil {
		t.Fatalf("start failures %v %v", s, req)
	}
	if sessionTime, requestTime := s.GetQueuedAt().AsTime(), req.GetQueuedAt().AsTime(); !sessionTime.Equal(originalQueueTime) || !requestTime.Equal(originalQueueTime) {
		t.Fatalf("queue timestamps after all failed starts: session %v, request %v, want %v", sessionTime, requestTime, originalQueueTime)
	}
	pending := make(map[string]ownsandv1.SandboxState)
	wantFailedRunners := make(map[string]int)
	for _, sb := range w.fake.Sandboxes(w.osOrg) {
		if _, exists := before[sb.GetSandboxId()]; !exists {
			pending[sb.GetSandboxId()] = sb.GetState()
			runner := w.runner(t, sb.GetLabels()["sandrun.runner-id"])
			wantFailedRunners[runner.GetRunnerId()] = 1
			if runner.GetRequestId() != s.GetDevSessionId() || runner.GetGuestOs() != sandrunv1.GuestOs_GUEST_OS_WINDOWS ||
				runner.GetState() != sandrunv1.RunnerState_RUNNER_STATE_FAILED || runner.GetEndReason() != sandrunv1.RunnerEndReason_RUNNER_END_REASON_START_FAILED {
				t.Fatalf("Windows preparation failure runner: %v", runner)
			}
		}
	}
	if len(pending) != 3 {
		t.Fatalf("%d new sandboxes for 3 attempts", len(pending))
	}
	defer func() {
		if len(pending) != 0 {
			t.Errorf("sandboxes awaiting deletion with their last observed states: %v", pending)
		}
	}()
	// The driver commits FAILED before it deletes the final sandbox.
	eventually(t, "all failed-start sandboxes to be deleted", func() bool {
		for _, sb := range w.fake.Sandboxes(w.osOrg) {
			id := sb.GetSandboxId()
			if _, tracked := pending[id]; !tracked {
				continue
			}
			if state := sb.GetState(); state == ownsandv1.SandboxState_SANDBOX_STATE_DELETED {
				delete(pending, id)
			} else {
				pending[id] = state
			}
		}
		return len(pending) == 0
	})
	// Each of the three attempt runners logs exactly one preparation failure;
	// no other runner and no repeated record may satisfy the check.
	if got := countRunnerLogRecords(w.env.Logs.String(), "runner_start_failure", "prepare_failed"); !maps.Equal(got, wantFailedRunners) {
		t.Fatalf("runner_start_failure records with cause prepare_failed per runner = %v, want exactly one for each of %v", got, wantFailedRunners)
	}
	w.fake.SetExec(nil, nil)

	// The maximum queue wait ends a session that never got capacity.
	w.fake.Update(w.osOrg, func(o *ownsandfake.Org) {
		o.CreateError = connect.NewWireError(connect.CodeUnavailable, errors.New("full"))
	})
	s = w.createSession(t, member, profileID)
	staysCtx(t, "queued", func(ctx context.Context) (bool, error) {
		session, err := w.sessionCtx(ctx, s.GetDevSessionId())
		return session.GetState() == sandrunv1.RequestState_REQUEST_STATE_QUEUED, err
	})
	w.env.Clock.Advance(time.Hour)
	s = w.waitState(t, s.GetDevSessionId(), sandrunv1.RequestState_REQUEST_STATE_EXPIRED)
	if s.GetEndReason() != sandrunv1.RequestEndReason_REQUEST_END_REASON_MAX_QUEUE_WAIT {
		t.Fatalf("expired %v", s)
	}
}

// countRunnerLogRecords decodes the JSON log lines and counts, per runner ID,
// the records whose message is msg and whose cause attribute is cause. Lines
// that are not JSON objects are ignored. A substring count would also match
// the cause on another event, another runner or a repeated record.
func countRunnerLogRecords(logs, msg, cause string) map[string]int {
	counts := make(map[string]int)
	for line := range strings.SplitSeq(logs, "\n") {
		var record struct {
			Message  string `json:"msg"`
			RunnerID string `json:"runner_id"`
			Cause    string `json:"cause"`
		}
		if json.Unmarshal([]byte(line), &record) == nil && record.Message == msg && record.Cause == cause {
			counts[record.RunnerID]++
		}
	}
	return counts
}

func TestCountRunnerLogRecords(t *testing.T) {
	t.Parallel()
	record := func(msg, runner, cause string) string {
		return fmt.Sprintf(`{"level":"WARN","msg":%q,"runner_id":%q,"organization_id":"org","cause":%q}`, msg, runner, cause)
	}
	wantRunners := map[string]int{"r1": 1, "r2": 1, "r3": 1}
	for name, tc := range map[string]struct {
		logs string
		want map[string]int
	}{
		"one record per runner": {
			logs: strings.Join([]string{record("runner_start_failure", "r1", "prepare_failed"), "not json", record("runner_start_failure", "r2", "prepare_failed"), record("runner_start_failure", "r3", "prepare_failed")}, "\n"),
			want: wantRunners,
		},
		"duplicate record": {
			logs: strings.Join([]string{record("runner_start_failure", "r1", "prepare_failed"), record("runner_start_failure", "r1", "prepare_failed"), record("runner_start_failure", "r2", "prepare_failed")}, "\n"),
			want: map[string]int{"r1": 2, "r2": 1},
		},
		"missing record": {
			logs: strings.Join([]string{record("runner_start_failure", "r1", "prepare_failed"), record("runner_start_failure", "r2", "prepare_failed")}, "\n"),
			want: map[string]int{"r1": 1, "r2": 1},
		},
		"other event with the same cause": {
			logs: strings.Join([]string{record("warm_runner_fill_stopped", "r1", "prepare_failed"), record("runner_start_failure", "r2", "prepare_failed")}, "\n"),
			want: map[string]int{"r2": 1},
		},
		"other cause": {
			logs: record("runner_start_failure", "r1", "sandbox_start_timeout"),
			want: map[string]int{},
		},
		"unexpected runner": {
			logs: strings.Join([]string{record("runner_start_failure", "r1", "prepare_failed"), record("runner_start_failure", "other", "prepare_failed")}, "\n"),
			want: map[string]int{"r1": 1, "other": 1},
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			if got := countRunnerLogRecords(tc.logs, "runner_start_failure", "prepare_failed"); !maps.Equal(got, tc.want) {
				t.Fatalf("counts = %v, want %v", got, tc.want)
			}
			if got := maps.Equal(countRunnerLogRecords(tc.logs, "runner_start_failure", "prepare_failed"), wantRunners); got != (name == "one record per runner") {
				t.Fatalf("matches the expected runners = %v for %q", got, name)
			}
		})
	}
}

func (w *workWorld) runningSession(t *testing.T) (*sandrunv1.DevSession, string) {
	t.Helper()
	profileID := w.createProfile(t, devProfileProto("linux-dev", 0, 0))
	s := w.createSession(t, w.env.User(w.org.Member), profileID)
	s = w.waitState(t, s.GetDevSessionId(), sandrunv1.RequestState_REQUEST_STATE_RUNNING)
	return s, w.runner(t, s.GetRunnerId()).GetOwnsandSandboxId()
}

func collectExec(t *testing.T, stream interface {
	Receive() bool
	Err() error
}, msg func() *sandrunv1.DevSessionExecEvent) ([]*sandrunv1.DevSessionExecEvent, error) {
	var out []*sandrunv1.DevSessionExecEvent
	for stream.Receive() {
		out = append(out, msg())
	}
	return out, stream.Err()
}

func newDevSessionMetricWorld(t *testing.T, timing devsession.Timing) (*workWorld, *sdkmetric.ManualReader) {
	t.Helper()
	reader := sdkmetric.NewManualReader()
	provider := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	t.Cleanup(func() {
		if err := provider.Shutdown(context.Background()); err != nil {
			t.Error(err)
		}
	})
	fake := ownsandfake.New()
	w := newWorkWorldWithOptions(t, fake, layers.Options{OwnSand: fake, DevSessionTiming: timing},
		func(o *app.Options) { o.Metrics = provider })
	return w, reader
}

func assertExitedDevSessionExecs(t *testing.T, reader *sdkmetric.ManualReader, want uint64) {
	t.Helper()
	assertWorkMetric(t, reader, "sandrun_dev_session_execs", attribute.NewSet(
		attribute.String("guest_os", "LINUX"), attribute.String("result", "exited")), want, 0)
}

func TestDevSessionExecResumeOffsets(t *testing.T) {
	t.Parallel()
	w, reader := newDevSessionMetricWorld(t, devsession.Timing{})
	s, _ := w.runningSession(t)
	ctx := t.Context()
	client := w.env.User(w.org.Member).DevSession
	execID := api.NewID()
	code := int64(3)
	emit := func(onEvent func(ownsand.ExecEvent) error, events ...ownsand.ExecEvent) (*ownsand.ExecResult, error) {
		for _, ev := range events {
			if err := onEvent(ev); err != nil {
				return nil, err
			}
		}
		return &ownsand.ExecResult{ExecID: execID, Kind: ownsand.ExecResultExited, ExitCode: &code}, nil
	}
	w.fake.SetExec(func(_ context.Context, _ string, p ownsand.ExecParams) (*ownsand.ExecResult, error) {
		return emit(p.OnEvent,
			ownsand.ExecEvent{Kind: ownsand.ExecEventStderr, Data: []byte("warn")},
			ownsand.ExecEvent{Kind: ownsand.ExecEventOutputTruncated, MissingStdout: ownsand.ByteRange{To: 20}},
		)
	}, func(_ context.Context, _, id string, p ownsand.AttachParams) (*ownsand.ExecResult, error) {
		if id != execID {
			return nil, fmt.Errorf("attach exec ID = %s, want %s", id, execID)
		}
		switch {
		case p.StdoutOffset == 10 && p.StderrOffset == 30:
			return emit(p.OnEvent,
				ownsand.ExecEvent{Kind: ownsand.ExecEventOutputTruncated, MissingStdout: ownsand.ByteRange{From: 10, To: 20}},
				ownsand.ExecEvent{Kind: ownsand.ExecEventStdout, Offset: 20, Data: []byte("data")},
				ownsand.ExecEvent{Kind: ownsand.ExecEventOutputTruncated, MissingStderr: ownsand.ByteRange{From: 30, To: 40}},
			)
		case p.StdoutOffset == 20 && p.StderrOffset == 30:
			return emit(p.OnEvent, ownsand.ExecEvent{Kind: ownsand.ExecEventStderr, Offset: p.StderrOffset, Data: []byte("next")})
		case p.StdoutOffset == 100 && p.StderrOffset == 300:
			return emit(p.OnEvent, ownsand.ExecEvent{
				Kind:          ownsand.ExecEventOutputTruncated,
				MissingStdout: ownsand.ByteRange{From: 100, To: 200},
				MissingStderr: ownsand.ByteRange{From: 300, To: 400},
			})
		default:
			return nil, fmt.Errorf("unexpected attach offsets (%d, %d)", p.StdoutOffset, p.StderrOffset)
		}
	})

	checkEvents := func(t *testing.T, events []*sandrunv1.DevSessionExecEvent, err error, count int) {
		t.Helper()
		if err != nil || len(events) != count || events[count-1].GetExited().GetExitCode() != code {
			t.Fatalf("events = %v, err = %v, want %d events ending with exit code %d", events, err, count, code)
		}
	}
	checkGap := func(t *testing.T, ev *sandrunv1.DevSessionExecEvent, stdout, stderr int64) *sandrunv1.DevSessionExecOutputTruncated {
		t.Helper()
		gap := ev.GetOutputTruncated()
		if gap == nil || gap.GetStdoutOffset() != stdout || gap.GetStderrOffset() != stderr {
			t.Errorf("truncation = %v, want offsets (%d, %d)", gap, stdout, stderr)
		}
		return gap
	}
	checkOutput := func(t *testing.T, output *sandrunv1.DevSessionExecOutput, offset int64, data string) {
		t.Helper()
		if output.GetOffset() != offset || string(output.GetData()) != data {
			t.Errorf("output = %v, want %q at offset %d", output, data, offset)
		}
	}
	attach := func(t *testing.T, stdout, stderr int64, count int) []*sandrunv1.DevSessionExecEvent {
		t.Helper()
		stream, err := client.AttachDevSessionExec(ctx, connect.NewRequest(&sandrunv1.AttachDevSessionExecRequest{
			OrganizationId: w.org.ID, DevSessionId: s.GetDevSessionId(), ExecId: strings.ToUpper(execID),
			StdoutOffset: stdout, StderrOffset: stderr,
		}))
		if err != nil {
			t.Fatal(err)
		}
		events, err := collectExec(t, stream, func() *sandrunv1.DevSessionExecEvent { return stream.Msg().GetEvent() })
		checkEvents(t, events, err, count)
		return events
	}

	t.Run("fresh exec", func(t *testing.T) {
		stream, err := client.ExecDevSession(ctx, connect.NewRequest(&sandrunv1.ExecDevSessionRequest{
			OrganizationId: w.org.ID, DevSessionId: s.GetDevSessionId(), ExecId: execID, Command: []string{"make", "test"},
		}))
		if err != nil {
			t.Fatal(err)
		}
		events, err := collectExec(t, stream, func() *sandrunv1.DevSessionExecEvent { return stream.Msg().GetEvent() })
		checkEvents(t, events, err, 3)
		checkOutput(t, events[0].GetStderr(), 0, "warn")
		checkGap(t, events[1], 20, 4)
	})
	t.Run("attach and resume", func(t *testing.T) {
		events := attach(t, 10, 30, 4)
		firstGap := checkGap(t, events[0], 20, 30)
		checkOutput(t, events[1].GetStdout(), 20, "data")
		checkGap(t, events[2], 24, 40)

		resumed := attach(t, firstGap.GetStdoutOffset(), firstGap.GetStderrOffset(), 2)
		checkOutput(t, resumed[0].GetStderr(), 30, "next")
	})
	t.Run("both streams", func(t *testing.T) {
		events := attach(t, 100, 300, 2)
		checkGap(t, events[0], 200, 400)
	})
	assertExitedDevSessionExecs(t, reader, 1)
}

func TestDevSessionExecGuestTimestamps(t *testing.T) {
	t.Parallel()
	w := newWorkWorld(t, devsession.Timing{})
	s, _ := w.runningSession(t)
	start := time.Date(2024, time.January, 1, 0, 0, 0, 123456789, time.UTC)
	end := time.Date(2024, time.January, 1, 0, 0, 2, 987654321, time.UTC)
	epoch := time.Unix(0, 0).UTC()
	for _, tc := range []struct {
		name               string
		start, end         *time.Time
		wantStart, wantEnd *timestamppb.Timestamp
	}{
		{"nanoseconds", &start, &end, &timestamppb.Timestamp{Seconds: 1704067200, Nanos: 123456789}, &timestamppb.Timestamp{Seconds: 1704067202, Nanos: 987654321}},
		{"epoch-without-end", &epoch, nil, &timestamppb.Timestamp{}, nil},
		{"epoch-without-start", nil, &epoch, nil, &timestamppb.Timestamp{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			execID := api.NewID()
			const stdout, stderr = "hello", "late"
			started := ownsand.ExecEvent{Kind: ownsand.ExecEventStarted, ExecID: execID, StartTime: tc.start}
			code := int64(3)
			exited := ownsand.ExecResult{ExecID: execID, Kind: ownsand.ExecResultExited, ExitCode: &code, EndTime: tc.end, TimedOut: true}
			w.fake.SetExec(func(_ context.Context, _ string, p ownsand.ExecParams) (*ownsand.ExecResult, error) {
				for _, ev := range []ownsand.ExecEvent{
					started,
					{Kind: ownsand.ExecEventStdout, ExecID: execID, Data: []byte(stdout)},
					{Kind: ownsand.ExecEventStderr, ExecID: execID, Data: []byte(stderr)},
				} {
					if err := p.OnEvent(ev); err != nil {
						return nil, err
					}
				}
				return &exited, nil
			}, func(_ context.Context, _, id string, p ownsand.AttachParams) (*ownsand.ExecResult, error) {
				if id != execID || p.StdoutOffset != int64(len(stdout)) || p.StderrOffset != int64(len(stderr)) {
					return nil, errors.New("attach did not resume the completed exec at the consumed offsets")
				}
				if err := p.OnEvent(started); err != nil {
					return nil, err
				}
				return &exited, nil
			})
			check := func(events []*sandrunv1.DevSessionExecEvent) {
				t.Helper()
				gotStart := events[0].GetStarted()
				gotEnd := events[len(events)-1].GetExited()
				if gotStart.GetExecId() != execID || !proto.Equal(gotStart.GetStartTime(), tc.wantStart) {
					t.Errorf("started = %v, want exec %s and time %v", gotStart, execID, tc.wantStart)
				}
				if gotEnd.GetExitCode() != code || !gotEnd.GetTimedOut() || !proto.Equal(gotEnd.GetEndTime(), tc.wantEnd) {
					t.Errorf("exited = %v, want exit code %d, timed_out and time %v", gotEnd, code, tc.wantEnd)
				}
			}

			ctx := t.Context()
			owner := w.env.User(w.org.Member)
			stream, err := owner.DevSession.ExecDevSession(ctx, connect.NewRequest(&sandrunv1.ExecDevSessionRequest{
				OrganizationId: w.org.ID, DevSessionId: s.GetDevSessionId(), ExecId: execID, Command: []string{"make", "test"},
			}))
			if err != nil {
				t.Fatal(err)
			}
			events, err := collectExec(t, stream, func() *sandrunv1.DevSessionExecEvent { return stream.Msg().GetEvent() })
			if err != nil || len(events) != 4 || string(events[1].GetStdout().GetData()) != stdout || string(events[2].GetStderr().GetData()) != stderr {
				t.Fatalf("exec events = %v, err = %v", events, err)
			}
			check(events)

			attach, err := w.env.User(w.org.Member).DevSession.AttachDevSessionExec(ctx, connect.NewRequest(&sandrunv1.AttachDevSessionExecRequest{
				OrganizationId: w.org.ID, DevSessionId: s.GetDevSessionId(), ExecId: execID,
				StdoutOffset: int64(len(events[1].GetStdout().GetData())), StderrOffset: int64(len(events[2].GetStderr().GetData())),
			}))
			if err != nil {
				t.Fatal(err)
			}
			events, err = collectExec(t, attach, func() *sandrunv1.DevSessionExecEvent { return attach.Msg().GetEvent() })
			if err != nil || len(events) != 2 {
				t.Fatalf("attach events = %v, err = %v", events, err)
			}
			check(events)
		})
	}
}

// devSessionExecFixtureTimeout bounds each client wait in TestDevSessionExec
// for a rotated exec response and for the attachments that follow it.
const devSessionExecFixtureTimeout = 5 * time.Second

func TestDevSessionExec(t *testing.T) {
	t.Parallel()
	w, reader := newDevSessionMetricWorld(t, devsession.Timing{StreamLimit: 600 * time.Millisecond, KeepaliveInterval: 150 * time.Millisecond})
	ctx := context.Background()
	s, _ := w.runningSession(t)
	var mu sync.Mutex
	var got ownsand.ExecParams
	rotatedID := api.NewID()
	var attachments atomic.Int32
	attachReady := make(chan struct{})
	w.fake.SetExec(func(ctx context.Context, id string, p ownsand.ExecParams) (*ownsand.ExecResult, error) {
		mu.Lock()
		got = p
		mu.Unlock()
		if p.Command[0] == "mkdir" {
			code := int64(0)
			return &ownsand.ExecResult{ExecID: p.ExecID, Kind: ownsand.ExecResultExited, ExitCode: &code}, nil
		}
		if p.Command[0] == "sleep" {
			for _, ev := range []ownsand.ExecEvent{
				{Kind: ownsand.ExecEventStdout, Offset: 0, Data: []byte("hello")},
				{Kind: ownsand.ExecEventStderr, Offset: 0, Data: []byte("ok")},
			} {
				if err := p.OnEvent(ev); err != nil {
					return nil, err
				}
			}
			<-ctx.Done()
			return nil, ctx.Err()
		}
		_ = p.OnEvent(ownsand.ExecEvent{Kind: ownsand.ExecEventStarted, ExecID: p.ExecID})
		_ = p.OnEvent(ownsand.ExecEvent{Kind: ownsand.ExecEventStdout, ExecID: p.ExecID, Offset: 0, Data: []byte("hello")})
		code := int64(3)
		return &ownsand.ExecResult{ExecID: p.ExecID, Kind: ownsand.ExecResultExited, ExitCode: &code}, nil
	}, func(ctx context.Context, id, execID string, p ownsand.AttachParams) (*ownsand.ExecResult, error) {
		if execID != rotatedID || p.StdoutOffset != 5 || p.StderrOffset != 2 {
			return nil, fmt.Errorf("attach got exec %s at offsets (%d, %d), want exec %s at (5, 2)", execID, p.StdoutOffset, p.StderrOffset, rotatedID)
		}
		if err := p.OnEvent(ownsand.ExecEvent{Kind: ownsand.ExecEventStderr, ExecID: execID, Offset: p.StderrOffset, Data: []byte("late")}); err != nil {
			return nil, err
		}
		sig := int32(9)
		if attachments.Add(1) == 2 {
			close(attachReady)
		}
		select {
		case <-attachReady:
			return &ownsand.ExecResult{ExecID: execID, Kind: ownsand.ExecResultExited, Signal: &sig}, nil
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	})
	ownerKeyID, ownerKey := w.env.NewAPIKey(w.org.ID, w.org.Member)
	owner := w.env.Bearer(ownerKey)
	execID := api.NewID()
	stream, err := owner.DevSession.ExecDevSession(ctx, connect.NewRequest(&sandrunv1.ExecDevSessionRequest{OrganizationId: w.org.ID, DevSessionId: s.GetDevSessionId(),
		ExecId: strings.ToUpper(execID), Command: []string{"make", "test"}, Env: map[string]string{"TOKEN": "SECRET-ENV-VALUE"}, WorkingDirectory: "src"}))
	if err != nil {
		t.Fatal(err)
	}
	events, err := collectExec(t, stream, func() *sandrunv1.DevSessionExecEvent { return stream.Msg().GetEvent() })
	if err != nil || len(events) != 3 || events[0].GetStarted() == nil || string(events[1].GetStdout().GetData()) != "hello" || events[2].GetExited().GetExitCode() != 3 {
		t.Fatalf("events %v %v", events, err)
	}
	assertExitedDevSessionExecs(t, reader, 1)
	firstUse := w.env.Clock.Now()
	if got := keyLastUsed(t, w.env, ownerKeyID); got == nil || !got.Equal(firstUse) {
		t.Fatalf("last use after exec admission = %v, want %v", got, firstUse)
	}
	mu.Lock()
	if got.ExecID != execID || got.WorkingDirectory != "/home/dev/work/src" || got.Env["TOKEN"] != "SECRET-ENV-VALUE" {
		t.Fatalf("params %+v", got)
	}
	mu.Unlock()
	if strings.Contains(w.env.Logs.String(), "SECRET-ENV-VALUE") || strings.Contains(w.env.Logs.String(), `"make"`) {
		t.Fatal("the exec environment or command reached the logs")
	}
	if !strings.Contains(w.env.Logs.String(), `"dev_session_exec_ended"`) {
		t.Fatal("no exec end log")
	}

	// A long command: the stream ends with OK and no final event before the
	// limit, with keepalives meanwhile.
	w.env.Clock.Advance(30 * time.Second)
	// The deadline starts right before the call and covers the whole receive
	// loop, so a response the server never closes fails here instead of
	// hanging the test until the package timeout.
	rotationCtx, cancelRotation := context.WithTimeout(t.Context(), devSessionExecFixtureTimeout)
	defer cancelRotation()
	stream, err = owner.DevSession.ExecDevSession(rotationCtx, connect.NewRequest(&sandrunv1.ExecDevSessionRequest{OrganizationId: w.org.ID, DevSessionId: s.GetDevSessionId(),
		ExecId: rotatedID, Command: []string{"sleep", "100"}}))
	if err != nil {
		t.Fatalf("exec rotation: start the rotated exec within %v: %v (context: %v)", devSessionExecFixtureTimeout, err, rotationCtx.Err())
	}
	events, err = collectExec(t, stream, func() *sandrunv1.DevSessionExecEvent { return stream.Msg().GetEvent() })
	if err != nil || rotationCtx.Err() != nil || len(events) < 3 {
		t.Fatalf("exec rotation: the rotated stream did not end with OK within %v: events = %v, err = %v, context: %v",
			devSessionExecFixtureTimeout, events, err, rotationCtx.Err())
	}
	cancelRotation()
	if got := keyLastUsed(t, w.env, ownerKeyID); got == nil || !got.Equal(firstUse) {
		t.Fatalf("last use after repeated exec = %v, want %v", got, firstUse)
	}
	stdout, stderr := events[0].GetStdout(), events[1].GetStderr()
	if string(stdout.GetData()) != "hello" || string(stderr.GetData()) != "ok" {
		t.Fatalf("unexpected output before rotation: %v", events[:2])
	}
	for _, ev := range events[2:] {
		if ev.GetKeepalive() == nil {
			t.Fatalf("non-keepalive event %v", ev)
		}
	}

	assertExitedDevSessionExecs(t, reader, 1)

	// Both attachments receive the retained result at the same time.
	// A fresh deadline bounds both workers. A stalled attach is canceled with
	// it and reported by the worker, so Wait always returns.
	attachCtx, cancelAttach := context.WithTimeout(t.Context(), devSessionExecFixtureTimeout)
	defer cancelAttach()
	var attaching sync.WaitGroup
	for range 2 {
		attaching.Go(func() {
			astream, err := owner.DevSession.AttachDevSessionExec(attachCtx, connect.NewRequest(&sandrunv1.AttachDevSessionExecRequest{
				OrganizationId: w.org.ID, DevSessionId: s.GetDevSessionId(), ExecId: rotatedID,
				StdoutOffset: stdout.GetOffset() + int64(len(stdout.GetData())),
				StderrOffset: stderr.GetOffset() + int64(len(stderr.GetData())),
			}))
			if err != nil {
				t.Errorf("exec attach: start the attachment within %v: %v (context: %v)", devSessionExecFixtureTimeout, err, attachCtx.Err())
				return
			}
			events, err := collectExec(t, astream, func() *sandrunv1.DevSessionExecEvent { return astream.Msg().GetEvent() })
			if err != nil || attachCtx.Err() != nil || len(events) < 2 || events[0].GetStderr().GetOffset() != 2 || events[len(events)-1].GetExited().GetSignal() != 9 {
				t.Errorf("exec attach: the attachment did not finish with the retained result within %v: events = %v, err = %v, context: %v",
					devSessionExecFixtureTimeout, events, err, attachCtx.Err())
			}
		})
	}
	attaching.Wait()
	cancelAttach()
	assertExitedDevSessionExecs(t, reader, 2)

	stream, err = owner.DevSession.ExecDevSession(ctx, connect.NewRequest(&sandrunv1.ExecDevSessionRequest{
		OrganizationId: w.org.ID, DevSessionId: s.GetDevSessionId(), ExecId: api.NewID(), Command: []string{"true"},
	}))
	if err != nil {
		t.Fatal(err)
	}
	events, err = collectExec(t, stream, func() *sandrunv1.DevSessionExecEvent { return stream.Msg().GetEvent() })
	if err != nil || len(events) != 3 || events[2].GetExited() == nil {
		t.Fatalf("new exec %v %v", events, err)
	}
	assertExitedDevSessionExecs(t, reader, 3)

	// Only the owner runs commands, also an organization owner cannot.
	otherKeyID, otherKey := w.env.NewAPIKey(w.org.ID, w.org.Owner)
	stream, err = w.env.Bearer(otherKey).DevSession.ExecDevSession(ctx, connect.NewRequest(&sandrunv1.ExecDevSessionRequest{OrganizationId: w.org.ID, DevSessionId: s.GetDevSessionId(),
		ExecId: api.NewID(), Command: []string{"id"}}))
	if err != nil {
		t.Fatalf("exec as organization owner: %v", err)
	}
	_, err = collectExec(t, stream, func() *sandrunv1.DevSessionExecEvent { return nil })
	wantCode(t, "organization owner execs", err, connect.CodePermissionDenied)
	if got := keyLastUsed(t, w.env, otherKeyID); got != nil {
		t.Fatalf("last use after denied exec = %v, want nil", got)
	}
	for name, req := range map[string]*sandrunv1.ExecDevSessionRequest{
		"bad exec id":   {ExecId: "x", Command: []string{"id"}},
		"empty command": {ExecId: api.NewID()},
	} {
		req.OrganizationId, req.DevSessionId = w.org.ID, s.GetDevSessionId()
		stream, err = owner.DevSession.ExecDevSession(ctx, connect.NewRequest(req))
		if err != nil {
			t.Fatalf("exec %s: %v", name, err)
		}
		_, err = collectExec(t, stream, func() *sandrunv1.DevSessionExecEvent { return nil })
		wantCode(t, name, err, connect.CodeInvalidArgument)
	}
	// A session that is not RUNNING accepts no command.
	if _, err := owner.DevSession.DeleteDevSession(ctx, connect.NewRequest(&sandrunv1.DeleteDevSessionRequest{OrganizationId: w.org.ID, DevSessionId: s.GetDevSessionId()})); err != nil {
		t.Fatal(err)
	}
	stream, err = owner.DevSession.ExecDevSession(ctx, connect.NewRequest(&sandrunv1.ExecDevSessionRequest{OrganizationId: w.org.ID, DevSessionId: s.GetDevSessionId(),
		ExecId: api.NewID(), Command: []string{"id"}}))
	if err != nil {
		t.Fatalf("exec in ended session: %v", err)
	}
	_, err = collectExec(t, stream, func() *sandrunv1.DevSessionExecEvent { return nil })
	wantCode(t, "ended session", err, connect.CodeFailedPrecondition)
}

// collectDevSessionFileRead checks the ordered events of one complete
// ReadDevSessionFile call that started at offset and returns the bytes and the
// snapshot size. A complete read is contiguous chunks, then exactly one end
// event as the last event, then a clean EOF that the caller has already
// checked. A chunk after the end, a repeated end or a missing end is an error.
func collectDevSessionFileRead(offset int64, events []*sandrunv1.ReadDevSessionFileResponse) ([]byte, int64, error) {
	var buf []byte
	next := offset
	for i, m := range events {
		switch {
		case m.GetChunk() != nil:
			c := m.GetChunk()
			if c.GetOffset() != next || len(c.GetData()) > 1<<20 {
				return nil, 0, errors.New("chunk offset")
			}
			buf = append(buf, c.GetData()...)
			next += int64(len(c.GetData()))
		case m.GetEnd() != nil:
			if i != len(events)-1 {
				return nil, 0, fmt.Errorf("end event %d of %d is not the last event", i+1, len(events))
			}
			return buf, m.GetEnd().GetSizeBytes(), nil
		default:
			return nil, 0, fmt.Errorf("event %d has neither a chunk nor an end", i+1)
		}
	}
	return nil, 0, errors.New("the read closed without an end event")
}

func TestCollectDevSessionFileRead(t *testing.T) {
	t.Parallel()
	chunk := func(offset int64, data string) *sandrunv1.ReadDevSessionFileResponse {
		return &sandrunv1.ReadDevSessionFileResponse{Event: &sandrunv1.ReadDevSessionFileResponse_Chunk{
			Chunk: &sandrunv1.DevSessionFileChunk{Offset: offset, Data: []byte(data)}}}
	}
	end := func(size int64) *sandrunv1.ReadDevSessionFileResponse {
		return &sandrunv1.ReadDevSessionFileResponse{Event: &sandrunv1.ReadDevSessionFileResponse_End{
			End: &sandrunv1.DevSessionFileEnd{SizeBytes: size}}}
	}
	for _, tc := range []struct {
		name     string
		offset   int64
		events   []*sandrunv1.ReadDevSessionFileResponse
		wantData string
		wantSize int64
		wantErr  bool
	}{
		{name: "chunks then one end", events: []*sandrunv1.ReadDevSessionFileResponse{chunk(0, "ab"), chunk(2, "cd"), end(4)}, wantData: "abcd", wantSize: 4},
		{name: "resumed offset keeps the snapshot size", offset: 3, events: []*sandrunv1.ReadDevSessionFileResponse{chunk(3, "d"), end(4)}, wantData: "d", wantSize: 4},
		{name: "empty file is only an end", events: []*sandrunv1.ReadDevSessionFileResponse{end(0)}, wantSize: 0},
		{name: "end first and then a chunk", events: []*sandrunv1.ReadDevSessionFileResponse{end(2), chunk(0, "ab")}, wantErr: true},
		{name: "chunk after the end", events: []*sandrunv1.ReadDevSessionFileResponse{chunk(0, "ab"), end(2), chunk(2, "cd")}, wantErr: true},
		{name: "repeated end", events: []*sandrunv1.ReadDevSessionFileResponse{chunk(0, "ab"), end(2), end(2)}, wantErr: true},
		{name: "close without an end", events: []*sandrunv1.ReadDevSessionFileResponse{chunk(0, "ab")}, wantErr: true},
		{name: "close without any event", wantErr: true},
		{name: "chunk at a wrong offset", events: []*sandrunv1.ReadDevSessionFileResponse{chunk(1, "ab"), end(3)}, wantErr: true},
		{name: "event without a chunk or an end", events: []*sandrunv1.ReadDevSessionFileResponse{{}, end(0)}, wantErr: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got, size, err := collectDevSessionFileRead(tc.offset, tc.events)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("got %q size %d, want an error", got, size)
				}
				return
			}
			if err != nil || string(got) != tc.wantData || size != tc.wantSize {
				t.Fatalf("got %q size %d %v, want %q size %d", got, size, err, tc.wantData, tc.wantSize)
			}
		})
	}
}

func TestDevSessionFiles(t *testing.T) {
	t.Parallel()
	w := newWorkWorld(t, devsession.Timing{})
	ctx := context.Background()
	s, sandboxID := w.runningSession(t)
	owner := w.env.User(w.org.Member)
	writeID := api.NewID()
	// Every record carries its chunk and record number, so no two chunks share
	// bytes and no read or write at a wrong offset can match the payload.
	const chunkSize = 1000
	var data []byte
	for i := range 3 {
		var chunk []byte
		for j := 0; len(chunk) < chunkSize; j++ {
			chunk = fmt.Appendf(chunk, "chunk-%d-%04d;", i, j)
		}
		data = append(data, chunk[:chunkSize]...)
	}
	swapped := slices.Concat(data[chunkSize:2*chunkSize], data[:chunkSize], data[2*chunkSize:])
	if len(data) != 3*chunkSize || bytes.Equal(data[:chunkSize], data[chunkSize:2*chunkSize]) ||
		bytes.Equal(data[chunkSize:2*chunkSize], data[2*chunkSize:]) || bytes.Equal(data[:chunkSize], data[2*chunkSize:]) ||
		bytes.Equal(data, swapped) {
		t.Fatal("the test payload chunks are not distinct")
	}
	write := func(offset int, chunk []byte, final bool) (*sandrunv1.WriteDevSessionFileResponse, error) {
		resp, err := owner.DevSession.WriteDevSessionFile(ctx, connect.NewRequest(&sandrunv1.WriteDevSessionFileRequest{OrganizationId: w.org.ID, DevSessionId: s.GetDevSessionId(),
			WriteId: writeID, Path: "out/a.txt", Offset: int64(offset), Data: chunk, Final: final, Mode: 0o755}))
		if err != nil {
			return nil, err
		}
		return resp.Msg, nil
	}
	if r, err := write(1000, data[1000:2000], false); err != nil || r.GetOffset() != 1000 || r.GetLength() != 1000 || r.GetFinished() {
		t.Fatalf("middle chunk %v %v", r, err)
	}
	if _, ok := w.fake.File(w.osOrg, sandboxID, "/home/dev/work/out/a.txt"); ok {
		t.Fatal("the file appeared before the final chunk")
	}
	_, err := owner.DevSession.WriteDevSessionFile(ctx, connect.NewRequest(&sandrunv1.WriteDevSessionFileRequest{
		OrganizationId: w.org.ID, DevSessionId: s.GetDevSessionId(), WriteId: writeID,
		Path: "out/other.txt", Data: data[:1000],
	}))
	wantCode(t, "changed path for the same write ID", err, connect.CodeInvalidArgument)
	if _, err := write(0, data[:1000], false); err != nil {
		t.Fatal(err)
	}
	r, err := write(2000, data[2000:], true)
	if err != nil || !r.GetFinished() || r.GetSizeBytes() != int64(len(data)) {
		t.Fatalf("final %v %v", r, err)
	}
	got, _ := w.fake.File(w.osOrg, sandboxID, "/home/dev/work/out/a.txt")
	if !bytes.Equal(got, data) {
		t.Fatalf("file %d bytes", len(got))
	}
	if bytes.Equal(got, swapped) {
		t.Fatal("the file has the first two chunks swapped")
	}
	_, err = owner.DevSession.WriteDevSessionFile(ctx, connect.NewRequest(&sandrunv1.WriteDevSessionFileRequest{OrganizationId: w.org.ID, DevSessionId: s.GetDevSessionId(),
		WriteId: api.NewID(), Path: "/x", Data: make([]byte, 1<<20+1)}))
	wantCode(t, "chunk above 1 MiB", err, connect.CodeInvalidArgument)
	_, err = owner.DevSession.WriteDevSessionFile(ctx, connect.NewRequest(&sandrunv1.WriteDevSessionFileRequest{OrganizationId: w.org.ID, DevSessionId: s.GetDevSessionId(),
		WriteId: api.NewID(), Path: "/x", Offset: math.MaxInt64, Data: []byte("x"), Final: true}))
	wantCode(t, "chunk end offset overflows", err, connect.CodeInvalidArgument)
	_, err = w.env.User(w.org.Admin).DevSession.WriteDevSessionFile(ctx, connect.NewRequest(&sandrunv1.WriteDevSessionFileRequest{OrganizationId: w.org.ID, DevSessionId: s.GetDevSessionId(),
		WriteId: api.NewID(), Path: "/x", Data: []byte("x"), Final: true}))
	wantCode(t, "admin writes", err, connect.CodePermissionDenied)

	// Read from an offset with the same read ID: the second call reads the
	// same snapshot.
	readID := api.NewID()
	read := func(offset int64) ([]byte, int64, error) {
		stream, err := owner.DevSession.ReadDevSessionFile(ctx, connect.NewRequest(&sandrunv1.ReadDevSessionFileRequest{OrganizationId: w.org.ID, DevSessionId: s.GetDevSessionId(),
			ReadId: readID, Path: "/home/dev/work/out/a.txt", Offset: offset}))
		if err != nil {
			return nil, 0, err
		}
		var events []*sandrunv1.ReadDevSessionFileResponse
		for stream.Receive() {
			events = append(events, stream.Msg())
		}
		if err := stream.Err(); err != nil {
			return nil, 0, err
		}
		return collectDevSessionFileRead(offset, events)
	}
	got, size, err := read(0)
	if err != nil || !bytes.Equal(got, data) || size != int64(len(data)) {
		t.Fatalf("read %d bytes size %d %v", len(got), size, err)
	}
	if bytes.Equal(got, swapped) {
		t.Fatal("the read has the first two chunks swapped")
	}
	w.fake.SetFile(w.osOrg, sandboxID, "/home/dev/work/out/a.txt", []byte("changed"))
	got, size, err = read(2500)
	if err != nil || !bytes.Equal(got, data[2500:]) || size != int64(len(data)) {
		t.Fatalf("read from offset %q size %d %v", got, size, err)
	}
	if !strings.Contains(w.env.Logs.String(), `"dev_session_file_read"`) || !strings.Contains(w.env.Logs.String(), `"dev_session_file_write"`) ||
		strings.Contains(w.env.Logs.String(), "chunk-1-0001") {
		t.Fatal("file transfer logs")
	}
}

func TestDevSessionFilesWriteRanges(t *testing.T) {
	t.Parallel()
	w := newWorkWorld(t, devsession.Timing{})
	session, sandboxID := w.runningSession(t)
	owner := w.env.User(w.org.Member)

	type chunk struct {
		offset int64
		data   string
		final  bool
		code   connect.Code
	}
	for _, tc := range []struct {
		name     string
		chunks   []chunk
		existing string
		want     string
	}{
		{
			name: "equal overlap",
			chunks: []chunk{
				{offset: 0, data: "abc"},
				{offset: 1, data: "bc"},
				{offset: 3, final: true},
			},
			want: "abc",
		},
		{
			name: "equal overlap at finish",
			chunks: []chunk{
				{offset: 0, data: "abc"},
				{offset: 1, data: "bc", final: true},
			},
			want: "abc",
		},
		{
			name: "same start extension",
			chunks: []chunk{
				{offset: 0, data: "ab"},
				{offset: 0, data: "abc", final: true},
			},
			want: "abc",
		},
		{
			name: "overlap bridges ranges",
			chunks: []chunk{
				{offset: 4, data: "efg"},
				{offset: 0, data: "ab"},
				{offset: 1, data: "bcde"},
				{offset: 7, final: true},
			},
			want: "abcdefg",
		},
		{
			name: "conflict with unpublished target",
			chunks: []chunk{
				{offset: 0, data: "abc"},
				{offset: 1, data: "XY", code: connect.CodeFailedPrecondition},
				{offset: 3, final: true},
			},
			want: "abc",
		},
		{
			name: "conflict in second range preserves target and staged bytes",
			chunks: []chunk{
				{offset: 0, data: "ab"},
				{offset: 4, data: "ef"},
				{offset: 1, data: "bCDXfg", code: connect.CodeFailedPrecondition},
				{offset: 2, data: "cd"},
				{offset: 6, final: true},
			},
			existing: "previous file",
			want:     "abcdef",
		},
		{
			name: "gap",
			chunks: []chunk{
				{offset: 0, data: "a"},
				{offset: 2, data: "c"},
				{offset: 3, final: true, code: connect.CodeFailedPrecondition},
			},
		},
		{
			name: "range exceeds final size",
			chunks: []chunk{
				{offset: 0, data: "abc"},
				{offset: 2, final: true, code: connect.CodeFailedPrecondition},
			},
		},
		{
			name: "empty file",
			chunks: []chunk{
				{offset: 42},
				{offset: 0, final: true},
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			writeID := api.NewID()
			path := "/home/dev/work/out/" + writeID
			content, exists := tc.existing, tc.existing != ""
			if exists {
				w.fake.SetFile(w.osOrg, sandboxID, path, []byte(content))
			}
			for i, c := range tc.chunks {
				res, err := owner.DevSession.WriteDevSessionFile(t.Context(), connect.NewRequest(&sandrunv1.WriteDevSessionFileRequest{
					OrganizationId: w.org.ID, DevSessionId: session.GetDevSessionId(), WriteId: writeID,
					Path: path, Offset: c.offset, Data: []byte(c.data), Final: c.final,
				}))
				if c.code != 0 {
					wantCode(t, fmt.Sprintf("chunk %d", i), err, c.code)
				} else {
					if err != nil {
						t.Fatalf("chunk %d: %v", i, err)
					}
					ack := res.Msg
					if ack.GetOffset() != c.offset || ack.GetLength() != int64(len(c.data)) || ack.GetFinished() != c.final {
						t.Fatalf("chunk %d acknowledgment: %v", i, ack)
					}
					if c.final {
						if ack.GetSizeBytes() != int64(len(tc.want)) {
							t.Fatalf("finished size %d, want %d", ack.GetSizeBytes(), len(tc.want))
						}
						content, exists = tc.want, true
					}
				}
				got, found := w.fake.File(w.osOrg, sandboxID, path)
				if found != exists || string(got) != content {
					t.Fatalf("after chunk %d: file exists %t with bytes %q, want exists %t with bytes %q", i, found, got, exists, content)
				}
			}
		})
	}
}

func TestDevSessionFilesReadPathBinding(t *testing.T) {
	t.Parallel()
	w := newWorkWorld(t, devsession.Timing{})
	session, sandboxID := w.runningSession(t)
	owner := w.env.User(w.org.Member)
	const firstPath = "/home/dev/work/out/a.txt"
	w.fake.SetFile(w.osOrg, sandboxID, firstPath, []byte("abcde"))
	w.fake.SetFile(w.osOrg, sandboxID, "/home/dev/work/out/b.txt", []byte("vwxyz"))

	read := func(readID, path string, offset int64) ([]*sandrunv1.ReadDevSessionFileResponse, error) {
		stream, err := owner.DevSession.ReadDevSessionFile(t.Context(), connect.NewRequest(&sandrunv1.ReadDevSessionFileRequest{
			OrganizationId: w.org.ID, DevSessionId: session.GetDevSessionId(),
			ReadId: readID, Path: path, Offset: offset,
		}))
		if err != nil {
			return nil, err
		}
		var events []*sandrunv1.ReadDevSessionFileResponse
		for stream.Receive() {
			events = append(events, stream.Msg())
		}
		return events, stream.Err()
	}
	wantRead := func(readID, path string, offset int64, data string, size int64) {
		t.Helper()
		events, err := read(readID, path, offset)
		if err != nil || len(events) != 2 {
			t.Fatalf("read %q at %d returned %v, error %v", path, offset, events, err)
		}
		chunk, end := events[0].GetChunk(), events[1].GetEnd()
		if chunk.GetOffset() != offset || string(chunk.GetData()) != data || end.GetSizeBytes() != size {
			t.Fatalf("read %q at %d returned %v", path, offset, events)
		}
	}

	readID := api.NewID()
	wantRead(readID, "out/a.txt", 0, "abcde", 5)

	events, err := read(readID, "out/b.txt", 2)
	if len(events) != 0 {
		t.Errorf("changed path returned events: %v", events)
	}
	wantCode(t, "changed path for the same read ID", err, connect.CodeFailedPrecondition)
	const restart = "Restart the file transfer from the beginning with a new operation ID."
	var ce *connect.Error
	if !errors.As(err, &ce) || ce.Message() != restart {
		t.Fatalf("changed path returned %v, want %q", err, restart)
	}

	w.fake.SetFile(w.osOrg, sandboxID, firstPath, []byte("changed"))
	wantRead(readID, firstPath, 2, "cde", 5)
	wantRead(api.NewID(), "out/b.txt", 2, "xyz", 5)
}

func TestDevSessionFileReadSnapshotEOF(t *testing.T) {
	t.Parallel()
	w := newWorkWorld(t, devsession.Timing{})
	session, sandboxID := w.runningSession(t)
	owner := w.env.User(w.org.Member)
	const path = "/home/dev/work/read.txt"
	w.fake.SetFile(w.osOrg, sandboxID, path, []byte("abc"))

	read := func(readID string, offset int64) ([]*sandrunv1.ReadDevSessionFileResponse, error) {
		stream, err := owner.DevSession.ReadDevSessionFile(t.Context(), connect.NewRequest(&sandrunv1.ReadDevSessionFileRequest{
			OrganizationId: w.org.ID, DevSessionId: session.GetDevSessionId(),
			ReadId: readID, Path: path, Offset: offset,
		}))
		if err != nil {
			return nil, err
		}
		var events []*sandrunv1.ReadDevSessionFileResponse
		for stream.Receive() {
			events = append(events, stream.Msg())
		}
		return events, stream.Err()
	}
	wantPastEOF := func(t *testing.T, readID string) {
		t.Helper()
		events, err := read(readID, 4)
		if len(events) != 0 {
			t.Errorf("past EOF returned events: %v", events)
		}
		wantCode(t, "past EOF", err, connect.CodeOutOfRange)
		var ce *connect.Error
		if !errors.As(err, &ce) || ce.Message() != "OwnSand: offset is beyond the end of the file" {
			t.Fatalf("past EOF returned %v", err)
		}
	}

	t.Run("fresh read past EOF", func(t *testing.T) {
		wantPastEOF(t, api.NewID())
	})
	readID := api.NewID()
	t.Run("read suffix", func(t *testing.T) {
		events, err := read(readID, 2)
		if err != nil || len(events) != 2 {
			t.Fatalf("suffix read returned %v, error %v", events, err)
		}
		chunk, end := events[0].GetChunk(), events[1].GetEnd()
		if chunk.GetOffset() != 2 || string(chunk.GetData()) != "c" || end.GetSizeBytes() != 3 {
			t.Fatalf("suffix read returned %v", events)
		}
	})

	w.fake.SetFile(w.osOrg, sandboxID, path, []byte("replaced"))
	t.Run("resumed read past snapshot EOF", func(t *testing.T) {
		wantPastEOF(t, readID)
	})
	t.Run("resumed read at snapshot EOF", func(t *testing.T) {
		events, err := read(readID, 3)
		if err != nil || len(events) != 1 || events[0].GetEnd().GetSizeBytes() != 3 {
			t.Fatalf("read at EOF returned %v, error %v", events, err)
		}
	})
}

func TestDevSessionFilesAfterBindingSaltRotation(t *testing.T) {
	t.Parallel()
	w := newWorkWorld(t, devsession.Timing{})
	session, sandboxID := w.runningSession(t)
	const path = "/home/dev/work/transfer.txt"
	w.fake.SetFile(w.osOrg, sandboxID, path, []byte("abc"))

	newKey, err := secrets.GenerateKey("rotated")
	if err != nil {
		t.Fatal(err)
	}
	keyring, err := secrets.NewKeyring(newKey, w.env.SecretKey)
	if err != nil {
		t.Fatal(err)
	}
	replica := w.env.NewReplica(t, testenv.WithLayers(w.fake, &layers.Layers{}),
		func(o *app.Options) { o.Secrets = keyring })
	original, rotated := w.env.User(w.org.Member), replica.User(w.org.Member)
	readID, writeID := api.NewID(), api.NewID()
	read := func(client *testenv.Clients, offset int64) (string, error) {
		t.Helper()
		stream, err := client.DevSession.ReadDevSessionFile(t.Context(), connect.NewRequest(&sandrunv1.ReadDevSessionFileRequest{
			OrganizationId: w.org.ID, DevSessionId: session.GetDevSessionId(),
			ReadId: readID, Path: path, Offset: offset,
		}))
		if err != nil {
			return "", err
		}
		var chunks strings.Builder
		for stream.Receive() {
			chunks.Write(stream.Msg().GetChunk().GetData())
		}
		return chunks.String(), stream.Err()
	}
	write := func(client *testenv.Clients, offset int64, data string, final bool) error {
		t.Helper()
		_, err := client.DevSession.WriteDevSessionFile(t.Context(), connect.NewRequest(&sandrunv1.WriteDevSessionFileRequest{
			OrganizationId: w.org.ID, DevSessionId: session.GetDevSessionId(),
			WriteId: writeID, Path: path, Offset: offset, Data: []byte(data), Final: final,
		}))
		return err
	}
	wantRestart := func(err error) {
		t.Helper()
		const restart = "Restart the file transfer from the beginning with a new operation ID."
		var ce *connect.Error
		if !errors.As(err, &ce) || ce.Code() != connect.CodeFailedPrecondition || ce.Message() != restart {
			t.Fatalf("rotated transfer returned %v, want failed_precondition with %q", err, restart)
		}
	}

	if data, err := read(original, 0); err != nil || data != "abc" {
		t.Fatalf("initial read = %q, %v", data, err)
	}
	if err := write(original, 0, "d", false); err != nil {
		t.Fatal(err)
	}
	data, err := read(rotated, 1)
	wantRestart(err)
	if data != "" {
		t.Fatalf("rotated read delivered %q before rejection", data)
	}
	wantRestart(write(rotated, 1, "x", false))
	wantRestart(write(rotated, 1, "x", true))
	if err := write(original, 1, "ef", true); err != nil {
		t.Fatalf("complete write with original salt: %v", err)
	}
	if data, ok := w.fake.File(w.osOrg, sandboxID, path); !ok || string(data) != "def" {
		t.Fatalf("file after original finish = %q (exists %t), want def", data, ok)
	}
	wantRestart(write(rotated, 1, "ef", true))
	if data, err := read(original, 1); err != nil || data != "bc" {
		t.Fatalf("read snapshot with original salt = %q, %v", data, err)
	}
}

func TestDevSessionWindowsUNCPaths(t *testing.T) {
	t.Parallel()
	w := newWindowsWorkWorld(t, devsession.Timing{})
	const workspace = `C:\work`
	profile := devProfileProto("windows-dev", 0, 0)
	profile.GuestOs = sandrunv1.GuestOs_GUEST_OS_WINDOWS
	w.useFakeWindowsTemplate(profile)
	profile.WorkspacePath = workspace
	owner := w.env.User(w.org.Member)
	session := w.createSession(t, owner, w.createProfile(t, profile))
	sessionID := session.GetDevSessionId()
	session = w.waitState(t, sessionID, sandrunv1.RequestState_REQUEST_STATE_RUNNING)
	sandboxID := w.runner(t, session.GetRunnerId()).GetOwnsandSandboxId()
	ctx := t.Context()

	exec := func(t *testing.T, input, want string) {
		t.Helper()
		dirs := make(chan string, 1)
		w.fake.SetExec(func(_ context.Context, _ string, p ownsand.ExecParams) (*ownsand.ExecResult, error) {
			dirs <- p.WorkingDirectory
			code := int64(0)
			return &ownsand.ExecResult{ExecID: p.ExecID, Kind: ownsand.ExecResultExited, ExitCode: &code}, nil
		}, nil)
		stream, err := owner.DevSession.ExecDevSession(ctx, connect.NewRequest(&sandrunv1.ExecDevSessionRequest{
			OrganizationId: w.org.ID, DevSessionId: sessionID, ExecId: api.NewID(),
			Command: []string{"cmd.exe", "/c", "cd"}, WorkingDirectory: input,
		}))
		if err != nil {
			t.Fatal(err)
		}
		events, err := collectExec(t, stream, func() *sandrunv1.DevSessionExecEvent { return stream.Msg().GetEvent() })
		if err != nil || len(events) != 1 || events[0].GetExited() == nil {
			t.Fatalf("exec events %v, error %v", events, err)
		}
		select {
		case got := <-dirs:
			if got != want {
				t.Errorf("forwarded working directory %q, want %q", got, want)
			}
		default:
			t.Error("working directory did not reach OwnSand")
		}
	}
	write := func(path string) (*connect.Response[sandrunv1.WriteDevSessionFileResponse], error) {
		return owner.DevSession.WriteDevSessionFile(ctx, connect.NewRequest(&sandrunv1.WriteDevSessionFileRequest{
			OrganizationId: w.org.ID, DevSessionId: sessionID, WriteId: api.NewID(),
			Path: path, Data: []byte("written"), Final: true,
		}))
	}
	read := func(path string) (*connect.ServerStreamForClient[sandrunv1.ReadDevSessionFileResponse], error) {
		return owner.DevSession.ReadDevSessionFile(ctx, connect.NewRequest(&sandrunv1.ReadDevSessionFileRequest{
			OrganizationId: w.org.ID, DevSessionId: sessionID, ReadId: api.NewID(), Path: path,
		}))
	}

	for _, tc := range []struct{ name, dir, path string }{
		{"forward", "//buildhost/share", "//buildhost/share/results.txt"},
		{"forward then back", `/\buildhost/share`, `/\buildhost/share/results.txt`},
		{"back then forward", `\/buildhost/share`, `\/buildhost/share/results.txt`},
		{"back", `\\buildhost\share`, `\\buildhost\share\results.txt`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			exec(t, tc.dir, tc.dir)

			resp, err := write(tc.path)
			if err != nil || !resp.Msg.GetFinished() {
				t.Fatalf("write response %v, error %v", resp, err)
			}
			if data, ok := w.fake.File(w.osOrg, sandboxID, tc.path); !ok || string(data) != "written" {
				t.Errorf("file at exact path %q: found %t, contents %q", tc.path, ok, data)
			}

			w.fake.SetFile(w.osOrg, sandboxID, tc.path, []byte("seeded"))
			stream, err := read(tc.path)
			if err != nil {
				t.Fatal(err)
			}
			var data []byte
			var end *sandrunv1.DevSessionFileEnd
			for stream.Receive() {
				data = append(data, stream.Msg().GetChunk().GetData()...)
				if e := stream.Msg().GetEnd(); e != nil {
					end = e
				}
			}
			if err := stream.Err(); err != nil || string(data) != "seeded" || end.GetSizeBytes() != int64(len(data)) {
				t.Fatalf("read at exact path %q: contents %q, end %v, error %v", tc.path, data, end, err)
			}
		})
	}

	t.Run("empty working directory", func(t *testing.T) {
		exec(t, "", workspace)
	})
	_, err := write("")
	wantCode(t, "empty write path", err, connect.CodeInvalidArgument)
	stream, err := read("")
	if err == nil {
		for stream.Receive() {
			t.Error("empty read path returned a message")
		}
		err = stream.Err()
	}
	wantCode(t, "empty read path", err, connect.CodeInvalidArgument)
}

func TestDevSessionExecOwnSandValidation(t *testing.T) {
	t.Parallel()
	w := newWorkWorld(t, devsession.Timing{})
	s, _ := w.runningSession(t)
	sdk, err := (ownsandclient.SDKFactory{BaseURL: "http://127.0.0.1:1"}).New(w.osOrg, ownsandKey('a'))
	if err != nil {
		t.Fatal(err)
	}
	w.fake.SetExec(sdk.Exec, nil)

	owner := w.env.User(w.org.Member)
	stream, err := owner.DevSession.ExecDevSession(t.Context(), connect.NewRequest(&sandrunv1.ExecDevSessionRequest{
		OrganizationId: w.org.ID, DevSessionId: s.GetDevSessionId(), ExecId: api.NewID(),
		Command: []string{"id"}, Env: map[string]string{"BIG": strings.Repeat("x", 300<<10)},
	}))
	if err != nil {
		t.Fatal(err)
	}
	if stream.Receive() {
		t.Fatal("oversized exec returned an event")
	}
	err = stream.Err()
	wantCode(t, "oversized exec", err, connect.CodeInvalidArgument)
	var ce *connect.Error
	if !errors.As(err, &ce) || !strings.Contains(ce.Message(), "more than 262144") || strings.Contains(ce.Message(), "try again") {
		t.Fatalf("oversized exec returned %v", err)
	}
}

func TestDevSessionFilesOwnSandErrors(t *testing.T) {
	t.Parallel()
	w := newWorkWorld(t, devsession.Timing{})
	ctx := context.Background()
	s, sandboxID := w.runningSession(t)
	owner := w.env.User(w.org.Member)
	upstream, err := w.fake.New(w.osOrg, ownsandKey('a'))
	if err != nil {
		t.Fatal(err)
	}
	const path = "/home/dev/work/transfer.txt"
	w.fake.SetFile(w.osOrg, sandboxID, path, []byte("hello"))
	readID := api.NewID()
	read := func(offset int64) (*connect.ServerStreamForClient[sandrunv1.ReadDevSessionFileResponse], error) {
		return owner.DevSession.ReadDevSessionFile(ctx, connect.NewRequest(&sandrunv1.ReadDevSessionFileRequest{
			OrganizationId: w.org.ID, DevSessionId: s.GetDevSessionId(), ReadId: readID, Path: path, Offset: offset,
		}))
	}
	stream, err := read(0)
	if err != nil {
		t.Fatal(err)
	}
	for stream.Receive() {
	}
	if err := stream.Err(); err != nil {
		t.Fatal(err)
	}

	const keyDiagnostic = "OwnSand rejected the organization's OwnSand API key"
	for _, tc := range []struct {
		name    string
		code    connect.Code
		message string
		want    string
		// guestDetail attaches the ErrorDetail that the guest helper sends for
		// a file system permission denial; wantCode defaults to failed_precondition.
		guestDetail bool
		wantCode    connect.Code
	}{
		{name: "operation mismatch", code: connect.CodePermissionDenied, message: "request does not match the recorded operation", want: "Restart the file transfer from the beginning with a new operation ID."},
		{name: "other permission error", code: connect.CodePermissionDenied, message: "access denied", want: keyDiagnostic},
		{name: "guest permission denial", code: connect.CodePermissionDenied, message: "write file: permission denied",
			want: "the guest denied access to the file or directory; check its permissions", guestDetail: true, wantCode: connect.CodePermissionDenied},
		// Keep this case last: it invalidates the OwnSand link, which later cases need ACTIVE.
		{name: "rejected API key", code: connect.CodeUnauthenticated, message: "invalid API key", want: keyDiagnostic},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// Record both writes upstream so SandRun's first call reopens each write.
			writeIDs := []string{api.NewID(), api.NewID()}
			for _, id := range writeIDs {
				write, err := upstream.OpenFileWrite(sandboxID, ownsand.FileWriteParams{WriteID: id, Path: path})
				if err != nil {
					t.Fatal(err)
				}
				if _, err := write.WriteChunk(ctx, 0, []byte("h")); err != nil {
					t.Fatal(err)
				}
			}
			w.fake.Update(w.osOrg, func(o *ownsandfake.Org) {
				fileErr := connect.NewWireError(tc.code, errors.New(tc.message))
				if tc.guestDetail {
					detail, err := connect.NewErrorDetail(&ownsandv1.ErrorDetail{Code: ownsandv1.ErrorCode_ERROR_CODE_PERMISSION_DENIED, Message: tc.message})
					if err != nil {
						t.Fatal(err)
					}
					fileErr.AddDetail(detail)
				}
				o.FileError = &ownsand.DataPathError{Err: fileErr}
			})
			t.Cleanup(func() { w.fake.Update(w.osOrg, func(o *ownsandfake.Org) { o.FileError = nil }) })
			wantError := func(operation string, err error) {
				t.Helper()
				code := tc.wantCode
				if code == 0 {
					code = connect.CodeFailedPrecondition
				}
				wantCode(t, operation, err, code)
				var ce *connect.Error
				if !errors.As(err, &ce) || ce.Message() != tc.want {
					t.Fatalf("%s: got %v, want %q", operation, err, tc.want)
				}
			}
			stream, err := read(1)
			if err != nil {
				t.Fatal(err)
			}
			if stream.Receive() {
				t.Fatalf("continued read returned a result: %v", stream.Msg())
			}
			wantError("continued read", stream.Err())
			for i, final := range []bool{false, true} {
				// A credential rejection invalidates the link. Relink before
				// checking the next RPC's handling of the upstream rejection.
				if tc.code == connect.CodeUnauthenticated {
					if _, err := w.setLink(w.org.Admin, w.osOrg, ownsandKey('a')); err != nil {
						t.Fatal(err)
					}
				}
				resp, err := owner.DevSession.WriteDevSessionFile(ctx, connect.NewRequest(&sandrunv1.WriteDevSessionFileRequest{
					OrganizationId: w.org.ID, DevSessionId: s.GetDevSessionId(), WriteId: writeIDs[i],
					Path: path, Offset: 1, Data: []byte("ello"), Final: final,
				}))
				if resp != nil {
					t.Fatalf("write final=%t returned a result: %v", final, resp.Msg)
				}
				operation := "reopened write chunk"
				if final {
					operation = "reopened write finalization"
				}
				wantError(operation, err)
			}
		})
	}
}

func newWorkWorld(t *testing.T, ds devsession.Timing) *workWorld {
	t.Helper()
	return newWorkWorldWithTiming(t, ds, nil)
}

// newWindowsWorkWorld is newWorkWorld with profile.Rules.WindowsGuests, for
// tests that cover Windows guest behavior against the fake OwnSand. Production
// rules reject WINDOWS profiles until OwnSand supports Windows with OUTBOUND.
func newWindowsWorkWorld(t *testing.T, ds devsession.Timing) *workWorld {
	t.Helper()
	fake := ownsandfake.New()
	return newWorkWorldWithOptions(t, fake, layers.Options{OwnSand: fake, DevSessionTiming: ds, WindowsGuests: true})
}

func newWorkWorldWithTiming(t *testing.T, ds devsession.Timing, timing *work.Timing) *workWorld {
	t.Helper()
	fake := ownsandfake.New()
	return newWorkWorldWithOptions(t, fake, layers.Options{OwnSand: fake, WorkTiming: timing, DevSessionTiming: ds})
}

func newWorkWorldWithProvider(t *testing.T, ds devsession.Timing, fake *ownsandfake.Fake, provider ownsandclient.Factory) *workWorld {
	t.Helper()
	return newWorkWorldWithOptions(t, fake, layers.Options{OwnSand: provider, DevSessionTiming: ds})
}

func newWorkWorldWithOptions(t *testing.T, fake *ownsandfake.Fake, opts layers.Options, appOpts ...testenv.Option) *workWorld {
	t.Helper()
	w := &world{fake: fake, l: &layers.Layers{}}
	w.env = testenv.New(t, append([]testenv.Option{testenv.WithLayerOptions(opts, w.l)}, appOpts...)...)
	w.org = w.env.NewOrg("alice")
	ww := &workWorld{world: w, osOrg: api.NewID()}
	w.fake.AddOrg(ww.osOrg, ownsandKey('a'))
	if _, err := w.setLink(w.org.Admin, ww.osOrg, ownsandKey('a')); err != nil {
		t.Fatal(err)
	}
	return ww
}

func (w *workWorld) createSession(t *testing.T, c *testenv.Clients, profileID string) *sandrunv1.DevSession {
	t.Helper()
	return w.createSessionContext(context.Background(), t, c, profileID)
}

// createSessionWithin is like createSession but fails the test when the RPC
// does not return within lockWaitTimeout. A fixture that holds a lock for the
// RPC's own queries uses it so a pool that cannot serve the RPC fails fast
// instead of blocking until the package test timeout.
func (w *workWorld) createSessionWithin(t *testing.T, c *testenv.Clients, profileID string) *sandrunv1.DevSession {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), lockWaitTimeout)
	defer cancel()
	return w.createSessionContext(ctx, t, c, profileID)
}

func (w *workWorld) createSessionContext(ctx context.Context, t *testing.T, c *testenv.Clients, profileID string) *sandrunv1.DevSession {
	t.Helper()
	resp, err := c.DevSession.CreateDevSession(ctx, connect.NewRequest(&sandrunv1.CreateDevSessionRequest{OrganizationId: w.org.ID, RunnerProfileId: profileID, Label: "build"}))
	if err != nil {
		t.Fatal(err)
	}
	return resp.Msg.GetDevSession()
}

// roleOf returns the role of the member userID of the organization.
func (w *workWorld) roleOf(t *testing.T, userID string) sandrunv1.Role {
	t.Helper()
	resp, err := w.env.User(w.org.Owner).Member.ListMembers(context.Background(), connect.NewRequest(&sandrunv1.ListMembersRequest{OrganizationId: w.org.ID}))
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range resp.Msg.GetMembers() {
		if m.GetUserId() == userID {
			return m.GetRole()
		}
	}
	t.Fatalf("%s is not a member of %s", userID, w.org.ID)
	return sandrunv1.Role_ROLE_UNSPECIFIED
}

func (w *workWorld) session(t *testing.T, id string) *sandrunv1.DevSession {
	t.Helper()
	session, err := w.sessionCtx(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	return session
}

// sessionCtx reads a dev session under ctx so a stalled GetDevSession returns
// the RPC error when the observation window ends.
func (w *workWorld) sessionCtx(ctx context.Context, id string) (*sandrunv1.DevSession, error) {
	return getDevSession(ctx, w.env.User(w.org.Owner).DevSession, w.org.ID, id)
}

// getDevSession reads one dev session through client under ctx.
func getDevSession(ctx context.Context, client sandrunv1connect.DevSessionServiceClient, orgID, id string) (*sandrunv1.DevSession, error) {
	resp, err := client.GetDevSession(ctx, connect.NewRequest(&sandrunv1.GetDevSessionRequest{OrganizationId: orgID, DevSessionId: id}))
	if err != nil {
		return nil, err
	}
	return resp.Msg.GetDevSession(), nil
}

func (w *workWorld) waitState(t *testing.T, id string, state sandrunv1.RequestState) *sandrunv1.DevSession {
	t.Helper()
	var last *sandrunv1.DevSession
	eventuallyCtx(t, "dev session "+state.String(), func(ctx context.Context) (bool, error) {
		session, err := w.sessionCtx(ctx, id)
		last = session
		return session.GetState() == state, err
	})
	return last
}

// TestCreateDevSessionDuringProfileDeletion: CreateDevSession waits for a
// profile deletion that holds the profile row and then fails with
// not_found, so no session of a deleted profile stays queued.
func TestCreateDevSessionDuringProfileDeletion(t *testing.T) {
	t.Parallel()
	w := newWorkWorld(t, devsession.Timing{})
	profileID := w.createProfile(t, devProfileProto("linux-dev", 0, 0))
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()

	// The observer and the lock holder use their own sessions, because the
	// blocked RPC can use every application pool connection.
	observer, err := pgx.ConnectConfig(ctx, w.env.DB.Pool.Config().ConnConfig)
	if err != nil {
		t.Fatalf("connect PostgreSQL lock observer: %v", err)
	}
	t.Cleanup(func() {
		closeCtx, cancelClose := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancelClose()
		if err := observer.Close(closeCtx); err != nil {
			t.Errorf("close PostgreSQL lock observer: %v", err)
		}
	})

	// The holder runs on its own session, so the pool keeps every connection
	// for the blocked RPC and the post-commit assertions.
	holder := holdTxOutsidePool(t, w.env, "DELETE FROM runner_profiles WHERE runner_profile_id = $1", profileID)
	// On failure, the deferred cancel stops a pending creation before the
	// holder's cleanup rolls the lock back.
	done := make(chan error, 1)
	go func() {
		_, err := w.env.User(w.org.Member).DevSession.CreateDevSession(ctx, connect.NewRequest(&sandrunv1.CreateDevSessionRequest{OrganizationId: w.org.ID, RunnerProfileId: profileID}))
		done <- err
	}()
	blockerPID := holder.pid
	ticker := time.NewTicker(20 * time.Millisecond)
	defer ticker.Stop()
	var waiting bool
	for !waiting {
		select {
		case err := <-done:
			t.Fatalf("CreateDevSession finished before waiting for the profile lock: %v", err)
		case <-ctx.Done():
			t.Fatalf("waiting for CreateDevSession to block on the profile lock: %v", ctx.Err())
		case <-ticker.C:
		}
		// Check which statement is blocked to verify the shared lock itself.
		if err := observer.QueryRow(ctx, `SELECT EXISTS (
			SELECT 1 FROM pg_stat_activity
			WHERE datname = current_database()
			  AND query LIKE 'SELECT 1 FROM runner_profiles WHERE % FOR SHARE'
			  AND $1 = ANY(pg_blocking_pids(pid))
		)`, blockerPID).Scan(&waiting); err != nil {
			t.Fatalf("observe CreateDevSession waiting for the profile lock: %v", err)
		}
	}
	t.Logf("CreateDevSession waited for the profile lock held by PostgreSQL backend %d", blockerPID)
	holder.commit()
	select {
	case err := <-done:
		wantCode(t, "create during deletion", err, connect.CodeNotFound)
	case <-ctx.Done():
		t.Fatalf("waiting for CreateDevSession after profile deletion: %v", ctx.Err())
	}
	var n int
	if err := w.env.DB.Pool.QueryRow(ctx, "SELECT count(*) FROM requests WHERE runner_profile_id = $1", profileID).Scan(&n); err != nil || n != 0 {
		t.Fatalf("%d requests of the deleted profile (%v)", n, err)
	}
}

// TestStartFailureAfterProfileDeletion covers a request whose runner profile
// is deleted while its runner starts: profile deletion skips runners bound to
// a STARTING request, so the failed-start settlement must end the request
// instead of requeueing it without a profile.
func TestStartFailureAfterProfileDeletion(t *testing.T) {
	t.Parallel()
	timing := testenv.FastWorkTiming()
	w := newWorkWorldWithTiming(t, devsession.Timing{}, &timing)
	ctx := t.Context()
	if _, err := w.env.User(w.org.Admin).Organization.UpdateOrganizationSettings(ctx, connect.NewRequest(&sandrunv1.UpdateOrganizationSettingsRequest{
		OrganizationId: w.org.ID, Settings: &sandrunv1.OrganizationSettings{MaxDevSessionsPerUser: proto.Int32(1)},
		UpdateMask: &fieldmaskpb.FieldMask{Paths: []string{"max_dev_sessions_per_user"}}})); err != nil {
		t.Fatal(err)
	}
	unavailable := connect.NewWireError(connect.CodeUnavailable, errors.New("OwnSand temporarily unavailable"))
	w.fake.Update(w.osOrg, func(o *ownsandfake.Org) {
		o.StartRunning = false
		o.GetError = unavailable
	})
	profileID := w.createProfile(t, devProfileProto("linux-dev", 0, 0))
	member := w.env.User(w.org.Member)
	session := w.createSession(t, member, profileID)
	requestID := session.GetDevSessionId()
	starting := w.waitState(t, requestID, sandrunv1.RequestState_REQUEST_STATE_STARTING)
	runnerID := starting.GetRunnerId()
	// Prevent replacement sandboxes if the request were to requeue.
	w.fake.Update(w.osOrg, func(o *ownsandfake.Org) { o.CreateError = unavailable })

	if _, err := w.env.User(w.org.Admin).Profile.DeleteRunnerProfile(ctx, connect.NewRequest(&sandrunv1.DeleteRunnerProfileRequest{
		OrganizationId: w.org.ID, RunnerProfileId: profileID})); err != nil {
		t.Fatal(err)
	}
	if s := w.session(t, requestID); s.GetState() != sandrunv1.RequestState_REQUEST_STATE_STARTING {
		t.Fatalf("profile deletion changed the starting session to %s", s.GetState())
	}
	w.env.Clock.Advance(timing.StartTimeout)

	s := w.waitState(t, requestID, sandrunv1.RequestState_REQUEST_STATE_CANCELED)
	if s.GetEndReason() != sandrunv1.RequestEndReason_REQUEST_END_REASON_PROFILE_DELETED {
		t.Fatalf("session end reason = %s, want PROFILE_DELETED", s.GetEndReason())
	}
	eventually(t, "failed runner cleaned up", func() bool {
		var pending bool
		if err := w.env.DB.Pool.QueryRow(ctx, "SELECT sandbox_cleanup FROM runners WHERE runner_id = $1", runnerID).Scan(&pending); err != nil {
			t.Fatal(err)
		}
		return !pending && w.fake.Active(w.osOrg) == 0
	})
	// The ended session no longer counts toward the per-user limit.
	w.fake.Update(w.osOrg, func(o *ownsandfake.Org) { o.CreateError = nil })
	newProfileID := w.createProfile(t, devProfileProto("linux-dev-2", 0, 0))
	w.createSession(t, member, newProfileID)
}
