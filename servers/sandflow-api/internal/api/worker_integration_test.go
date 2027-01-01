// SPDX-License-Identifier: FSL-1.1-ALv2

package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5"
	"google.golang.org/protobuf/proto"

	"github.com/delinoio/mono/go/sandrun"
	"github.com/delinoio/mono/go/uuidv7"
	accounts "github.com/delinoio/mono/protos/delino/accounts/v1"
	"github.com/delinoio/mono/protos/delino/accounts/v1/accountsv1connect"
	crew "github.com/delinoio/mono/protos/delino/sandcrew/v1"
	"github.com/delinoio/mono/protos/delino/sandcrew/v1/sandcrewv1connect"
	v1 "github.com/delinoio/mono/protos/delino/sandflow/v1"
	run "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/protos/delino/sandrun/v1/sandrunv1connect"
	"github.com/delinoio/mono/servers/internal/productaccess"
	"github.com/delinoio/mono/servers/sandflow-api/internal/db"
	"github.com/delinoio/mono/servers/sandflow-api/internal/engine"
)

const (
	crewResource = "https://sandcrew.api.delino.io"
	scriptPath   = "/tmp/workflow.ts"
	maxOutput    = 512 << 10
)

var actor = struct {
	OwnerUserID, OrganizationID, RunnerProfileID string
	Vendor                                       crew.AgentVendor
}{
	OwnerUserID: "owner", OrganizationID: "0191baab-7179-75ec-a104-9cc1645730bf",
	RunnerProfileID: "0191baab-7179-75ec-a104-9cc1645730cd",
	Vendor:          crew.AgentVendor_AGENT_VENDOR_OPENAI_CODEX,
}

func TestWorkerRejectsRejoinedMembership(t *testing.T) {
	t.Parallel()
	worker := os.Getenv("SANDFLOW_TEST_WORKER")
	if worker == "" {
		t.Skip("set SANDFLOW_TEST_WORKER to the built worker")
	}
	ctx := t.Context()
	store := database(t)
	workflow := validDefinition(t)
	org := workflow.OrganizationId
	directory := &directoryFixture{organization: org, member: id(t)}
	api := client(t, &Service{DB: store, Access: directory})
	saved, err := api.SaveWorkflow(ctx, scoped(org, &v1.SaveWorkflowRequest{Workflow: workflow}))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := api.StartRun(ctx, scoped(org, &v1.StartRunRequest{WorkflowId: saved.Msg.Workflow.WorkflowId, RequestId: id(t)})); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Pool.Exec(ctx, "UPDATE workflows SET next_trigger=now()-interval '5 hours'"); err != nil {
		t.Fatal(err)
	}
	newMember := id(t)
	checks := make(chan struct{}, 2)
	mux := http.NewServeMux()
	mux.HandleFunc("/token", func(writer http.ResponseWriter, request *http.Request) {
		if request.FormValue("resource") != productaccess.Audience || request.FormValue("scope") != "accounts:product-access" {
			t.Error("worker requested an execution token after rejoin")
		}
		fmt.Fprint(writer, `{"access_token":"machine","token_type":"Bearer","expires_in":3600}`)
	})
	path := accountsv1connect.ProductAccessServiceCheckProductAccessProcedure
	mux.Handle(path, connect.NewUnaryHandler(path, func(_ context.Context, req *connect.Request[accounts.CheckProductAccessRequest]) (*connect.Response[accounts.CheckProductAccessResponse], error) {
		if req.Header().Get("Authorization") != "Bearer machine" || req.Header().Values("Delino-Acting-User") != nil || req.Msg.UserId != "owner" || req.Msg.OrganizationId != org || req.Msg.Product != accounts.Product_PRODUCT_SANDFLOW || req.Msg.DelegatingClientId != "" {
			t.Error("incorrect directory request")
		}
		checks <- struct{}{}
		return connect.NewResponse(&accounts.CheckProductAccessResponse{MembershipId: newMember, Role: accounts.ProductRole_PRODUCT_ROLE_ADMIN}), nil
	}))
	startAccessTestWorker(t, worker, store, mux)
	deadline := time.After(10 * time.Second)
	for range 2 {
		select {
		case <-checks:
		case <-deadline:
			t.Fatal("timer and claimed run must both check access")
		}
	}
	for {
		var blocked bool
		if err := store.Pool.QueryRow(ctx, `SELECT next_trigger>now() AND (SELECT count(*) FROM runs)=1 AND EXISTS (SELECT 1 FROM runs WHERE due_at>now() AND lease_id IS NULL AND lease_until IS NULL) FROM workflows`).Scan(&blocked); err != nil {
			t.Fatal(err)
		}
		if blocked {
			return
		}
		select {
		case <-deadline:
			t.Fatal("expected a deferred timer and run")
		case <-time.After(20 * time.Millisecond):
		}
	}
}

