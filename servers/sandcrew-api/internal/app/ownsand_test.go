// SPDX-License-Identifier: FSL-1.1-ALv2

package app

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/durationpb"

	os "github.com/delinoio/mono/protos/delino/ownsand/v1"
	rpc "github.com/delinoio/mono/protos/delino/ownsand/v1/ownsandv1connect"
	pb "github.com/delinoio/mono/protos/delino/sandcrew/v1"
	"github.com/delinoio/mono/servers/sandcrew-api/internal/db/dbtest"
	"github.com/delinoio/mono/servers/sandcrew-api/internal/sandrun/sandrunfake"
)

// sandboxFake exercises the SDK over Connect, including its relay grants,
// chunked writes, offset reads and streaming bridge reattachment.
type sandboxFake struct {
	rpc.UnimplementedSandboxServiceHandler
	rpc.UnimplementedDataPathServiceHandler
	rpc.UnimplementedRelayServiceHandler
	t                                           *testing.T
	mu                                          sync.Mutex
	sandbox                                     *os.Sandbox
	create                                      *os.CreateSandboxRequest
	loseReply                                   bool
	deletes, pauses, resumes, attaches, lookups int
	paths                                       map[string]string
	files                                       map[string][]byte
	prompts                                     []string
	stdout                                      []byte
	seq                                         uint64
	wake                                        chan struct{}
	dir                                         string
}

func sandboxEnv(t *testing.T) (*env, *sandboxFake) {
	f := &sandboxFake{t: t, files: map[string][]byte{}, paths: map[string]string{}, wake: make(chan struct{}, 1)}
	mux := http.NewServeMux()
	mux.Handle(rpc.NewSandboxServiceHandler(f))
	mux.Handle(rpc.NewDataPathServiceHandler(f))
	mux.Handle(rpc.NewRelayServiceHandler(f))
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+sandrunfake.Token || r.Header.Get("Delino-Acting-User") != alice {
			t.Error("missing delegated OwnSand identity")
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		mux.ServeHTTP(w, r)
	}))
	t.Cleanup(server.Close)
	e := newEnv(t, func(e *env) {
		e.config.OwnSandAPIURL = server.URL
		e.config.EnableOwnSandSessions = true
		f.sandbox = &os.Sandbox{OrganizationId: e.org, SandboxId: dbtest.ID(t), DeviceId: dbtest.ID(t), GuestOs: os.GuestOs_GUEST_OS_LINUX, State: os.SandboxState_SANDBOX_STATE_QUEUED}
	}).setup()
	return e, f
}
func (f *sandboxFake) set(state os.SandboxState) *os.Sandbox {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.sandbox.State = state
	return proto.CloneOf(f.sandbox)
}
func (f *sandboxFake) CreateSandbox(_ context.Context, r *connect.Request[os.CreateSandboxRequest]) (*connect.Response[os.CreateSandboxResponse], error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.create != nil {
		f.t.Error("duplicate OwnSand create")
	}
	f.create = r.Msg
	if f.loseReply {
		return nil, connect.NewError(connect.CodeUnavailable, errors.New("lost reply"))
	}
	return connect.NewResponse(&os.CreateSandboxResponse{Sandbox: proto.CloneOf(f.sandbox)}), nil
}
func (f *sandboxFake) GetSandboxByCreateRequest(_ context.Context, r *connect.Request[os.GetSandboxByCreateRequestRequest]) (*connect.Response[os.GetSandboxByCreateRequestResponse], error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.lookups++
	if !proto.Equal(r.Msg.CreateRequest, f.create) {
		f.t.Error("recovery request changed")
	}
	return connect.NewResponse(&os.GetSandboxByCreateRequestResponse{Sandbox: proto.CloneOf(f.sandbox)}), nil
}
func (f *sandboxFake) GetSandbox(_ context.Context, r *connect.Request[os.GetSandboxRequest]) (*connect.Response[os.GetSandboxResponse], error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if r.Msg.OrganizationId != f.sandbox.OrganizationId || r.Msg.SandboxId != f.sandbox.SandboxId {
		return nil, connect.NewError(connect.CodeNotFound, errors.New("missing"))
	}
	return connect.NewResponse(&os.GetSandboxResponse{Sandbox: proto.CloneOf(f.sandbox)}), nil
}
func (f *sandboxFake) DeleteSandbox(_ context.Context, r *connect.Request[os.DeleteSandboxRequest]) (*connect.Response[os.DeleteSandboxResponse], error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if r.Msg.SandboxId != f.sandbox.SandboxId {
		f.t.Error("wrong sandbox")
	}
	f.deletes++
	f.sandbox.State = os.SandboxState_SANDBOX_STATE_DELETED
	return connect.NewResponse(&os.DeleteSandboxResponse{Sandbox: proto.CloneOf(f.sandbox)}), nil
}
func (f *sandboxFake) PauseSandbox(context.Context, *connect.Request[os.PauseSandboxRequest]) (*connect.Response[os.PauseSandboxResponse], error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.pauses++
	f.sandbox.State = os.SandboxState_SANDBOX_STATE_PAUSED
	return connect.NewResponse(&os.PauseSandboxResponse{Sandbox: proto.CloneOf(f.sandbox)}), nil
}
func (f *sandboxFake) ResumeSandbox(context.Context, *connect.Request[os.ResumeSandboxRequest]) (*connect.Response[os.ResumeSandboxResponse], error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.resumes++
	f.sandbox.State = os.SandboxState_SANDBOX_STATE_RUNNING
	return connect.NewResponse(&os.ResumeSandboxResponse{Sandbox: proto.CloneOf(f.sandbox)}), nil
}

