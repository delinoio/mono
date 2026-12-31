// SPDX-License-Identifier: FSL-1.1-ALv2

package assistant

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect"

	"github.com/delinoio/mono/go/uuidv7"
	crew "github.com/delinoio/mono/protos/delino/sandcrew/v1"
	rpc "github.com/delinoio/mono/protos/delino/sandcrew/v1/sandcrewv1connect"
	"github.com/delinoio/mono/servers/lino-api/internal/memory"
)

const testOwner = "owner"

func newID(t *testing.T) string {
	t.Helper()
	id, err := uuidv7.NewString()
	if err != nil {
		t.Fatal(err)
	}
	return id
}

type fakeMemory struct {
	evidence  []memory.Evidence
	documents map[string]memory.Input
}

func (m *fakeMemory) Context(_ context.Context, owner, query string, limit int) ([]memory.Evidence, error) {
	if owner != testOwner {
		return nil, memory.ErrNotFound
	}
	return slices.Clone(m.evidence[:min(limit, len(m.evidence))]), nil
}
func (m *fakeMemory) ContextByIDs(ctx context.Context, owner string, ids []string) ([]memory.Evidence, error) {
	return m.Context(ctx, owner, "", len(ids))
}
func (m *fakeMemory) Exists(_ context.Context, owner string, ids []string) (bool, error) {
	if owner != testOwner {
		return false, memory.ErrNotFound
	}
	for _, id := range ids {
		if !slices.ContainsFunc(m.evidence, func(item memory.Evidence) bool { return item.ID == id }) {
			return false, nil
		}
	}
	return true, nil
}

func (m *fakeMemory) SaveGenerated(_ context.Context, owner string, in memory.Input) (memory.Evidence, error) {
	if owner != testOwner {
		return memory.Evidence{}, memory.ErrNotFound
	}
	m.documents[in.RequestID] = in
	return memory.Evidence{ID: in.RequestID}, nil
}

type sandcrewStub struct {
	rpc.UnimplementedSessionServiceHandler
	mu                sync.Mutex
	t                 *testing.T
	sessions          map[string]*crew.Session
	prompts           map[string]string
	replies           map[string]string
	starts, removals  int
	nextState         crew.SessionState
	loseResponse      bool
	requestPermission bool
	respond           func(*crew.CreateSessionRequest) string
}

func (f *sandcrewStub) CreateSession(_ context.Context, req *connect.Request[crew.CreateSessionRequest]) (*connect.Response[crew.CreateSessionResponse], error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	r := req.Msg
	if r.PermissionMode != readOnly || len(r.SessionSecretIds) != 0 || r.Vendor != crew.AgentVendor_AGENT_VENDOR_OPENAI_CODEX || r.ModeId != "" || !uuidv7.Valid(r.ClientRequestId) {
		f.t.Error("unsafe session")
	}
	id := r.ClientRequestId
	if existing := f.sessions[id]; existing != nil {
		if f.prompts[id] != r.FirstMessage {
			f.t.Error("changed prompt on recovery")
		}
		return connect.NewResponse(&crew.CreateSessionResponse{Session: existing}), nil
	}
	f.starts++
	f.sessions[id] = &crew.Session{OrganizationId: r.OrganizationId, RunnerProfileId: r.RunnerProfileId, Vendor: r.Vendor, SessionId: id, OwnerUserId: testOwner, PermissionMode: readOnly, State: f.nextState}
	f.prompts[id] = r.FirstMessage
	if f.respond != nil {
		f.replies[id] = f.respond(r)
	}
	if f.loseResponse {
		f.loseResponse = false
		return nil, connect.NewError(connect.CodeUnavailable, errors.New("lost response"))
	}
	return connect.NewResponse(&crew.CreateSessionResponse{Session: f.sessions[id]}), nil
}