func startAccessTestWorker(t *testing.T, worker string, store *db.DB, mux *http.ServeMux) {
	t.Helper()
	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)
	cmd := exec.CommandContext(t.Context(), worker)
	cmd.Env = []string{"DATABASE_URL=" + store.Pool.Config().ConnConfig.ConnString(), "LOGTO_M2M_CLIENT_ID=client", "LOGTO_M2M_CLIENT_SECRET=fixture", "LOGTO_TOKEN_ENDPOINT=" + server.URL + "/token", "ACCOUNTS_API_URL=" + server.URL, "SANDRUN_API_URL=" + server.URL, "SANDCREW_API_URL=" + server.URL}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })
}

func TestWorkerDefersBlockedWork(t *testing.T) {
	t.Parallel()
	worker := os.Getenv("SANDFLOW_TEST_WORKER")
	if worker == "" {
		t.Skip("set SANDFLOW_TEST_WORKER to the built worker")
	}
	ctx := t.Context()
	store := database(t)
	const blockedRuns, blockedTimers = 300, 100
	blockedOrg, readyOrg := id(t), id(t)
	blockedMember, readyMember := id(t), id(t)
	var blockedWorkflow, readyWorkflow, blockedRun, readyRun string
	if err := store.InTx(ctx, func(tx pgx.Tx) error {
		seed := func(owner, org, member string, due time.Time, timers, runs int) (string, string, error) {
			var workflowID, runID string
			for timer := range timers {
				w := validDefinition(t)
				w.OrganizationId, w.WorkflowId = org, id(t)
				definition, err := proto.Marshal(w)
				if err != nil {
					return "", "", err
				}
				if _, err := tx.Exec(ctx, "INSERT INTO workflows(workflow_id,owner_id,definition,next_trigger,membership_id) VALUES($1,$2,$3,$4,$5)", w.WorkflowId, owner, definition, due, member); err != nil {
					return "", "", err
				}
				if timer != 0 {
					continue
				}
				workflowID = w.WorkflowId
				for range runs {
					r, err := start(ctx, tx, w, id(t), "", "", due)
					if err != nil {
						return "", "", err
					}
					runID = r.RunId
				}
			}
			return workflowID, runID, nil
		}
		now := time.Now()
		var err error
		blockedWorkflow, blockedRun, err = seed("blocked-owner", blockedOrg, blockedMember, now.Add(-2*time.Hour), blockedTimers, blockedRuns)
		if err != nil {
			return err
		}
		readyWorkflow, readyRun, err = seed("ready-owner", readyOrg, readyMember, now.Add(-time.Hour), 1, 1)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	stored := func() (state, summary [][]byte) {
		t.Helper()
		if err := store.Pool.QueryRow(ctx, `SELECT array_agg(state ORDER BY run_id), array_agg(summary ORDER BY run_id)
			FROM runs WHERE workflow_id=$1`, blockedWorkflow).Scan(&state, &summary); err != nil {
			t.Fatal(err)
		}
		return state, summary
	}
	stateBefore, summaryBefore := stored()

	var restored atomic.Bool
	mux := http.NewServeMux()
	mux.HandleFunc("/token", func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprint(w, `{"access_token":"machine","token_type":"Bearer","expires_in":3600}`)
	})
	path := accountsv1connect.ProductAccessServiceCheckProductAccessProcedure
	mux.Handle(path, connect.NewUnaryHandler(path, func(_ context.Context, req *connect.Request[accounts.CheckProductAccessRequest]) (*connect.Response[accounts.CheckProductAccessResponse], error) {
		var member string
		switch {
		case req.Msg.OrganizationId == blockedOrg && req.Msg.UserId == "blocked-owner":
			member = blockedMember
		case req.Msg.OrganizationId == readyOrg && req.Msg.UserId == "ready-owner":
			member = readyMember
		default:
			t.Error("unexpected membership check")
			return nil, connect.NewError(connect.CodeNotFound, errors.New("unknown membership"))
		}
		return connect.NewResponse(&accounts.CheckProductAccessResponse{MembershipId: member, Role: accounts.ProductRole_PRODUCT_ROLE_MEMBER}), nil
	}))
	path = accountsv1connect.UsageServiceGetOrganizationBillingProcedure
	mux.Handle(path, connect.NewUnaryHandler(path, func(_ context.Context, req *connect.Request[accounts.GetOrganizationBillingRequest]) (*connect.Response[accounts.GetOrganizationBillingResponse], error) {
		status := accounts.BillingStatus_BILLING_STATUS_ALLOWED
		if req.Msg.OrganizationId == blockedOrg && !restored.Load() {
			status = accounts.BillingStatus_BILLING_STATUS_BLOCKED
		}
		return connect.NewResponse(&accounts.GetOrganizationBillingResponse{Status: &accounts.OrganizationBillingStatus{
			OrganizationId: req.Msg.OrganizationId, Service: req.Msg.Service, Status: status,
		}}), nil
	}))
	path = sandcrewv1connect.SessionServiceCreateSessionProcedure
	mux.Handle(path, connect.NewUnaryHandler(path, func(_ context.Context, req *connect.Request[crew.CreateSessionRequest]) (*connect.Response[crew.CreateSessionResponse], error) {
		if req.Msg.OrganizationId == blockedOrg && !restored.Load() {
			t.Error("dispatched a blocked run")
		}
		return nil, connect.NewError(connect.CodePermissionDenied, errors.New("fixture stops the manager on dispatch"))
	}))
	startAccessTestWorker(t, worker, store, mux)

	waitFor := func(description, query string, args ...any) {
		t.Helper()
		deadline := time.NewTimer(10 * time.Second)
		defer deadline.Stop()
		for {
			var done bool
			if err := store.Pool.QueryRow(ctx, query, args...).Scan(&done); err != nil {
				t.Fatal(err)
			}
			if done {
				return
			}
			select {
			case <-deadline.C:
				t.Fatal(description)
			case <-time.After(20 * time.Millisecond):
			}
		}
	}
	waitFor("ready work did not advance past the blocked queue", `SELECT
		(SELECT due_at IS NULL FROM runs WHERE run_id=$1)
		AND (SELECT count(*)=2 FROM runs WHERE workflow_id=$2)`, readyRun, readyWorkflow)
	waitFor("blocked work was not deferred", `SELECT
		(SELECT count(*)=$1 FROM runs WHERE workflow_id=$2 AND due_at>now() AND lease_id IS NULL AND lease_until IS NULL)
		AND (SELECT count(*)=$3 FROM workflows WHERE owner_id='blocked-owner' AND next_trigger>now())
		AND (SELECT count(*)=$1 FROM runs JOIN workflows USING (workflow_id) WHERE owner_id='blocked-owner')`,
		blockedRuns, blockedWorkflow, blockedTimers)
	stateAfter, summaryAfter := stored()
	if !slices.EqualFunc(stateBefore, stateAfter, bytes.Equal) || !slices.EqualFunc(summaryBefore, summaryAfter, bytes.Equal) {
		t.Fatal("deferral changed blocked run state or summaries")
	}
	restored.Store(true)
	// Let the deferred run become due without waiting a minute.
	if _, err := store.Pool.Exec(ctx, `UPDATE runs SET due_at=now() WHERE run_id=$1`, blockedRun); err != nil {
		t.Fatal(err)
	}
	waitFor("run did not advance after billing access was restored", `SELECT due_at IS NULL FROM runs WHERE run_id=$1`, blockedRun)
}

type fixture struct {
	native func(*http.ServeMux)
	sandcrewv1connect.UnimplementedSessionServiceHandler
	sandrunv1connect.UnimplementedDevSessionServiceHandler
	t                                   *testing.T
	mu                                  sync.Mutex
	prompts                             []string
	created, submitted, execID, program string
	deleted, starts                     int
	badMode, deny, script, duplicate    bool
	worker, handoff                     bool
	member                              string
	failureOutput                       string
	exit                                int64
	faults                              *workerFaults
	transcript                          func(*crew.ListSessionEventsResponse)
	workerText                          string
}

type workerFaults struct {
	mu           sync.Mutex
	requests     map[string][]proto.Message
	injected     map[string]int
	restartAfter string
	reject       func(string, proto.Message, int) error
}

func (f *fixture) request(method string, message proto.Message) error {
	if f.faults == nil {
		return nil
	}
	faults := f.faults
	faults.mu.Lock()
	defer faults.mu.Unlock()
	if faults.requests == nil {
		faults.requests = make(map[string][]proto.Message)
		faults.injected = make(map[string]int)
	}
	faults.requests[method] = append(faults.requests[method], proto.Clone(message))
	if err := faults.reject(method, message, len(faults.requests[method])); err != nil {
		faults.injected[method]++
		return err
	}
	return nil
}

func (f *workerFaults) restartReady() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.injected[f.restartAfter] > 0
}

