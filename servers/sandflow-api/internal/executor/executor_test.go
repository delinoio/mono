// SPDX-License-Identifier: FSL-1.1-ALv2

package executor

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect"

	"github.com/delinoio/mono/go/sandrun"
	"github.com/delinoio/mono/go/uuidv7"
	crew "github.com/delinoio/mono/protos/delino/sandcrew/v1"
	"github.com/delinoio/mono/protos/delino/sandcrew/v1/sandcrewv1connect"
	run "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/protos/delino/sandrun/v1/sandrunv1connect"
	"github.com/delinoio/mono/servers/sandflow-api/internal/engine"
)

var actor = Actor{
	OwnerUserID: "owner", OrganizationID: "0191baab-7179-75ec-a104-9cc1645730bf",
	RunnerProfileID: "0191baab-7179-75ec-a104-9cc1645730cd",
	Vendor:          crew.AgentVendor_AGENT_VENDOR_OPENAI_CODEX,
}

type fixture struct {
	sandcrewv1connect.UnimplementedSessionServiceHandler
	sandrunv1connect.UnimplementedDevSessionServiceHandler
	t                                   *testing.T
	mu                                  sync.Mutex
	prompts                             []string
	created, submitted, execID, program string
	deleted, starts                     int
	badMode, deny, script, duplicate    bool
	worker                              bool
	failureOutput                       string
	exit                                int64
}

func (f *fixture) client() *Client {
	mux := http.NewServeMux()
	mux.Handle(sandcrewv1connect.NewSessionServiceHandler(f))
	mux.Handle(sandrunv1connect.NewDevSessionServiceHandler(f))
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/token" {
			resource, scope := r.FormValue("resource"), r.FormValue("scope")
			if (resource != crewResource || scope != "sandcrew:act-for-user") &&
				(resource != sandrun.DefaultBaseURL || scope != "sandrun:act-for-user") {
				f.t.Errorf("unexpected grant %s %s", resource, scope)
			}
			fmt.Fprintf(w, `{"access_token":%q,"token_type":"Bearer","expires_in":3600}`, scope)
			return
		}
		service := "sandrun"
		if strings.Contains(r.URL.Path, "delino.sandcrew.") {
			service = "sandcrew"
		}
		if r.Header.Get("Delino-Acting-User") != "owner" || r.Header.Get("Authorization") != "Bearer "+service+":act-for-user" {
			f.t.Error("missing or mismatched delegated identity")
		}
		mux.ServeHTTP(w, r)
	}))
	f.t.Cleanup(srv.Close)
	c, err := New(Config{TokenEndpoint: srv.URL + "/token", SandRunURL: srv.URL, SandCrewURL: srv.URL, ClientID: "client", ClientSecret: "fixture"})
	if err != nil {
		f.t.Fatal(err)
	}
	return c
}

func (f *fixture) session() *crew.Session {
	mode := crew.PermissionMode_PERMISSION_MODE_READ_ONLY
	if f.badMode || f.worker {
		mode = crew.PermissionMode_PERMISSION_MODE_AUTO_APPROVE
	}
	return &crew.Session{
		SessionId: "manager", OrganizationId: actor.OrganizationID, OwnerUserId: actor.OwnerUserID,
		RunnerProfileId: actor.RunnerProfileID, Vendor: actor.Vendor, PermissionMode: mode,
		State: crew.SessionState_SESSION_STATE_RUNNING, OwnsandDeviceId: "manager-device",
	}
}

func (f *fixture) CreateSession(_ context.Context, r *connect.Request[crew.CreateSessionRequest]) (*connect.Response[crew.CreateSessionResponse], error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if (r.Msg.GetPermissionMode() == crew.PermissionMode_PERMISSION_MODE_READ_ONLY) == f.worker || len(r.Msg.GetSessionSecretIds()) != 0 {
		f.t.Error("wrong agent permission or session secrets")
	}
	if f.deny {
		return nil, connect.NewError(connect.CodePermissionDenied, errors.New("private vendor details"))
	}
	f.prompts = append(f.prompts, r.Msg.GetFirstMessage())
	f.created = r.Msg.GetClientRequestId()
	return connect.NewResponse(&crew.CreateSessionResponse{Session: f.session()}), nil
}

func (f *fixture) SendMessage(_ context.Context, r *connect.Request[crew.SendMessageRequest]) (*connect.Response[crew.SendMessageResponse], error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if r.Msg.GetSessionId() != "manager" {
		f.t.Error("wrong manager session")
	}
	f.prompts = append(f.prompts, r.Msg.GetText())
	f.submitted = r.Msg.GetClientMessageId()
	return connect.NewResponse(&crew.SendMessageResponse{Session: f.session()}), nil
}

