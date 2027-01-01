// SPDX-License-Identifier: FSL-1.1-ALv2

package app

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/durationpb"

	pb "github.com/delinoio/mono/protos/delino/sandcrew/v1"
	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/servers/sandcrew-api/internal/db/dbtest"
	"github.com/delinoio/mono/servers/sandcrew-api/internal/sandrun/sandrunfake"
	"github.com/delinoio/mono/servers/sandcrew-api/internal/transcripts"
)

const (
	devRunning  = sandrunv1.RequestState_REQUEST_STATE_RUNNING
	devPausing  = sandrunv1.RequestState_REQUEST_STATE_PAUSING
	devPaused   = sandrunv1.RequestState_REQUEST_STATE_PAUSED
	devResuming = sandrunv1.RequestState_REQUEST_STATE_RESUMING
	devEnded    = sandrunv1.RequestState_REQUEST_STATE_ENDED
	devFailed   = sandrunv1.RequestState_REQUEST_STATE_FAILED
)

func (e *env) message(s *pb.Session, text string) *pb.SendMessageRequest {
	return &pb.SendMessageRequest{OrganizationId: e.org, SessionId: s.SessionId, ClientMessageId: dbtest.ID(e.t), Text: text}
}
func (e *env) resume(s *pb.Session) *pb.ResumeSessionRequest {
	return &pb.ResumeSessionRequest{OrganizationId: e.org, SessionId: s.SessionId}
}

func TestStates(t *testing.T) {
	t.Parallel()
	e := newEnv(t).setup()
	c := e.manual()
	e.fake.Auto(false, false, false)
	s := e.create(alice, "hi")
	g := e.guest(s.SessionId)
	if s.State != queued {
		t.Fatal(s)
	}
	g.SetState(sandrunv1.RequestState_REQUEST_STATE_STARTING)
	e.reach(s.SessionId, starting)
	g.SetState(devRunning)
	m := e.next(c)
	e.quiet("a state before hello", func() bool { return e.state(s.SessionId) != starting })
	boot(m.g, m.x)
	in := g.TakeInput(t.Context())
	m.emit(accepted(in.InputId), activity(working))
	e.reach(s.SessionId, running)
	g.SetOnline(false)
	e.reach(s.SessionId, offline)
	g.SetOnline(true)
	e.reach(s.SessionId, running)
	// A queued prompt starts without an IDLE, so the session keeps running.
	call(t, e.as(alice).SendMessage, e.message(s, "queued"))
	m.emit(accepted(g.TakeInput(t.Context()).InputId), turnEnded())
	e.eventually("the first turn", func() bool { return e.sequence(s.SessionId) == 10 })
	if got := e.state(s.SessionId); got != running {
		t.Fatal(got)
	}
	m.emit(activity(working), turnEnded(), activity(idle))
	e.reach(s.SessionId, waiting)
	if e.metric("queue_wait_seconds", "CREATE") != 1 || e.metric("time_to_first_event_seconds") != 1 {
		t.Fatal("start metrics")
	}
	e.eventually("the gauge", func() bool {
		return e.metric("sessions", "WAITING_FOR_INPUT", "CLAUDE_CODE") == 1 && e.metric("sessions", "QUEUED") == 0
	})
}

func TestPauseDelay(t *testing.T) {
	t.Parallel()
	e := newEnv(t).setup()
	e.fake.Auto(true, false, false)
	s, m := e.idleSession(e.manual())
	m.emit(says("after the flush"))
	e.eventually("the event", func() bool { return e.tail(s.SessionId) == 1 })
	set := func(d string) {
		e.exec("UPDATE sessions SET waiting_since=now()-$2::interval WHERE session_id=$1", s.SessionId, d)
	}
	set("9 minutes 57 seconds")
	e.quiet("an early pause", func() bool { return e.state(s.SessionId) != waiting })
	// A shorter delay applies to the next evaluation. An open watch does not
	// prevent the pause.
	w := e.watch(alice, s.SessionId, 0)
	e.settings(&pb.OrganizationSettings{PauseDelay: durationpb.New(5 * time.Minute)}, "pause_delay")
	e.reach(s.SessionId, pausing)
	e.eventually("the pause call", func() bool { return m.g.State() == devPausing })
	if n := len(e.fake.Calls("PauseDevSession")); n != 1 || e.tail(s.SessionId) != 0 {
		t.Fatal(n, "the tail was not flushed before the pause")
	}
	fails(t, connect.CodeFailedPrecondition, e.as(alice).ResumeSession, e.resume(s))
	m.g.SetState(devPaused)
	e.reach(s.SessionId, paused)
	got := e.get(alice, s.SessionId)
	if d := got.ScheduledDeletionTime.AsTime().Sub(got.PausedAt.AsTime()); d != 30*24*time.Hour {
		t.Fatal(d)
	}
	select {
	case err := <-w.done:
		t.Fatal(err)
	default:
	}
}

func TestPauseFailure(t *testing.T) {
	t.Parallel()
	e := newEnv(t).setup()
	s, _ := e.idleSession(e.manual())
	var calls atomic.Int32
	e.fake.Before("PauseDevSession", func(context.Context, sandrunfake.Call) error {
		switch calls.Add(1) {
		case 1:
			return lost(sandrunfake.Call{})
		case 2:
			return connect.NewError(connect.CodeFailedPrecondition, errors.New("not now"))
		}
		return nil
	})
	e.exec("UPDATE sessions SET waiting_since=now()-interval '1 hour'")
	e.eventually("the rejection", func() bool { return e.metric("pause_failures", "FAILED_PRECONDITION") == 1 })
	// The pause delay starts again after the rejection.
	e.reach(s.SessionId, waiting)
	e.quiet("another pause", func() bool { return calls.Load() != 2 })
	if e.metric("pause_failures", "UNAVAILABLE") != 1 {
		t.Fatal("metric")
	}
	e.pause(s.SessionId)
}