func (f *fixture) origin() string {
	mux := http.NewServeMux()
	path := accountsv1connect.ProductAccessServiceCheckProductAccessProcedure
	mux.Handle(path, connect.NewUnaryHandler(path, func(_ context.Context, r *connect.Request[accounts.CheckProductAccessRequest]) (*connect.Response[accounts.CheckProductAccessResponse], error) {
		return connect.NewResponse(&accounts.CheckProductAccessResponse{MembershipId: f.member, Role: accounts.ProductRole_PRODUCT_ROLE_ADMIN}), nil
	}))
	path = accountsv1connect.UsageServiceGetOrganizationBillingProcedure
	mux.Handle(path, connect.NewUnaryHandler(path, func(_ context.Context, r *connect.Request[accounts.GetOrganizationBillingRequest]) (*connect.Response[accounts.GetOrganizationBillingResponse], error) {
		if r.Msg.OrganizationId != actor.OrganizationID || r.Msg.Service != accounts.ServiceId_SERVICE_ID_SANDFLOW || r.Header().Get("Authorization") != "Bearer accounts:report-usage" {
			f.t.Error("invalid billing request")
		}
		return connect.NewResponse(&accounts.GetOrganizationBillingResponse{Status: &accounts.OrganizationBillingStatus{OrganizationId: r.Msg.OrganizationId, Service: r.Msg.Service, Status: accounts.BillingStatus_BILLING_STATUS_ALLOWED}}), nil
	}))
	if f.native != nil {
		f.native(mux)
	}
	mux.Handle(sandcrewv1connect.NewSessionServiceHandler(f))
	mux.Handle(sandrunv1connect.NewDevSessionServiceHandler(f))
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/token" {
			resource, scope := r.FormValue("resource"), r.FormValue("scope")
			if !(resource == productaccess.Audience && (scope == "accounts:report-usage" || scope == "accounts:product-access")) && (resource != crewResource || scope != "sandcrew:act-for-user") &&
				(resource != sandrun.DefaultBaseURL || scope != "sandrun:act-for-user") && (f.native == nil || resource != "https://ownsand.api.delino.io" || scope != "ownsand:act-for-user") {
				f.t.Errorf("unexpected grant %s %s", resource, scope)
			}
			fmt.Fprintf(w, `{"access_token":%q,"token_type":"Bearer","expires_in":3600}`, scope)
			return
		}
		if strings.Contains(r.URL.Path, "delino.accounts.") {
			mux.ServeHTTP(w, r)
			return
		}
		service := "sandrun"
		if strings.Contains(r.URL.Path, "delino.ownsand.") {
			service = "ownsand"
		}
		if strings.Contains(r.URL.Path, "delino.sandcrew.") {
			service = "sandcrew"
		}
		if r.Header.Get("Delino-Acting-User") != "owner" || r.Header.Get("Authorization") != "Bearer "+service+":act-for-user" {
			f.t.Error("missing or mismatched delegated identity")
		}
		mux.ServeHTTP(w, r)
	}))
	f.t.Cleanup(srv.Close)
	return srv.URL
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
	if err := f.request("CreateSession", r.Msg); err != nil {
		return nil, err
	}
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
	if err := f.request("SendMessage", r.Msg); err != nil {
		return nil, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if r.Msg.GetSessionId() != "manager" {
		f.t.Error("wrong manager session")
	}
	f.prompts = append(f.prompts, r.Msg.GetText())
	f.submitted = r.Msg.GetClientMessageId()
	return connect.NewResponse(&crew.SendMessageResponse{Session: f.session()}), nil
}

