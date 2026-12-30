// SPDX-License-Identifier: FSL-1.1-ALv2

package app

import (
	"strings"
	"testing"

	"google.golang.org/protobuf/encoding/protojson"

	pb "github.com/delinoio/mono/protos/delino/sandcrew/v1"
	"github.com/delinoio/mono/servers/sandcrew-api/internal/db/dbtest"
	"github.com/delinoio/mono/servers/sandcrew-api/internal/sandrun/sandrunfake"
)

func TestResumeReplaysAcceptedPermissionMode(t *testing.T) {
	const ask = pb.PermissionMode_PERMISSION_MODE_ASK
	e := newEnv(t).setup()
	bridges := e.manual()
	c := e.as(alice)
	s, m := e.idleSession(bridges)
	call(t, c.SetSessionMode, &pb.SetSessionModeRequest{OrganizationId: e.org, SessionId: s.SessionId,
		ClientMessageId: dbtest.ID(t), Mode: &pb.SetSessionModeRequest_PermissionMode{PermissionMode: ask}})
	in := m.g.TakeInput(t.Context())
	matched := mode(ask)
	matched.GetModeChanged().PermissionInputId = in.GetInputId()
	replayed := m.g.Emit(m.x, sandrunfake.LogOnly, accepted(in.GetInputId()), matched)
	if e.sequence(s.SessionId) >= int(replayed.Sequence) {
		t.Fatal("the collector already received the log-only result")
	}
	m.g.Forget(m.x)
	m.g.SetState(devPaused)
	e.reach(s.SessionId, paused)
	call(t, c.ResumeSession, e.resume(s))
	next := e.next(bridges)
	var start pb.BridgeStartConfig
	if err := protojson.Unmarshal(next.g.File(".sandcrew/start.json"), &start); err != nil {
		t.Fatal(err)
	}
	if start.PermissionMode != ask || e.get(alice, s.SessionId).PermissionMode != ask || e.sequence(s.SessionId) != int(replayed.Sequence) {
		t.Fatalf("resume did not use the accepted log-only mode: %v", &start)
	}
}

func TestResumeFiltersGuestModeChoicesInAsk(t *testing.T) {
	const ask, permissive = pb.PermissionMode_PERMISSION_MODE_ASK, "bypassPermissions"
	e := newEnv(t).setup()
	bridges := e.manual()
	s := e.create(alice, "hello", func(r *pb.CreateSessionRequest) { r.PermissionMode = ask })
	m := e.next(bridges)
	boot(m.g, m.x)
	m.emit(accepted(m.g.TakeInput(t.Context()).GetInputId()), turnEnded(), activity(idle))
	e.reach(s.SessionId, waiting)
	reported := mode(ask)
	reported.GetModeChanged().CurrentModeId = permissive
	last := m.emit(reported, &pb.BridgeEvent{Event: &pb.BridgeEvent_ConfigOptions{ConfigOptions: &pb.ConfigOptions{Options: []*pb.ConfigOption{
		{ConfigOptionId: "mode", Category: pb.ConfigOptionCategory_CONFIG_OPTION_CATEGORY_MODE, CurrentValueId: permissive},
		{ConfigOptionId: "model", Category: pb.ConfigOptionCategory_CONFIG_OPTION_CATEGORY_MODEL, CurrentValueId: "small"},
	}}}})
	e.eventually("the saved guest reports", func() bool { return e.sequence(s.SessionId) == int(last.Sequence) })
	m.g.Forget(m.x)
	m.g.SetState(devPaused)
	e.reach(s.SessionId, paused)
	call(t, e.as(alice).ResumeSession, e.resume(s))
	next := e.next(bridges)
	var start pb.BridgeStartConfig
	if err := protojson.Unmarshal(next.g.File(".sandcrew/start.json"), &start); err != nil {
		t.Fatal(err)
	}
	if start.PermissionMode != ask || start.ModeId != "" || len(start.ConfigOptions) != 1 ||
		start.ConfigOptions[0].ConfigOptionId != "model" || start.ConfigOptions[0].ValueId != "small" {
		t.Fatalf("unexpected approval policy or options on resume: %v", &start)
	}
}