func TestInputWhilePausing(t *testing.T) {
	t.Parallel()
	for _, kind := range []string{"message", "answer"} {
		t.Run(kind, func(t *testing.T) {
			e := newEnv(t).setup()
			e.fake.Auto(true, false, false)
			s, m := e.idleSession(e.manual())
			permission := dbtest.ID(t)
			if kind == "answer" {
				m.emit(mode(pb.PermissionMode_PERMISSION_MODE_ASK), activity(working), request(permission), activity(pb.AgentActivity_AGENT_ACTIVITY_WAITING_FOR_PERMISSION))
				e.eventually("the request", func() bool { return e.sequence(s.SessionId) == 15 })
			}
			e.exec("UPDATE sessions SET waiting_since=now()-interval '1 hour'")
			e.eventually("PAUSING", func() bool { return m.g.State() == devPausing })
			var first, again *pb.Session
			if kind == "message" {
				req := e.message(s, "while pausing")
				first, again = call(t, e.as(alice).SendMessage, req).Session, call(t, e.as(alice).SendMessage, req).Session
			} else {
				req := &pb.AnswerPermissionRequest{OrganizationId: e.org, SessionId: s.SessionId, PermissionRequestId: permission, OptionId: "yes", ClientMessageId: dbtest.ID(t)}
				first, again = call(t, e.as(alice).AnswerPermission, req).Session, call(t, e.as(alice).AnswerPermission, req).Session
				req.ClientMessageId = dbtest.ID(t)
				fails(t, connect.CodeFailedPrecondition, e.as(alice).AnswerPermission, req)
			}
			if first.State != pausing || !proto.Equal(first, again) || e.count("pending_inputs") != 1 {
				t.Fatal(first)
			}
			for _, code := range []error{
				func() error {
					_, err := e.as(alice).CancelTurn(t.Context(), connect.NewRequest(&pb.CancelTurnRequest{OrganizationId: e.org, SessionId: s.SessionId, ClientMessageId: dbtest.ID(t)}))
					return err
				}(),
				func() error {
					_, err := e.as(alice).ResumeSession(t.Context(), connect.NewRequest(e.resume(s)))
					return err
				}(),
			} {
				if connect.CodeOf(code) != connect.CodeFailedPrecondition {
					t.Fatal(code)
				}
			}
			e.quiet("a resume before PAUSED", func() bool { return len(e.fake.Calls("ResumeDevSession")) != 0 })
			var failed atomic.Bool
			e.fake.Before("ResumeDevSession", func(context.Context, sandrunfake.Call) error {
				if failed.CompareAndSwap(false, true) {
					return lost(sandrunfake.Call{})
				}
				return nil
			})
			m.g.SetState(devPaused)
			e.reach(s.SessionId, resuming)
			e.quiet("another resume", func() bool { return len(e.fake.Calls("ResumeDevSession")) != 2 })
			if e.metric("resume_failures", "UNAVAILABLE") != 1 || len(m.g.Files(".sandcrew/inbox")) != 0 {
				t.Fatal("resume")
			}
			m.g.SetState(devResuming)
			e.reach(s.SessionId, pb.SessionState_SESSION_STATE_RESUMING)
			m.g.SetState(devRunning)
			in := m.g.TakeInput(t.Context())
			if kind == "message" && in.GetPrompt().GetText() != "while pausing" || kind == "answer" && in.GetPermissionAnswer().GetOptionId() != "yes" {
				t.Fatal(in)
			}
			e.reach(s.SessionId, running)
			if e.metric("queue_wait_seconds", "RESUME") != 1 {
				t.Fatal("metric")
			}
		})
	}
}

func request(id string) *pb.BridgeEvent {
	return &pb.BridgeEvent{Event: &pb.BridgeEvent_PermissionRequest{PermissionRequest: &pb.PermissionRequest{PermissionRequestId: id, ToolCallId: "t",
		Options: []*pb.PermissionOption{{OptionId: "yes", Name: "Allow", Kind: 1}, {OptionId: "no", Name: "Reject", Kind: 3}}}}}
}

func TestPermissions(t *testing.T) {
	t.Parallel()
	e := newEnv(t).setup()
	s, m := e.idleSession(e.manual())
	id := dbtest.ID(t)
	answer := func(permission, option string) *pb.AnswerPermissionRequest {
		return &pb.AnswerPermissionRequest{OrganizationId: e.org, SessionId: s.SessionId, PermissionRequestId: permission, OptionId: option, ClientMessageId: dbtest.ID(t)}
	}
	c := e.as(alice)
	fails(t, connect.CodeFailedPrecondition, c.AnswerPermission, answer(id, "yes"))
	m.emit(mode(pb.PermissionMode_PERMISSION_MODE_ASK), activity(working), request(id), activity(pb.AgentActivity_AGENT_ACTIVITY_WAITING_FOR_PERMISSION))
	e.eventually("the request", func() bool { return e.sequence(s.SessionId) == 15 })
	e.reach(s.SessionId, waiting)
	fails(t, connect.CodeInvalidArgument, c.AnswerPermission, answer(id, "maybe"))
	if e.count("pending_inputs") != 0 {
		t.Fatal("input")
	}
	first := answer(id, "yes")
	if got := call(t, c.AnswerPermission, first).Session; got.State != running {
		t.Fatal(got)
	}
	call(t, c.AnswerPermission, first)
	fails(t, connect.CodeFailedPrecondition, c.AnswerPermission, answer(id, "yes"))
	fails(t, connect.CodeFailedPrecondition, c.AnswerPermission, answer(id, "maybe"))
	in := m.g.TakeInput(t.Context())
	// A rejected answer can be given again.
	m.emit(&pb.BridgeEvent{Event: &pb.BridgeEvent_InputRejected{InputRejected: &pb.InputRejected{InputId: in.InputId, Reason: pb.InputRejectionReason_INPUT_REJECTION_REASON_UNKNOWN_OPTION}}})
	e.reach(s.SessionId, waiting)
	call(t, c.AnswerPermission, answer(id, "no"))
	in = m.g.TakeInput(t.Context())
	m.emit(accepted(in.InputId), &pb.BridgeEvent{Event: &pb.BridgeEvent_PermissionResponse{PermissionResponse: &pb.PermissionResponse{PermissionRequestId: id, Outcome: 1, OptionId: "no"}}}, activity(working))
	e.eventually("the response", func() bool { return e.sequence(s.SessionId) == 19 })
	fails(t, connect.CodeFailedPrecondition, c.AnswerPermission, answer(id, "yes"))
	fails(t, connect.CodeInvalidArgument, c.SetSessionMode, &pb.SetSessionModeRequest{OrganizationId: e.org, SessionId: s.SessionId, ClientMessageId: dbtest.ID(t)})
	fails(t, connect.CodeInvalidArgument, c.SendMessage, &pb.SendMessageRequest{OrganizationId: e.org, SessionId: s.SessionId, ClientMessageId: "x", Text: "t"})
	fails(t, connect.CodeInvalidArgument, c.SendMessage, e.message(s, ""))
}