func (f *fixture) GetSession(_ context.Context, r *connect.Request[crew.GetSessionRequest]) (*connect.Response[crew.GetSessionResponse], error) {
	if err := f.request("GetSession", r.Msg); err != nil {
		return nil, err
	}
	return connect.NewResponse(&crew.GetSessionResponse{Session: f.session()}), nil
}

func chunk(s string) *crew.ContentChunk {
	return &crew.ContentChunk{Content: &crew.ContentBlock{Block: &crew.ContentBlock_Text{Text: s}}}
}

func (f *fixture) ListSessionEvents(_ context.Context, r *connect.Request[crew.ListSessionEventsRequest]) (*connect.Response[crew.ListSessionEventsResponse], error) {
	if err := f.request("ListSessionEvents", r.Msg); err != nil {
		return nil, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	after := r.Msg.GetAfterSequence()
	turn := len(f.prompts) - 1
	output := `{"steps":[{"name":"Test","kind":"command","payload":{"command":["echo","$HOME"]}}]}`
	if f.worker {
		output = "worker evidence"
		if f.workerText != "" {
			output = f.workerText
		}
	}
	if turn == 1 {
		output = `{"done":true,"output":"verified","memory":"new note"}`
	}
	if after != uint64(turn*4) && after != uint64(turn*4)+2 {
		return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("incorrect cursor"))
	}
	page := &crew.ListSessionEventsResponse{}
	if after%4 == 0 {
		page.Events = []*crew.TranscriptEvent{
			{Sequence: after + 1, Event: &crew.TranscriptEvent_UserMessageChunk{UserMessageChunk: chunk(f.prompts[turn])}},
			{Sequence: after + 2, Event: &crew.TranscriptEvent_AgentMessageChunk{AgentMessageChunk: chunk(output[:4])}},
		}
		page.NextSequence = after + 2
	} else {
		page.Events = []*crew.TranscriptEvent{
			{Sequence: after + 1, Event: &crew.TranscriptEvent_AgentMessageChunk{AgentMessageChunk: chunk(output[4:])}},
			{Sequence: after + 2, Event: &crew.TranscriptEvent_TurnEnded{TurnEnded: &crew.TurnEnded{StopReason: crew.StopReason_STOP_REASON_END_TURN}}},
		}
	}
	if f.transcript != nil {
		f.transcript(page)
	}
	return connect.NewResponse(page), nil
}

func devSession() *run.DevSession {
	return &run.DevSession{
		DevSessionId: "dev", OwnerUserId: actor.OwnerUserID, OrganizationId: actor.OrganizationID,
		RunnerProfileId: actor.RunnerProfileID, GuestOs: run.GuestOs_GUEST_OS_LINUX,
		State: run.RequestState_REQUEST_STATE_RUNNING, OwnsandDeviceId: "worker-device",
	}
}

