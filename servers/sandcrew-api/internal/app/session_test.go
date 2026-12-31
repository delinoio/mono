// SPDX-License-Identifier: FSL-1.1-ALv2

package app

import (
	"bytes"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/fieldmaskpb"

	pb "github.com/delinoio/mono/protos/delino/sandcrew/v1"
	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/servers/sandcrew-api/internal/db/dbtest"
)

func mask(paths ...string) *fieldmaskpb.FieldMask { return &fieldmaskpb.FieldMask{Paths: paths} }

func TestSession(t *testing.T) {
	t.Parallel()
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
	if len(x.Env) != 5 || x.Env["SANDCREW_SESSION_ID"] != s.SessionId || x.Env["SANDCREW_VENDOR_CREDENTIAL"] != apiKey || x.Env["TOKEN"] != "canary-secret" || x.Env[pb.BridgeControlKeyEnv] == "" || x.Env[pb.BridgeStartDigestEnv] != pb.BridgeStartDigest(g.File(".sandcrew/start.json")) {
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
	// The end of the turn flushes the transcript to the store. Wait for it so
	// that DeleteSession deletes the chunk instead of racing with the upload.
	e.eventually("the transcript flush", func() bool {
		return e.tail(s.SessionId) == 0 && e.count("transcript_uploads") == 0
	})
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

// The options of a vendor come from the newest session that advertised any,
// however many newer sessions advertised nothing.
func TestAgentOptions(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	start := time.Now().Add(-time.Hour).Truncate(time.Microsecond)
	organization := func() string {
		org := dbtest.ID(t)
		e.fake.SetMember(org, alice, sandrunv1.Role_ROLE_MEMBER)
		e.fake.SetMember(org, carol, sandrunv1.Role_ROLE_MEMBER)
		call(t, e.as(carol).GetAgentOptions, &pb.GetAgentOptionsRequest{OrganizationId: org, Vendor: claude})
		return org
	}
	// The row is an ended session of carol, so that no job changes it.
	store := func(org, id string, vendor pb.AgentVendor, minute int, info *pb.AgentInfo) {
		raw, err := protojson.Marshal(info)
		if err != nil {
			t.Fatal(err)
		}
		at := start.Add(time.Duration(minute) * time.Minute)
		e.exec(`INSERT INTO sessions (session_id,organization_id,owner_user_id,vendor,runner_profile_id,guest_os,dev_session_id,state,end_reason,ended_at,created_at,vendor_credential_id,user_generation,client_request_id,request_fingerprint,agent_options)
 VALUES ($1,$2,$3,$4,$5,1,$6,10,1,$7,$7,$8,1,$9,'fingerprint',$10)`, id, org, carol, vendor, e.profile, dbtest.ID(t), at, dbtest.ID(t), dbtest.ID(t), raw)
	}
	// An identifier of the guest can hold U+0000.
	offers := func(name string) *pb.AgentInfo {
		return &pb.AgentInfo{AgentVersion: "9.9\x00", AvailableModes: []*pb.SessionMode{{ModeId: name}},
			ConfigOptions: []*pb.ConfigOption{{ConfigOptionId: "model", CurrentValueId: name}}}
	}
	silent := func(org string, vendor pb.AgentVendor, minute, count int) {
		for range count {
			store(org, dbtest.ID(t), vendor, minute, &pb.AgentInfo{AgentVersion: "9.9\x00"})
		}
	}
	get := func(user, org string, vendor pb.AgentVendor) *pb.GetAgentOptionsResponse {
		return call(t, e.as(user).GetAgentOptions, &pb.GetAgentOptionsRequest{OrganizationId: org, Vendor: vendor})
	}
	expect := func(t *testing.T, o *pb.GetAgentOptionsResponse, mode, current string) {
		t.Helper()
		if len(o.AvailableModes) != 1 || len(o.ConfigOptions) != 1 || o.AvailableModes[0].ModeId != mode || o.ConfigOptions[0].CurrentValueId != current {
			t.Fatal(o)
		}
	}
	empty := func(t *testing.T, o *pb.GetAgentOptionsResponse) {
		t.Helper()
		if len(o.AvailableModes)+len(o.ConfigOptions) != 0 {
			t.Fatal(o)
		}
	}

	for _, count := range []int{19, 20, 25, 40, 41} {
		t.Run(fmt.Sprintf("%d newer silent sessions", count), func(t *testing.T) {
			org := organization()
			store(org, dbtest.ID(t), claude, 0, offers("old"))
			for i := range count {
				silent(org, claude, i+1, 1)
			}
			expect(t, get(carol, org, claude), "old", "old")
			// The current values of another member stay hidden.
			expect(t, get(alice, org, claude), "old", "")
			empty(t, get(carol, org, codex))
		})
	}
	t.Run("newest advertising session wins", func(t *testing.T) {
		org := organization()
		store(org, dbtest.ID(t), claude, 0, offers("a"))
		store(org, dbtest.ID(t), claude, 1, offers("b"))
		silent(org, claude, 2, 25)
		expect(t, get(carol, org, claude), "b", "b")
	})
	t.Run("sessions of one creation time", func(t *testing.T) {
		org := organization()
		ids := []string{dbtest.ID(t), dbtest.ID(t)}
		slices.Sort(ids)
		// The session with the greater identifier comes first, so the silent
		// sessions of the same time are read before both.
		store(org, ids[0], claude, 0, offers("low"))
		store(org, ids[1], claude, 0, offers("high"))
		silent(org, claude, 0, 25)
		expect(t, get(carol, org, claude), "high", "high")
	})
	t.Run("other vendor and organization", func(t *testing.T) {
		org, other := organization(), organization()
		store(org, dbtest.ID(t), claude, 0, offers("mine"))
		silent(org, codex, 1, 25)
		store(org, dbtest.ID(t), codex, 2, offers("codex"))
		silent(other, claude, 3, 25)
		expect(t, get(carol, org, claude), "mine", "mine")
		empty(t, get(carol, other, claude))
	})
	t.Run("no session advertised", func(t *testing.T) {
		org := organization()
		silent(org, claude, 0, 40)
		empty(t, get(carol, org, claude))
	})
	t.Run("errors", func(t *testing.T) {
		c := e.as(carol)
		fails(t, connect.CodeNotFound, c.GetAgentOptions, &pb.GetAgentOptionsRequest{OrganizationId: dbtest.ID(t), Vendor: claude})
		fails(t, connect.CodeInvalidArgument, c.GetAgentOptions, &pb.GetAgentOptionsRequest{OrganizationId: organization()})
		fails(t, connect.CodeInvalidArgument, c.GetAgentOptions, &pb.GetAgentOptionsRequest{OrganizationId: organization(), Vendor: 99})
	})
}