func TestResumeFromPaused(t *testing.T) {
	t.Parallel()
	e := newEnv(t).setup()
	e.fake.Auto(true, true, false)
	s, m := e.idleSession(e.manual())
	e.pause(s.SessionId)
	c := e.as(alice)
	for _, err := range []error{
		errorOf(c.CancelTurn(t.Context(), connect.NewRequest(&pb.CancelTurnRequest{OrganizationId: e.org, SessionId: s.SessionId, ClientMessageId: dbtest.ID(t)}))),
		errorOf(c.SetSessionMode(t.Context(), connect.NewRequest(&pb.SetSessionModeRequest{OrganizationId: e.org, SessionId: s.SessionId, ClientMessageId: dbtest.ID(t), Mode: &pb.SetSessionModeRequest_ModeId{ModeId: "m"}}))),
		errorOf(c.SetSessionConfigOption(t.Context(), connect.NewRequest(&pb.SetSessionConfigOptionRequest{OrganizationId: e.org, SessionId: s.SessionId, ClientMessageId: dbtest.ID(t), ConfigOptionId: "a", ValueId: "b"}))),
	} {
		if connect.CodeOf(err) != connect.CodeFailedPrecondition {
			t.Fatal(err)
		}
	}
	// The input stays when SandRun does not answer, and the retry of the
	// client with the same ID starts the resume.
	e.fake.Before("ResumeDevSession", func(context.Context, sandrunfake.Call) error { return lost(sandrunfake.Call{}) })
	req := e.message(s, "resume please")
	fails(t, connect.CodeUnavailable, c.SendMessage, req)
	e.fake.Before("ResumeDevSession", nil)
	e.quiet("a resume without the user", func() bool { return len(e.fake.Calls("ResumeDevSession")) != 1 })
	first := call(t, c.SendMessage, req).Session
	if first.State != resuming || e.count("pending_inputs") != 1 || !proto.Equal(first, call(t, c.SendMessage, req).Session) {
		t.Fatal(first)
	}
	// The wait is too long: SandRun returns to PAUSED, and no resume starts.
	m.g.SetState(devPaused)
	e.reach(s.SessionId, paused)
	got := e.get(alice, s.SessionId)
	if !got.ResumeWaitExpired || got.ScheduledDeletionTime == nil || e.count("pending_inputs") != 1 {
		t.Fatal(got)
	}
	e.quiet("a resume by itself", func() bool { return len(e.fake.Calls("ResumeDevSession")) != 2 })
	if got := call(t, c.ResumeSession, e.resume(s)).Session; got.State != resuming || got.ResumeWaitExpired || got.ScheduledDeletionTime != nil {
		t.Fatal(got)
	}
	call(t, c.ResumeSession, e.resume(s))
	m.g.SetState(devRunning)
	if in := m.g.TakeInput(t.Context()); in.GetPrompt().GetText() != "resume please" {
		t.Fatal(in)
	}
	e.reach(s.SessionId, running)
	if n := len(m.g.Execs()); n != 1 {
		t.Fatal("the bridge started again", n)
	}
}

func errorOf[T any](_ T, err error) error { return err }

// A collector can attach to the running dev session before the server reads
// that it runs again. Its stream stays open, so it attaches again.
func TestCatchUpWithOpenStream(t *testing.T) {
	t.Parallel()
	e := newEnv(t).setup()
	s, m := e.idleSession(e.manual())
	attaches := len(m.g.Attaches(m.x))
	m.g.SetState(devPausing)
	e.reach(s.SessionId, pausing)
	// The stream of the collector stays open over this change.
	m.g.SetState(devRunning)
	e.reach(s.SessionId, waiting)
	e.eventually("the new attach", func() bool { return len(m.g.Attaches(m.x)) > attaches })
	// The new stream delivers events.
	m.emit(activity(working))
	e.reach(s.SessionId, running)
}

// The processes of the guest are gone after the resume, so the bridge starts
// again on its log.
func TestBridgeRestartAfterResume(t *testing.T) {
	t.Parallel()
	t.Run("fast", func(t *testing.T) { testBridgeRestartAfterResume(t, false) })
	// A keepalive before the not_found of the attach confirms no exec.
	t.Run("slow attach", func(t *testing.T) { testBridgeRestartAfterResume(t, true) })
}

func testBridgeRestartAfterResume(t *testing.T, slow bool) {
	e := newEnv(t).setup()
	c := e.manual()
	s, m := e.idleSession(c)
	last := e.sequence(s.SessionId)
	e.pause(s.SessionId)
	m.g.Forget(m.x)
	e.fake.SlowExecs(slow)
	call(t, e.as(alice).SendMessage, e.message(s, "continue"))
	next := e.next(c)
	if next.x.ID == m.x.ID || next.g != m.g {
		t.Fatal("exec")
	}
	boot(next.g, next.x)
	if in := next.g.TakeInput(t.Context()); in.GetPrompt().GetText() != "continue" {
		t.Fatal(in)
	}
	e.eventually("the new events", func() bool { return e.sequence(s.SessionId) == last+6 })
	e.reach(s.SessionId, running)
	next.g.Exit(next.x, 0)
	if got := e.reason(s.SessionId); got != pb.SessionEndReason_SESSION_END_REASON_AGENT_EXITED {
		t.Fatal(got)
	}
}