func (f *fixture) CreateDevSession(_ context.Context, r *connect.Request[run.CreateDevSessionRequest]) (*connect.Response[run.CreateDevSessionResponse], error) {
	if err := f.request("CreateDevSession", r.Msg); err != nil {
		return nil, err
	}
	if r.Msg.GetOrganizationId() != actor.OrganizationID || r.Msg.GetRunnerProfileId() != actor.RunnerProfileID {
		f.t.Error("mismatched execution authority")
	}
	s := devSession()
	s.State = run.RequestState_REQUEST_STATE_QUEUED
	return connect.NewResponse(&run.CreateDevSessionResponse{DevSession: s}), nil
}

func (f *fixture) GetDevSession(_ context.Context, r *connect.Request[run.GetDevSessionRequest]) (*connect.Response[run.GetDevSessionResponse], error) {
	if err := f.request("GetDevSession", r.Msg); err != nil {
		return nil, err
	}
	return connect.NewResponse(&run.GetDevSessionResponse{DevSession: devSession()}), nil
}

func (f *fixture) DeleteDevSession(context.Context, *connect.Request[run.DeleteDevSessionRequest]) (*connect.Response[run.DeleteDevSessionResponse], error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.deleted++
	return connect.NewResponse(&run.DeleteDevSessionResponse{}), nil
}

func (f *fixture) WriteDevSessionFile(_ context.Context, r *connect.Request[run.WriteDevSessionFileRequest]) (*connect.Response[run.WriteDevSessionFileResponse], error) {
	if err := f.request("WriteDevSessionFile", r.Msg); err != nil {
		return nil, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	m := r.Msg
	if m.Offset == 0 {
		f.program = ""
	}
	if !f.script || m.Path != scriptPath || m.Mode != 0600 || int64(len(f.program)) != m.Offset || len(m.Data) > 1<<20 {
		f.t.Error("unexpected script upload")
	}
	f.program += string(m.Data)
	return connect.NewResponse(&run.WriteDevSessionFileResponse{WriteId: m.WriteId, Offset: m.Offset, Length: int64(len(m.Data)), Finished: m.Final, SizeBytes: int64(len(f.program))}), nil
}

func (f *fixture) ExecDevSession(_ context.Context, r *connect.Request[run.ExecDevSessionRequest], s *connect.ServerStream[run.ExecDevSessionResponse]) error {
	if err := f.request("ExecDevSession", r.Msg); err != nil {
		return err
	}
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
		if f.worker {
			line := `sandflow:{"step":{"ordinal":1,"kind":"agent","name":"Review","payload":{"prompt":"do the work"}}}`
			if f.starts == 1 {
				output = line
			} else {
				output = line + "\n" + output
			}
		}
	}
	if !slices.Equal(r.Msg.GetCommand(), want) {
		f.t.Error("wrong guest command")
	}
	// A clean stream end without an exit rotates to AttachDevSessionExec.
	return s.Send(&run.ExecDevSessionResponse{Event: &run.DevSessionExecEvent{Event: &run.DevSessionExecEvent_Stdout{Stdout: &run.DevSessionExecOutput{Data: []byte(output)}}}})
}