func TestUnconfirmedLegacyExecRetainsItsInputFormat(t *testing.T) {
	e := newEnv(t).setup()
	e.fake.Auto(false, true, true)
	bridges := e.manual()
	s := e.create(alice, "hello")
	g := e.guest(s.SessionId)
	legacyID := dbtest.ID(t)
	const binaryPath, startPath = ".sandcrew/bin/sandcrew-bridge", ".sandcrew/start.json"
	const legacyBinary, legacyStart = "legacy bridge", `{"permissionMode":"PERMISSION_MODE_AUTO_APPROVE"}`
	g.SetFile(binaryPath, []byte(legacyBinary))
	g.SetFile(startPath, []byte(legacyStart))
	e.exec("UPDATE sessions SET bridge_exec_id=$1 WHERE session_id=$2", legacyID, s.SessionId)
	g.SetState(devRunning)
	legacy := e.next(bridges)
	if legacy.x.ID != legacyID || legacy.x.Env[pb.BridgeControlKeyEnv] != "" || legacy.x.Env[pb.BridgeStartDigestEnv] != "" ||
		string(g.File(binaryPath)) != legacyBinary || string(g.File(startPath)) != legacyStart {
		t.Fatal("the retry did not preserve legacy provisioning and environment")
	}
	oldHello := hello(1)
	oldHello.GetHello().ProtocolVersion.Minor = 2
	legacy.emit(oldHello, activity(idle))
	legacy.emit(accepted(g.TakeInput(t.Context()).GetInputId()), turnEnded(), activity(idle))
	e.reach(s.SessionId, waiting)
	call(t, e.as(alice).SetSessionMode, &pb.SetSessionModeRequest{OrganizationId: e.org, SessionId: s.SessionId,
		ClientMessageId: dbtest.ID(t), Mode: &pb.SetSessionModeRequest_PermissionMode{PermissionMode: pb.PermissionMode_PERMISSION_MODE_ASK}})
	e.eventually("the legacy approval file", func() bool { return len(g.Files(".sandcrew/inbox")) == 1 })
	files := g.Files(".sandcrew/inbox")
	if strings.Count(files[0], ".") != 1 {
		t.Fatalf("the legacy bridge received a signed file: %v", files)
	}
	in := g.TakeInput(t.Context())
	legacy.emit(accepted(in.GetInputId()), mode(pb.PermissionMode_PERMISSION_MODE_ASK))
	e.eventually("the change from the legacy bridge", func() bool {
		return e.get(alice, s.SessionId).PermissionMode == pb.PermissionMode_PERMISSION_MODE_ASK
	})
}

func TestPermissionModeRequiresMatchingAcceptedInputAcrossResume(t *testing.T) {
	const ask, auto = pb.PermissionMode_PERMISSION_MODE_ASK, pb.PermissionMode_PERMISSION_MODE_AUTO_APPROVE
	e := newEnv(t).setup()
	bridges := e.manual()
	c := e.as(alice)
	s := e.create(alice, "hello", func(r *pb.CreateSessionRequest) { r.PermissionMode = ask })
	m := e.next(bridges)
	boot(m.g, m.x)
	m.emit(accepted(m.g.TakeInput(t.Context()).GetInputId()), turnEnded(), activity(idle))
	e.reach(s.SessionId, waiting)
	if got := e.get(alice, s.SessionId).PermissionMode; got != ask {
		t.Fatalf("startup mode report changed the policy to %s", got)
	}

	call(t, c.SetSessionMode, &pb.SetSessionModeRequest{OrganizationId: e.org, SessionId: s.SessionId,
		ClientMessageId: dbtest.ID(t), Mode: &pb.SetSessionModeRequest_PermissionMode{PermissionMode: auto}})
	// Pause after the file is written but before the bridge accepts it.
	e.eventually("the written approval input", func() bool {
		return len(m.g.Files(".sandcrew/inbox")) == 1
	})
	m.g.Emit(m.x, sandrunfake.LogOnly, mode(auto))
	m.g.Forget(m.x)
	m.g.SetState(devPaused)
	e.reach(s.SessionId, paused)
	call(t, c.ResumeSession, e.resume(s))
	next := e.next(bridges)
	var start pb.BridgeStartConfig
	if err := protojson.Unmarshal(next.g.File(".sandcrew/start.json"), &start); err != nil {
		t.Fatal(err)
	}
	if start.PermissionMode != ask || next.x.Env[pb.BridgeControlKeyEnv] == m.x.Env[pb.BridgeControlKeyEnv] {
		t.Fatal("resume used the guest's mode report or reused the previous approval key")
	}
	boot(next.g, next.x)
	in := next.g.TakeInput(t.Context())
	if in.GetSetMode().GetPermissionMode() != auto {
		t.Fatalf("pending approval input was not delivered to the new exec: %v", in)
	}
	wrong := mode(auto)
	wrong.GetModeChanged().PermissionInputId = dbtest.ID(t)
	last := next.emit(accepted(in.InputId), wrong)
	e.eventually("the mismatched mode report", func() bool { return e.sequence(s.SessionId) == int(last.Sequence) })
	if got := e.get(alice, s.SessionId).PermissionMode; got != ask {
		t.Fatalf("mismatched mode report changed the policy to %s", got)
	}
	matched := mode(auto)
	matched.GetModeChanged().PermissionInputId = in.InputId
	next.emit(matched)
	e.eventually("the authorized policy change", func() bool { return e.get(alice, s.SessionId).PermissionMode == auto })
}
