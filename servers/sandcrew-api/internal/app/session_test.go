// SPDX-License-Identifier: FSL-1.1-ALv2

package app

import (
	"bytes"
	"strings"
	"testing"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/fieldmaskpb"

	pb "github.com/delinoio/mono/protos/delino/sandcrew/v1"
	"github.com/delinoio/mono/servers/sandcrew-api/internal/db/dbtest"
)

func mask(paths ...string) *fieldmaskpb.FieldMask { return &fieldmaskpb.FieldMask{Paths: paths} }

func TestSession(t *testing.T) {
	e := newEnv(t).setup()
	e.fake.OnBridge(chat(t.Context()))
	secret := call(t, e.as(carol).creds.SetSessionSecret, &pb.SetSessionSecretRequest{OrganizationId: e.org, Name: "TOKEN", Value: "canary-secret"}).Secret
	s := e.create(carol, "canary-prompt", func(r *pb.CreateSessionRequest) {
		r.Label, r.SessionSecretIds, r.ModeId = "my session", []string{secret.SessionSecretId}, "plan"
		r.ConfigOptions = []*pb.ConfigOptionSelection{{ConfigOptionId: "model", ValueId: "small"}}
	})
	if s.OwnerUserId != carol || s.Vendor != claude || s.GuestOs != 1 || s.PermissionMode != 1 || s.Label != "my session" {
		t.Fatal(s)
	}
	e.reach(s.SessionId, waiting)
	g := e.guest(s.SessionId)
	x := g.Execs()[0]
	if g.Label() != "sandcrew "+s.SessionId || strings.Join(x.Command, " ") != "/work/.sandcrew/bin/sandcrew-bridge run --state-dir /work/.sandcrew" || x.Dir != "/work" {
		t.Fatal(g.Label(), x.Command, x.Dir)
	}
	if len(x.Env) != 3 || x.Env["SANDCREW_SESSION_ID"] != s.SessionId || x.Env["SANDCREW_VENDOR_CREDENTIAL"] != apiKey || x.Env["TOKEN"] != "canary-secret" {
		t.Fatal(x.Env)
	}
	if !bytes.Equal(g.File(".sandcrew/bin/sandcrew-bridge"), bridgeBinary) {
		t.Fatal("bridge binary")
	}
	start := new(pb.BridgeStartConfig)
	if err := protojson.Unmarshal(g.File(".sandcrew/start.json"), start); err != nil {
		t.Fatal(err)
	}
	if want := (&pb.BridgeStartConfig{SessionId: s.SessionId, Vendor: claude, CredentialKind: 1, PermissionMode: 1, ModeId: "plan", ConfigOptions: []*pb.ConfigOptionSelection{{ConfigOptionId: "model", ValueId: "small"}}}); !proto.Equal(start, want) {
		t.Fatal(start)
	}
	// A second message, the transcript and the owner-only fields.
	id := dbtest.ID(t)
	first := call(t, e.as(carol).SendMessage, &pb.SendMessageRequest{OrganizationId: e.org, SessionId: s.SessionId, ClientMessageId: id, Text: "second"}).Session
	again := call(t, e.as(carol).SendMessage, &pb.SendMessageRequest{OrganizationId: e.org, SessionId: s.SessionId, ClientMessageId: id, Text: "second"}).Session
	if !proto.Equal(first, again) || first.State != running {
		t.Fatal(first, again)
	}
	var prompts []string
	e.eventually("the second turn", func() bool {
		prompts = nil
		for _, ev := range e.events(carol, s.SessionId) {
			if m := ev.GetUserMessageChunk(); m != nil {
				prompts = append(prompts, m.Content.GetText())
			}
		}
		return len(prompts) == 2 && e.state(s.SessionId) == waiting
	})
	if prompts[0] != "canary-prompt" || prompts[1] != "second" || e.count("pending_inputs") != 0 {
		t.Fatal(prompts)
	}
	mine, other := e.get(carol, s.SessionId), e.get(alice, s.SessionId)
	if mine.Agent.GetAgentVersion() != "9.9" || mine.Agent.CurrentModeId != "default" || len(mine.Agent.ConfigOptions) != 1 || mine.StartedAt == nil || other.Agent != nil {
		t.Fatal(mine, other)
	}
	options := call(t, e.as(alice).GetAgentOptions, &pb.GetAgentOptionsRequest{OrganizationId: e.org, Vendor: claude})
	if len(options.AvailableModes) != 1 || len(options.ConfigOptions) != 1 || options.ConfigOptions[0].CurrentValueId != "" {
		t.Fatal(options)
	}
	if o := call(t, e.as(alice).GetAgentOptions, &pb.GetAgentOptionsRequest{OrganizationId: e.org, Vendor: codex}); len(o.AvailableModes)+len(o.ConfigOptions) != 0 {
		t.Fatal(o)
	}

	// A mode change reaches the bridge and the session.
	call(t, e.as(carol).SetSessionMode, &pb.SetSessionModeRequest{OrganizationId: e.org, SessionId: s.SessionId, ClientMessageId: dbtest.ID(t), Mode: &pb.SetSessionModeRequest_PermissionMode{PermissionMode: 2}})
	e.eventually("ASK", func() bool { return e.get(carol, s.SessionId).PermissionMode == pb.PermissionMode_PERMISSION_MODE_ASK })

	// Every owner-only RPC treats the session of another user as missing.
	c, org, sid := e.as(alice), e.org, s.SessionId
	nf := connect.CodeNotFound
	fails(t, nf, c.SendMessage, &pb.SendMessageRequest{OrganizationId: org, SessionId: sid, ClientMessageId: dbtest.ID(t), Text: "x"})
	fails(t, nf, c.AnswerPermission, &pb.AnswerPermissionRequest{OrganizationId: org, SessionId: sid, ClientMessageId: dbtest.ID(t)})
	fails(t, nf, c.CancelTurn, &pb.CancelTurnRequest{OrganizationId: org, SessionId: sid, ClientMessageId: dbtest.ID(t)})
	fails(t, nf, c.SetSessionMode, &pb.SetSessionModeRequest{OrganizationId: org, SessionId: sid, ClientMessageId: dbtest.ID(t)})
	fails(t, nf, c.SetSessionConfigOption, &pb.SetSessionConfigOptionRequest{OrganizationId: org, SessionId: sid, ClientMessageId: dbtest.ID(t)})
	fails(t, nf, c.ResumeSession, &pb.ResumeSessionRequest{OrganizationId: org, SessionId: sid})
	fails(t, nf, c.DeleteSession, &pb.DeleteSessionRequest{OrganizationId: org, SessionId: sid})
	fails(t, nf, c.ListSessionEvents, &pb.ListSessionEventsRequest{OrganizationId: org, SessionId: sid})
	fails(t, nf, c.RestartSessionFromTranscript, &pb.RestartSessionFromTranscriptRequest{OrganizationId: org, SessionId: sid, FirstMessage: "x", ClientRequestId: dbtest.ID(t)})
	stream, err := c.WatchSession(t.Context(), connect.NewRequest(&pb.WatchSessionRequest{OrganizationId: org, SessionId: sid}))
	if err != nil || stream.Receive() || connect.CodeOf(stream.Err()) != nf {
		t.Fatal(err, stream.Err())
	}
	call(t, e.as(carol).DeleteSession, &pb.DeleteSessionRequest{OrganizationId: org, SessionId: sid})
	fails(t, nf, e.as(carol).GetSession, &pb.GetSessionRequest{OrganizationId: org, SessionId: sid})
	if len(e.fake.Calls("DeleteDevSession")) != 1 || len(e.store.keys(sid)) != 0 {
		t.Fatal("deletion")
	}
}