func (f *fixture) AttachDevSessionExec(_ context.Context, r *connect.Request[run.AttachDevSessionExecRequest], s *connect.ServerStream[run.AttachDevSessionExecResponse]) error {
	if err := f.request("AttachDevSessionExec", r.Msg); err != nil {
		return err
	}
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

// Exercise the compiled Rust worker against Go Connect handlers and the real
// store. Restart it after the first saved poll to force durable recovery.
func drive(t *testing.T, f *fixture, mode engine.Mode, source string) *engine.Run {
	t.Helper()
	d := database(t)
	worker := os.Getenv("SANDFLOW_TEST_WORKER")
	if worker == "" {
		t.Skip("set SANDFLOW_TEST_WORKER to the built worker")
	}
	checkStepCharge := f.member != ""
	if f.member == "" {
		f.member = id(t)
	}
	origin := f.origin()
	ctx := t.Context()
	archive := new(archiveFixture)
	service := &Service{DB: d, Archive: archive, Access: &directoryFixture{member: f.member, organization: actor.OrganizationID}}
	c := client(t, service)
	w := validDefinition(t)
	w.Source, w.OrganizationId, w.RunnerProfileId = source, actor.OrganizationID, actor.RunnerProfileID
	if mode == engine.ModeTypeScript {
		w.Mode = v1.Mode_MODE_TYPESCRIPT
	}
	saved, err := c.SaveWorkflow(ctx, request(&v1.SaveWorkflowRequest{Workflow: w}))
	if err != nil {
		t.Fatal(err)
	}
	wid := saved.Msg.Workflow.WorkflowId
	if _, err = c.SaveMemory(ctx, request(&v1.SaveMemoryRequest{WorkflowId: wid, Markdown: "old note"})); err != nil {
		t.Fatal(err)
	}
	var firstAttempt string
	if f.handoff {
		started, err := c.StartRun(ctx, request(&v1.StartRunRequest{WorkflowId: wid, RequestId: id(t)}))
		if err != nil {
			t.Fatal(err)
		}
		firstAttempt = started.Msg.Run.Steps[0].Attempts[0].AttemptId
		// Replace the lease while the Rust worker is in SandCrew. The stale
		// turn must not commit its failure. The next claim reuses the attempt.
		replacement := id(t)
		f.faults = &workerFaults{reject: func(method string, msg proto.Message, call int) error {
			if method != "CreateSession" {
				return nil
			}
			req := msg.(*crew.CreateSessionRequest)
			if req.ClientRequestId != firstAttempt || req.RunnerProfileId != actor.RunnerProfileID {
				t.Error("changed attempt or profile after lease loss")
			}
			if call != 1 {
				return nil
			}
			tag, err := d.Pool.Exec(ctx, "UPDATE runs SET lease_id=$1,lease_until=now()-interval '1 second' WHERE run_id=$2 AND lease_until>now()", replacement, started.Msg.Run.RunId)
			if err != nil || tag.RowsAffected() != 1 {
				t.Errorf("could not supersede lease: %v", err)
			}
			return connect.NewError(connect.CodePermissionDenied, errors.New("stale turn"))
		}}
		w = saved.Msg.Workflow
		w.RunnerProfileId = id(t)
		if _, err = c.SaveWorkflow(ctx, request(&v1.SaveWorkflowRequest{Workflow: w})); err != nil {
			t.Fatal(err)
		}
		if _, err = c.SaveMemory(ctx, request(&v1.SaveMemoryRequest{WorkflowId: wid, Revision: 1, Markdown: "concurrent edit"})); err != nil {
			t.Fatal(err)
		}
	} else if _, err = d.Pool.Exec(ctx, "UPDATE workflows SET next_trigger=now()-interval '5 hours'"); err != nil {
		t.Fatal(err)
	}
	startWorker := func() func() {
		cmd := exec.CommandContext(ctx, worker)
		cmd.Env = []string{"DATABASE_URL=" + d.Pool.Config().ConnConfig.ConnString(), "LOGTO_M2M_CLIENT_ID=client", "LOGTO_M2M_CLIENT_SECRET=fixture", "LOGTO_TOKEN_ENDPOINT=" + origin + "/token", "SANDRUN_API_URL=" + origin, "SANDCREW_API_URL=" + origin}
		cmd.Env = append(cmd.Env, "ACCOUNTS_API_URL="+origin)
		cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		stop := sync.OnceFunc(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })
		t.Cleanup(stop)
		return stop
	}
	stop := startWorker()
	restarted := false
	for deadline := time.Now().Add(time.Minute); time.Now().Before(deadline); {
		time.Sleep(50 * time.Millisecond)
		var data []byte
		if err := d.Pool.QueryRow(ctx, "SELECT state FROM runs WHERE lease_id IS NULL").Scan(&data); err != nil {
			continue
		}
		var e execution
		if err := json.Unmarshal(data, &e); err != nil {
			t.Fatal(err)
		}
		flow := e.Run
		switch flow.Status {
		case engine.StatusSucceeded, engine.StatusPaused:
			var count int
			if err := d.Pool.QueryRow(ctx, "SELECT count(*) FROM runs").Scan(&count); err != nil || count != 1 {
				t.Fatal("unexpected scheduled runs")
			}
			if flow.Status == engine.StatusSucceeded && mode == engine.ModeGoal {
				want := "new note"
				if f.handoff {
					want = "concurrent edit"
					if flow.Steps[0].Attempts[0].ID != firstAttempt {
						t.Fatal("replaced a pending attempt")
					}
				}
				var doc string
				if err := d.Pool.QueryRow(ctx, "SELECT markdown FROM memory WHERE revision=2").Scan(&doc); err != nil || doc != want {
					t.Fatal("missing memory")
				}
			}
			if err := service.archiveNext(ctx); err != nil {
				t.Fatal(err)
			}
			if (archive.key != "") != (flow.Status == engine.StatusSucceeded) {
				t.Fatalf("unexpected archive for %s", flow.Status)
			}
			read := request(&v1.GetRunRequest{RunId: flow.ID})
			if checkStepCharge {
				var qty, cost int64
				if err := d.Pool.QueryRow(ctx, "SELECT sum(quantity),sum(amount_usd_micros) FROM product_usage WHERE organization_id=$1 AND meter=$2", actor.OrganizationID, int32(accounts.Meter_METER_SANDFLOW_STEP)).Scan(&qty, &cost); err != nil || qty != 1 || cost != 1000 {
					t.Fatalf("expected a single paid step after restart: %d, %d, %v", qty, cost, err)
				}
			}
			got, err := c.GetRun(ctx, read)
			if err != nil || !proto.Equal(got.Msg.Run, e.history()) {
				t.Fatalf("changed worker history: %v", err)
			}
			return flow
		case engine.StatusWaiting:
			if flow.WakeAt == nil {
				f.mu.Lock()
				if f.starts != 0 {
					t.Error("ran before approval")
				}
				f.mu.Unlock()
				approval := request(&v1.InterveneRequest{RunId: flow.ID, StepId: flow.Steps[len(flow.Steps)-1].ID, Action: v1.Action_ACTION_APPROVE})

				_, err := c.Intervene(ctx, approval)
				if err != nil {
					t.Fatal(err)
				}
			} else if !restarted && (f.faults == nil || f.faults.restartAfter == "" || f.faults.restartReady()) {
				stop()
				startWorker()
				restarted = true
			}
		}
	}
	t.Fatal("workflow did not finish")
	return nil
}