func (f *sandboxFake) AuthorizeRelay(context.Context, *connect.Request[os.AuthorizeRelayRequest]) (*connect.Response[os.AuthorizeRelayResponse], error) {
	return connect.NewResponse(&os.AuthorizeRelayResponse{GrantId: dbtest.ID(f.t), ExpiresIn: durationpb.New(time.Minute)}), nil
}

func (f *sandboxFake) emit(events ...*pb.BridgeEvent) {
	for _, ev := range events {
		f.seq++
		ev.Sequence = f.seq
		ev.Time = seconds()
		for {
			line := sandrunfake.Encode(ev)
			end := uint64(len(f.stdout) + len(line))
			if ev.LogEndOffset == end {
				f.stdout = append(f.stdout, line...)
				break
			}
			ev.LogEndOffset = end
		}
	}
	select {
	case f.wake <- struct{}{}:
	default:
	}
}
func (f *sandboxFake) WriteFile(_ context.Context, r *connect.Request[os.WriteFileRequest]) (*connect.Response[os.WriteFileResponse], error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	m := r.Msg
	if m.Offset == 0 {
		f.paths[m.WriteId] = m.Path
		f.files[m.Path] = nil
	}
	path := f.paths[m.WriteId]
	if int64(len(f.files[path])) != m.Offset {
		return nil, errors.New("bad offset")
	}
	f.files[path] = append(f.files[path], m.Data...)
	if m.Finish != nil && strings.Contains(path, "/inbox/") {
		in := new(pb.BridgeInput)
		if err := protojson.Unmarshal(f.files[path], in); err != nil {
			return nil, err
		}
		text := in.GetPrompt().GetText()
		f.prompts = append(f.prompts, text)
		f.emit(accepted(in.InputId), heard(text), activity(working), says("reply"), turnEnded(), activity(idle))
	}
	return connect.NewResponse(&os.WriteFileResponse{WriteId: m.WriteId, Offset: m.Offset, Length: int64(len(m.Data)), Finished: m.Finish != nil, SizeBytes: m.Finish.GetSizeBytes()}), nil
}
func (f *sandboxFake) ReadFile(_ context.Context, r *connect.Request[os.ReadFileRequest], out *connect.ServerStream[os.ReadFileResponse]) error {
	f.mu.Lock()
	data := bytes.Clone(f.stdout)
	f.mu.Unlock()
	if !strings.HasSuffix(r.Msg.Path, "/events.jsonl") {
		return errors.New("unexpected read")
	}
	if err := out.Send(&os.ReadFileResponse{Event: &os.FileReadEvent{Event: &os.FileReadEvent_Accepted{Accepted: &os.RequestAccepted{}}}}); err != nil {
		return err
	}
	if off := r.Msg.Offset; off < int64(len(data)) {
		if err := out.Send(&os.ReadFileResponse{Event: &os.FileReadEvent{Event: &os.FileReadEvent_Chunk{Chunk: &os.FileChunk{Offset: off, Data: data[off:]}}}}); err != nil {
			return err
		}
	}
	return out.Send(&os.ReadFileResponse{Event: &os.FileReadEvent{Event: &os.FileReadEvent_End{End: &os.FileReadEnd{SizeBytes: int64(len(data))}}}})
}

