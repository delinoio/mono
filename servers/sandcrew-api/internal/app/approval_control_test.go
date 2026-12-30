// SPDX-License-Identifier: FSL-1.1-ALv2

package app

import (
	"testing"

	"google.golang.org/protobuf/encoding/protojson"

	pb "github.com/delinoio/mono/protos/delino/sandcrew/v1"
	"github.com/delinoio/mono/servers/sandcrew-api/internal/db/dbtest"
	"github.com/delinoio/mono/servers/sandcrew-api/internal/sandrun/sandrunfake"
)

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
