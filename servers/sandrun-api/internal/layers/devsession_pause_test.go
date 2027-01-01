// SPDX-License-Identifier: FSL-1.1-ALv2

package layers_test

import (
	"context"
	"errors"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/fieldmaskpb"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/servers/sandrun-api/internal/api"
	"github.com/delinoio/mono/servers/sandrun-api/internal/devsession"
	"github.com/delinoio/mono/servers/sandrun-api/internal/layers"
	"github.com/delinoio/mono/servers/sandrun-api/internal/ownsandclient/ownsandfake"
	"github.com/delinoio/mono/servers/sandrun-api/internal/testenv"
)

// Short names of the request states in these tests.
const (
	stateQueued       = sandrunv1.RequestState_REQUEST_STATE_QUEUED
	stateRunning      = sandrunv1.RequestState_REQUEST_STATE_RUNNING
	stateEnded        = sandrunv1.RequestState_REQUEST_STATE_ENDED
	stateFailed       = sandrunv1.RequestState_REQUEST_STATE_FAILED
	statePausing      = sandrunv1.RequestState_REQUEST_STATE_PAUSING
	statePaused       = sandrunv1.RequestState_REQUEST_STATE_PAUSED
	stateResumeQueued = sandrunv1.RequestState_REQUEST_STATE_RESUME_QUEUED
	stateResuming     = sandrunv1.RequestState_REQUEST_STATE_RESUMING
)

var pauseStates = []sandrunv1.RequestState{statePausing, statePaused, stateResumeQueued, stateResuming}

var errNoCapacity = connect.NewWireError(connect.CodeUnavailable, errors.New("the device has no free capacity to resume the sandbox"))

func (w *workWorld) pause(t *testing.T, c *testenv.Clients, id string) (*sandrunv1.DevSession, error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), testenv.FixtureRPCTimeout())
	defer cancel()
	resp, err := c.DevSession.PauseDevSession(ctx, connect.NewRequest(&sandrunv1.PauseDevSessionRequest{OrganizationId: w.org.ID, DevSessionId: id}))
	if err != nil {
		return nil, err
	}
	return resp.Msg.GetDevSession(), nil
}

func (w *workWorld) resume(t *testing.T, c *testenv.Clients, id string) (*sandrunv1.DevSession, error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), testenv.FixtureRPCTimeout())
	defer cancel()
	resp, err := c.DevSession.ResumeDevSession(ctx, connect.NewRequest(&sandrunv1.ResumeDevSessionRequest{OrganizationId: w.org.ID, DevSessionId: id}))
	if err != nil {
		return nil, err
	}
	return resp.Msg.GetDevSession(), nil
}

func wantSessionState(t *testing.T, what string, s *sandrunv1.DevSession, err error, want sandrunv1.RequestState) {
	t.Helper()
	if err != nil || s.GetState() != want {
		t.Fatalf("%s: %v (%v), want %v", what, s, err, want)
	}
}

