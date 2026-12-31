// SPDX-License-Identifier: FSL-1.1-ALv2

package control

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/delinoio/mono/go/uuidv7"
	v1 "github.com/delinoio/mono/protos/delino/lino/v1"
	"github.com/delinoio/mono/protos/delino/lino/v1/linov1connect"
	"github.com/delinoio/mono/protos/delino/sandcrew/v1/sandcrewv1connect"
	"github.com/delinoio/mono/servers/internal/dbfixture"
	"github.com/delinoio/mono/servers/internal/logtojwt"
	"github.com/delinoio/mono/servers/lino-api/internal/assistant"
	"github.com/delinoio/mono/servers/lino-api/internal/db"
	"github.com/delinoio/mono/servers/lino-api/internal/memory"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"google.golang.org/protobuf/proto"
)

type fakeIssuer struct{}

func (fakeIssuer) Validate(_ context.Context, raw string) (logtojwt.Token, error) {
	t := logtojwt.Token{Subject: raw, ClientID: "desktop", Scopes: []string{"lino:use"}}
	switch raw {
	case "invalid":
		return t, errors.New("private error")
	case "capture", "mixed":
		t.ClientID = "share-client"
		t.Subject = "alice"
		t.Scopes = []string{"lino:share"}
		if raw == "mixed" {
			t.Scopes = append(t.Scopes, "lino:use")
		}
	case "unregistered":
		t.Scopes = []string{"lino:share"}
	case "unscoped-mobile":
		t.ClientID = "share-client"
	case "machine":
		t.ClientID = raw
	case "wrong-scope":
		t.Scopes = []string{"other:use"}
	}
	return t, nil
}

func auth[T any](name string, req *T) *connect.Request[T] {
	r := connect.NewRequest(req)
	r.Header().Set("Authorization", "Bearer "+name)
	return r
}

func client(t *testing.T, pool *pgxpool.Pool) linov1connect.LinoServiceClient {
	t.Helper()
	srv := httptest.NewServer(Handler(pool, fakeIssuer{}, "share-client"))
	t.Cleanup(srv.Close)
	return linov1connect.NewLinoServiceClient(srv.Client(), srv.URL, connect.WithProtoJSON())
}

func id(t *testing.T) string {
	t.Helper()
	key, err := uuidv7.NewString()
	if err != nil {
		t.Fatal(err)
	}
	return key
}

func TestAuthorization(t *testing.T) {
	t.Parallel()
	c := client(t, nil)
	for name, code := range map[string]connect.Code{
		"invalid": connect.CodeUnauthenticated, "machine": connect.CodePermissionDenied, "wrong-scope": connect.CodePermissionDenied,
		"unregistered": connect.CodePermissionDenied, "missing": connect.CodeUnauthenticated, "impersonate": connect.CodePermissionDenied, "duplicate": connect.CodeUnauthenticated,
		"unscoped-mobile": connect.CodePermissionDenied,
	} {
		t.Run(name, func(t *testing.T) {
			r := auth(name, &v1.GetHomeRequest{})
			switch name {
			case "missing":
				r.Header().Del("Authorization")
			case "impersonate":
				r.Header().Set("Delino-Acting-User", "someone")
			case "duplicate":
				r.Header().Add("Authorization", "Bearer bob")
			}
			_, err := c.GetHome(t.Context(), r)
			if connect.CodeOf(err) != code || strings.Contains(err.Error(), "private error") {
				t.Fatalf("unexpected error %v", err)
			}
		})
	}
}