func (f *sandcrewStub) GetSession(_ context.Context, req *connect.Request[crew.GetSessionRequest]) (*connect.Response[crew.GetSessionResponse], error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return connect.NewResponse(&crew.GetSessionResponse{Session: f.sessions[req.Msg.SessionId]}), nil
}

func (f *sandcrewStub) DeleteSession(_ context.Context, req *connect.Request[crew.DeleteSessionRequest]) (*connect.Response[crew.DeleteSessionResponse], error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	id := req.Msg.SessionId
	if req.Msg.ClientRequestId != "" {
		if id != "" {
			f.t.Error("ambiguous cleanup")
		}
		id = req.Msg.ClientRequestId
	} else if f.sessions[id] == nil {
		f.t.Error("deleted unknown session")
	}
	delete(f.sessions, id)
	f.removals++
	return connect.NewResponse(&crew.DeleteSessionResponse{}), nil
}

func (f *sandcrewStub) ListSessionEvents(_ context.Context, req *connect.Request[crew.ListSessionEventsRequest]) (*connect.Response[crew.ListSessionEventsResponse], error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.requestPermission {
		return connect.NewResponse(&crew.ListSessionEventsResponse{Events: []*crew.TranscriptEvent{
			{Sequence: 1, Event: &crew.TranscriptEvent_PermissionRequest{PermissionRequest: &crew.PermissionRequest{PermissionRequestId: "untrusted"}}},
		}}), nil
	}
	text := f.replies[req.Msg.SessionId]
	if req.Msg.AfterSequence == 0 {
		return connect.NewResponse(&crew.ListSessionEventsResponse{NextSequence: 1, Events: []*crew.TranscriptEvent{
			{Sequence: 1, Event: &crew.TranscriptEvent_AgentThoughtChunk{AgentThoughtChunk: &crew.ContentChunk{Content: &crew.ContentBlock{Block: &crew.ContentBlock_Text{Text: "PRIVATE THOUGHT"}}}}},
		}}), nil
	}
	return connect.NewResponse(&crew.ListSessionEventsResponse{Events: []*crew.TranscriptEvent{
		{Sequence: 2, Event: &crew.TranscriptEvent_AgentMessageChunk{AgentMessageChunk: &crew.ContentChunk{Content: &crew.ContentBlock{Block: &crew.ContentBlock_Text{Text: text}}}}},
		{Sequence: 3, Event: &crew.TranscriptEvent_TurnEnded{TurnEnded: &crew.TurnEnded{StopReason: crew.StopReason_STOP_REASON_END_TURN}}},
	}}), nil
}

type fixture struct {
	t      *testing.T
	crew   *sandcrewStub
	memory *fakeMemory
	now    time.Time
	state  State
	worker Worker
}

func setup(t *testing.T) *fixture {
	t.Helper()
	f := &fixture{t: t, now: time.Date(2030, 1, 1, 9, 0, 0, 0, time.UTC), state: NewState()}
	f.state.Execution = Execution{OrganizationID: newID(t), RunnerProfileID: newID(t), Vendor: "CODEX"}
	f.memory = &fakeMemory{documents: map[string]memory.Input{}, evidence: []memory.Evidence{
		{ID: newID(t), Original: "Kyoto inn", SourceURL: "https://example.com/inn"},
		{ID: newID(t), Original: "Osaka cafe", SourceURL: "https://example.com/cafe"},
	}}
	f.crew = &sandcrewStub{t: t, sessions: map[string]*crew.Session{}, prompts: map[string]string{}, replies: map[string]string{}, nextState: crew.SessionState_SESSION_STATE_WAITING_FOR_INPUT}
	_, handler := rpc.NewSessionServiceHandler(f.crew)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer machine" || r.Header.Get("Delino-Acting-User") != testOwner {
			t.Error("missing delegated auth")
		}
		handler.ServeHTTP(w, r)
	}))
	t.Cleanup(server.Close)
	var lock sync.Mutex
	f.worker = Worker{Endpoint: server.URL, Token: func(context.Context) (string, error) { return "machine", nil }, Now: func() time.Time { return f.now }, Memory: f.memory,
		Update: func(ctx context.Context, owner string, fn func(*State, Documents) error) error {
			lock.Lock()
			defer lock.Unlock()
			if owner != testOwner {
				t.Errorf("wrong owner")
			}
			// Round-trip the row before each update, as a new process would.
			raw, err := json.Marshal(f.state)
			if err != nil {
				return err
			}
			var next State
			if err := json.Unmarshal(raw, &next); err != nil {
				return err
			}
			if err := fn(&next, f.memory); err != nil {
				return err
			}
			f.state = next
			return nil
		}}
	return f
}