// holdPauses makes PauseSandbox wait until release, or until its call ends.
func (w *workWorld) holdPauses() (release func()) {
	done := make(chan struct{})
	w.fake.SetPauseHook(func(ctx context.Context, _ string) error {
		select {
		case <-done:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	})
	return func() { close(done) }
}

func (w *workWorld) setResumeError(err error) {
	w.fake.Update(w.osOrg, func(o *ownsandfake.Org) { o.ResumeError = err })
}

func (w *workWorld) sandboxOf(t *testing.T, s *sandrunv1.DevSession) string {
	t.Helper()
	return w.runner(t, s.GetRunnerId()).GetOwnsandSandboxId()
}

func (w *workWorld) sandboxState(t *testing.T, sandboxID string) ownsandv1.SandboxState {
	t.Helper()
	for _, sb := range w.fake.Sandboxes(w.osOrg) {
		if sb.GetSandboxId() == sandboxID {
			return sb.GetState()
		}
	}
	t.Fatalf("no sandbox %s", sandboxID)
	return 0
}

// sessionIn returns a dev session of c in one of the pause states and keeps it
// there until the fake changes.
func (w *workWorld) sessionIn(t *testing.T, c *testenv.Clients, profileID string, state sandrunv1.RequestState) *sandrunv1.DevSession {
	t.Helper()
	s := w.waitState(t, w.createSession(t, c, profileID).GetDevSessionId(), stateRunning)
	id := s.GetDevSessionId()
	if state == statePausing {
		w.holdPauses()
	} else {
		w.fake.SetPauseHook(nil)
	}
	s, err := w.pause(t, c, id)
	wantSessionState(t, "pause", s, err, statePausing)
	if state == statePausing {
		return s
	}
	s = w.waitState(t, id, statePaused)
	switch state {
	case statePaused:
		return s
	case stateResumeQueued:
		w.setResumeError(errNoCapacity)
	case stateResuming:
		// OwnSand accepts the resume, and the device never confirms it.
		w.fake.SetResumeHook(func(ctx context.Context, _ string) error {
			<-ctx.Done()
			return ctx.Err()
		})
	}
	if _, err := w.resume(t, c, id); err != nil {
		t.Fatal(err)
	}
	return w.waitState(t, id, state)
}

func TestDevSessionPauseAndResume(t *testing.T) {
	t.Parallel()
	w := newWorkWorld(t, devsession.Timing{})
	ctx := t.Context()
	profileID := w.createProfile(t, devProfileProto("linux-dev", 0, 0))
	owner := w.env.User(w.org.Member)
	_, key := w.env.NewAPIKey(w.org.ID, w.org.Member)
	keyed := w.env.Bearer(key)
	s := w.waitState(t, w.createSession(t, owner, profileID).GetDevSessionId(), stateRunning)
	id := s.GetDevSessionId()
	sandboxID := w.sandboxOf(t, s)
	started := s.GetStartedAt().AsTime()
	if s.GetPausedAt() != nil || s.GetResumeQueuedAt() != nil || s.GetDeviceState() != sandrunv1.DeviceState_DEVICE_STATE_ONLINE {
		t.Fatalf("running session: %v", s)
	}

	// Only the session owner can pause and resume, also against an owner and an
	// admin of the organization.
	for name, c := range map[string]*testenv.Clients{"organization owner": w.env.User(w.org.Owner), "admin": w.env.User(w.org.Admin)} {
		_, err := w.pause(t, c, id)
		wantCode(t, name+" pauses", err, connect.CodePermissionDenied)
		_, err = w.resume(t, c, id)
		wantCode(t, name+" resumes", err, connect.CodePermissionDenied)
	}
	_, err := w.pause(t, w.env.User("outsider"), id)
	wantCode(t, "outsider pauses", err, connect.CodeNotFound)
	_, err = w.pause(t, owner, api.NewID())
	wantCode(t, "unknown session", err, connect.CodeNotFound)
	_, err = w.pause(t, owner, "x")
	wantCode(t, "malformed session", err, connect.CodeInvalidArgument)

	unusable := func(what string) {
		t.Helper()
		stream, err := owner.DevSession.ExecDevSession(ctx, connect.NewRequest(&sandrunv1.ExecDevSessionRequest{
			OrganizationId: w.org.ID, DevSessionId: id, ExecId: api.NewID(), Command: []string{"true"}}))
		if err == nil {
			for stream.Receive() {
			}
			err = stream.Err()
			_ = stream.Close()
		}
		wantCode(t, what+": exec", err, connect.CodeFailedPrecondition)
		attach, err := owner.DevSession.AttachDevSessionExec(ctx, connect.NewRequest(&sandrunv1.AttachDevSessionExecRequest{
			OrganizationId: w.org.ID, DevSessionId: id, ExecId: api.NewID()}))
		if err == nil {
			for attach.Receive() {
			}
			err = attach.Err()
			_ = attach.Close()
		}
		wantCode(t, what+": attach", err, connect.CodeFailedPrecondition)
		_, err = owner.DevSession.WriteDevSessionFile(ctx, connect.NewRequest(&sandrunv1.WriteDevSessionFileRequest{
			OrganizationId: w.org.ID, DevSessionId: id, WriteId: api.NewID(), Path: "a", Data: []byte("a"), Final: true}))
		wantCode(t, what+": write", err, connect.CodeFailedPrecondition)
	}
	listed := func(what string, state sandrunv1.RequestState) {
		t.Helper()
		sessions, err := owner.DevSession.ListDevSessions(ctx, connect.NewRequest(&sandrunv1.ListDevSessionsRequest{OrganizationId: w.org.ID}))
		if err != nil || len(sessions.Msg.GetDevSessions()) != 1 || sessions.Msg.GetDevSessions()[0].GetState() != state {
			t.Fatalf("%s: listed sessions %v (%v)", what, sessions, err)
		}
		requests, err := owner.Work.ListRequests(ctx, connect.NewRequest(&sandrunv1.ListRequestsRequest{OrganizationId: w.org.ID}))
		if err != nil || len(requests.Msg.GetRequests()) != 1 || requests.Msg.GetRequests()[0].GetState() != state {
			t.Fatalf("%s: listed requests %v (%v)", what, requests, err)
		}
		if r := w.runner(t, s.GetRunnerId()); r.GetState() != sandrunv1.RunnerState_RUNNER_STATE_BUSY {
			t.Fatalf("%s: runner %v", what, r)
		}
	}

	// A resume of a RUNNING session changes nothing.
	got, err := w.resume(t, owner, id)
	wantSessionState(t, "resume of a running session", got, err, stateRunning)

	release := w.holdPauses()
	got, err = w.pause(t, owner, id)
	wantSessionState(t, "pause", got, err, statePausing)
	got, err = w.pause(t, keyed, id)
	wantSessionState(t, "repeated pause with a key", got, err, statePausing)
	unusable("PAUSING")
	listed("PAUSING", statePausing)
	_, err = w.resume(t, owner, id)
	wantCode(t, "resume while PAUSING", err, connect.CodeFailedPrecondition)
	release()

	s = w.waitState(t, id, statePaused)
	if s.GetPausedAt() == nil || s.GetResumeQueuedAt() != nil || !s.GetStartedAt().AsTime().Equal(started) {
		t.Fatalf("paused session: %v", s)
	}
	pausedAt := s.GetPausedAt().AsTime()
	if state := w.sandboxState(t, sandboxID); state != ownsandv1.SandboxState_SANDBOX_STATE_PAUSED {
		t.Fatalf("sandbox %v", state)
	}
	got, err = w.pause(t, owner, id)
	wantSessionState(t, "repeated pause", got, err, statePaused)
	unusable("PAUSED")
	listed("PAUSED", statePaused)
	_, err = owner.Work.CancelRequest(ctx, connect.NewRequest(&sandrunv1.CancelRequestRequest{OrganizationId: w.org.ID, RequestId: id}))
	if testenv.Code(err) != connect.CodePermissionDenied && testenv.Code(err) != connect.CodeFailedPrecondition {
		t.Fatalf("cancel of a paused session: %v", err)
	}

	// The personal API key of the owner can resume.
	w.setResumeError(errNoCapacity)
	got, err = w.resume(t, keyed, id)
	wantSessionState(t, "resume with a key", got, err, stateResumeQueued)
	queuedAt := got.GetResumeQueuedAt()
	if queuedAt == nil {
		t.Fatalf("resume_queued_at is not set: %v", got)
	}
	calls := w.fake.Calls("ResumeSandbox")
	eventually(t, "more resume attempts", func() bool { return w.fake.Calls("ResumeSandbox") > calls+1 })
	got, err = w.resume(t, owner, id)
	wantSessionState(t, "repeated resume", got, err, stateResumeQueued)
	if !proto.Equal(got.GetResumeQueuedAt(), queuedAt) {
		t.Fatalf("a repeated resume moved the queue time from %v to %v", queuedAt, got.GetResumeQueuedAt())
	}
	_, err = w.pause(t, owner, id)
	wantCode(t, "pause while RESUME_QUEUED", err, connect.CodeFailedPrecondition)
	_, err = w.env.User(w.org.Admin).Work.CancelRequest(ctx, connect.NewRequest(&sandrunv1.CancelRequestRequest{OrganizationId: w.org.ID, RequestId: id}))
	wantCode(t, "cancel while RESUME_QUEUED", err, connect.CodeFailedPrecondition)
	unusable("RESUME_QUEUED")
	listed("RESUME_QUEUED", stateResumeQueued)

	// Capacity becomes free, but the device needs longer than one call.
	confirm := make(chan struct{})
	w.fake.SetResumeHook(func(ctx context.Context, _ string) error {
		select {
		case <-confirm:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	})
	w.setResumeError(nil)
	s = w.waitState(t, id, stateResuming)
	if !proto.Equal(s.GetResumeQueuedAt(), queuedAt) {
		t.Fatalf("resuming session: %v", s)
	}
	got, err = w.resume(t, owner, id)
	wantSessionState(t, "resume while RESUMING", got, err, stateResuming)
	_, err = w.pause(t, owner, id)
	wantCode(t, "pause while RESUMING", err, connect.CodeFailedPrecondition)
	unusable("RESUMING")
	listed("RESUMING", stateResuming)
	w.fake.SetSandboxState(w.osOrg, sandboxID, ownsandv1.SandboxState_SANDBOX_STATE_RUNNING)
	s = w.waitState(t, id, stateRunning)
	if s.GetResumeQueuedAt() != nil || !s.GetPausedAt().AsTime().Equal(pausedAt) || !s.GetStartedAt().AsTime().Equal(started) {
		t.Fatalf("resumed session: %v", s)
	}
	close(confirm)

	stream, err := owner.DevSession.ExecDevSession(ctx, connect.NewRequest(&sandrunv1.ExecDevSessionRequest{
		OrganizationId: w.org.ID, DevSessionId: id, ExecId: api.NewID(), Command: []string{"true"}}))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := collectExec(t, stream, func() *sandrunv1.DevSessionExecEvent { return stream.Msg().GetEvent() }); err != nil {
		t.Fatalf("exec after the resume: %v", err)
	}

	// Each change has one event with the session owner; the repeated and the
	// rejected calls have none.
	events, err := w.env.User(w.org.Admin).Audit.ListAuditEvents(ctx, connect.NewRequest(&sandrunv1.ListAuditEventsRequest{OrganizationId: w.org.ID}))
	if err != nil {
		t.Fatal(err)
	}
	byAction := map[sandrunv1.AuditAction][]*sandrunv1.AuditEvent{}
	for _, e := range events.Msg.GetEvents() {
		byAction[e.GetAction()] = append(byAction[e.GetAction()], e)
	}
	paused, resumed := byAction[sandrunv1.AuditAction_AUDIT_ACTION_DEV_SESSION_PAUSED], byAction[sandrunv1.AuditAction_AUDIT_ACTION_DEV_SESSION_RESUMED]
	if len(paused) != 1 || len(resumed) != 1 {
		t.Fatalf("%d pause and %d resume events, want one each", len(paused), len(resumed))
	}
	for _, e := range []*sandrunv1.AuditEvent{paused[0], resumed[0]} {
		if e.GetTargetId() != id || e.GetTargetKind() != sandrunv1.AuditTargetKind_AUDIT_TARGET_KIND_DEV_SESSION ||
			e.GetActorUserId() != w.org.Member || e.GetSubjectUserId() != w.org.Member || e.GetActorClientId() != "" {
			t.Fatalf("event %v", e)
		}
	}
	if paused[0].GetActorApiKeyId() != "" || resumed[0].GetActorApiKeyId() == "" {
		t.Fatalf("API key of the events: %v %v", paused[0], resumed[0])
	}

	// A session that ended can be neither paused nor resumed.
	if _, err := owner.DevSession.DeleteDevSession(ctx, connect.NewRequest(&sandrunv1.DeleteDevSessionRequest{OrganizationId: w.org.ID, DevSessionId: id})); err != nil {
		t.Fatal(err)
	}
	_, err = w.pause(t, owner, id)
	wantCode(t, "pause of an ended session", err, connect.CodeFailedPrecondition)
	_, err = w.resume(t, owner, id)
	wantCode(t, "resume of an ended session", err, connect.CodeFailedPrecondition)
	if s := w.session(t, id); s.GetDeviceState() != sandrunv1.DeviceState_DEVICE_STATE_UNSPECIFIED {
		t.Fatalf("ended session reports a device state: %v", s)
	}
}

// TestDevSessionPauseNeedsRunning rejects a pause before the session runs.
func TestDevSessionPauseNeedsRunning(t *testing.T) {
	t.Parallel()
	w := newWorkWorld(t, devsession.Timing{})
	profileID := w.createProfile(t, devProfileProto("linux-dev", 0, 0))
	owner := w.env.User(w.org.Member)
	w.fake.Update(w.osOrg, func(o *ownsandfake.Org) { o.StartRunning = false })
	id := w.waitState(t, w.createSession(t, owner, profileID).GetDevSessionId(), sandrunv1.RequestState_REQUEST_STATE_STARTING).GetDevSessionId()
	_, err := w.pause(t, owner, id)
	wantCode(t, "pause while STARTING", err, connect.CodeFailedPrecondition)
	_, err = w.resume(t, owner, id)
	wantCode(t, "resume while STARTING", err, connect.CodeFailedPrecondition)
	w.fake.Update(w.osOrg, func(o *ownsandfake.Org) { o.CreateError = errNoCapacity })
	id = w.createSession(t, owner, profileID).GetDevSessionId()
	_, err = w.pause(t, owner, id)
	wantCode(t, "pause while QUEUED", err, connect.CodeFailedPrecondition)
	_, err = w.resume(t, owner, id)
	wantCode(t, "resume while QUEUED", err, connect.CodeFailedPrecondition)
}

// TestDevSessionPauseRetries keeps a session PAUSING while OwnSand cannot
// confirm the pause, and finishes it afterwards.
func TestDevSessionPauseRetries(t *testing.T) {
	t.Parallel()
	w := newWorkWorld(t, devsession.Timing{})
	owner := w.env.User(w.org.Member)
	s := w.waitState(t, w.createSession(t, owner, w.createProfile(t, devProfileProto("linux-dev", 0, 0))).GetDevSessionId(), stateRunning)
	w.fake.Update(w.osOrg, func(o *ownsandfake.Org) {
		o.PauseError = connect.NewWireError(connect.CodeUnavailable, errors.New("PauseSandbox timed out"))
	})
	if _, err := w.pause(t, owner, s.GetDevSessionId()); err != nil {
		t.Fatal(err)
	}
	eventually(t, "repeated pause calls", func() bool { return w.fake.Calls("PauseSandbox") > 2 })
	if got := w.session(t, s.GetDevSessionId()); got.GetState() != statePausing || got.GetPausedAt() != nil {
		t.Fatalf("session %v", got)
	}
	w.fake.Update(w.osOrg, func(o *ownsandfake.Org) { o.PauseError = nil })
	w.waitState(t, s.GetDevSessionId(), statePaused)
}

// TestDevSessionResumeQueueOrder dispatches resumes and creations in one
// priority order. A resume has the current priority of its runner profile and
// waits from the time of the resume, not from the creation.
func TestDevSessionResumeQueueOrder(t *testing.T) {
	t.Parallel()
	w := newWorkWorld(t, devsession.Timing{})
	ctx := t.Context()
	normal := w.createProfile(t, devProfileProto("normal", 0, sandrunv1.Priority_PRIORITY_NORMAL))
	// The vCPU count tells the create calls of the two profiles apart.
	highProfile := devProfileProto("high", 0, sandrunv1.Priority_PRIORITY_HIGH)
	highProfile.Resources.VcpuCount++
	high := w.createProfile(t, highProfile)
	rising := w.createProfile(t, devProfileProto("rising", 0, sandrunv1.Priority_PRIORITY_LOW))
	owner := w.env.User(w.org.Member)
	w.fake.Update(w.osOrg, func(o *ownsandfake.Org) { o.MaxSandboxes = 1 })
	paused := func(profileID string) string {
		t.Helper()
		id := w.waitState(t, w.createSession(t, owner, profileID).GetDevSessionId(), stateRunning).GetDevSessionId()
		if _, err := w.pause(t, owner, id); err != nil {
			t.Fatal(err)
		}
		w.waitState(t, id, statePaused)
		return id
	}
	a, b := paused(normal), paused(rising)
	// The pauses freed the capacity, and this session takes it.
	w.waitState(t, w.createSession(t, owner, normal).GetDevSessionId(), stateRunning)

	w.env.Clock.Advance(time.Second)
	older := w.createSession(t, owner, normal).GetDevSessionId()
	w.env.Clock.Advance(time.Second)
	if _, err := w.resume(t, owner, a); err != nil {
		t.Fatal(err)
	}
	w.env.Clock.Advance(time.Second)
	first := w.createSession(t, owner, high).GetDevSessionId()
	// The profile of b got a higher priority after b was created.
	if _, err := w.env.User(w.org.Admin).Profile.UpdateRunnerProfile(ctx, connect.NewRequest(&sandrunv1.UpdateRunnerProfileRequest{
		OrganizationId: w.org.ID, RunnerProfileId: rising, Profile: &sandrunv1.RunnerProfile{Priority: sandrunv1.Priority_PRIORITY_HIGH},
		UpdateMask: &fieldmaskpb.FieldMask{Paths: []string{"priority"}}})); err != nil {
		t.Fatal(err)
	}
	w.env.Clock.Advance(time.Second)
	if _, err := w.resume(t, owner, b); err != nil {
		t.Fatal(err)
	}
	if got := workRequest(t, w, b).GetPriority(); got != sandrunv1.Priority_PRIORITY_HIGH {
		t.Fatalf("priority of the resume = %v", got)
	}
	stays(t, "the sessions wait for capacity", func() bool {
		return w.session(t, a).GetState() == stateResumeQueued && w.session(t, b).GetState() == stateResumeQueued &&
			w.session(t, first).GetState() == stateQueued && w.session(t, older).GetState() == stateQueued
	})

	// A pass offers each waiting session to OwnSand in queue order. The test reads
	// this order from the calls of one whole pass while nothing fits. It does not
	// free capacity to see which session starts: capacity that becomes free in the
	// middle of a pass goes to the next session of that pass.
	sandboxes := map[string]string{w.sandboxOf(t, w.session(t, a)): a, w.sandboxOf(t, w.session(t, b)): b}
	var mu sync.Mutex
	var calls []string
	record := func(id string) {
		mu.Lock()
		defer mu.Unlock()
		calls = append(calls, id)
	}
	w.fake.SetCreateRequestHook(func(_ context.Context, req *ownsandv1.CreateSandboxRequest) error {
		if req.GetResources().GetVcpuCount() == highProfile.GetResources().GetVcpuCount() {
			record(first)
		} else {
			record(older)
		}
		return nil
	})
	w.fake.SetResumeHook(func(_ context.Context, sandboxID string) error {
		record(sandboxes[sandboxID])
		return nil
	})
	// The pass that runs when the hooks are set can be recorded in part, so the
	// checked pass is the one between the second and the third call for first.
	order := []string{first, b, older, a}
	var pass []string
	eventually(t, "a whole pass", func() bool {
		mu.Lock()
		defer mu.Unlock()
		var starts []int
		for i, id := range calls {
			if id == first {
				starts = append(starts, i)
			}
		}
		if len(starts) < 3 {
			return false
		}
		pass = slices.Clone(calls[starts[1]:starts[2]])
		return true
	})
	if !slices.Equal(pass, order) {
		t.Fatalf("a pass offered the sessions %v, want %v", pass, order)
	}
	w.fake.Update(w.osOrg, func(o *ownsandfake.Org) { o.MaxSandboxes = 0 })
	for _, id := range order {
		w.waitState(t, id, stateRunning)
	}
}

// resumeQueuePausedWorld builds a world where the paused dev session a and the
// queued request b of the same profile wait behind another profile that holds
// the only sandbox. The listed profile contains only a and b.
func resumeQueuePausedWorld(t *testing.T) (w *workWorld, owner *testenv.Clients, profile, a, b string) {
	t.Helper()
	w = newWorkWorld(t, devsession.Timing{})
	owner = w.env.User(w.org.Member)
	profile = w.createProfile(t, devProfileProto("queue", 0, sandrunv1.Priority_PRIORITY_NORMAL))
	holderProfile := w.createProfile(t, devProfileProto("holder", 0, sandrunv1.Priority_PRIORITY_NORMAL))
	w.fake.Update(w.osOrg, func(o *ownsandfake.Org) { o.MaxSandboxes = 1 })
	a = w.waitState(t, w.createSession(t, owner, profile).GetDevSessionId(), stateRunning).GetDevSessionId()
	if _, err := w.pause(t, owner, a); err != nil {
		t.Fatal(err)
	}
	w.waitState(t, a, statePaused)
	holder := w.createSession(t, owner, holderProfile).GetDevSessionId()
	w.waitState(t, holder, stateRunning)
	w.env.Clock.Advance(time.Second)
	b = w.createSession(t, owner, profile).GetDevSessionId()
	w.waitState(t, b, stateQueued)
	return w, owner, profile, a, b
}

// resumeQueueOrderWorld is resumeQueuePausedWorld after the owner of a asked
// to resume it, with a resume time later than the creation of b.
func resumeQueueOrderWorld(t *testing.T) (w *workWorld, owner *testenv.Clients, profile, a, b string) {
	t.Helper()
	w, owner, profile, a, b = resumeQueuePausedWorld(t)
	w.env.Clock.Advance(time.Second)
	if _, err := w.resume(t, owner, a); err != nil {
		t.Fatal(err)
	}
	w.waitState(t, a, stateResumeQueued)
	return w, owner, profile, a, b
}

// TestDevSessionListRequestsResumeQueueOrder lists open requests after a paused
// dev session resumes behind a queued request that is newer than the session.
// The list orders the RESUME_QUEUED session by its resume time, like the
// dispatcher, not by its original queue time.
func TestDevSessionListRequestsResumeQueueOrder(t *testing.T) {
	t.Parallel()
	w, owner, profile, a, b := resumeQueueOrderWorld(t)

	// The original queue time of a is earlier than b, but its resume time is
	// later. Both the active-only and the mixed list return b first.
	for _, includeEnded := range []bool{false, true} {
		var got []string
		token := ""
		for page := 0; ; page++ {
			if page > 3 {
				t.Fatalf("IncludeEnded=%v: pagination did not end, requests %v", includeEnded, got)
			}
			resp, err := owner.Work.ListRequests(t.Context(), connect.NewRequest(&sandrunv1.ListRequestsRequest{
				OrganizationId: w.org.ID, RunnerProfileId: profile, IncludeEnded: includeEnded, PageSize: 1, PageToken: token}))
			if err != nil {
				t.Fatal(err)
			}
			for _, r := range resp.Msg.GetRequests() {
				got = append(got, r.GetRequestId())
			}
			if token = resp.Msg.GetNextPageToken(); token == "" {
				break
			}
		}
		if want := []string{b, a}; !slices.Equal(got, want) {
			t.Fatalf("IncludeEnded=%v: requests = %v, want %v", includeEnded, got, want)
		}
	}
}

// TestDevSessionListRequestsResumeTransitionPagination reads pages of open
// requests while a RESUME_QUEUED dev session changes state between the page
// reads. Its resume time stays the continuation key, so the later page returns
// it and no request is skipped or repeated.
func TestDevSessionListRequestsResumeTransitionPagination(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name   string
		change func(t *testing.T, w *workWorld, a string)
		want   sandrunv1.RequestState
	}{
		{
			name: "resuming",
			// A resume call that reaches its limit counts as accepted, so the
			// dispatcher moves the dev session to RESUMING while the sandbox
			// stays PAUSED.
			change: func(t *testing.T, w *workWorld, _ string) {
				w.fake.SetResumeHook(func(context.Context, string) error {
					return connect.NewWireError(connect.CodeDeadlineExceeded, errors.New("resume call limit"))
				})
			},
			want: stateResuming,
		},
		{
			name: "running",
			change: func(t *testing.T, w *workWorld, a string) {
				w.fake.SetSandboxState(w.osOrg, w.sandboxOf(t, w.session(t, a)), ownsandv1.SandboxState_SANDBOX_STATE_RUNNING)
			},
			want: stateRunning,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			w, owner, profile, a, b := resumeQueueOrderWorld(t)
			list := func(includeEnded bool, token string) ([]string, string) {
				t.Helper()
				resp, err := owner.Work.ListRequests(t.Context(), connect.NewRequest(&sandrunv1.ListRequestsRequest{
					OrganizationId: w.org.ID, RunnerProfileId: profile, IncludeEnded: includeEnded, PageSize: 1, PageToken: token}))
				if err != nil {
					t.Fatal(err)
				}
				var ids []string
				for _, r := range resp.Msg.GetRequests() {
					ids = append(ids, r.GetRequestId())
				}
				return ids, resp.Msg.GetNextPageToken()
			}

			// The first page of each order returns b, whose token sorts before
			// the resume time of a.
			tokens := map[bool]string{}
			for _, includeEnded := range []bool{false, true} {
				got, token := list(includeEnded, "")
				if want := []string{b}; !slices.Equal(got, want) || token == "" {
					t.Fatalf("IncludeEnded=%v: first page = %v, token %q, want %v", includeEnded, got, token, want)
				}
				tokens[includeEnded] = token
			}

			// The change of state of a between the page reads must not move its
			// continuation key back before b, or the next page loses it.
			tc.change(t, w, a)
			w.waitState(t, a, tc.want)
			for _, includeEnded := range []bool{false, true} {
				var got []string
				token := tokens[includeEnded]
				for page := 0; token != ""; page++ {
					if page > 3 {
						t.Fatalf("IncludeEnded=%v: pagination did not end, requests %v", includeEnded, got)
					}
					var ids []string
					ids, token = list(includeEnded, token)
					got = append(got, ids...)
				}
				if want := []string{a}; !slices.Equal(got, want) {
					t.Fatalf("IncludeEnded=%v: remaining requests = %v, want %v", includeEnded, got, want)
				}
			}
		})
	}
}

