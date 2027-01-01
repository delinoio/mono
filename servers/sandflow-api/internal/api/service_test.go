// SPDX-License-Identifier: FSL-1.1-ALv2

package api

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/delinoio/mono/go/uuidv7"
	v1 "github.com/delinoio/mono/protos/delino/sandflow/v1"
	rpc "github.com/delinoio/mono/protos/delino/sandflow/v1/sandflowv1connect"
	"github.com/delinoio/mono/servers/internal/dbfixture"
	"github.com/delinoio/mono/servers/internal/logtojwt"
	"github.com/delinoio/mono/servers/internal/productaccess"
	"github.com/delinoio/mono/servers/sandflow-api/internal/db"
	"github.com/delinoio/mono/servers/sandflow-api/internal/engine"
)

type identities struct{}

func (identities) Validate(_ context.Context, raw string) (logtojwt.Token, error) {
	t := logtojwt.Token{Subject: raw, ClientID: "machine", Scopes: []string{"sandflow:use"}}
	if raw == "wrong-scope" {
		t.Scopes = nil
	}
	return t, nil
}

type testBilling struct{ err error }

func (b *testBilling) Allow(context.Context, string) error { return b.err }

type testAccess struct{ member string }

func (a testAccess) Check(_ context.Context, user, org string) (productaccess.Grant, error) {
	if org != actor.OrganizationID {
		return productaccess.Grant{}, productaccess.ErrDenied
	}
	member := a.member
	if user != "owner" {
		member = "0191baab-7179-75ec-a104-9cc1645730ca"
	}
	return productaccess.Grant{OrganizationID: org, MembershipID: member}, nil
}
func (testAccess) Activate(context.Context, string, string) error { return nil }

func client(t *testing.T, s *Service) rpc.WorkflowServiceClient {
	t.Helper()
	if s.Billing == nil {
		s.Billing = &testBilling{}
	}
	if s.Access == nil {
		s.Access = testAccess{member: id(t)}
	}
	server := httptest.NewServer(s.Handler(identities{}))
	t.Cleanup(server.Close)
	return rpc.NewWorkflowServiceClient(server.Client(), server.URL)
}

func request[T any](msg *T) *connect.Request[T] {
	r := connect.NewRequest(msg)
	r.Header().Set("Authorization", "Bearer owner")
	r.Header().Set(productaccess.OrganizationHeader, actor.OrganizationID)
	return r
}