// A bridge that starts again after a resume gets the choices that were in
// effect, not the choices of the creation.
func TestChoicesAfterRestart(t *testing.T) {
	t.Parallel()
	const modeCategory, modelCategory, otherCategory = pb.ConfigOptionCategory_CONFIG_OPTION_CATEGORY_MODE, pb.ConfigOptionCategory_CONFIG_OPTION_CATEGORY_MODEL, pb.ConfigOptionCategory_CONFIG_OPTION_CATEGORY_THOUGHT_LEVEL
	options := func(mode, effort, model string) *pb.BridgeEvent {
		return &pb.BridgeEvent{Event: &pb.BridgeEvent_ConfigOptions{ConfigOptions: &pb.ConfigOptions{Options: []*pb.ConfigOption{
			{ConfigOptionId: "mode", Category: modeCategory, CurrentValueId: mode},
			{ConfigOptionId: "effort", Category: otherCategory, CurrentValueId: effort},
			{ConfigOptionId: "model", Category: modelCategory, CurrentValueId: model},
			{ConfigOptionId: "speed", CurrentValueId: "normal"}}}}}
	}
	mode := func(id string) *pb.BridgeEvent {
		return &pb.BridgeEvent{Event: &pb.BridgeEvent_ModeChanged{ModeChanged: &pb.ModeChanged{CurrentModeId: id, PermissionMode: pb.PermissionMode_PERMISSION_MODE_AUTO_APPROVE}}}
	}
	start := func(g *sandrunfake.Guest) string {
		config := new(pb.BridgeStartConfig)
		if err := protojson.Unmarshal(g.File(".sandcrew/start.json"), config); err != nil {
			t.Fatal(err)
		}
		out := config.ModeId
		for _, o := range config.ConfigOptions {
			out += " " + o.ConfigOptionId + "=" + o.ValueId
		}
		return out
	}
	e := newEnv(t).setup()
	c := e.manual()
	s := e.create(alice, "hi", func(r *pb.CreateSessionRequest) {
		r.ModeId, r.ConfigOptions = "plan", []*pb.ConfigOptionSelection{{ConfigOptionId: "effort", ValueId: "high"}}
	})
	m := e.next(c)
	// restart loses the guest processes in a pause.
	restart := func() {
		t.Helper()
		m.g.Forget(m.x)
		m.g.SetState(devPaused)
		e.reach(s.SessionId, paused)
		call(t, e.as(alice).ResumeSession, e.resume(s))
		m = e.next(c)
	}
	check := func(want string) {
		t.Helper()
		if got := start(m.g); got != want {
			t.Fatalf("got %q, want %q", got, want)
		}
	}
	// The events of a start show the defaults first.
	defaults := []*pb.BridgeEvent{hello(1), activity(pb.AgentActivity_AGENT_ACTIVITY_STARTING), options("default", "low", "large"), mode("default")}
	check("plan effort=high")
	m.emit(defaults...)
	m.emit(options("plan", "low", "large"), mode("plan"), options("plan", "high", "large"), activity(idle))
	m.emit(accepted(m.g.TakeInput(t.Context()).InputId), activity(working), turnEnded(), activity(idle))
	e.reach(s.SessionId, waiting)
	restart()
	check("plan effort=high")
	m.emit(defaults...)
	m.emit(options("plan", "high", "large"), mode("plan"), activity(idle))
	// The user changes the model, which lowers the effort, and then the mode.
	m.emit(options("plan", "medium", "small"), mode("default"), options("default", "medium", "small"))
	e.reach(s.SessionId, waiting)
	restart()
	check("default model=small mode=default effort=medium")
	// The next bridge is lost before it applies the choices.
	last := int(m.emit(defaults...).Sequence)
	e.eventually("the events", func() bool { return e.sequence(s.SessionId) == last })
	restart()
	check("default model=small mode=default effort=medium")
	// A change that the guest logged but the stream did not deliver counts too.
	m.emit(defaults...)
	m.emit(options("default", "medium", "small"), mode("default"), activity(idle))
	e.reach(s.SessionId, waiting)
	m.g.Emit(m.x, sandrunfake.LogOnly, mode("acceptEdits"))
	restart()
	check("acceptEdits model=small effort=medium")
}

func TestRetention(t *testing.T) {
	t.Parallel()
	e := newEnv(t).setup()
	keep := func(v *pb.PausedSessionRetention) {
		e.settings(&pb.OrganizationSettings{PausedSessionRetention: v}, "paused_session_retention")
	}
	c := e.manual()
	old, m := e.idleSession(c)
	e.pause(old.SessionId)
	shown := e.get(alice, old.SessionId).ScheduledDeletionTime
	keep(&pb.PausedSessionRetention{Retention: &pb.PausedSessionRetention_Unlimited{Unlimited: true}})
	e.quiet("a change of the shown time", func() bool { return !proto.Equal(e.get(alice, old.SessionId).ScheduledDeletionTime, shown) })
	fresh, _ := e.idleSession(c)
	e.pause(fresh.SessionId)
	if v := e.get(alice, fresh.SessionId).ScheduledDeletionTime; v != nil {
		t.Fatal(v)
	}
	// The time comes for both, but only one has it.
	e.exec("UPDATE sessions SET paused_at=paused_at-interval '40 days',scheduled_deletion_at=scheduled_deletion_at-interval '40 days'")
	if got := e.reason(old.SessionId); got != pb.SessionEndReason_SESSION_END_REASON_PAUSED_RETENTION_EXPIRED {
		t.Fatal(got)
	}
	e.eventually("the deletion", func() bool { return m.g.State() == devEnded })
	// The database commit is visible before the worker records the end metric
	// and then logs the transition to ENDED.
	e.eventually("the session end log", func() bool {
		records := e.logs.records("session_state_changed")
		return len(records) > 0 && records[len(records)-1]["state"] == "ENDED"
	})
	e.quiet("another end", func() bool {
		return len(e.fake.Calls("DeleteDevSession")) != 1 || e.metric("session_ends") != 1 || e.state(fresh.SessionId) != paused
	})
	fails(t, connect.CodeFailedPrecondition, e.as(alice).SendMessage, e.message(old, "late"))

	// A limited retention does not add a time to a running pause, and a shorter
	// one makes a shown time earlier.
	keep(nil)
	e.quiet("a new time", func() bool { return e.get(alice, fresh.SessionId).ScheduledDeletionTime != nil })
	third, _ := e.idleSession(c)
	e.pause(third.SessionId)
	keep(&pb.PausedSessionRetention{Retention: &pb.PausedSessionRetention_Duration{Duration: durationpb.New(24 * time.Hour)}})
	e.eventually("the earlier time", func() bool {
		v := e.get(alice, third.SessionId)
		return v.ScheduledDeletionTime.AsTime().Equal(v.PausedAt.AsTime().Add(24 * time.Hour))
	})
	keep(nil)
	e.quiet("a later time", func() bool {
		v := e.get(alice, third.SessionId)
		return !v.ScheduledDeletionTime.AsTime().Equal(v.PausedAt.AsTime().Add(24 * time.Hour))
	})
}