func (f *fixture) tick() {
	f.t.Helper()
	if err := f.worker.Tick(f.t.Context(), testOwner); err != nil {
		f.t.Fatal(err)
	}
}

func (f *fixture) message(text string) {
	f.t.Helper()
	if _, err := f.state.SendMessage(newID(f.t), text, nil); err != nil {
		f.t.Fatal(err)
	}
}

func TestTravelMonitorAndUnrelatedConversation(t *testing.T) {
	t.Parallel()
	f := setup(t)
	source := f.memory.evidence[0].ID
	var task string
	f.crew.respond = func(r *crew.CreateSessionRequest) string {
		switch r.Label {
		case "Lino plan":
			if strings.Contains(r.FirstMessage, "Kyoto inn") {
				t.Error("planner received retrieved evidence")
			}
			if strings.Contains(r.FirstMessage, `"Request":"booked, stop"`) {
				return `{"action":"stop","taskID":"` + task + `","text":"Stopped."}`
			}
			if strings.Contains(r.FirstMessage, `"Request":"exclude 5am"`) {
				return `{"action":"edit","taskID":"` + task + `","condition":"Japan below 300000 KRW after 6am","text":"No early departures."}`
			}
			if strings.Contains(r.FirstMessage, `"Request":"hello"`) {
				return `{"action":"reply","text":"Hello!"}`
			}
			return `{"action":"create","kind":"monitor","condition":"Japan below 300000 KRW","everyMinutes":60,"text":"I will check the fare and the inn."}`
		case "Lino check":
			if !strings.Contains(r.FirstMessage, "Kyoto inn") || !strings.Contains(r.FirstMessage, "Osaka cafe") {
				t.Error("missing trip evidence")
			}
			return `{"outcome":"notify","text":"275000 KRW and a room","key":"275000 KRW flight 143","evidence":"https://example.com/inn checked today","memoryIDs":["` + source + `"],"urgent":true}`
		default:
			t.Error("unexpected delegation")
			return ""
		}
	}
	f.message("watch fares")
	f.tick()
	if len(f.state.Tasks) != 1 {
		t.Fatalf("task not created: %+v", f.state.Messages)
	}
	task = f.state.Tasks[0].ID
	f.crew.nextState = crew.SessionState_SESSION_STATE_DISCONNECTED
	f.tick()
	if f.state.Tasks[0].BlockedReason == "" || !f.state.Tasks[0].LastSuccess.IsZero() {
		t.Fatal("an offline check must leave a gap")
	}
	f.crew.nextState = crew.SessionState_SESSION_STATE_WAITING_FOR_INPUT
	f.message("hello")
	f.tick()
	if f.state.Messages[len(f.state.Messages)-1].Text != "Hello!" {
		t.Fatal("chat waited for the monitor")
	}
	f.message("exclude 5am")
	f.tick()
	if !strings.Contains(f.state.Tasks[0].Condition, "6am") {
		t.Fatal("missed feedback")
	}
	f.tick()
	if len(f.state.Briefings) != 1 || !f.state.Briefings[0].Urgent || f.state.Tasks[0].BlockedReason != "" {
		t.Fatalf("missing alert: %+v", f.state.Tasks[0])
	}
	success := f.state.Tasks[0].LastSuccess
	f.now = f.now.Add(time.Hour)
	f.crew.nextState = crew.SessionState_SESSION_STATE_DISCONNECTED
	f.tick()
	if !f.state.Tasks[0].LastSuccess.Equal(success) || f.state.Tasks[0].BlockedReason == "" {
		t.Fatal("missed check overwrote last success")
	}
	f.crew.sessions[f.state.Tasks[0].SessionID].State = crew.SessionState_SESSION_STATE_WAITING_FOR_INPUT
	f.now = f.now.Add(retryInterval)
	f.tick()
	if !f.state.Tasks[0].LastSuccess.After(success) || len(f.state.Briefings) != 1 {
		t.Fatal("missing recovery or duplicate alert")
	}
	f.crew.nextState = crew.SessionState_SESSION_STATE_WAITING_FOR_INPUT
	f.message("booked, stop")
	f.tick()
	f.now = f.now.Add(24 * time.Hour)
	f.tick()
	if f.state.Tasks[0].Status != stopped || len(f.memory.evidence) != 2 || len(f.crew.sessions) != 0 || !f.state.NextWake().IsZero() {
		t.Fatalf("stop did not preserve material or release sessions: %+v", f.state.Tasks[0])
	}
}