func (f *fixture) GetSession(context.Context, *connect.Request[crew.GetSessionRequest]) (*connect.Response[crew.GetSessionResponse], error) {
	return connect.NewResponse(&crew.GetSessionResponse{Session: f.session()}), nil
}

func chunk(s string) *crew.ContentChunk {
	return &crew.ContentChunk{Content: &crew.ContentBlock{Block: &crew.ContentBlock_Text{Text: s}}}
}

func (f *fixture) ListSessionEvents(_ context.Context, r *connect.Request[crew.ListSessionEventsRequest]) (*connect.Response[crew.ListSessionEventsResponse], error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	after := r.Msg.GetAfterSequence()
	turn := len(f.prompts) - 1
	output := `{"steps":[{"name":"Test","kind":"command","payload":{"command":["echo","$HOME"]}}]}`
	if f.worker {
		output = "worker evidence"
	}
	if turn == 1 {
		output = `{"done":true,"output":"verified","memory":"new note"}`
	}
	if after != uint64(turn*4) && after != uint64(turn*4)+2 {
		return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("incorrect cursor"))
	}
	if after%4 == 0 {
		return connect.NewResponse(&crew.ListSessionEventsResponse{Events: []*crew.TranscriptEvent{
			{Sequence: after + 1, Event: &crew.TranscriptEvent_UserMessageChunk{UserMessageChunk: chunk(f.prompts[turn])}},
			{Sequence: after + 2, Event: &crew.TranscriptEvent_AgentMessageChunk{AgentMessageChunk: chunk(output[:4])}},
		}, NextSequence: after + 2}), nil
	}
	return connect.NewResponse(&crew.ListSessionEventsResponse{Events: []*crew.TranscriptEvent{
		{Sequence: after + 1, Event: &crew.TranscriptEvent_AgentMessageChunk{AgentMessageChunk: chunk(output[4:])}},
		{Sequence: after + 2, Event: &crew.TranscriptEvent_TurnEnded{TurnEnded: &crew.TurnEnded{StopReason: crew.StopReason_STOP_REASON_END_TURN}}},
	}}), nil
}

func devSession() *run.DevSession {
	return &run.DevSession{
		DevSessionId: "dev", OwnerUserId: actor.OwnerUserID, OrganizationId: actor.OrganizationID,
		RunnerProfileId: actor.RunnerProfileID, GuestOs: run.GuestOs_GUEST_OS_LINUX,
		State: run.RequestState_REQUEST_STATE_RUNNING, OwnsandDeviceId: "worker-device",
	}
}

func (f *fixture) CreateDevSession(_ context.Context, r *connect.Request[run.CreateDevSessionRequest]) (*connect.Response[run.CreateDevSessionResponse], error) {
	if r.Msg.GetOrganizationId() != actor.OrganizationID || r.Msg.GetRunnerProfileId() != actor.RunnerProfileID {
		f.t.Error("mismatched execution authority")
	}
	s := devSession()
	s.State = run.RequestState_REQUEST_STATE_QUEUED
	return connect.NewResponse(&run.CreateDevSessionResponse{DevSession: s}), nil
}

func (f *fixture) GetDevSession(context.Context, *connect.Request[run.GetDevSessionRequest]) (*connect.Response[run.GetDevSessionResponse], error) {
	return connect.NewResponse(&run.GetDevSessionResponse{DevSession: devSession()}), nil
}

func (f *fixture) DeleteDevSession(context.Context, *connect.Request[run.DeleteDevSessionRequest]) (*connect.Response[run.DeleteDevSessionResponse], error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.deleted++
	return connect.NewResponse(&run.DeleteDevSessionResponse{}), nil
}

func (f *fixture) WriteDevSessionFile(_ context.Context, r *connect.Request[run.WriteDevSessionFileRequest]) (*connect.Response[run.WriteDevSessionFileResponse], error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	m := r.Msg
	if !f.script || m.Path != scriptPath || m.Mode != 0600 || int64(len(f.program)) != m.Offset || len(m.Data) > 1<<20 {
		f.t.Error("unexpected script upload")
	}
	f.program += string(m.Data)
	return connect.NewResponse(&run.WriteDevSessionFileResponse{WriteId: m.WriteId, Offset: m.Offset, Length: int64(len(m.Data)), Finished: m.Final, SizeBytes: int64(len(f.program))}), nil
}