func TestEndings(t *testing.T) {
	t.Parallel()
	r := func(name string) pb.SessionEndReason {
		return pb.SessionEndReason(pb.SessionEndReason_value["SESSION_END_REASON_"+name])
	}
	dev := func(state sandrunv1.RequestState, reason string) func(*env, manual) {
		return func(_ *env, m manual) {
			m.g.End(state, sandrunv1.RequestEndReason(sandrunv1.RequestEndReason_value["REQUEST_END_REASON_"+reason]))
		}
	}
	for name, tc := range map[string]struct {
		end     func(*env, manual)
		want    pb.SessionEndReason
		deletes int
	}{
		"device lost":    {dev(devFailed, "RUNNER_LOST"), r("DEVICE_LOST"), 0},
		"restore failed": {dev(devFailed, "RESTORE_FAILED"), r("RESTORE_FAILED"), 0},
		"start failed":   {dev(devFailed, "RUNNER_START_FAILED"), r("START_FAILED"), 0},
		"deleted":        {dev(devEnded, "SESSION_DELETED"), r("EXECUTOR_ENDED"), 0},
		"ttl":            {dev(devEnded, "SESSION_TTL_EXPIRED"), r("EXECUTOR_ENDED"), 0},
		"executor access removed": {func(e *env, _ manual) {
			e.fake.Before("GetDevSession", func(context.Context, sandrunfake.Call) error {
				return connect.NewError(connect.CodeNotFound, errors.New("session no longer available"))
			})
		}, r("EXECUTOR_ENDED"), 0},
		"agent exited": {func(_ *env, m manual) {
			m.emit(&pb.BridgeEvent{Event: &pb.BridgeEvent_AgentExited{AgentExited: &pb.AgentExited{ExitCodeUnsigned: proto.Uint32(1)}}})
			m.g.Exit(m.x, 0)
		}, r("AGENT_EXITED"), 1},
		"exec ended": {func(_ *env, m manual) { m.g.Exit(m.x, 137) }, r("AGENT_EXITED"), 1},
		// The bridge gave up its stdout, so the last events are only in the log.
		"abandoned stdout": {func(_ *env, m manual) {
			m.g.Emit(m.x, sandrunfake.LogOnly, says("last words"))
			m.g.Emit(m.x, sandrunfake.LogOnly, &pb.BridgeEvent{Event: &pb.BridgeEvent_AgentExited{AgentExited: &pb.AgentExited{}}})
			m.g.Exit(m.x, 0)
		}, r("AGENT_EXITED"), 1},
	} {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t).setup()
			s, m := e.idleSession(e.manual())
			last := e.sequence(s.SessionId)
			tc.end(e, m)
			if got := e.reason(s.SessionId); got != tc.want {
				t.Fatal(got)
			}
			e.eventually("the cleanup", func() bool {
				return !scalar[bool](e, "SELECT dev_cleanup FROM sessions") && e.tail(s.SessionId) == 0
			})
			// The database commit is visible before the worker records the
			// end metric and then logs the transition to ENDED.
			e.eventually("the session end log", func() bool {
				records := e.logs.records("session_state_changed")
				return len(records) > 0 && records[len(records)-1]["state"] == "ENDED"
			})
			if n := len(e.fake.Calls("DeleteDevSession")); n != tc.deletes {
				t.Fatalf("DeleteDevSession calls = %d, want %d", n, tc.deletes)
			}
			for _, c := range e.fake.Calls("DeleteDevSession") {
				if c.Origin != "" {
					t.Fatalf("DeleteDevSession origin = %q, want none", c.Origin)
				}
			}
			if n := e.metric("session_ends", strings.TrimPrefix(tc.want.String(), "SESSION_END_REASON_")); n != 1 {
				t.Fatalf("session_ends for %s = %d, want 1", tc.want, n)
			}

			got := e.get(alice, s.SessionId)
			if got.EndedAt == nil || got.EndReason != tc.want || len(e.events(alice, s.SessionId)) < last {
				t.Fatal(got)
			}
			if name == "abandoned stdout" && len(e.events(alice, s.SessionId)) != last+2 {
				t.Fatal("last words")
			}
			fails(t, connect.CodeFailedPrecondition, e.as(alice).SendMessage, e.message(s, "late"))
			fails(t, connect.CodeFailedPrecondition, e.as(alice).ResumeSession, e.resume(s))
			records := e.logs.records("session_state_changed")
			if final := records[len(records)-1]; final["previous_state"] != "WAITING_FOR_INPUT" || final["state"] != "ENDED" || final["end_reason"] == nil {
				t.Fatal(final)
			}
		})
	}
}