func database(t *testing.T) *pgxpool.Pool {
	t.Helper()
	fixture := dbfixture.Fixture{EnvVar: "LINO_TEST_DATABASE_URL", NamePrefix: "lino_control_"}
	pool, err := pgxpool.New(t.Context(), fixture.NewEmptyURL(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	for range 2 {
		if err := db.Migrate(t.Context(), pool); err != nil {
			t.Fatal(err)
		}
	}
	return pool
}

func TestPersonalAssistant(t *testing.T) {
	t.Parallel()
	pool := database(t)
	c := client(t, pool)
	ctx := t.Context()
	memory, err := c.SaveMemory(ctx, auth("alice", &v1.SaveMemoryRequest{RequestId: id(t), Name: "ticket.txt", Content: []byte("Osaka"), ExtractedText: "Kansai"}))
	if err != nil {
		t.Fatal(err)
	}
	mid := memory.Msg.Memory.MemoryId
	if _, err = c.GetMemory(ctx, auth("bob", &v1.GetMemoryRequest{MemoryId: mid})); connect.CodeOf(err) != connect.CodeNotFound {
		t.Fatalf("cross-owner read: %v", err)
	}
	if _, err = c.SendMessage(ctx, auth("bob", &v1.SendMessageRequest{RequestId: id(t), MemoryIds: []string{mid}, Text: "hello"})); connect.CodeOf(err) != connect.CodeNotFound {
		t.Fatalf("cross-owner source: %v", err)
	}
	result, err := c.GetMemory(ctx, auth("alice", &v1.GetMemoryRequest{MemoryId: mid}))
	if err != nil || string(result.Msg.Content) != "Osaka" || result.Msg.Memory.ExtractedText != "Kansai" {
		t.Fatalf("read: %v %v", result, err)
	}
	msg := &v1.SendMessageRequest{RequestId: id(t), MemoryIds: []string{mid}, Text: "Watch prices"}
	first, err := c.SendMessage(ctx, auth("alice", msg))
	if err != nil {
		t.Fatal(err)
	}
	again, err := c.SendMessage(ctx, auth("alice", msg))
	if err != nil || !proto.Equal(first.Msg, again.Msg) {
		t.Fatalf("replay changed receipt: %v %v %v", first, again, err)
	}
	msg.Text = "Another request"
	if _, err = c.SendMessage(ctx, auth("alice", msg)); connect.CodeOf(err) != connect.CodeAlreadyExists {
		t.Fatalf("conflict: %v", err)
	}
	if _, err = c.ConfigureExecution(ctx, auth("alice", &v1.ConfigureExecutionRequest{OrganizationId: id(t), RunnerProfileId: id(t), Vendor: v1.Vendor_VENDOR_CLAUDE})); err != nil {
		t.Fatal(err)
	}
	if _, err = c.UpdateSettings(ctx, auth("alice", &v1.UpdateSettingsRequest{Settings: &v1.Settings{MaxConcurrent: 3, DailyModelTurns: 5, QuietStart: 21, QuietEnd: 7, TimeZone: "Asia/Seoul"}})); err != nil {
		t.Fatal(err)
	}
	// Reconnect through a fresh handler using the existing database.
	c = client(t, pool)
	home, err := c.GetHome(ctx, auth("alice", &v1.GetHomeRequest{}))
	if err != nil {
		t.Fatal(err)
	}
	a := home.Msg
	if a.UserId != "alice" || a.Settings.MaxConcurrent != 3 || a.Execution.GetVendor() != v1.Vendor_VENDOR_CLAUDE || len(a.Messages) != 1 || a.PendingCount != 1 || a.Messages[0].Text != "Watch prices" {
		t.Fatalf("restored state %v", a)
	}
	other, err := c.GetHome(ctx, auth("bob", &v1.GetHomeRequest{}))
	if err != nil || other.Msg.UserId != "bob" || len(other.Msg.Messages) != 0 || other.Msg.Execution != nil {
		t.Fatalf("other state %v %v", other, err)
	}
	if _, err = c.UpdateMemory(ctx, auth("alice", &v1.UpdateMemoryRequest{MemoryId: mid, Title: "Japan", Text: "Spring"})); err != nil {
		t.Fatal(err)
	}
	if _, err = c.DeleteMemory(ctx, auth("alice", &v1.DeleteMemoryRequest{MemoryId: mid})); err != nil {
		t.Fatal(err)
	}
	// A late retry must not resurrect a turn after its source was deleted.
	msg.Text = "Watch prices"
	if _, err = c.SendMessage(ctx, auth("alice", msg)); err != nil {
		t.Fatal(err)
	}
	home, err = c.GetHome(ctx, auth("alice", &v1.GetHomeRequest{}))
	if err != nil || home.Msg.PendingCount != 0 {
		t.Fatalf("deleted evidence remains queued: %v %v", home, err)
	}
}

func TestLeaseRecoveryAndConcurrentEdits(t *testing.T) {
	t.Parallel()
	s := store{database(t)}
	ctx := t.Context()
	reqID := id(t)
	var group sync.WaitGroup
	for range 8 {
		group.Go(func() {
			if _, err := s.send(ctx, "alice", reqID, "hello", nil); err != nil {
				t.Error(err)
			}
		})
	}
	group.Wait()
	first, err := s.claim(ctx)
	if err != nil || first.owner != "alice" {
		t.Fatalf("claim %v %v", first, err)
	}
	if _, err = s.claim(ctx); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("duplicate claim: %v", err)
	}
	if _, err = s.send(ctx, "alice", id(t), "second", nil); err != nil {
		t.Fatal(err)
	}
	if _, err = s.pool.Exec(ctx, "UPDATE assistants SET lease_until=now()-interval '1 minute' WHERE owner_id='alice'"); err != nil {
		t.Fatal(err)
	}
	second, err := s.claim(ctx)
	if err != nil || second.lease == first.lease {
		t.Fatalf("recovery %v %v", second, err)
	}
	old := context.WithValue(ctx, leaseKey{}, first.lease)
	if err = s.update(old, "alice", func(*assistant.State) error { t.Fatal("expired lease admitted"); return nil }); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatal(err)
	}
	if err = s.release(ctx, first, false); err != nil {
		t.Fatal(err)
	}
	if _, err = s.claim(ctx); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("expired lease released successor: %v", err)
	}
	current := context.WithValue(ctx, leaseKey{}, second.lease)
	worker := assistant.Worker{Update: s.workerUpdate}
	if err = worker.Tick(current, "alice"); err != nil {
		t.Fatal(err)
	}
	if err = s.release(ctx, second, false); err != nil {
		t.Fatal(err)
	}
	state, err := s.read(ctx, "alice")
	if err != nil || len(state.Turns) != 2 || len(state.Messages) < 2 || state.Messages[1].Text != "second" || state.Turns[0].LastProblem == "" || !state.NextWake().After(time.Now()) {
		t.Fatalf("pending work lost: %v %v", state, err)
	}
}