// TestDevSessionListRequestsOlderInstanceResumeUpdate updates the paused dev
// session a the way an instance of the previous release does: the resume
// changes resume_queue_time without queue_order_time, and the later start of
// the resume clears the resume fields. The list keeps the latest resume time
// and orders b before a in both updates.
func TestDevSessionListRequestsOlderInstanceResumeUpdate(t *testing.T) {
	t.Parallel()
	w, owner, profile, a, b := resumeQueuePausedWorld(t)
	w.env.Clock.Advance(time.Second)
	resumeAt := w.env.Clock.Now()
	oldUpdate := func(resume *time.Time, state sandrunv1.RequestState) {
		t.Helper()
		resumeTime, deadline := any(nil), any(nil)
		if resume != nil {
			resumeTime, deadline = *resume, resume.Add(time.Hour)
		}
		ct, err := w.env.DB.Pool.Exec(t.Context(), `UPDATE requests SET state = $2, resume_queue_time = $3, resume_queue_deadline = $4, update_time = $5
			WHERE request_id = $1 AND queue_order_time IS NOT NULL`, a, int16(state), resumeTime, deadline, resumeAt)
		if err != nil {
			t.Fatal(err)
		}
		if n := ct.RowsAffected(); n != 1 {
			t.Fatalf("older-instance update changed %d rows, want 1", n)
		}
	}
	list := func(includeEnded bool) []string {
		t.Helper()
		var got []string
		token := ""
		for page := 0; ; page++ {
			if page > 3 {
				t.Fatalf("IncludeEnded=%v: pagination did not end, requests %v", includeEnded, got)
			}
			resp, err := owner.Work.ListRequests(t.Context(), connect.NewRequest(&sandrunv1.ListRequestsRequest{
				OrganizationId: w.org.ID, RunnerProfileId: profile, IncludeEnded: includeEnded, PageSize: 1, PageToken: token}))
			if err != nil {
				t.Fatal(err)
			}
			for _, r := range resp.Msg.GetRequests() {
				got = append(got, r.GetRequestId())
			}
			if token = resp.Msg.GetNextPageToken(); token == "" {
				return got
			}
		}
	}
	oldUpdate(&resumeAt, stateResumeQueued)
	for _, includeEnded := range []bool{false, true} {
		if got := list(includeEnded); !slices.Equal(got, []string{b, a}) {
			t.Fatalf("IncludeEnded=%v after the old resume: requests = %v, want %v", includeEnded, got, []string{b, a})
		}
	}
	oldUpdate(nil, stateRunning)
	for _, includeEnded := range []bool{false, true} {
		if got := list(includeEnded); !slices.Equal(got, []string{b, a}) {
			t.Fatalf("IncludeEnded=%v after clearing the resume fields: requests = %v, want %v", includeEnded, got, []string{b, a})
		}
	}
}