func TestStartFailures(t *testing.T) {
	t.Parallel()
	want := pb.SessionEndReason_SESSION_END_REASON_START_FAILED
	for name, play := range map[string]func(*env){
		"install": func(e *env) {
			e.fake.OnBridge(func(g *sandrunfake.Guest, x *sandrunfake.Exec) {
				m := manual{g, x}
				m.emit(hello(1), bridgeError(pb.BridgeErrorKind_BRIDGE_ERROR_KIND_AGENT_INSTALL_FAILED))
				g.Exit(x, 2)
			})
		},
		"exit without hello": func(e *env) {
			e.fake.OnBridge(func(g *sandrunfake.Guest, x *sandrunfake.Exec) { g.Exit(x, 1) })
		},
		"write": func(e *env) {
			e.fake.Before("WriteDevSessionFile", func(context.Context, sandrunfake.Call) error {
				return connect.NewError(connect.CodePermissionDenied, errors.New("read-only"))
			})
		},
		"exec rejected after a keepalive": func(e *env) {
			e.fake.SlowExecs(true)
			var calls atomic.Int32
			e.fake.After("ExecDevSession", func(sandrunfake.Call) error {
				// The probe passes.
				if calls.Add(1) == 1 {
					return nil
				}
				return connect.NewError(connect.CodeInvalidArgument, errors.New("too large"))
			})
		},
		"exec": func(e *env) {
			e.options.Timing.Provision = 100 * time.Millisecond
			e.fake.Before("ExecDevSession", func(context.Context, sandrunfake.Call) error { return lost(sandrunfake.Call{}) })
		},
	} {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t, play).setup()
			s := e.create(alice, "hi")
			if got := e.reason(s.SessionId); got != want {
				t.Fatal(got)
			}
			e.eventually("the deletion", func() bool { return e.guest(s.SessionId).State() == devEnded })
		})
	}
	t.Run("queue expired", func(t *testing.T) {
		e := newEnv(t).setup()
		e.fake.Auto(false, true, true)
		s := e.create(alice, "hi")
		e.guest(s.SessionId).End(sandrunv1.RequestState_REQUEST_STATE_EXPIRED, sandrunv1.RequestEndReason_REQUEST_END_REASON_MAX_QUEUE_WAIT)
		if got := e.reason(s.SessionId); got != pb.SessionEndReason_SESSION_END_REASON_QUEUE_EXPIRED {
			t.Fatal(got)
		}
	})
	t.Run("deleted credential", func(t *testing.T) {
		e := newEnv(t).setup()
		e.fake.Auto(false, true, true)
		s := e.create(alice, "hi")
		e.exec("DELETE FROM vendor_credentials")
		e.guest(s.SessionId).SetState(devRunning)
		if got := e.reason(s.SessionId); got != want {
			t.Fatal(got)
		}
	})
}

// A failed step of the start is repeated without a second bridge.
func TestStartRetries(t *testing.T) {
	t.Parallel()
	e := newEnv(t).setup()
	c := e.manual()
	var calls atomic.Int32
	e.fake.After("ExecDevSession", func(sandrunfake.Call) error {
		// The probe passes, and the reply of the bridge exec is lost.
		if calls.Add(1) == 2 {
			return lost(sandrunfake.Call{})
		}
		return nil
	})
	s, m := e.idleSession(c)
	if n := len(m.g.Execs()); n != 1 || e.state(s.SessionId) != waiting {
		t.Fatal(n)
	}
}

// A failed write is repeated with the same name and bytes, and later inputs
// wait for it.
func TestDelivery(t *testing.T) {
	t.Parallel()
	e := newEnv(t).setup()
	c := e.manual()
	e.fake.Auto(false, true, true)
	s := e.create(alice, "first")
	for _, text := range []string{"second", "third"} {
		if got := call(t, e.as(alice).SendMessage, e.message(s, text)).Session; got.State != queued {
			t.Fatal(got)
		}
	}
	e.guest(s.SessionId).SetState(devRunning)
	m := e.next(c)
	var failures atomic.Int32
	e.fake.After("WriteDevSessionFile", func(sandrunfake.Call) error {
		// The guest has the file, but the reply is lost.
		if failures.Add(1) <= 2 {
			return lost(sandrunfake.Call{})
		}
		return nil
	})
	boot(m.g, m.x)
	e.eventually("every input", func() bool {
		return scalar[int](e, "SELECT count(*) FROM pending_inputs WHERE written_at IS NOT NULL") == 3
	})
	if n := len(m.g.Files(".sandcrew/inbox")); n != 3 || failures.Load() != 5 {
		t.Fatal(n, failures.Load())
	}
	for _, want := range []string{"first", "second", "third"} {
		if got := m.g.TakeInput(t.Context()).GetPrompt().GetText(); got != want {
			t.Fatal(got, want)
		}
	}
}

func TestRestartFromTranscript(t *testing.T) {
	t.Parallel()
	e := newEnv(t).setup()
	c := e.manual()
	secret := call(t, e.as(alice).creds.SetSessionSecret, &pb.SetSessionSecretRequest{OrganizationId: e.org, Name: "TOKEN", Value: "v"}).Secret
	s := e.create(alice, "first prompt", func(r *pb.CreateSessionRequest) {
		r.SessionSecretIds, r.ModeId, r.Label = []string{secret.SessionSecretId}, "plan", "label"
	})
	m := e.next(c)
	boot(m.g, m.x)
	m.emit(accepted(m.g.TakeInput(t.Context()).InputId), heard("first prompt"), says("an answer"),
		&pb.BridgeEvent{Event: &pb.BridgeEvent_AgentThoughtChunk{AgentThoughtChunk: text("a thought")}},
		&pb.BridgeEvent{Event: &pb.BridgeEvent_ToolCall{ToolCall: &pb.ToolCall{ToolCallId: "t", Title: "Edit file", Status: 3, RawInput: `"raw data"`, Content: []*pb.ToolCallContent{{Content: &pb.ToolCallContent_Diff{Diff: &pb.Diff{Path: "a.txt", OldText: proto.String("old\n"), NewText: "new\n"}}}}}}},
		turnEnded(), activity(idle), says("after the flush"))
	e.eventually("the events", func() bool { return e.sequence(s.SessionId) == 14 })
	req := &pb.RestartSessionFromTranscriptRequest{OrganizationId: e.org, SessionId: s.SessionId, ClientRequestId: dbtest.ID(t), FirstMessage: "go on"}
	fails(t, connect.CodeFailedPrecondition, e.as(alice).RestartSessionFromTranscript, req)
	m.g.End(devFailed, sandrunv1.RequestEndReason_REQUEST_END_REASON_RUNNER_LOST)
	e.reach(s.SessionId, ended)
	next := call(t, e.as(alice).RestartSessionFromTranscript, req).Session
	if again := call(t, e.as(alice).RestartSessionFromTranscript, req).Session; again.SessionId != next.SessionId || next.PreviousSessionId != s.SessionId || next.Label != "label" {
		t.Fatal(next)
	}
	n := e.next(c)
	file := string(n.g.File(".sandcrew/previous-session.md"))
	for _, want := range []string{"first prompt", "an answer", "Edit file (COMPLETED)", "-old\n+new\n", "after the flush"} {
		if !strings.Contains(file, want) {
			t.Fatal(want, file)
		}
	}
	if strings.Contains(file, "a thought") || strings.Contains(file, "raw data") || n.x.Env["TOKEN"] != "v" || !strings.Contains(string(n.g.File(".sandcrew/start.json")), "plan") {
		t.Fatal(file, n.x.Env)
	}
	boot(n.g, n.x)
	p := n.g.TakeInput(t.Context()).GetPrompt()
	if p.GetAttachmentPath() != ".sandcrew/previous-session.md" || !strings.HasSuffix(p.Text, "The workspace is otherwise empty.\n\ngo on") || !strings.Contains(p.Text, "`.sandcrew/previous-session.md`") {
		t.Fatal(p)
	}
	// The previous session can be gone when the new one starts.
	e.fake.Auto(false, true, true)
	n.g.End(devFailed, sandrunv1.RequestEndReason_REQUEST_END_REASON_RUNNER_LOST)
	e.reach(next.SessionId, ended)
	req.ClientRequestId, req.SessionId = dbtest.ID(t), next.SessionId
	third := call(t, e.as(alice).RestartSessionFromTranscript, req).Session
	call(t, e.as(alice).DeleteSession, &pb.DeleteSessionRequest{OrganizationId: e.org, SessionId: next.SessionId})
	e.guest(third.SessionId).SetState(devRunning)
	if file := string(e.next(c).g.File(".sandcrew/previous-session.md")); !strings.Contains(file, "was deleted") {
		t.Fatal(file)
	}
}