func (f *fixture) ExecDevSession(_ context.Context, r *connect.Request[run.ExecDevSessionRequest], s *connect.ServerStream[run.ExecDevSessionResponse]) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.starts++
	f.execID = r.Msg.GetExecId()
	if !uuidv7.Valid(f.execID) || len(r.Msg.GetEnv()) != 0 {
		f.t.Error("unexpected exec identity or environment")
	}
	if f.duplicate {
		return connect.NewError(connect.CodeAlreadyExists, errors.New("already admitted"))
	}
	output := "hello"
	want := []string{"echo", "$HOME"}
	if f.script {
		want = []string{"/usr/local/bin/sje", "run", scriptPath}
		if r.Msg.Timeout.AsDuration() != 30*time.Second || !strings.Contains(f.program, "__sandflowWorkflow") {
			f.t.Error("missing workflow upload or deadline")
		}
		output = `sandflow:{"output":"checked"}`
	}
	if !slices.Equal(r.Msg.GetCommand(), want) {
		f.t.Error("wrong guest command")
	}
	// A clean stream end without an exit rotates to AttachDevSessionExec.
	return s.Send(&run.ExecDevSessionResponse{Event: &run.DevSessionExecEvent{Event: &run.DevSessionExecEvent_Stdout{Stdout: &run.DevSessionExecOutput{Data: []byte(output)}}}})
}

func (f *fixture) AttachDevSessionExec(_ context.Context, r *connect.Request[run.AttachDevSessionExecRequest], s *connect.ServerStream[run.AttachDevSessionExecResponse]) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if r.Msg.ExecId != f.execID || f.duplicate && r.Msg.StdoutOffset != 0 || !f.duplicate && r.Msg.StdoutOffset == 0 {
		f.t.Error("wrong continuation ID or output offset")
	}
	if f.failureOutput != "" {
		if err := s.Send(&run.AttachDevSessionExecResponse{Event: &run.DevSessionExecEvent{Event: &run.DevSessionExecEvent_Stderr{
			Stderr: &run.DevSessionExecOutput{Data: []byte(f.failureOutput)},
		}}}); err != nil {
			return err
		}
		return connect.NewError(connect.CodePermissionDenied, errors.New("private session details"))
	}
	return s.Send(&run.AttachDevSessionExecResponse{Event: &run.DevSessionExecEvent{Event: &run.DevSessionExecEvent_Exited{Exited: &run.DevSessionExecExited{Status: &run.DevSessionExecExited_ExitCode{ExitCode: f.exit}}}}})
}

// Recreate the run and binding between polls. Only the database snapshot
// and upstream sessions should be needed after worker loss.
func drive(t *testing.T, f *fixture, mode engine.Mode, source string) *engine.Run {
	t.Helper()
	c := f.client()
	now := time.Now()
	flow, err := engine.NewRun("run", "workflow", engine.Definition{Mode: mode, Source: source}, nil, "old note", now)
	if err != nil {
		t.Fatal(err)
	}
	for range 25 {
		switch flow.Status {
		case engine.StatusSucceeded, engine.StatusPaused:
			return flow
		case engine.StatusWaiting:
			if flow.WakeAt == nil {
				f.mu.Lock()
				if f.starts != 0 {
					t.Error("ran before approval")
				}
				f.mu.Unlock()
				if err := flow.Intervene(engine.ActionApprove, flow.Steps[len(flow.Steps)-1].ID, nil, now); err != nil {
					t.Fatal(err)
				}
			} else {
				now = *flow.WakeAt
			}
		}
		if err := flow.Advance(t.Context(), c.For(actor), now); err != nil {
			t.Fatal(err)
		}
		raw, err := json.Marshal(flow)
		if err != nil {
			t.Fatal(err)
		}
		flow = new(engine.Run)
		if err := json.Unmarshal(raw, flow); err != nil {
			t.Fatal(err)
		}
	}
	t.Fatal("workflow did not finish")
	return nil
}

func TestManagerDelegatesAfterApprovalAndReceivesResult(t *testing.T) {
	f := &fixture{t: t}
	flow := drive(t, f, engine.ModeGoal, "Collect evidence")
	f.mu.Lock()
	defer f.mu.Unlock()
	if flow.Status != engine.StatusSucceeded || flow.Memory != "new note" || string(flow.Output) != `"verified"` {
		t.Fatalf("unexpected result %s: %s", flow.Status, flow.Error)
	}
	if f.starts != 1 || f.deleted != 1 || len(f.prompts) != 2 || !strings.Contains(f.prompts[0], "old note") ||
		strings.Contains(f.prompts[1], "old note") || !strings.Contains(f.prompts[1], "hello") {
		t.Error("unexpected execution or memory scope")
	}
	if len(flow.Steps) != 4 || flow.Steps[0].Attempts[0].ID != f.created || flow.Steps[3].Attempts[0].ID != f.submitted ||
		flow.Steps[0].Attempts[0].DeviceID != "manager-device" || flow.Steps[2].Attempts[0].DeviceID != "worker-device" {
		t.Error("missing per-attempt identity or device")
	}
}