func TestDurableRequestRetryAndRecall(t *testing.T) {
	t.Parallel()
	f := setup(t)
	id := newID(t)
	source := f.memory.evidence[0].ID
	for range 2 {
		if _, err := f.state.SendMessage(id, "where did we stay?", []string{source}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := f.state.SendMessage(id, "new content", nil); !errors.Is(err, ErrConflict) {
		t.Fatal(err)
	}
	f.crew.loseResponse = true
	f.crew.respond = func(r *crew.CreateSessionRequest) string {
		if r.Label == "Lino plan" {
			return `{"action":"recall","query":"inn"}`
		}
		return `{"text":"Kyoto, here is the itinerary.","memoryIDs":["` + source + `"],"document":{"title":"Itinerary","text":"Visit the cafe."}}`
	}
	f.tick()
	f.now = f.now.Add(retryInterval)
	f.tick()
	f.tick()
	f.tick()
	last := f.state.Messages[len(f.state.Messages)-1]
	if len(f.memory.documents) != 1 || f.crew.starts != 2 || f.crew.removals != 2 || f.state.ModelTurns != 2 || len(last.MemoryIDs) != 2 || last.MemoryIDs[0] != source {
		t.Fatalf("recovery or document handling failed: %+v, %d creates", last, f.crew.starts)
	}
}

func TestPermissionRequestsCannotAuthorizeExternalActions(t *testing.T) {
	t.Parallel()
	f := setup(t)
	if err := f.state.createTask(f.now, turn{}, result{Kind: monitor, Condition: "watch availability"}); err != nil {
		t.Fatal(err)
	}
	f.crew.requestPermission = true
	f.tick()
	f.tick()
	task := f.state.Tasks[0]
	if task.Status != paused || !task.LastSuccess.IsZero() || !slices.ContainsFunc(task.History, func(r Record) bool { return r.Event == "permission_denied" }) || len(f.crew.sessions) > 0 || len(f.state.Briefings) != 1 {
		t.Fatalf("permission denial not persisted: %+v", task)
	}
}

func TestCancelUnconfirmedCreation(t *testing.T) {
	t.Parallel()
	f := setup(t)
	f.crew.loseResponse = true
	f.message("temporary private request")
	f.tick()
	if len(f.state.Turns) != 1 || f.state.Turns[0].SessionID != "" || f.crew.starts != 1 {
		t.Fatal("expected an ambiguous creation")
	}
	v := f.state.Turns[0]
	if err := f.state.Configure(f.state.Settings, Execution{}); err != nil {
		t.Fatal(err)
	}
	if len(f.state.Turns) != 0 || len(f.state.Cleanup) != 1 || f.state.Cleanup[0].RequestID != v.ID || f.state.Cleanup[0].OrganizationID != v.Execution.OrganizationID {
		t.Fatal("missing cancellation receipt")
	}
	f.tick()
	f.tick()
	if f.crew.starts != 1 || len(f.crew.sessions) != 0 || f.crew.removals != 1 || len(f.state.Cleanup) != 0 {
		t.Fatal("lost or duplicated cancellation")
	}
}

func TestDeletedSearchResultCannotEnterPrompt(t *testing.T) {
	t.Parallel()
	f := setup(t)
	v := turn{ID: newID(t), Operation: recall, Text: "where did we stay?", Next: f.now}
	f.state.Turns = []turn{v}
	// The query snapshot still has both entries. The owner's transaction
	// already processed deletion before the worker could record its sources.
	snapshot := *f.memory
	f.worker.Memory = &snapshot
	deleted := f.memory.evidence[0]
	f.memory.evidence = f.memory.evidence[1:]
	f.state.MemoryDeleted(deleted.ID)
	f.tick()
	if f.crew.starts != 0 || len(f.state.Turns) != 1 || f.state.Turns[0].Prompt != "" || len(f.state.Turns[0].MemoryIDs) != 0 {
		t.Fatal("stored or sent a prompt from an obsolete search result")
	}
	f.worker.Memory = f.memory
	f.crew.nextState = crew.SessionState_SESSION_STATE_RUNNING
	f.now = f.now.Add(pollInterval)
	f.tick()
	prompt := f.crew.prompts[v.ID]
	if f.crew.starts != 1 || f.state.ModelTurns != 1 || strings.Contains(prompt, deleted.Original) || strings.Contains(prompt, deleted.ID) || !strings.Contains(prompt, "Osaka cafe") {
		t.Fatal("retry did not use fresh evidence with the original reservation")
	}
}

func TestCanceledRecallCannotSaveDocument(t *testing.T) {
	t.Parallel()
	f := setup(t)
	v := turn{ID: newID(t), Operation: recall, Execution: f.state.Execution, SessionID: newID(t)}
	f.state.Turns = []turn{v}
	if err := f.state.Configure(f.state.Settings, Execution{}); err != nil {
		t.Fatal(err)
	}
	r := result{Text: "Itinerary", Document: &struct{ Title, Text string }{"Trip", "Canceled details"}}
	if err := f.worker.finish(t.Context(), testOwner, v, r, ""); err != nil {
		t.Fatal(err)
	}
	if len(f.memory.documents) != 0 {
		t.Fatal("canceled turn left a document")
	}
}

func TestExecutionCanonicalUUIDs(t *testing.T) {
	t.Parallel()
	f := setup(t)
	lower := f.state.Execution
	upper := Execution{OrganizationID: strings.ToUpper(lower.OrganizationID), RunnerProfileID: strings.ToUpper(lower.RunnerProfileID), Vendor: lower.Vendor}
	f.message("pending question")
	if err := f.state.Configure(f.state.Settings, upper); err != nil {
		t.Fatal(err)
	}
	if f.state.Execution != lower || len(f.state.Turns) != 1 {
		t.Fatal("letter case changed execution or canceled the turn")
	}
	// A persisted creation from before normalization should still reconcile.
	c, err := f.worker.client(t.Context(), testOwner)
	if err != nil {
		t.Fatal(err)
	}
	v := turn{ID: newID(t), Operation: plan, Prompt: "request", Execution: lower}
	if _, err := c.session(t.Context(), v); err != nil {
		t.Fatal(err)
	}
	v.Execution = upper
	if _, err := c.session(t.Context(), v); err != nil {
		t.Fatal(err)
	}
	if f.crew.starts != 1 {
		t.Fatal("duplicate session")
	}
}