func (e *env) chunks(id string) string {
	return scalar[string](e, "SELECT coalesce(string_agg(format('%s-%s',first_sequence,last_sequence),',' ORDER BY first_sequence),'') FROM transcript_chunks WHERE session_id=$1", id)
}

func TestFlush(t *testing.T) { //nolint:paralleltest // Not parallel: replaces the default logger.
	e := newEnv(t, captureDefaultLogs).setup()
	s, m := e.idleSession(e.manual())
	if n := len(e.store.keys(s.SessionId)); n < 1 || e.count("transcript_uploads") != 0 {
		t.Fatal(n)
	}
	last := e.sequence(s.SessionId)
	// The count threshold.
	for i := range transcripts.FlushEvents - 1 {
		m.emit(says(fmt.Sprint(i)))
	}
	e.eventually("the events", func() bool { return e.sequence(s.SessionId) == last+transcripts.FlushEvents-1 })
	e.quiet("an early flush", func() bool { return e.tail(s.SessionId) != transcripts.FlushEvents-1 })
	m.emit(says("the last one"))
	e.eventually("the flush by count", func() bool {
		return e.sequence(s.SessionId) == last+transcripts.FlushEvents && e.tail(s.SessionId) == 0
	})
	// A full batch makes the flusher read the tail once more, also below the
	// thresholds, and the tail can be empty before that read. The restart waits
	// for the flusher, so the read cannot take the events that follow.
	e.restart()
	// The size threshold.
	m.emit(says(strings.Repeat("x", 600<<10)))
	e.quiet("an early flush", func() bool {
		return e.sequence(s.SessionId) == last+transcripts.FlushEvents+1 && e.tail(s.SessionId) != 1
	})
	m.emit(says(strings.Repeat("y", 600<<10)))
	e.eventually("the flush by size", func() bool {
		return e.sequence(s.SessionId) == last+transcripts.FlushEvents+2 && e.tail(s.SessionId) == 0
	})
	e.restart()
	// The end of the session.
	m.emit(says("unflushed"))
	e.eventually("the event", func() bool { return e.tail(s.SessionId) == 1 })
	m.g.Exit(m.x, 0)
	e.reach(s.SessionId, ended)
	e.eventually("the flush at the end", func() bool { return e.tail(s.SessionId) == 0 && e.count("transcript_uploads") == 0 })
	if n := len(e.events(alice, s.SessionId)); n != last+transcripts.FlushEvents+3 {
		t.Fatal(n, e.chunks(s.SessionId))
	}
	if len(e.logs.records("transcript_flushed")) < 4 {
		t.Fatal("records")
	}
}

func TestFlushFailure(t *testing.T) {
	t.Parallel()
	e := newEnv(t).setup()
	var failures atomic.Int32
	e.store.hook(func(context.Context, string) error {
		if failures.Add(1) <= 2 {
			return errors.New("R2 is down")
		}
		return nil
	})
	s, _ := e.idleSession(e.manual())
	if e.metric("r2_flush_failures") != 2 || len(e.events(alice, s.SessionId)) != 11 {
		t.Fatal("retry")
	}
	e.eventually("the superseded objects", func() bool { return e.count("transcript_uploads") == 0 })
}