// TestDevSessionResumeDoesNotBlockQueue keeps a resume that does not fit in the
// queue while a request behind it starts.
func TestDevSessionResumeDoesNotBlockQueue(t *testing.T) {
	t.Parallel()
	w := newWorkWorld(t, devsession.Timing{})
	profileID := w.createProfile(t, devProfileProto("linux-dev", 0, 0))
	owner := w.env.User(w.org.Member)
	s := w.sessionIn(t, owner, profileID, stateResumeQueued)
	w.waitState(t, w.createSession(t, owner, profileID).GetDevSessionId(), stateRunning)
	if got := w.session(t, s.GetDevSessionId()); got.GetState() != stateResumeQueued {
		t.Fatalf("session %v", got)
	}
}

// TestDevSessionResumeMaxQueueWait returns a resume to PAUSED at the end of the
// maximum queue wait of its profile. The owner can ask again.
func TestDevSessionResumeMaxQueueWait(t *testing.T) {
	t.Parallel()
	w := newWorkWorld(t, devsession.Timing{})
	profileID := w.createProfile(t, devProfileProto("linux-dev", 0, 0))
	owner := w.env.User(w.org.Member)
	s := w.sessionIn(t, owner, profileID, statePaused)
	id := s.GetDevSessionId()
	// The wait of the resume starts with the resume, not with the creation.
	w.env.Clock.Advance(2 * time.Hour)
	w.setResumeError(errNoCapacity)
	if _, err := w.resume(t, owner, id); err != nil {
		t.Fatal(err)
	}
	w.env.Clock.Advance(59 * time.Minute)
	stays(t, "the resume waits", func() bool { return w.session(t, id).GetState() == stateResumeQueued })
	w.env.Clock.Advance(time.Minute)
	got := w.waitState(t, id, statePaused)
	if got.GetResumeQueuedAt() != nil || got.GetEndReason() != 0 || got.GetEndedAt() != nil || !proto.Equal(got.GetPausedAt(), s.GetPausedAt()) {
		t.Fatalf("session after the maximum queue wait: %v", got)
	}
	if r := w.runner(t, got.GetRunnerId()); r.GetState() != sandrunv1.RunnerState_RUNNER_STATE_BUSY {
		t.Fatalf("runner %v", r)
	}
	w.setResumeError(nil)
	if _, err := w.resume(t, owner, id); err != nil {
		t.Fatal(err)
	}
	w.waitState(t, id, stateRunning)
}

