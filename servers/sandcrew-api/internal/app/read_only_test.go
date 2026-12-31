// SPDX-License-Identifier: FSL-1.1-ALv2

package app

import (
	"testing"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"

	pb "github.com/delinoio/mono/protos/delino/sandcrew/v1"
	run "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/servers/sandcrew-api/internal/db/dbtest"
)

func TestReadOnlyCreationAndRestart(t *testing.T) {
	t.Parallel()
	const restricted = pb.PermissionMode_PERMISSION_MODE_READ_ONLY
	e := newEnv(t).setup()
	c := e.as(alice)
	bridges := e.manual()
	req := e.creation("summarize this request")
	req.PermissionMode = restricted
	for _, change := range []func(*pb.CreateSessionRequest){
		func(r *pb.CreateSessionRequest) { r.SessionSecretIds = []string{dbtest.ID(t)} },
		func(r *pb.CreateSessionRequest) { r.ModeId = "bypassPermissions" },
		func(r *pb.CreateSessionRequest) {
			r.ConfigOptions = []*pb.ConfigOptionSelection{{ConfigOptionId: "mode", ValueId: "bypassPermissions"}}
		},
		func(r *pb.CreateSessionRequest) { r.PermissionMode = 99 },
	} {
		bad := proto.CloneOf(req)
		change(bad)
		fails(t, connect.CodeInvalidArgument, c.CreateSession, bad)
	}
	if len(e.fake.Calls("CreateDevSession")) != 0 {
		t.Fatal("a rejected request allocated a sandbox")
	}
	checkStart := func(s *pb.Session) manual {
		t.Helper()
		m := e.next(bridges)
		start := new(pb.BridgeStartConfig)
		if err := protojson.Unmarshal(m.g.File(".sandcrew/start.json"), start); err != nil {
			t.Fatal(err)
		}
		if s.PermissionMode != restricted || start.PermissionMode != restricted || start.ModeId != "" || len(start.ConfigOptions) != 0 {
			t.Fatal(s, start)
		}
		return m
	}

	s := call(t, c.CreateSession, req).Session
	m := checkStart(s)
	// The fake reports AUTO_APPROVE from the guest. It must not relax the policy.
	boot(m.g, m.x)
	m.emit(accepted(m.g.TakeInput(t.Context()).InputId), heard(req.FirstMessage), turnEnded(), activity(idle))
	e.reach(s.SessionId, waiting)
	if again := call(t, c.CreateSession, req).Session; again.SessionId != s.SessionId || again.PermissionMode != restricted {
		t.Fatal(again)
	}
	req.PermissionMode = pb.PermissionMode_PERMISSION_MODE_AUTO_APPROVE
	fails(t, connect.CodeInvalidArgument, c.CreateSession, req)
	fails(t, connect.CodeFailedPrecondition, c.SetSessionMode, &pb.SetSessionModeRequest{
		OrganizationId: e.org, SessionId: s.SessionId, ClientMessageId: dbtest.ID(t),
		Mode: &pb.SetSessionModeRequest_PermissionMode{PermissionMode: pb.PermissionMode_PERMISSION_MODE_AUTO_APPROVE},
	})
	fails(t, connect.CodeFailedPrecondition, c.SetSessionConfigOption, &pb.SetSessionConfigOptionRequest{
		OrganizationId: e.org, SessionId: s.SessionId, ClientMessageId: dbtest.ID(t), ConfigOptionId: "mode", ValueId: "bypassPermissions",
	})
	fails(t, connect.CodeFailedPrecondition, c.AnswerPermission, &pb.AnswerPermissionRequest{
		OrganizationId: e.org, SessionId: s.SessionId, ClientMessageId: dbtest.ID(t), PermissionRequestId: dbtest.ID(t), OptionId: "once",
	})
	m.g.End(devFailed, run.RequestEndReason_REQUEST_END_REASON_RUNNER_LOST)
	e.reach(s.SessionId, ended)
	next := call(t, c.RestartSessionFromTranscript, &pb.RestartSessionFromTranscriptRequest{
		OrganizationId: e.org, SessionId: s.SessionId, ClientRequestId: dbtest.ID(t), FirstMessage: "continue",
	}).Session
	checkStart(next)
}