func TestManagerDelegatesAfterApprovalAndReceivesResult(t *testing.T) {
	t.Parallel()
	f := &fixture{t: t, handoff: true}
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
	t.Parallel()
	f := &fixture{t: t, script: true}
	flow := drive(t, f, engine.ModeTypeScript, `export default async function workflow(){return "checked"}`)
	f.mu.Lock()
	defer f.mu.Unlock()
	if flow.Status != engine.StatusSucceeded || string(flow.Output) != `"checked"` || f.starts != 1 || f.deleted != 1 {
		t.Fatalf("unexpected SJE outcome %s: %s", flow.Status, flow.Error)
	}
}

func TestManagerRejectsPermissionDowngradeAndRedactsRPCError(t *testing.T) {
	t.Parallel()
	for _, denied := range []bool{true, false} {
		f := &fixture{t: t, badMode: !denied, deny: denied}
		flow := drive(t, f, engine.ModeGoal, "Collect evidence")
		if flow.Status != engine.StatusPaused || flow.Error == "" || strings.Contains(flow.Error, "private vendor details") {
			t.Error("failure was not safe")
		}
	}
}

func TestRecoveryAfterStartAndNonzeroExit(t *testing.T) {
	t.Parallel()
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
	t.Parallel()
	for _, tc := range []struct {
		name, stderr, wantError string
	}{
		{"stream failure", "diagnostic", "request failed"},
		{"output limit", strings.Repeat("x", maxOutput), "exceeded its limit"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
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
	t.Parallel()
	f := &fixture{t: t, script: true, worker: true, member: id(t)}
	flow := drive(t, f, engine.ModeTypeScript, `export default async function workflow(){await agent("Review","do the work");return "checked"}`)
	if flow.Status != engine.StatusSucceeded || len(flow.Steps) != 3 || string(flow.Steps[1].Result) != `{"sessionId":"manager","text":"worker evidence"}` {
		t.Fatalf("missing transcript evidence: %s %s", flow.Status, flow.Error)
	}
}

func TestWorkerKeepsTransientAttemptsPending(t *testing.T) {
	t.Parallel()
	faults := &workerFaults{
		restartAfter: "ListSessionEvents",
		reject: func(method string, _ proto.Message, call int) error {
			code := connect.CodeResourceExhausted
			switch method {
			case "CreateSession", "CreateDevSession", "ExecDevSession":
				if call != 1 {
					return nil
				}
			case "GetSession":
				if call == 1 {
					panic(http.ErrAbortHandler) // Drop the transport before sending headers.
				}
				return nil
			case "ListSessionEvents":
				if call != 2 {
					return nil
				}
			case "GetDevSession":
				if call != 4 { // Poll an admitted exec before its first attach.
					return nil
				}
				code = connect.CodeUnavailable
			case "AttachDevSessionExec":
				if call > 4 {
					return nil
				}
			case "SendMessage":
				if call != 1 {
					return nil
				}
				code = connect.CodeAborted
			default:
				return nil
			}
			return connect.NewError(code, errors.New("private transient details"))
		},
	}
	f := &fixture{t: t, faults: faults, member: id(t)}
	flow := drive(t, f, engine.ModeGoal, "Collect evidence")
	if flow.Status != engine.StatusSucceeded || string(flow.Output) != `"verified"` {
		t.Fatalf("workflow failed after a transient error: %s: %s", flow.Status, flow.Error)
	}
	for _, step := range flow.Steps {
		if len(step.Attempts) != 1 {
			t.Fatalf("replaced the attempt for %s", step.Name)
		}
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.prompts) != 2 || f.starts != 1 || f.deleted != 1 {
		t.Fatal("transient errors duplicated admissions or skipped cleanup")
	}
	faults.mu.Lock()
	defer faults.mu.Unlock()
	for _, method := range []string{"CreateSession", "CreateDevSession", "ExecDevSession", "SendMessage"} {
		calls := faults.requests[method]
		if len(calls) != 2 || !proto.Equal(calls[0], calls[1]) {
			t.Errorf("%s retry changed the request or number of calls", method)
		}
	}
	pages := faults.requests["ListSessionEvents"]
	if len(pages) != 5 || pages[1].(*crew.ListSessionEventsRequest).AfterSequence != 2 || !proto.Equal(pages[1], pages[2]) {
		t.Error("event poll lost its saved cursor")
	}
	attaches := faults.requests["AttachDevSessionExec"]
	if len(attaches) != 5 {
		t.Fatalf("attach made %d calls; want 5", len(attaches))
	}
	for _, attach := range attaches {
		m := attach.(*run.AttachDevSessionExecRequest)
		if m.ExecId != f.execID || m.DevSessionId != "dev" || m.StdoutOffset != 5 || m.StderrOffset != 0 {
			t.Error("attach retry changed the session, exec or offsets")
		}
	}
}

func TestWorkerResumesRateLimitedModuleUpload(t *testing.T) {
	t.Parallel()
	faults := &workerFaults{
		restartAfter: "WriteDevSessionFile",
		reject: func(method string, message proto.Message, call int) error {
			if method == "WriteDevSessionFile" && call == 3 && message.(*run.WriteDevSessionFileRequest).Offset > 0 ||
				method == "ExecDevSession" && call == 2 {
				return connect.NewError(connect.CodeResourceExhausted, errors.New("private transient details"))
			}
			return nil
		},
	}
	// Escaped backslashes from the previous agent result make replay span multiple file chunks.
	f := &fixture{t: t, faults: faults, script: true, worker: true, workerText: strings.Repeat(`\`, 370<<10)}
	flow := drive(t, f, engine.ModeTypeScript, `export default async function workflow(){await agent("Review","do the work");return "checked"}`)
	if flow.Status != engine.StatusSucceeded || len(flow.Steps) != 3 || len(flow.Steps[2].Attempts) != 1 {
		t.Fatalf("workflow failed after a rate-limited upload: %s: %s", flow.Status, flow.Error)
	}
	faults.mu.Lock()
	defer faults.mu.Unlock()
	writes := faults.requests["WriteDevSessionFile"]
	if len(writes) != 4 || !proto.Equal(writes[2], writes[3]) {
		t.Fatalf("module retry rewrote acknowledged bytes or changed the request: %d writes", len(writes))
	}
	first, resumed := writes[1].(*run.WriteDevSessionFileRequest), writes[3].(*run.WriteDevSessionFileRequest)
	if first.Offset != 0 || !resumed.Final || resumed.Offset != int64(len(first.Data)) || first.WriteId != resumed.WriteId {
		t.Error("module upload lost its write ID or offset")
	}
}

func TestWorkerStopsOnPermanentPollErrors(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, method string
		code         connect.Code
		transcript   func(*crew.ListSessionEventsResponse)
	}{
		{name: "permission denied", method: "GetSession", code: connect.CodePermissionDenied},
		{name: "not found", method: "GetSession", code: connect.CodeNotFound},
		{name: "invalid create", method: "CreateDevSession", code: connect.CodeInvalidArgument},
		{name: "oversized page", method: "ListSessionEvents", transcript: func(page *crew.ListSessionEventsResponse) {
			page.Events[1].Event = &crew.TranscriptEvent_AgentMessageChunk{AgentMessageChunk: chunk(strings.Repeat("x", 8<<20))}
		}},
		{name: "transcript gap", method: "ListSessionEvents", transcript: func(page *crew.ListSessionEventsResponse) {
			page.Events[1].Sequence++
		}},
		{name: "failed turn", method: "ListSessionEvents", transcript: func(page *crew.ListSessionEventsResponse) {
			page.Events[1].Event = &crew.TranscriptEvent_TurnEnded{TurnEnded: &crew.TurnEnded{StopReason: crew.StopReason_STOP_REASON_UNSPECIFIED}}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			faults := &workerFaults{reject: func(method string, _ proto.Message, _ int) error {
				if method == tc.method && tc.code != 0 {
					return connect.NewError(tc.code, errors.New("private failure details"))
				}
				return nil
			}}
			flow := drive(t, &fixture{t: t, faults: faults, transcript: tc.transcript}, engine.ModeGoal, "Collect evidence")
			faults.mu.Lock()
			defer faults.mu.Unlock()
			if flow.Status != engine.StatusPaused || flow.Error == "" || strings.Contains(flow.Error, "private failure details") || len(faults.requests[tc.method]) != 1 {
				t.Fatalf("expected one terminal %s failure: %s %s", tc.method, flow.Status, flow.Error)
			}
		})
	}
}

func TestWorkerRetriesAmbiguousDevSessionCreation(t *testing.T) {
	t.Parallel()
	faults := &workerFaults{
		restartAfter: "CreateDevSession",
		reject: func(method string, _ proto.Message, call int) error {
			if method == "CreateDevSession" && call == 1 {
				return connect.NewError(connect.CodeUnavailable, errors.New("lost response"))
			}
			return nil
		},
	}
	flow := drive(t, &fixture{t: t, faults: faults, member: id(t)}, engine.ModeGoal, "Collect evidence")
	faults.mu.Lock()
	defer faults.mu.Unlock()
	calls := faults.requests["CreateDevSession"]
	if flow.Status != engine.StatusSucceeded || len(calls) != 2 || !proto.Equal(calls[0], calls[1]) {
		t.Fatalf("ambiguous creation: %s, %d calls", flow.Status, len(calls))
	}
	if got := calls[0].(*run.CreateDevSessionRequest).ClientRequestId; got == "" || got != flow.Steps[2].Attempts[0].ID {
		t.Fatalf("wrong creation key %q", got)
	}
}