// TestDevSessionResumeExpiresDuringPass ends the maximum queue wait of two
// resumes while the dispatcher pass that read both waits for the first one. The
// first call is in progress, so its result decides. The second resume expired
// before its call, so its sandbox stays paused.
func TestDevSessionResumeExpiresDuringPass(t *testing.T) {
	t.Parallel()
	timing := testenv.FastWorkTiming()
	timing.CreateTimeout = time.Minute
	w := newWorkWorldWithTiming(t, devsession.Timing{}, &timing)
	profileID := w.createProfile(t, devProfileProto("linux-dev", 0, 0))
	owner := w.env.User(w.org.Member)
	first, second := w.sessionIn(t, owner, profileID, statePaused), w.sessionIn(t, owner, profileID, statePaused)
	firstSandbox, secondSandbox := w.sandboxOf(t, first), w.sandboxOf(t, second)

	// Both resumes are in the queue before a call can succeed. Then the first
	// call waits, and the calls for the second sandbox are counted.
	w.setResumeError(errNoCapacity)
	for _, s := range []*sandrunv1.DevSession{first, second} {
		if _, err := w.resume(t, owner, s.GetDevSessionId()); err != nil {
			t.Fatal(err)
		}
		w.env.Clock.Advance(time.Second)
	}
	entered, release := make(chan struct{}), make(chan struct{})
	var enter sync.Once
	var secondCalls atomic.Int32
	w.fake.SetResumeHook(func(ctx context.Context, sandboxID string) error {
		if sandboxID != firstSandbox {
			secondCalls.Add(1)
			return nil
		}
		enter.Do(func() { close(entered) })
		select {
		case <-release:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	})
	select {
	case <-entered:
	case <-time.After(observeBudget):
		t.Fatal("the first resume was not sent")
	}
	// A pass that began before the hook can have sent the second resume.
	before := secondCalls.Load()
	w.env.Clock.Advance(time.Hour)
	w.waitState(t, second.GetDevSessionId(), statePaused)
	stays(t, "the resume with a call in progress", func() bool { return w.session(t, first.GetDevSessionId()).GetState() == stateResumeQueued })
	w.setResumeError(nil)
	close(release)
	w.waitState(t, first.GetDevSessionId(), stateRunning)
	stays(t, "the expired resume", func() bool { return w.session(t, second.GetDevSessionId()).GetState() == statePaused })
	if got := secondCalls.Load(); got != before {
		t.Fatalf("%d calls resumed the sandbox of an expired resume", got-before)
	}
	if state := w.sandboxState(t, secondSandbox); state != ownsandv1.SandboxState_SANDBOX_STATE_PAUSED {
		t.Fatalf("sandbox of the expired resume: %v", state)
	}
	// The owner can ask again.
	if _, err := w.resume(t, owner, second.GetDevSessionId()); err != nil {
		t.Fatal(err)
	}
	w.waitState(t, second.GetDevSessionId(), stateRunning)
}

// TestDevSessionResumeUnconfirmed returns a resume that OwnSand accepted and the
// device never confirmed to the queue.
func TestDevSessionResumeUnconfirmed(t *testing.T) {
	t.Parallel()
	w := newWorkWorld(t, devsession.Timing{})
	owner := w.env.User(w.org.Member)
	s := w.sessionIn(t, owner, w.createProfile(t, devProfileProto("linux-dev", 0, 0)), stateResuming)
	id := s.GetDevSessionId()
	stays(t, "the resume is in progress", func() bool { return w.session(t, id).GetState() == stateResuming })
	w.setResumeError(errNoCapacity)
	w.fake.SetResumeHook(nil)
	w.env.Clock.Advance(2 * time.Minute)
	got := w.waitState(t, id, stateResumeQueued)
	if !proto.Equal(got.GetResumeQueuedAt(), s.GetResumeQueuedAt()) {
		t.Fatalf("the resume lost its place in the queue: %v", got)
	}
	w.setResumeError(nil)
	w.waitState(t, id, stateRunning)
}

// TestDevSessionFollowsLateResume follows a sandbox that runs although the
// session is PAUSED, for example after a resume whose answer was lost.
func TestDevSessionFollowsLateResume(t *testing.T) {
	t.Parallel()
	w := newWorkWorld(t, devsession.Timing{})
	owner := w.env.User(w.org.Member)
	profileID := w.createProfile(t, devProfileProto("linux-dev", 0, 0))
	for _, state := range []sandrunv1.RequestState{statePaused, stateResumeQueued} {
		s := w.sessionIn(t, owner, profileID, state)
		w.fake.SetSandboxState(w.osOrg, w.sandboxOf(t, s), ownsandv1.SandboxState_SANDBOX_STATE_RUNNING)
		if got := w.waitState(t, s.GetDevSessionId(), stateRunning); got.GetResumeQueuedAt() != nil {
			t.Fatalf("session %v", got)
		}
	}
}

// TestDevSessionResumeWithoutProfile resumes a session whose runner profile was
// deleted while it was paused, with the priority and the wait of its creation.
func TestDevSessionResumeWithoutProfile(t *testing.T) {
	t.Parallel()
	w := newWorkWorld(t, devsession.Timing{})
	owner := w.env.User(w.org.Member)
	profileID := w.createProfile(t, devProfileProto("linux-dev", 0, sandrunv1.Priority_PRIORITY_LOW))
	id := w.sessionIn(t, owner, profileID, statePaused).GetDevSessionId()
	if _, err := w.env.User(w.org.Admin).Profile.DeleteRunnerProfile(t.Context(), connect.NewRequest(&sandrunv1.DeleteRunnerProfileRequest{
		OrganizationId: w.org.ID, RunnerProfileId: profileID})); err != nil {
		t.Fatal(err)
	}
	if got := w.session(t, id); got.GetState() != statePaused {
		t.Fatalf("session after the profile deletion: %v", got)
	}
	w.setResumeError(errNoCapacity)
	if _, err := w.resume(t, owner, id); err != nil {
		t.Fatal(err)
	}
	if got := workRequest(t, w, id).GetPriority(); got != sandrunv1.Priority_PRIORITY_LOW {
		t.Fatalf("priority %v", got)
	}
	w.env.Clock.Advance(time.Hour)
	w.waitState(t, id, statePaused)
	w.setResumeError(nil)
	if _, err := w.resume(t, owner, id); err != nil {
		t.Fatal(err)
	}
	w.waitState(t, id, stateRunning)
}

// TestDevSessionResumeWithoutProfileAfterResume resumes a session without its
// runner profile after an earlier resume took another priority from the profile.
// The resume then has the priority of the creation.
func TestDevSessionResumeWithoutProfileAfterResume(t *testing.T) {
	t.Parallel()
	w := newWorkWorld(t, devsession.Timing{})
	ctx := t.Context()
	owner, admin := w.env.User(w.org.Member), w.env.User(w.org.Admin)
	profileID := w.createProfile(t, devProfileProto("linux-dev", 0, sandrunv1.Priority_PRIORITY_HIGH))
	id := w.sessionIn(t, owner, profileID, statePaused).GetDevSessionId()
	resume := func(what string, want sandrunv1.Priority) {
		t.Helper()
		if _, err := w.resume(t, owner, id); err != nil {
			t.Fatal(err)
		}
		if got := workRequest(t, w, id).GetPriority(); got != want {
			t.Fatalf("priority of the %s = %v, want %v", what, got, want)
		}
		w.waitState(t, id, stateRunning)
		if _, err := w.pause(t, owner, id); err != nil {
			t.Fatal(err)
		}
		w.waitState(t, id, statePaused)
	}
	for _, priority := range []sandrunv1.Priority{sandrunv1.Priority_PRIORITY_LOW, sandrunv1.Priority_PRIORITY_NORMAL} {
		if _, err := admin.Profile.UpdateRunnerProfile(ctx, connect.NewRequest(&sandrunv1.UpdateRunnerProfileRequest{
			OrganizationId: w.org.ID, RunnerProfileId: profileID, Profile: &sandrunv1.RunnerProfile{Priority: priority},
			UpdateMask: &fieldmaskpb.FieldMask{Paths: []string{"priority"}}})); err != nil {
			t.Fatal(err)
		}
		resume("resume with the profile", priority)
	}
	if _, err := admin.Profile.DeleteRunnerProfile(ctx, connect.NewRequest(&sandrunv1.DeleteRunnerProfileRequest{
		OrganizationId: w.org.ID, RunnerProfileId: profileID})); err != nil {
		t.Fatal(err)
	}
	resume("resume without the profile", sandrunv1.Priority_PRIORITY_HIGH)
}

// TestDevSessionResumeReclaimsWarmRunner frees capacity for a resume from the
// warm runners of the same device only.
func TestDevSessionResumeReclaimsWarmRunner(t *testing.T) {
	t.Parallel()
	w := newWorkWorld(t, devsession.Timing{})
	owner := w.env.User(w.org.Member)
	// The fake alternates between two devices: the session gets device-0, and the
	// warm runners get device-1 and device-0.
	s := w.sessionIn(t, owner, w.createProfile(t, devProfileProto("linux-dev", 0, 0)), statePaused)
	w.createProfile(t, devProfileProto("warm", 2, 0))
	warm := func() []*sandrunv1.Runner {
		ctx, cancel := context.WithTimeout(t.Context(), testenv.FixtureRPCTimeout())
		defer cancel()
		rs, err := listRunners(ctx, owner.Work, w.org.ID, sandrunv1.RunnerState_RUNNER_STATE_WARM)
		if err != nil {
			t.Fatal(err)
		}
		return rs
	}
	eventually(t, "two warm runners", func() bool { return len(warm()) == 2 })
	device := s.GetOwnsandDeviceId()
	onDevice := func(rs []*sandrunv1.Runner) (same, other int) {
		for _, r := range rs {
			if r.GetOwnsandDeviceId() == device {
				same++
			} else {
				other++
			}
		}
		return same, other
	}
	if same, other := onDevice(warm()); same != 1 || other != 1 {
		t.Fatalf("warm runners on %s and elsewhere: %d and %d", device, same, other)
	}
	w.setResumeError(errNoCapacity)
	if _, err := w.resume(t, owner, s.GetDevSessionId()); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the warm runner of the device to be reclaimed", func() bool { same, _ := onDevice(warm()); return same == 0 })
	// The waiting resume is demand, so no warm runner takes the capacity again.
	stays(t, "the warm runners", func() bool { same, other := onDevice(warm()); return same == 0 && other == 1 })
	w.setResumeError(nil)
	w.waitState(t, s.GetDevSessionId(), stateRunning)
}

// TestDevSessionEndsWhilePaused maps the OwnSand end reasons of a paused or
// resuming sandbox.
func TestDevSessionEndsWhilePaused(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		state   sandrunv1.RequestState
		reason  ownsandv1.SandboxEndReason
		sandbox ownsandv1.SandboxState
		want    sandrunv1.RequestState
		end     sandrunv1.RequestEndReason
		runner  sandrunv1.RunnerState
	}{
		"restore failed": {stateResuming, ownsandv1.SandboxEndReason_SANDBOX_END_REASON_RESTORE_FAILED, ownsandv1.SandboxState_SANDBOX_STATE_FAILED,
			stateFailed, sandrunv1.RequestEndReason_REQUEST_END_REASON_RESTORE_FAILED, sandrunv1.RunnerState_RUNNER_STATE_FAILED},
		"restore failed in the queue": {stateResumeQueued, ownsandv1.SandboxEndReason_SANDBOX_END_REASON_RESTORE_FAILED, ownsandv1.SandboxState_SANDBOX_STATE_FAILED,
			stateFailed, sandrunv1.RequestEndReason_REQUEST_END_REASON_RESTORE_FAILED, sandrunv1.RunnerState_RUNNER_STATE_FAILED},
		"lost while paused": {statePaused, ownsandv1.SandboxEndReason_SANDBOX_END_REASON_LOST_ON_DEVICE, ownsandv1.SandboxState_SANDBOX_STATE_FAILED,
			stateFailed, sandrunv1.RequestEndReason_REQUEST_END_REASON_RUNNER_LOST, sandrunv1.RunnerState_RUNNER_STATE_FAILED},
		"device removed while pausing": {statePausing, ownsandv1.SandboxEndReason_SANDBOX_END_REASON_DEVICE_REMOVED, ownsandv1.SandboxState_SANDBOX_STATE_FAILED,
			stateFailed, sandrunv1.RequestEndReason_REQUEST_END_REASON_RUNNER_LOST, sandrunv1.RunnerState_RUNNER_STATE_FAILED},
		"max ttl while paused": {statePaused, ownsandv1.SandboxEndReason_SANDBOX_END_REASON_MAX_TTL_EXPIRED, ownsandv1.SandboxState_SANDBOX_STATE_DELETED,
			stateEnded, sandrunv1.RequestEndReason_REQUEST_END_REASON_SESSION_TTL_EXPIRED, sandrunv1.RunnerState_RUNNER_STATE_DELETED},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			w := newWorkWorld(t, devsession.Timing{})
			s := w.sessionIn(t, w.env.User(w.org.Member), w.createProfile(t, devProfileProto("linux-dev", 0, 0)), tc.state)
			w.fake.EndSandbox(w.osOrg, w.sandboxOf(t, s), tc.reason, tc.sandbox)
			got := w.waitState(t, s.GetDevSessionId(), tc.want)
			if got.GetEndReason() != tc.end || got.GetResumeQueuedAt() != nil || got.GetDeviceState() != 0 {
				t.Fatalf("session %v", got)
			}
			if r := w.runner(t, got.GetRunnerId()); r.GetState() != tc.runner || r.GetEndReason() != sandrunv1.RunnerEndReason_RUNNER_END_REASON_SANDBOX_ENDED {
				t.Fatalf("runner %v", r)
			}
		})
	}
}