func (f *sandboxFake) Exec(ctx context.Context, r *connect.Request[os.ExecRequest], out *connect.ServerStream[os.ExecResponse]) error {
	m := r.Msg
	probe := m.Command[0] == "uname"
	if !probe {
		f.mu.Lock()
		f.dir = m.WorkingDirectory
		if !bytes.Equal(f.files[m.Command[0]], bridgeBinary) || m.Env["SANDCREW_VENDOR_CREDENTIAL"] != apiKey || len(f.files[m.Command[3]+"/start.json"]) == 0 {
			f.t.Error("bridge not provisioned")
		}
		f.emit(hello(1), activity(idle))
		f.mu.Unlock()
	}
	return f.follow(ctx, probe, 0, func(ev *os.ExecEvent) error { return out.Send(&os.ExecResponse{Event: ev}) })
}

func (f *sandboxFake) AttachExec(ctx context.Context, r *connect.Request[os.AttachExecRequest], out *connect.ServerStream[os.AttachExecResponse]) error {
	f.mu.Lock()
	f.attaches++
	f.mu.Unlock()
	return f.follow(ctx, false, r.Msg.StdoutOffset, func(ev *os.ExecEvent) error { return out.Send(&os.AttachExecResponse{Event: ev}) })
}
func (f *sandboxFake) follow(ctx context.Context, probe bool, off int64, send func(*os.ExecEvent) error) error {
	if err := send(&os.ExecEvent{Event: &os.ExecEvent_Accepted{Accepted: &os.RequestAccepted{}}}); err != nil {
		return err
	}
	if err := send(&os.ExecEvent{Event: &os.ExecEvent_Started{Started: &os.ExecStarted{}}}); err != nil {
		return err
	}
	if probe {
		if err := send(&os.ExecEvent{Event: &os.ExecEvent_Stdout{Stdout: &os.ExecOutput{Data: []byte("x86_64")}}}); err != nil {
			return err
		}
		return send(&os.ExecEvent{Event: &os.ExecEvent_Exited{Exited: &os.ExecExited{Status: &os.ExecExited_ExitCode{}}}})
	}
	for {
		f.mu.Lock()
		data := bytes.Clone(f.stdout[off:])
		f.mu.Unlock()
		if len(data) > 0 {
			if err := send(&os.ExecEvent{Event: &os.ExecEvent_Stdout{Stdout: &os.ExecOutput{Offset: off, Data: data}}}); err != nil {
				return err
			}
			off += int64(len(data))
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-f.wake:
		}
	}
}