func TestWorkflowModuleUsesDisposableGuest(t *testing.T) {
	f := &fixture{t: t, script: true}
	flow := drive(t, f, engine.ModeTypeScript, `export default async function workflow(){return "checked"}`)
	f.mu.Lock()
	defer f.mu.Unlock()
	if flow.Status != engine.StatusSucceeded || string(flow.Output) != `"checked"` || f.starts != 1 || f.deleted != 1 {
		t.Fatalf("unexpected SJE outcome %s: %s", flow.Status, flow.Error)
	}
}

func TestManagerRejectsPermissionDowngradeAndRedactsRPCError(t *testing.T) {
	for _, denied := range []bool{true, false} {
		f := &fixture{t: t, badMode: !denied, deny: denied}
		flow := drive(t, f, engine.ModeGoal, "Collect evidence")
		if flow.Status != engine.StatusPaused || flow.Error == "" || strings.Contains(flow.Error, "private vendor details") {
			t.Error("failure was not safe")
		}
	}
}

func TestRecoveryAfterStartAndNonzeroExit(t *testing.T) {
	f := &fixture{t: t, duplicate: true, exit: 17}
	flow := drive(t, f, engine.ModeGoal, "Collect evidence")
	f.mu.Lock()
	defer f.mu.Unlock()
	if flow.Status != engine.StatusPaused || !strings.Contains(flow.Error, "nonzero") || f.starts != 1 || f.deleted != 1 {
		t.Fatalf("unexpected command outcome %s: %s", flow.Status, flow.Error)
	}
	if !strings.Contains(string(flow.Steps[2].Attempts[0].Output), `"exitCode":17`) {
		t.Error("missing exit status")
	}
}

func TestCommandKeepsPartialOutputAfterCleanup(t *testing.T) {
	for _, tc := range []struct {
		name, stderr, wantError string
	}{
		{"stream failure", "diagnostic", "could not confirm"},
		{"output limit", strings.Repeat("x", maxOutput), "exceeded its limit"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := &fixture{t: t, failureOutput: tc.stderr}
			flow := drive(t, f, engine.ModeGoal, "Collect evidence")
			f.mu.Lock()
			defer f.mu.Unlock()
			if flow.Status != engine.StatusPaused || !strings.Contains(flow.Error, tc.wantError) ||
				strings.Contains(flow.Error, "private session details") || f.starts != 1 || f.deleted != 1 {
				t.Fatalf("unexpected command outcome %s: %s", flow.Status, flow.Error)
			}
			attempt := flow.Steps[2].Attempts[0]
			var result struct {
				Stdout, Stderr string
				ExitCode       json.RawMessage
			}
			if err := json.Unmarshal(attempt.Output, &result); err != nil {
				t.Fatal(err)
			}
			if result.Stdout != "hello" || result.Stderr != tc.stderr[:min(len(tc.stderr), maxOutput-len("hello"))] ||
				string(result.ExitCode) != "null" || len(attempt.State) != 0 {
				t.Fatal("expected bounded command evidence without a fabricated exit status or continuation")
			}
		})
	}
}

func TestWorkerCollectsAgentOutputAcrossPages(t *testing.T) {
	f := &fixture{t: t, worker: true}
	exec := f.client().For(actor)
	req := engine.Request{
		AttemptID: "0191baab-7179-75ec-a104-9cc1645730cf", Kind: engine.KindAgent,
		Payload: json.RawMessage(`{"prompt":"do the work"}`),
	}
	for poll := range 3 {
		res, err := exec.Execute(t.Context(), req)
		if err != nil || res.Error != "" || res.Pending != (poll < 2) {
			t.Fatalf("poll %d: %v %s", poll, err, res.Error)
		}
		if !res.Pending && string(res.Output) != `{"sessionId":"manager","text":"worker evidence"}` {
			t.Error("missing transcript evidence")
		}
		req.SessionID, req.State = res.SessionID, res.State
	}
}

func TestOutputGapAndLimit(t *testing.T) {
	x := execution{}
	capture := x.capture(3)
	if capture(sandrun.ExecEvent{Kind: sandrun.ExecEventStdout, Data: []byte("abc")}) != nil ||
		capture(sandrun.ExecEvent{Kind: sandrun.ExecEventStderr, Data: []byte("x")}) == nil ||
		capture(sandrun.ExecEvent{Kind: sandrun.ExecEventOutputTruncated}) == nil {
		t.Error("incorrect output bounds")
	}
}

func TestRejectInvalidTargets(t *testing.T) {
	for _, origin := range []string{"http://outside.example", "https://x?token=1", "https://a@x", "https://x/path", ""} {
		if validEndpoint(origin, false) {
			t.Errorf("accepted %q", origin)
		}
	}
}