// TestDevSessionDeviceState reports an unreachable device in every state with a
// runner, and keeps the session.
func TestDevSessionDeviceState(t *testing.T) {
	t.Parallel()
	w := newWorkWorld(t, devsession.Timing{})
	owner := w.env.User(w.org.Member)
	profileID := w.createProfile(t, devProfileProto("linux-dev", 0, 0))
	for _, state := range []sandrunv1.RequestState{stateRunning, statePaused} {
		s := w.waitState(t, w.createSession(t, owner, profileID).GetDevSessionId(), stateRunning)
		id, sandboxID := s.GetDevSessionId(), w.sandboxOf(t, s)
		before := ownsandv1.SandboxState_SANDBOX_STATE_RUNNING
		if state == statePaused {
			if _, err := w.pause(t, owner, id); err != nil {
				t.Fatal(err)
			}
			w.waitState(t, id, statePaused)
			before = ownsandv1.SandboxState_SANDBOX_STATE_PAUSED
		}
		device := func(want sandrunv1.DeviceState) {
			t.Helper()
			eventually(t, "device state "+want.String(), func() bool { return w.session(t, id).GetDeviceState() == want })
			if got := w.session(t, id); got.GetState() != state {
				t.Fatalf("session %v, want %v", got, state)
			}
		}
		device(sandrunv1.DeviceState_DEVICE_STATE_ONLINE)
		w.fake.SetSandboxState(w.osOrg, sandboxID, ownsandv1.SandboxState_SANDBOX_STATE_UNREACHABLE)
		device(sandrunv1.DeviceState_DEVICE_STATE_OFFLINE)
		if state == statePaused {
			// An offline device leaves the resume in the queue until it returns.
			if _, err := w.resume(t, owner, id); err != nil {
				t.Fatal(err)
			}
			stays(t, "the resume waits for the device", func() bool { return w.session(t, id).GetState() == stateResumeQueued })
		}
		w.fake.SetSandboxState(w.osOrg, sandboxID, before)
		if state == statePaused {
			w.waitState(t, id, stateRunning)
			state = stateRunning
		}
		device(sandrunv1.DeviceState_DEVICE_STATE_ONLINE)
	}
	// An offline device delays a pause.
	s := w.waitState(t, w.createSession(t, owner, profileID).GetDevSessionId(), stateRunning)
	w.fake.SetSandboxState(w.osOrg, w.sandboxOf(t, s), ownsandv1.SandboxState_SANDBOX_STATE_UNREACHABLE)
	if _, err := w.pause(t, owner, s.GetDevSessionId()); err != nil {
		t.Fatal(err)
	}
	stays(t, "the pause waits for the device", func() bool { return w.session(t, s.GetDevSessionId()).GetState() == statePausing })
	w.fake.SetSandboxState(w.osOrg, w.sandboxOf(t, s), ownsandv1.SandboxState_SANDBOX_STATE_RUNNING)
	w.waitState(t, s.GetDevSessionId(), statePaused)
}