func TestSendMessageFullQueue(t *testing.T) {
	t.Parallel()
	s := store{database(t)}
	c := client(t, s.pool)
	ctx := t.Context()
	const owner = "alice"
	firstRequest := &v1.SendMessageRequest{RequestId: id(t), Text: "first message"}
	first, err := c.SendMessage(ctx, auth(owner, firstRequest))
	if err != nil {
		t.Fatal(err)
	}
	if err = s.update(ctx, owner, func(state *assistant.State) error {
		for range 63 {
			if _, err := state.SendMessage(id(t), "waiting message", nil); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	before, err := c.GetHome(ctx, auth(owner, &v1.GetHomeRequest{}))
	if err != nil {
		t.Fatal(err)
	}
	if before.Msg.PendingCount != 64 || len(before.Msg.Messages) != 64 {
		t.Fatalf("expected 64 waiting messages, got %d turns and %d messages", before.Msg.PendingCount, len(before.Msg.Messages))
	}

	overflow := &v1.SendMessageRequest{RequestId: id(t), Text: "overflow message"}
	_, err = c.SendMessage(ctx, auth(owner, overflow))
	var rpcErr *connect.Error
	if !errors.As(err, &rpcErr) || rpcErr.Code() != connect.CodeResourceExhausted || len(rpcErr.Details()) != 0 {
		t.Errorf("expected resource_exhausted without rate-limit details, got %v", err)
	}
	again, err := c.SendMessage(ctx, auth(owner, firstRequest))
	if err != nil || !proto.Equal(first.Msg, again.Msg) {
		t.Errorf("replay changed receipt: %v %v %v", first, again, err)
	}
	conflict := &v1.SendMessageRequest{RequestId: firstRequest.RequestId, Text: "different message"}
	if _, err = c.SendMessage(ctx, auth(owner, conflict)); connect.CodeOf(err) != connect.CodeAlreadyExists {
		t.Errorf("expected already_exists for different content, got %v", err)
	}
	after, err := c.GetHome(ctx, auth(owner, &v1.GetHomeRequest{}))
	if err != nil {
		t.Fatal(err)
	}
	if !proto.Equal(before.Msg, after.Msg) {
		t.Error("send attempts changed the full queue or its messages")
	}
	var received bool
	err = s.pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM message_receipts WHERE owner_id=$1 AND request_id=$2)`,
		owner, overflow.RequestId).Scan(&received)
	if err != nil || received {
		t.Errorf("overflow request receipt exists: %t, query error: %v", received, err)
	}
}

func TestUpdateTaskDisallowedAction(t *testing.T) {
	t.Parallel()
	s := store{database(t)}
	c := client(t, s.pool)
	ctx := t.Context()
	activeID, completedID := id(t), id(t)
	if err := s.update(ctx, "alice", func(state *assistant.State) error {
		state.Tasks = []assistant.Task{{ID: activeID, Status: "active"}, {ID: completedID, Status: "completed"}}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	for _, tt := range []struct {
		name   string
		taskID string
		action v1.TaskAction
	}{
		{"resume active task", activeID, v1.TaskAction_TASK_ACTION_RESUME},
		{"pause completed task", completedID, v1.TaskAction_TASK_ACTION_PAUSE},
	} {
		t.Run(tt.name, func(t *testing.T) {
			req := &v1.UpdateTaskRequest{TaskId: tt.taskID, Action: tt.action}
			if _, err := c.UpdateTask(t.Context(), auth("alice", req)); connect.CodeOf(err) != connect.CodeFailedPrecondition {
				t.Fatalf("expected failed_precondition, got %v", err)
			}
		})
	}
}

func TestTaskAndBriefing(t *testing.T) {
	t.Parallel()
	s := store{database(t)}
	c := client(t, s.pool)
	ctx := t.Context()
	tid, bid := id(t), id(t)
	err := s.update(ctx, "alice", func(state *assistant.State) error {
		state.Tasks = []assistant.Task{{ID: tid, Status: "active", Condition: "Check for a lower fare", CreatedAt: time.Now()}}
		state.Briefings = []assistant.Briefing{{ID: bid, TaskID: tid, Text: "A fare is available", Urgent: true}}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = c.MarkRead(ctx, auth("bob", &v1.MarkReadRequest{BriefingId: bid})); connect.CodeOf(err) != connect.CodeNotFound {
		t.Fatalf("cross-owner read: %v", err)
	}
	if _, err = c.MarkRead(ctx, auth("alice", &v1.MarkReadRequest{BriefingId: bid})); err != nil {
		t.Fatal(err)
	}
	for _, action := range []v1.TaskAction{v1.TaskAction_TASK_ACTION_PAUSE, v1.TaskAction_TASK_ACTION_EDIT, v1.TaskAction_TASK_ACTION_RESUME, v1.TaskAction_TASK_ACTION_STOP} {
		_, err = c.UpdateTask(ctx, auth("alice", &v1.UpdateTaskRequest{TaskId: tid, Action: action, Condition: "No early flights"}))
		if err != nil {
			t.Fatal(err)
		}
	}
	home, err := c.GetHome(ctx, auth("alice", &v1.GetHomeRequest{}))
	if err != nil {
		t.Fatal(err)
	}
	task := home.Msg.Tasks[0]
	if !home.Msg.Briefings[0].Read || task.Status != v1.TaskStatus_TASK_STATUS_STOPPED || task.Condition != "No early flights" || len(task.History) != 4 || task.NextCheck != nil {
		t.Fatal(home.Msg)
	}
}

// The desktop can disconnect after a send. A background scheduler still
// acquires the owner and forwards the work with delegated credentials.
func TestBackgroundDispatch(t *testing.T) {
	t.Parallel()
	pool := database(t)
	c := client(t, pool)
	ctx := t.Context()
	execution := &v1.ConfigureExecutionRequest{OrganizationId: id(t), RunnerProfileId: id(t), Vendor: v1.Vendor_VENDOR_CODEX}
	if _, err := c.ConfigureExecution(ctx, auth("alice", execution)); err != nil {
		t.Fatal(err)
	}
	if _, err := c.SendMessage(ctx, auth("alice", &v1.SendMessageRequest{RequestId: id(t), Text: "What is next?"})); err != nil {
		t.Fatal(err)
	}
	called := make(chan struct{}, 1)
	crew := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != sandcrewv1connect.SessionServiceCreateSessionProcedure || r.Header.Get("Authorization") != "Bearer service" || r.Header.Get("Delino-Acting-User") != "alice" {
			t.Error("wrong delegated request")
		}
		w.WriteHeader(http.StatusServiceUnavailable)
		select {
		case called <- struct{}{}:
		default:
		}
	}))
	defer crew.Close()
	run, stop := context.WithCancel(ctx)
	exited := make(chan struct{})
	go func() {
		defer close(exited)
		Run(run, pool, crew.URL, func(context.Context) (string, error) { return "service", nil })
	}()
	defer func() { stop(); <-exited }()
	select {
	case <-called:
	case <-time.After(10 * time.Second):
		t.Fatal("the scheduler never dispatched the owner's request")
	}
}

func TestShareScope(t *testing.T) {
	t.Parallel()
	c := client(t, database(t))
	ctx := t.Context()
	if _, err := c.SendMessage(ctx, auth("alice", &v1.SendMessageRequest{RequestId: id(t), Text: "Private conversation"})); err != nil {
		t.Fatal(err)
	}
	req := &v1.SaveMemoryRequest{RequestId: id(t), Text: "A shared note"}
	for _, token := range []string{"capture", "mixed"} {
		home, err := c.GetHome(ctx, auth(token, &v1.GetHomeRequest{}))
		if err != nil || !proto.Equal(home.Msg, &v1.GetHomeResponse{UserId: "alice"}) {
			t.Fatalf("expected only the signed-in subject, got %v %v", home, err)
		}
		saved, err := c.SaveMemory(ctx, auth(token, req))
		if err != nil {
			t.Fatal(err)
		}
		mid := saved.Msg.GetMemory().GetMemoryId()
		if !uuidv7.Valid(mid) || !proto.Equal(saved.Msg.Memory, &v1.Memory{MemoryId: mid}) {
			t.Fatal("share save disclosed private fields")
		}
		if _, err = c.UpdateMemory(ctx, auth("alice", &v1.UpdateMemoryRequest{MemoryId: mid, Title: "Private follow-up"})); err != nil {
			t.Fatal(err)
		}
		if _, err = c.GetMemory(ctx, auth(token, &v1.GetMemoryRequest{MemoryId: mid})); connect.CodeOf(err) != connect.CodePermissionDenied {
			t.Fatalf("capture read: %v", err)
		}
		if _, err = c.SendMessage(ctx, auth(token, &v1.SendMessageRequest{RequestId: id(t), Text: "Send"})); connect.CodeOf(err) != connect.CodePermissionDenied {
			t.Fatalf("capture task: %v", err)
		}
	}
}

func TestWorkerDocumentRollsBackWithOwnerState(t *testing.T) {
	t.Parallel()
	s := store{database(t)}
	ctx := t.Context()
	rollback := errors.New("state update failed")
	err := s.workerUpdate(ctx, "alice", func(_ *assistant.State, docs assistant.Documents) error {
		if _, err := docs.SaveGenerated(ctx, "alice", memory.Input{RequestID: id(t), Title: "Trip", Text: "Instructions"}); err != nil {
			return err
		}
		return rollback
	})
	if !errors.Is(err, rollback) {
		t.Fatal(err)
	}
	var count int
	if err := s.pool.QueryRow(ctx, "SELECT count(*) FROM lino_memories WHERE owner_id='alice'").Scan(&count); err != nil || count != 0 {
		t.Fatalf("found %d documents after rollback: %v", count, err)
	}
}