func baseSpec() *pb.SandboxSpec {
	return &pb.SandboxSpec{GuestOs: pb.GuestOs_GUEST_OS_LINUX, Source: &pb.SandboxSpec_BaseImage{BaseImage: pb.GuestOs_GUEST_OS_LINUX}, VcpuCount: 2, MemoryMib: 2048, DiskGib: 20, Priority: pb.SandboxPriority_SANDBOX_PRIORITY_HIGH, Labels: map[string]string{"purpose": "review"}}
}
func TestOwnSandDirect(t *testing.T) {
	t.Parallel()
	e, f := sandboxEnv(t)
	client := e.as(alice)
	req := e.creation("review")
	req.RunnerProfileId = ""
	req.SandboxSpec = baseSpec()
	req.OutputSchemaJson = `{"type":"object"}`
	req.FallbackVendors = []pb.AgentVendor{codex}
	req.PermissionMode = pb.PermissionMode_PERMISSION_MODE_READ_ONLY
	fails(t, connect.CodeFailedPrecondition, client.CreateSession, req)
	call(t, client.creds.SetVendorCredential, &pb.SetVendorCredentialRequest{OrganizationId: e.org, Scope: pb.CredentialScope_CREDENTIAL_SCOPE_USER, Vendor: codex, Kind: pb.VendorCredentialKind_VENDOR_CREDENTIAL_KIND_API_KEY, Value: []byte("fallback-credential")})
	cur := call(t, client.CreateSession, req).Session
	id := cur.SessionId
	if cur.State != queued || !cur.SandboxOwned || cur.ExecutorKind != pb.ExecutorKind_EXECUTOR_KIND_OWNSAND_DIRECT || cur.OwnsandSandboxId != f.sandbox.SandboxId || cur.OutputSchemaJson != req.OutputSchemaJson || len(cur.FallbackVendors) != 1 || cur.FallbackVendors[0] != codex {
		t.Fatal(cur)
	}
	if call(t, client.CreateSession, req).Session.SessionId != id {
		t.Fatal("create was not idempotent")
	}
	req.OutputSchemaJson = "{}"
	fails(t, connect.CodeInvalidArgument, client.CreateSession, req)
	if other := e.get(bob, id); other.OwnsandSandboxId != "" || other.OutputSchemaJson != "" || len(other.FallbackVendors) != 0 || other.OwnsandDeviceId != "" {
		t.Fatal("owner data visible")
	}
	f.set(os.SandboxState_SANDBOX_STATE_CREATING)
	e.reach(id, starting)
	f.set(os.SandboxState_SANDBOX_STATE_RUNNING)
	e.reach(id, waiting)
	call(t, client.SendMessage, &pb.SendMessageRequest{OrganizationId: e.org, SessionId: id, ClientMessageId: dbtest.ID(t), Text: "again"})
	e.reach(id, waiting)
	call(t, client.PauseSession, &pb.PauseSessionRequest{OrganizationId: e.org, SessionId: id})
	e.reach(id, paused)
	call(t, client.ResumeSession, &pb.ResumeSessionRequest{OrganizationId: e.org, SessionId: id})
	e.reach(id, waiting)
	call(t, client.DeleteSession, &pb.DeleteSessionRequest{OrganizationId: e.org, SessionId: id})
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.dir != "/workspace" || len(f.prompts) != 2 || !strings.Contains(f.prompts[0], cur.OutputSchemaJson) || f.prompts[1] != "again" {
		t.Fatal("unexpected bridge input")
	}
	if f.deletes != 1 || f.resumes != 1 || f.pauses != 1 || f.attaches < 1 {
		t.Fatal(f.deletes, f.resumes, f.pauses, f.attaches)
	}
	r := f.create
	if r.LifetimeMembershipId == "" || r.IdempotencyKey != id || r.Priority != os.SandboxPriority_SANDBOX_PRIORITY_HIGH || r.MaxQueueWait.AsDuration() != 15*time.Minute || r.IdleTtl.AsDuration() != 24*time.Hour || r.MaxTtl != nil || r.Labels["purpose"] != "review" {
		t.Fatal(r)
	}
	if len(e.fake.Calls("CreateDevSession", "DeleteDevSession")) != 0 {
		t.Fatal("unexpected SandRun execution")
	}
}
func TestOwnSandAttach(t *testing.T) {
	t.Parallel()
	e, f := sandboxEnv(t)
	client := e.as(alice)
	req := e.creation("review")
	req.RunnerProfileId = ""
	req.ExistingSandboxId = dbtest.ID(t)
	req.WorkspacePath = "/home/project"
	fails(t, connect.CodeNotFound, client.CreateSession, req)
	req.ExistingSandboxId = f.sandbox.SandboxId
	fails(t, connect.CodeFailedPrecondition, client.CreateSession, req)
	sb := f.set(os.SandboxState_SANDBOX_STATE_RUNNING)
	cur := call(t, client.CreateSession, req).Session
	if cur.SandboxOwned || cur.ExecutorKind != pb.ExecutorKind_EXECUTOR_KIND_OWNSAND_ATTACH || cur.OwnsandSandboxId != sb.SandboxId || cur.OwnsandDeviceId != sb.DeviceId || cur.GuestOs != pb.GuestOs_GUEST_OS_LINUX {
		t.Fatal(cur)
	}
	e.reach(cur.SessionId, waiting)
	fails(t, connect.CodeFailedPrecondition, client.PauseSession, &pb.PauseSessionRequest{OrganizationId: e.org, SessionId: cur.SessionId})
	e.exec("UPDATE sessions SET waiting_since=now()-interval '1 hour' WHERE session_id=$1", cur.SessionId)
	e.quiet("automatic pause of an attached sandbox", func() bool { return e.state(cur.SessionId) != waiting })
	call(t, client.DeleteSession, &pb.DeleteSessionRequest{OrganizationId: e.org, SessionId: cur.SessionId})
	fails(t, connect.CodeNotFound, client.GetSession, &pb.GetSessionRequest{OrganizationId: e.org, SessionId: cur.SessionId})
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.deletes != 0 || f.pauses != 0 || f.create != nil || f.dir != req.WorkspacePath {
		t.Fatal("changed attached sandbox lifecycle or ignored workspace")
	}
}
func TestOwnSandLostCreation(t *testing.T) {
	t.Parallel()
	e, f := sandboxEnv(t)
	f.mu.Lock()
	f.loseReply = true
	f.mu.Unlock()
	req := e.creation("review")
	req.RunnerProfileId = ""
	req.SandboxSpec = baseSpec()
	client := e.as(alice)
	fails(t, connect.CodeUnavailable, client.CreateSession, req)
	e.settle()
	cur := call(t, client.CreateSession, req).Session
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.lookups != 1 || cur.OwnsandSandboxId != f.sandbox.SandboxId || cur.SessionId != f.create.IdempotencyKey {
		t.Fatal("did not recover original OwnSand allocation")
	}
}