func TestInitialPermissionIdentity(t *testing.T) {
	t.Parallel()
	e := newEnv(t).setup()
	c := e.as(alice)
	req := e.creation("hello")
	first := call(t, c.CreateSession, req).Session
	req.PermissionMode = pb.PermissionMode_PERMISSION_MODE_AUTO_APPROVE
	if again := call(t, c.CreateSession, req).Session; again.SessionId != first.SessionId {
		t.Fatal(again)
	}
	req.PermissionMode = pb.PermissionMode_PERMISSION_MODE_ASK
	fails(t, connect.CodeInvalidArgument, c.CreateSession, req)
	req.ClientRequestId = dbtest.ID(t)
	if got := call(t, c.CreateSession, req).Session.PermissionMode; got != req.PermissionMode {
		t.Fatal(got)
	}
	fails(t, connect.CodeInvalidArgument, c.SetSessionMode, &pb.SetSessionModeRequest{
		OrganizationId: e.org, SessionId: first.SessionId, ClientMessageId: dbtest.ID(t),
		Mode: &pb.SetSessionModeRequest_PermissionMode{PermissionMode: pb.PermissionMode_PERMISSION_MODE_READ_ONLY},
	})
}

func TestAllModesRequireAuthenticatedBridgeBeforePrompt(t *testing.T) {
	t.Parallel()
	e := newEnv(t).setup()
	bridges := e.manual()
	for _, permission := range []pb.PermissionMode{
		pb.PermissionMode_PERMISSION_MODE_READ_ONLY,
		pb.PermissionMode_PERMISSION_MODE_AUTO_APPROVE,
		pb.PermissionMode_PERMISSION_MODE_ASK,
	} {
		s := e.create(alice, "hello", func(req *pb.CreateSessionRequest) {
			req.PermissionMode = permission
		})
		m := e.next(bridges)
		old := hello(1)
		old.GetHello().ProtocolVersion.Minor = pb.BridgeControlMinor - 1
		m.emit(old, activity(idle))
		if got := e.reason(s.SessionId); got != pb.SessionEndReason_SESSION_END_REASON_BRIDGE_UNSUPPORTED {
			t.Fatal(permission, got)
		}
		if files := m.g.Files(".sandcrew/inbox"); len(files) != 0 {
			t.Fatal(permission, files)
		}
	}
}

func TestRestartUsesInitialPermission(t *testing.T) {
	t.Parallel()
	e := newEnv(t).setup()
	bridges := e.manual()
	s := e.create(alice, "hello", func(req *pb.CreateSessionRequest) {
		req.PermissionMode = pb.PermissionMode_PERMISSION_MODE_ASK
	})
	m := e.next(bridges)
	// The scripted bridge reports AUTO_APPROVE at startup.
	boot(m.g, m.x)
	m.emit(accepted(m.g.TakeInput(t.Context()).InputId), turnEnded(), activity(idle))
	e.reach(s.SessionId, waiting)
	m.g.End(devFailed, run.RequestEndReason_REQUEST_END_REASON_RUNNER_LOST)
	e.reach(s.SessionId, ended)
	next := call(t, e.as(alice).RestartSessionFromTranscript, &pb.RestartSessionFromTranscriptRequest{
		OrganizationId: e.org, SessionId: s.SessionId, ClientRequestId: dbtest.ID(t), FirstMessage: "continue",
	}).Session
	if next.PermissionMode != pb.PermissionMode_PERMISSION_MODE_ASK {
		t.Fatal(next.PermissionMode)
	}
	e.exec(`UPDATE sessions SET runtime=(runtime::jsonb-'start_permission')::json WHERE session_id=$1`, s.SessionId)
	before := len(e.fake.Calls("CreateDevSession"))
	fails(t, connect.CodeFailedPrecondition, e.as(alice).RestartSessionFromTranscript, &pb.RestartSessionFromTranscriptRequest{
		OrganizationId: e.org, SessionId: s.SessionId, ClientRequestId: dbtest.ID(t), FirstMessage: "continue",
	})
	if len(e.fake.Calls("CreateDevSession")) != before {
		t.Fatal("created a dev session without the original permission mode")
	}
}