// TestDevSessionTeardownInPauseStates ends a session in each pause state with
// each operation that ends sessions, and deletes its sandbox.
func TestDevSessionTeardownInPauseStates(t *testing.T) {
	t.Parallel()
	for _, state := range pauseStates {
		for name, tc := range map[string]struct {
			end    func(context.Context, *workWorld, string) error
			reason sandrunv1.RequestEndReason
			gone   bool
		}{
			"owner deletes": {reason: sandrunv1.RequestEndReason_REQUEST_END_REASON_SESSION_DELETED, end: func(ctx context.Context, w *workWorld, id string) error {
				_, err := w.env.User(w.org.Member).DevSession.DeleteDevSession(ctx, connect.NewRequest(&sandrunv1.DeleteDevSessionRequest{OrganizationId: w.org.ID, DevSessionId: id}))
				return err
			}},
			"admin deletes": {reason: sandrunv1.RequestEndReason_REQUEST_END_REASON_SESSION_DELETED, end: func(ctx context.Context, w *workWorld, id string) error {
				_, err := w.env.User(w.org.Admin).DevSession.DeleteDevSession(ctx, connect.NewRequest(&sandrunv1.DeleteDevSessionRequest{OrganizationId: w.org.ID, DevSessionId: id}))
				return err
			}},
			"member removed": {reason: sandrunv1.RequestEndReason_REQUEST_END_REASON_MEMBER_REMOVED, end: func(ctx context.Context, w *workWorld, _ string) error {
				_, err := w.env.User(w.org.Owner).Member.RemoveMember(ctx, connect.NewRequest(&sandrunv1.RemoveMemberRequest{OrganizationId: w.org.ID, UserId: w.org.Member}))
				return err
			}},
			"link removed": {reason: sandrunv1.RequestEndReason_REQUEST_END_REASON_SESSION_DELETED, end: func(ctx context.Context, w *workWorld, _ string) error {
				_, err := w.env.User(w.org.Admin).OwnSandLink.RemoveOwnSandLink(ctx, connect.NewRequest(&sandrunv1.RemoveOwnSandLinkRequest{OrganizationId: w.org.ID}))
				return err
			}},
			"organization deleted": {gone: true, end: func(ctx context.Context, w *workWorld, _ string) error {
				_, err := w.env.User(w.org.Owner).Organization.DeleteOrganization(ctx, connect.NewRequest(&sandrunv1.DeleteOrganizationRequest{OrganizationId: w.org.ID}))
				return err
			}},
		} {
			t.Run(state.String()+"/"+name, func(t *testing.T) {
				t.Parallel()
				w := newWorkWorld(t, devsession.Timing{})
				s := w.sessionIn(t, w.env.User(w.org.Member), w.createProfile(t, devProfileProto("linux-dev", 0, 0)), state)
				sandboxID := w.sandboxOf(t, s)
				ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
				defer cancel()
				if err := tc.end(ctx, w, s.GetDevSessionId()); err != nil {
					t.Fatal(err)
				}
				eventually(t, "the sandbox deletion", func() bool {
					return w.sandboxState(t, sandboxID) == ownsandv1.SandboxState_SANDBOX_STATE_DELETED
				})
				if tc.gone {
					return
				}
				got := w.session(t, s.GetDevSessionId())
				if got.GetState() != stateEnded || got.GetEndReason() != tc.reason || got.GetResumeQueuedAt() != nil {
					t.Fatalf("session %v", got)
				}
				// The session left the queue: no later pass resumes it.
				w.setResumeError(nil)
				w.fake.SetResumeHook(nil)
				time.Sleep(300 * time.Millisecond)
				calls := w.fake.Calls("ResumeSandbox")
				stays(t, "the resume calls", func() bool { return w.fake.Calls("ResumeSandbox") == calls })
			})
		}
	}
}