// The server stops after R2 acknowledged an upload and before the commit.
func TestCrashDuringFlush(t *testing.T) {
	t.Parallel()
	for _, then := range []string{"flush", "delete"} {
		t.Run(then, func(t *testing.T) {
			e := newEnv(t).setup()
			c := e.manual()
			s, m := e.idleSession(c)
			last := e.sequence(s.SessionId)
			before := len(e.store.keys(s.SessionId))
			stored := make(chan struct{})
			e.store.hook(func(ctx context.Context, key string) error {
				e.store.mu.Lock()
				e.store.objects[key] = []byte("acknowledged")
				e.store.mu.Unlock()
				close(stored)
				<-ctx.Done()
				return ctx.Err()
			})
			m.emit(says("interrupted"), turnEnded())
			<-stored
			e.stop()
			e.store.hook(nil)
			if e.count("transcript_uploads") != 1 || e.tail(s.SessionId) != 2 || len(e.store.keys(s.SessionId)) != before+1 {
				t.Fatal("crash state")
			}
			// The exit left the outcome of the upload unknown, so its key stays
			// queued after each deletion.
			due := func() {
				e.exec("UPDATE pending_object_deletions SET not_before=now()")
				e.eventually("the object deletion", func() bool {
					return scalar[int](e, "SELECT count(*) FROM pending_object_deletions WHERE not_before<=now() OR settled") == 0
				})
				if e.count("pending_object_deletions") == 0 {
					t.Fatal("unknown upload retired")
				}
			}
			if then == "flush" {
				e.start()
				e.eventually("the repeated flush", func() bool { return e.tail(s.SessionId) == 0 && e.count("transcript_uploads") == 0 })
				if e.count("pending_object_deletions") != 1 || len(e.events(alice, s.SessionId)) != last+2 {
					t.Fatal("superseded")
				}
				due()
				if n := len(e.store.keys(s.SessionId)); n != before+1 {
					t.Fatal(n)
				}
				return
			}
			// Keep the lease holder from flushing first.
			e.store.hook(func(ctx context.Context, _ string) error { <-ctx.Done(); return ctx.Err() })
			e.start()
			call(t, e.as(alice).DeleteSession, &pb.DeleteSessionRequest{OrganizationId: e.org, SessionId: s.SessionId})
			if n := e.count("pending_object_deletions"); n < 1 {
				t.Fatal(n)
			}
			e.quiet("a deletion before not_before", func() bool { return e.count("pending_object_deletions") == 0 })
			due()
			if keys := e.store.keys(s.SessionId); len(keys) != 0 {
				t.Fatal(keys)
			}
		})
	}
}

func TestDeleteDuringUpload(t *testing.T) {
	t.Parallel()
	e := newEnv(t).setup()
	s, m := e.idleSession(e.manual())
	uploading, release := make(chan struct{}), make(chan struct{})
	e.store.hook(func(context.Context, string) error { close(uploading); <-release; return nil })
	m.emit(says("late"), turnEnded())
	<-uploading
	call(t, e.as(alice).DeleteSession, &pb.DeleteSessionRequest{OrganizationId: e.org, SessionId: s.SessionId})
	if len(e.store.keys(s.SessionId)) != 0 || e.count("pending_object_deletions") != 1 {
		t.Fatal("deletion")
	}
	if left := scalar[bool](e, "SELECT not_before>now()+interval '30 seconds' FROM pending_object_deletions"); !left {
		t.Fatal("not_before")
	}
	close(release)
	e.eventually("the late object", func() bool { return len(e.store.keys(s.SessionId)) == 1 })
	e.quiet("a chunk row", func() bool { return e.count("transcript_chunks") != 0 || e.count("transcript_uploads") != 0 })
	e.exec("UPDATE pending_object_deletions SET not_before=now()")
	e.eventually("its deletion", func() bool { return len(e.store.keys(s.SessionId)) == 0 && e.count("pending_object_deletions") == 0 })
}

func TestDelete(t *testing.T) {
	t.Parallel()
	e := newEnv(t).setup()
	s, m := e.idleSession(e.manual())
	del := &pb.DeleteSessionRequest{OrganizationId: e.org, SessionId: s.SessionId}
	e.fake.Before("DeleteDevSession", func(context.Context, sandrunfake.Call) error { return lost(sandrunfake.Call{}) })
	fails(t, connect.CodeUnavailable, e.as(alice).DeleteSession, del)
	if len(e.events(alice, s.SessionId)) == 0 {
		t.Fatal("a failed deletion removed the transcript")
	}
	e.fake.Before("DeleteDevSession", func(context.Context, sandrunfake.Call) error {
		return connect.NewError(connect.CodeNotFound, errors.New("gone"))
	})
	e.store.mu.Lock()
	e.store.failDel = true
	e.store.mu.Unlock()
	call(t, e.as(alice).DeleteSession, del)
	fails(t, connect.CodeNotFound, e.as(alice).ListSessionEvents, &pb.ListSessionEventsRequest{OrganizationId: e.org, SessionId: s.SessionId})
	for _, table := range []string{"sessions", "pending_inputs", "input_idempotency", "transcript_tail", "transcript_chunks", "transcript_uploads", "session_viewers"} {
		if n := e.count(table); n != 0 {
			t.Fatal(table, n)
		}
	}
	e.eventually("a failed attempt", func() bool { return scalar[int](e, "SELECT min(attempts) FROM pending_object_deletions") > 0 })
	e.store.mu.Lock()
	e.store.failDel = false
	e.store.mu.Unlock()
	e.eventually("the retried object deletion", func() bool { return e.count("pending_object_deletions") == 0 && len(e.store.keys(s.SessionId)) == 0 })
	m.emit(says("ignored"))
}

func TestPauseSession(t *testing.T) {
	t.Parallel()
	e := newEnv(t).setup()
	e.fake.Auto(true, false, false)
	c := e.manual()
	s := e.create(alice, "pause")
	m := e.next(c)
	boot(m.g, m.x)
	m.emit(accepted(m.g.TakeInput(t.Context()).InputId), activity(working))
	e.reach(s.SessionId, running)
	req := &pb.PauseSessionRequest{OrganizationId: e.org, SessionId: s.SessionId}
	pause := e.as(alice).PauseSession
	fails(t, connect.CodeFailedPrecondition, pause, req)
	m.emit(turnEnded(), activity(idle))
	e.reach(s.SessionId, waiting)
	fails(t, connect.CodeNotFound, e.as(carol).PauseSession, req)
	for range 2 {
		if got := call(t, pause, req).Session.State; got != pausing {
			t.Fatal(got)
		}
	}
	e.eventually("manual pause", func() bool { return m.g.State() == devPausing })
	m.g.SetState(devPaused)
	e.reach(s.SessionId, paused)
	if got := call(t, pause, req).Session.State; got != paused || len(e.fake.Calls("PauseDevSession")) != 1 {
		t.Fatal("duplicate pause", got)
	}
	m.g.End(devFailed, sandrunv1.RequestEndReason_REQUEST_END_REASON_RUNNER_LOST)
	e.reach(s.SessionId, ended)
	fails(t, connect.CodeFailedPrecondition, pause, req)
}