func id(t *testing.T) string {
	t.Helper()
	v, err := uuidv7.NewString()
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func TestRejectsImpersonationAndBadTokens(t *testing.T) {
	t.Parallel()
	c := client(t, &Service{})
	for _, auth := range []string{"", "Basic x", "Bearer wrong-scope", "Bearer machine", "Bearer owner"} {
		r := connect.NewRequest(&v1.ListWorkflowsRequest{})
		r.Header().Set("Authorization", auth)
		if auth == "Bearer owner" {
			r.Header().Set("Delino-Acting-User", "different")
		}
		if _, err := c.ListWorkflows(t.Context(), r); connect.CodeOf(err) != connect.CodeUnauthenticated {
			t.Errorf("unexpected result for %q: %v", auth, err)
		}
	}
}

func validDefinition(t *testing.T) *v1.Workflow {
	return &v1.Workflow{Name: "Maintenance", Source: "Summarize the results", Mode: v1.Mode_MODE_GOAL, Vendor: v1.Vendor_VENDOR_OPENAI_CODEX, OrganizationId: actor.OrganizationID, RunnerProfileId: id(t), EventName: "release", IntervalSeconds: 60}
}

func TestWorkflowValidation(t *testing.T) {
	t.Parallel()
	w := validDefinition(t)
	if err := validateWorkflow(w); err != nil {
		t.Fatal(err)
	}
	for _, mutate := range []func(*v1.Workflow){
		func(w *v1.Workflow) { w.IntervalSeconds = 59 },
		func(w *v1.Workflow) { w.Source = strings.Repeat("x", 128<<10+1) },
		func(w *v1.Workflow) { w.Mode = v1.Mode(200) },
		func(w *v1.Workflow) { w.RunnerProfileId = "unknown" },
		func(w *v1.Workflow) { w.EventName = "changed\x00" },
		func(w *v1.Workflow) { w.Vendor = v1.Vendor_VENDOR_UNSPECIFIED },
	} {
		w := validDefinition(t)
		mutate(w)
		if err := validateWorkflow(w); connect.CodeOf(err) != connect.CodeInvalidArgument {
			t.Fatalf("accepted invalid workflow: %v", err)
		}
	}
}

func database(t *testing.T) *db.DB {
	t.Helper()
	fixture := dbfixture.Fixture{EnvVar: "SANDFLOW_TEST_DATABASE_URL", NamePrefix: "sandflow_test_", Migrate: func(ctx context.Context, url string, _ int64) error {
		d, err := db.Open(ctx, url)
		if err != nil {
			return err
		}
		defer d.Close()
		return d.Migrate(ctx)
	}}
	d, err := db.Open(t.Context(), fixture.NewURL(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(d.Close)
	return d
}

// Set up the durable state that an API operation reads. Worker integration
// tests exercise the actual scheduler, lease checks and memory publication.
func setRunState(t *testing.T, s *Service, runID string, status engine.Status) {
	t.Helper()
	ctx := t.Context()
	err := s.DB.InTx(ctx, func(tx pgx.Tx) error {
		var raw []byte
		if err := tx.QueryRow(ctx, "SELECT state FROM runs WHERE run_id=$1 FOR UPDATE", runID).Scan(&raw); err != nil {
			return err
		}
		var e execution
		if err := json.Unmarshal(raw, &e); err != nil {
			return err
		}
		r := e.Run
		now := time.Now().UTC()
		r.UpdatedAt, r.Status = now, status
		controller := &r.Steps[0]
		controller.Status = engine.StatusSucceeded
		a := &controller.Attempts[0]
		a.EndedAt, a.DeviceID, a.SessionID = &now, "device", "session"
		switch status {
		case engine.StatusWaiting:
			controller.Result = json.RawMessage(`{"steps":[{"kind":"approval","name":"Deploy","payload":{"prompt":"Proceed?"}}]}`)
			r.Steps = append(r.Steps, engine.Step{ID: id(t), Name: "Deploy", Kind: engine.KindApproval, Status: engine.StatusWaiting, ParentID: controller.ID, Ordinal: 1, Payload: json.RawMessage(`{"prompt":"Proceed?"}`), Attempts: []engine.Attempt{{ID: id(t), StartedAt: now}}})
		case engine.StatusSucceeded:
			controller.Result = json.RawMessage(`{"done":true,"output":"ready"}`)
			r.Output = json.RawMessage(`"ready"`)
		default:
			t.Fatalf("unexpected fixture status %s", status)
		}
		a.Output = controller.Result
		return save(ctx, tx, e)
	})
	if err != nil {
		t.Fatal(err)
	}
}

func create(t *testing.T, c rpc.WorkflowServiceClient) *v1.Workflow {
	t.Helper()
	response, err := c.SaveWorkflow(t.Context(), request(&v1.SaveWorkflowRequest{Workflow: validDefinition(t)}))
	if err != nil {
		t.Fatal(err)
	}
	return response.Msg.Workflow
}

func TestWorkflowScheduleSkipFields(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	s := &Service{DB: database(t)}
	c := client(t, s)
	save := func(w *v1.Workflow) *v1.Workflow {
		t.Helper()
		response, err := c.SaveWorkflow(ctx, request(&v1.SaveWorkflowRequest{Workflow: w}))
		if err != nil {
			t.Fatal(err)
		}
		return response.Msg.Workflow
	}
	verify := func(w *v1.Workflow, skippedAt *timestamppb.Timestamp, count uint64) {
		t.Helper()
		if !proto.Equal(w.LastSkippedAt, skippedAt) || w.SkippedCount != count {
			t.Fatalf("skip fields = (%v, %d), want (%v, %d)", w.LastSkippedAt, w.SkippedCount, skippedAt, count)
		}
	}
	w := validDefinition(t)
	w.LastSkippedAt, w.SkippedCount = timestamppb.Now(), 99
	w = save(w)
	verify(w, nil, 0)

	skippedAt := time.Now().UTC().Truncate(time.Microsecond)
	if _, err := s.DB.Pool.Exec(ctx, "UPDATE workflows SET last_skipped_at=$2,skipped_count=3 WHERE workflow_id=$1", w.WorkflowId, skippedAt); err != nil {
		t.Fatal(err)
	}
	w.LastSkippedAt, w.SkippedCount = timestamppb.New(skippedAt.Add(-time.Hour)), 99
	w = save(w)
	verify(w, timestamppb.New(skippedAt), 3)
	list, err := c.ListWorkflows(ctx, request(&v1.ListWorkflowsRequest{}))
	if err != nil {
		t.Fatal(err)
	}
	if len(list.Msg.Workflows) != 1 {
		t.Fatalf("listed %d workflows, want 1", len(list.Msg.Workflows))
	}
	verify(list.Msg.Workflows[0], timestamppb.New(skippedAt), 3)
	var raw []byte
	if err := s.DB.Pool.QueryRow(ctx, "SELECT definition FROM workflows WHERE workflow_id=$1", w.WorkflowId).Scan(&raw); err != nil {
		t.Fatal(err)
	}
	var persisted v1.Workflow
	if err := proto.Unmarshal(raw, &persisted); err != nil {
		t.Fatal(err)
	}
	verify(&persisted, nil, 0)
}

func TestManualAndEventStartsWithAnUnfinishedRun(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	s := &Service{DB: database(t)}
	c := client(t, s)
	w := create(t, c)
	manual := &v1.StartRunRequest{WorkflowId: w.WorkflowId, RequestId: id(t)}
	event := &v1.StartRunRequest{WorkflowId: w.WorkflowId, RequestId: id(t), EventName: w.EventName}
	start := func(delivery *v1.StartRunRequest) string {
		t.Helper()
		response, err := c.StartRun(ctx, request(delivery))
		if err != nil {
			t.Fatal(err)
		}
		return response.Msg.Run.RunId
	}
	first, second, third := start(manual), start(event), start(&v1.StartRunRequest{WorkflowId: w.WorkflowId, RequestId: id(t)})
	if first == second || second == third || first == third || start(event) != second {
		t.Fatal("manual and event deliveries did not create distinct runs or the retry created a new run")
	}
	cancelled, err := c.Intervene(ctx, request(&v1.InterveneRequest{RunId: first, Action: v1.Action_ACTION_CANCEL}))
	if err != nil {
		t.Fatal(err)
	}
	var finishedAt *time.Time
	if err := s.DB.Pool.QueryRow(ctx, "SELECT finished_at FROM runs WHERE run_id=$1", first).Scan(&finishedAt); err != nil {
		t.Fatal(err)
	}
	if finishedAt == nil || !finishedAt.Equal(cancelled.Msg.Run.UpdatedAt.AsTime().Truncate(time.Microsecond)) {
		t.Fatalf("cancelled run finish time = %v, want %v", finishedAt, cancelled.Msg.Run.UpdatedAt)
	}
}

func TestDurableDispatchAndOwnerIsolation(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	s := &Service{DB: database(t)}
	c := client(t, s)
	w := create(t, c)
	originalProfile := w.RunnerProfileId
	originalOrg := w.OrganizationId
	edit := &v1.SaveMemoryRequest{WorkflowId: w.WorkflowId, Markdown: "important fact"}
	if _, err := c.SaveMemory(ctx, request(edit)); err != nil {
		t.Fatal(err)
	}
	delivery := &v1.StartRunRequest{WorkflowId: w.WorkflowId, RequestId: id(t), InputJson: `{"a":1}`, EventName: "unexpected"}
	if _, err := c.StartRun(ctx, request(delivery)); connect.CodeOf(err) != connect.CodeFailedPrecondition {
		t.Fatalf("event mismatch: %v", err)
	}
	delivery.EventName = w.EventName
	result, err := c.StartRun(ctx, request(delivery))
	if err != nil {
		t.Fatal(err)
	}
	runID := result.Msg.Run.RunId
	w.RunnerProfileId = id(t)
	w.OrganizationId = id(t)
	if _, err := c.SaveWorkflow(ctx, request(&v1.SaveWorkflowRequest{Workflow: w})); connect.CodeOf(err) != connect.CodePermissionDenied {
		t.Fatalf("changed execution organization: %v", err)
	}
	w.OrganizationId = originalOrg
	w.EventName = ""
	if _, err := c.SaveWorkflow(ctx, request(&v1.SaveWorkflowRequest{Workflow: w})); err != nil {
		t.Fatal(err)
	}
	if _, err := c.SaveWorkflow(ctx, request(&v1.SaveWorkflowRequest{Workflow: w})); connect.CodeOf(err) != connect.CodeAborted {
		t.Fatalf("accepted stale revision: %v", err)
	}
	repeat, err := c.StartRun(ctx, request(delivery))
	if err != nil || repeat.Msg.Run.RunId != runID {
		t.Fatalf("redelivery: %v", err)
	}
	delivery.InputJson = "null"
	if _, err := c.StartRun(ctx, request(delivery)); connect.CodeOf(err) != connect.CodeAlreadyExists {
		t.Fatalf("conflicting redelivery: %v", err)
	}
	other := request(&v1.GetRunRequest{RunId: runID})
	other.Header().Set("Authorization", "Bearer other")
	if _, err := c.GetRun(ctx, other); connect.CodeOf(err) != connect.CodeNotFound {
		t.Fatalf("read another owner's run: %v", err)
	}
	var state []byte
	if err := s.DB.Pool.QueryRow(ctx, "UPDATE runs SET lease_id=$1, lease_until=now()+interval '1 minute' WHERE run_id=$2 RETURNING state", id(t), runID).Scan(&state); err != nil {
		t.Fatal(err)
	}
	var pinned execution
	if err := json.Unmarshal(state, &pinned); err != nil || pinned.Run.Memory != "important fact" || pinned.RunnerProfileID != originalProfile || pinned.OrganizationID != originalOrg {
		t.Fatalf("execution settings changed: %v", err)
	}
	if _, err := c.Intervene(ctx, request(&v1.InterveneRequest{RunId: runID, Action: v1.Action_ACTION_CANCEL})); connect.CodeOf(err) != connect.CodeAborted {
		t.Fatalf("cancelled leased run: %v", err)
	}
	if _, err := s.DB.Pool.Exec(ctx, "UPDATE runs SET lease_until=now()-interval '1 minute'"); err != nil {
		t.Fatal(err)
	}
	edit.Markdown = "new information"
	if _, err := c.SaveMemory(ctx, request(edit)); connect.CodeOf(err) != connect.CodeAborted {
		t.Fatalf("accepted stale memory edit: %v", err)
	}
	edit.Revision = 1
	if _, err := c.SaveMemory(ctx, request(edit)); err != nil {
		t.Fatal(err)
	}
	setRunState(t, s, runID, engine.StatusSucceeded)
	res, err := c.GetRun(ctx, request(&v1.GetRunRequest{RunId: runID}))
	if err != nil {
		t.Fatal(err)
	}
	run := res.Msg.Run
	if run.OrganizationId != originalOrg || run.Status != v1.Status_STATUS_SUCCEEDED || run.OutputJson != `"ready"` || run.Steps[0].Attempts[0].AttemptId != result.Msg.Run.Steps[0].Attempts[0].AttemptId || run.Steps[0].Attempts[0].DeviceId != "device" {
		t.Fatalf("bad recovery: %v", run)
	}
	memories := func(query string) []*v1.Memory {
		t.Helper()
		res, err := c.ListMemory(ctx, request(&v1.ListMemoryRequest{WorkflowId: w.WorkflowId, Query: query}))
		if err != nil {
			t.Fatal(err)
		}
		return res.Msg.Memories
	}
	if m := memories(""); len(m) != 2 || m[0].Markdown != edit.Markdown {
		t.Fatalf("memory overwrite: %v", m)
	}
	if m := memories("important"); len(m) != 1 || m[0].Revision != 1 {
		t.Fatalf("search: %v", m)
	}
	edit.Revision = 2
	edit.Markdown = ""
	if _, err := c.SaveMemory(ctx, request(edit)); err != nil {
		t.Fatal(err)
	}
	if m := memories(""); len(m) != 1 || m[0].Markdown != "" || m[0].Revision != 3 {
		t.Fatalf("did not erase history: %v", m)
	}
}

func TestApprovalIntervention(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	s := &Service{DB: database(t)}
	c := client(t, s)
	w := create(t, c)
	started, err := c.StartRun(ctx, request(&v1.StartRunRequest{WorkflowId: w.WorkflowId, RequestId: id(t)}))
	if err != nil {
		t.Fatal(err)
	}
	setRunState(t, s, started.Msg.Run.RunId, engine.StatusWaiting)
	var due bool
	if err := s.DB.Pool.QueryRow(ctx, "SELECT due_at IS NOT NULL FROM runs").Scan(&due); err != nil || due {
		t.Fatalf("approval was runnable: %v", err)
	}
	list, err := c.ListRuns(ctx, request(&v1.ListRunsRequest{WorkflowId: w.WorkflowId}))
	if err != nil || len(list.Msg.Runs) != 1 {
		t.Fatalf("list: %v", err)
	}
	run, err := c.GetRun(ctx, request(&v1.GetRunRequest{RunId: list.Msg.Runs[0].RunId}))
	if err != nil || len(run.Msg.Run.Steps) != 2 {
		t.Fatalf("history: %v %v", run, err)
	}
	answer := &v1.InterveneRequest{RunId: run.Msg.Run.RunId, StepId: run.Msg.Run.Steps[1].StepId, Action: v1.Action_ACTION_APPROVE}
	if _, err := c.Intervene(ctx, request(answer)); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Intervene(ctx, request(answer)); connect.CodeOf(err) != connect.CodeFailedPrecondition {
		t.Fatalf("second approval accepted: %v", err)
	}
}

func TestPagination(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	c := client(t, &Service{DB: database(t)})
	first := create(t, c)
	var oldest string
	for i := 0; i <= pageSize; i++ {
		if i > 0 {
			create(t, c)
		}
		_, err := c.SaveMemory(ctx, request(&v1.SaveMemoryRequest{WorkflowId: first.WorkflowId, Revision: uint32(i), Markdown: "Searchable"}))
		if err != nil {
			t.Fatal(err)
		}
		run, err := c.StartRun(ctx, request(&v1.StartRunRequest{WorkflowId: first.WorkflowId, RequestId: id(t)}))
		if err != nil {
			t.Fatal(err)
		}
		if i == 0 {
			oldest = run.Msg.Run.RunId
		}
	}
	ws, err := c.ListWorkflows(ctx, request(&v1.ListWorkflowsRequest{}))
	if err != nil || len(ws.Msg.Workflows) != pageSize || ws.Msg.NextPageToken == "" {
		t.Fatalf("workflow page: %v", err)
	}
	ws, err = c.ListWorkflows(ctx, request(&v1.ListWorkflowsRequest{PageToken: ws.Msg.NextPageToken}))
	if err != nil || len(ws.Msg.Workflows) != 1 || ws.Msg.Workflows[0].WorkflowId != first.WorkflowId || ws.Msg.NextPageToken != "" {
		t.Fatalf("last workflow page: %v", err)
	}
	rs, err := c.ListRuns(ctx, request(&v1.ListRunsRequest{WorkflowId: first.WorkflowId}))
	if err != nil || len(rs.Msg.Runs) != pageSize || rs.Msg.NextPageToken == "" {
		t.Fatalf("run page: %v", err)
	}
	rs, err = c.ListRuns(ctx, request(&v1.ListRunsRequest{WorkflowId: first.WorkflowId, PageToken: rs.Msg.NextPageToken}))
	if err != nil || len(rs.Msg.Runs) != 1 || rs.Msg.Runs[0].RunId != oldest || rs.Msg.NextPageToken != "" {
		t.Fatalf("last run page: %v", err)
	}
	ms, err := c.ListMemory(ctx, request(&v1.ListMemoryRequest{WorkflowId: first.WorkflowId, Query: "Searchable"}))
	if err != nil || len(ms.Msg.Memories) != pageSize || ms.Msg.NextPageToken == "" {
		t.Fatalf("memory page: %v", err)
	}
	ms, err = c.ListMemory(ctx, request(&v1.ListMemoryRequest{WorkflowId: first.WorkflowId, Query: "Searchable", PageToken: ms.Msg.NextPageToken}))
	if err != nil || len(ms.Msg.Memories) != 1 || ms.Msg.Memories[0].Revision != 1 || ms.Msg.NextPageToken != "" {
		t.Fatalf("last memory page: %v", err)
	}
}