// TestDevSessionLimitCountsPauseStates counts a paused session for the per-user
// limit in every pause state.
func TestDevSessionLimitCountsPauseStates(t *testing.T) {
	t.Parallel()
	for _, state := range pauseStates {
		t.Run(state.String(), func(t *testing.T) {
			t.Parallel()
			w := newWorkWorld(t, devsession.Timing{})
			ctx := t.Context()
			profileID := w.createProfile(t, devProfileProto("linux-dev", 0, 0))
			if _, err := w.env.User(w.org.Admin).Organization.UpdateOrganizationSettings(ctx, connect.NewRequest(&sandrunv1.UpdateOrganizationSettingsRequest{
				OrganizationId: w.org.ID, Settings: &sandrunv1.OrganizationSettings{MaxDevSessionsPerUser: proto.Int32(1)},
				UpdateMask: &fieldmaskpb.FieldMask{Paths: []string{"max_dev_sessions_per_user"}}})); err != nil {
				t.Fatal(err)
			}
			owner := w.env.User(w.org.Member)
			s := w.sessionIn(t, owner, profileID, state)
			_, err := owner.DevSession.CreateDevSession(ctx, connect.NewRequest(&sandrunv1.CreateDevSessionRequest{OrganizationId: w.org.ID, RunnerProfileId: profileID}))
			wantCode(t, "second session", err, connect.CodeResourceExhausted)
			if _, err := owner.DevSession.DeleteDevSession(ctx, connect.NewRequest(&sandrunv1.DeleteDevSessionRequest{OrganizationId: w.org.ID, DevSessionId: s.GetDevSessionId()})); err != nil {
				t.Fatal(err)
			}
			w.createSession(t, owner, profileID)
		})
	}
}

// TestDelegatedPauseAndResume lets a calling service pause and resume a session
// of its acting user, and of nobody else.
func TestDelegatedPauseAndResume(t *testing.T) {
	t.Parallel()
	opt, token, _ := delegationTokens(t)
	fake := ownsandfake.New()
	w := newWorkWorldWithOptions(t, fake, layers.Options{OwnSand: fake}, opt)
	ctx := t.Context()
	service := w.env.Bearer(token).DevSession
	id := w.waitState(t, w.createSession(t, w.env.User(w.org.Member), w.createProfile(t, devProfileProto("linux-dev", 0, 0))).GetDevSessionId(), stateRunning).GetDevSessionId()
	pause := &sandrunv1.PauseDevSessionRequest{OrganizationId: w.org.ID, DevSessionId: id}
	resume := &sandrunv1.ResumeDevSessionRequest{OrganizationId: w.org.ID, DevSessionId: id}
	for _, user := range []string{w.org.Owner, w.org.Admin} {
		_, err := service.PauseDevSession(ctx, actingAs(user, pause))
		wantCode(t, "pause for "+user, err, connect.CodePermissionDenied)
	}
	if _, err := service.PauseDevSession(ctx, actingAs(w.org.Member, pause)); err != nil {
		t.Fatal(err)
	}
	w.waitState(t, id, statePaused)
	_, err := service.ResumeDevSession(ctx, actingAs(w.org.Admin, resume))
	wantCode(t, "resume for an admin", err, connect.CodePermissionDenied)
	if _, err := service.ResumeDevSession(ctx, actingAs(w.org.Member, resume)); err != nil {
		t.Fatal(err)
	}
	w.waitState(t, id, stateRunning)
	events, err := w.env.User(w.org.Admin).Audit.ListAuditEvents(ctx, connect.NewRequest(&sandrunv1.ListAuditEventsRequest{OrganizationId: w.org.ID}))
	if err != nil {
		t.Fatal(err)
	}
	var actions []sandrunv1.AuditAction
	for _, e := range events.Msg.GetEvents() {
		if e.GetTargetId() != id || e.GetAction() == sandrunv1.AuditAction_AUDIT_ACTION_DEV_SESSION_CREATED {
			continue
		}
		if e.GetActorUserId() != w.org.Member || e.GetActorClientId() != serviceID || e.GetSubjectUserId() != w.org.Member || e.GetActorApiKeyId() != "" {
			t.Fatalf("event %v", e)
		}
		actions = append(actions, e.GetAction())
	}
	if !slices.Equal(actions, []sandrunv1.AuditAction{sandrunv1.AuditAction_AUDIT_ACTION_DEV_SESSION_RESUMED, sandrunv1.AuditAction_AUDIT_ACTION_DEV_SESSION_PAUSED}) {
		t.Fatalf("actions %v", actions)
	}
}