func TestOwnSandRetention(t *testing.T) {
	t.Parallel()
	e, f := sandboxEnv(t)
	f.set(os.SandboxState_SANDBOX_STATE_RUNNING)
	cur := e.create(alice, "review", func(req *pb.CreateSessionRequest) {
		req.RunnerProfileId = ""
		req.SandboxSpec = baseSpec()
	})
	e.pause(cur.SessionId)
	e.stop()
	e.exec("UPDATE sessions SET scheduled_deletion_at=now() WHERE session_id=$1", cur.SessionId)
	recovering(e)
	e.start()
	if reason := e.reason(cur.SessionId); reason != pb.SessionEndReason_SESSION_END_REASON_PAUSED_RETENTION_EXPIRED {
		t.Fatal(reason)
	}
	e.eventually("owned sandbox cleanup", func() bool { f.mu.Lock(); defer f.mu.Unlock(); return f.deletes == 1 })
}

func TestOwnSandRollout(t *testing.T) {
	t.Parallel()
	e, f := sandboxEnv(t)
	e.stop()
	e.config.EnableOwnSandSessions = false
	e.start()
	client := e.as(alice)
	req := e.creation("review")
	req.RunnerProfileId = ""
	req.SandboxSpec = baseSpec()
	fails(t, connect.CodeFailedPrecondition, client.CreateSession, req)
	attachment := e.creation("attach")
	attachment.RunnerProfileId = ""
	attachment.ExistingSandboxId = f.set(os.SandboxState_SANDBOX_STATE_RUNNING).SandboxId
	fails(t, connect.CodeFailedPrecondition, client.CreateSession, attachment)
	if e.count("session_creation_intents") != 0 || e.count("sessions") != 0 {
		t.Fatal("disabled executor wrote a session or intent")
	}
	f.set(os.SandboxState_SANDBOX_STATE_QUEUED)
	e.stop()
	e.config.EnableOwnSandSessions = true
	e.start()
	cur := call(t, e.as(alice).CreateSession, req).Session
	e.stop()
	e.config.EnableOwnSandSessions = false
	e.start()
	client = e.as(alice)
	if retry := call(t, client.CreateSession, req).Session; retry.SessionId != cur.SessionId || retry.OwnsandSandboxId != f.sandbox.SandboxId {
		t.Fatal("reader release did not recover the original session")
	}
	call(t, client.DeleteSession, &pb.DeleteSessionRequest{OrganizationId: e.org, SessionId: cur.SessionId})
}
