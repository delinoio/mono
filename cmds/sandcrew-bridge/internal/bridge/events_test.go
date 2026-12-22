// SPDX-License-Identifier: Apache-2.0

package bridge

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/delinoio/mono/cmds/sandcrew-bridge/internal/agent"
	"github.com/delinoio/mono/cmds/sandcrew-bridge/internal/eventlog"
	sandcrewv1 "github.com/delinoio/mono/protos/delino/sandcrew/v1"
)

func TestNormalizesEveryUpdateKind(t *testing.T) {
	h := newHarness(t)
	h.run()
	idle := h.waitIdle()
	id := h.write(prompt("all-updates"))
	end := h.waitKind(idle, "turn_ended")
	h.waitState(end, sandcrewv1.AgentActivity_AGENT_ACTIVITY_IDLE)
	events := h.events()[idle+1:]
	want := []string{
		"input_accepted", "user_message_chunk", "session_state",
		"user_message_chunk", "agent_message_chunk", "agent_thought_chunk", "tool_call", "tool_call_update", "plan",
		"mode_changed", "config_options", "unknown_update", "bridge_error", "bridge_error", "turn_ended", "session_state",
	}
	if got := kinds(events); !slices.Equal(got, want) {
		t.Fatalf("events %v, want %v", got, want)
	}
	if events[0].GetInputAccepted().GetInputId() != id || events[1].GetUserMessageChunk().GetContent().GetText() != "all-updates" ||
		events[2].GetSessionState().GetState() != sandcrewv1.AgentActivity_AGENT_ACTIVITY_WORKING {
		t.Fatalf("turn start %v", events[:3])
	}
	if events[3].GetUserMessageChunk().GetContent().GetText() != "replayed" || events[4].GetAgentMessageChunk().GetContent().GetText() != "hello" {
		t.Fatalf("chunks %v %v", events[3], events[4])
	}
	link := events[5].GetAgentThoughtChunk().GetContent().GetResourceLink()
	if link.GetUri() != "file:///w/a.go" || link.GetName() != "a.go" || link.GetSize() != 12 {
		t.Fatalf("resource link %v", link)
	}
	call := events[6].GetToolCall()
	if call.GetToolCallId() != "call-1" || call.GetKind() != sandcrewv1.ToolKind_TOOL_KIND_EDIT || call.GetStatus() != sandcrewv1.ToolCallStatus_TOOL_CALL_STATUS_PENDING ||
		call.GetRawInput() != `{"file":"a.go"}` || len(call.GetLocations()) != 1 || call.GetLocations()[0].GetLine() != 3 || len(call.GetContent()) != 4 {
		t.Fatalf("tool call %v", call)
	}
	diff := call.GetContent()[0].GetDiff()
	if diff.GetPath() != "/w/a.go" || diff.GetOldText() != "a" || diff.GetNewText() != "b" || call.GetContent()[1].GetDiff().OldText != nil {
		t.Fatalf("diffs %v", call.GetContent())
	}
	if call.GetContent()[2].GetTerminal().GetTerminalId() != "term-1" || !strings.Contains(call.GetContent()[3].GetBlock().GetUnsupported(), `"type":"image"`) {
		t.Fatalf("terminal and image content %v", call.GetContent())
	}
	update := events[7].GetToolCallUpdate()
	if update.GetToolCallId() != "call-1" || update.GetStatus() != sandcrewv1.ToolCallStatus_TOOL_CALL_STATUS_COMPLETED || update.RawOutput == nil ||
		update.GetRawOutput() != `{"ok":true}` || update.Title != nil || update.Kind != nil || update.Content != nil {
		t.Fatalf("tool call update %v", update)
	}
	entries := events[8].GetPlan().GetEntries()
	if len(entries) != 1 {
		t.Fatalf("plan entry count %d, want 1: %v", len(entries), events[8])
	}
	entry := entries[0]
	if entry.GetContent() != "Step" || entry.GetPriority() != sandcrewv1.PlanEntryPriority_PLAN_ENTRY_PRIORITY_HIGH || entry.GetStatus() != sandcrewv1.PlanEntryStatus_PLAN_ENTRY_STATUS_IN_PROGRESS {
		t.Fatalf("plan %v", entry)
	}
	if events[9].GetModeChanged().GetCurrentModeId() != "plan" || events[9].GetModeChanged().GetPermissionMode() != sandcrewv1.PermissionMode_PERMISSION_MODE_AUTO_APPROVE {
		t.Fatalf("mode_changed %v", events[9])
	}
	unknown := events[11].GetUnknownUpdate()
	if unknown.GetSessionUpdate() != "available_commands_update" || !strings.Contains(unknown.GetRawJson(), `"availableCommands"`) {
		t.Fatalf("unknown_update %v", unknown)
	}
	for _, e := range events[12:14] {
		if e.GetBridgeError().GetKind() != sandcrewv1.BridgeErrorKind_BRIDGE_ERROR_KIND_ACP_PROTOCOL_ERROR {
			t.Fatalf("bridge_error %v, want ACP_PROTOCOL_ERROR", e)
		}
	}
	if events[14].GetTurnEnded().GetStopReason() != sandcrewv1.StopReason_STOP_REASON_END_TURN {
		t.Fatalf("turn_ended %v", events[14])
	}
	if files := inboxFiles(t, h.stateDir); len(files) != 0 {
		t.Fatalf("inbox files remain: %v", files)
	}
	h.checkLog()
}

func TestPlanUpdatesRejectMalformedEntries(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	h.run()
	idle := h.waitIdle()
	h.agent.update(map[string]any{
		"sessionUpdate": "plan",
		"entries":       []any{map[string]any{"content": "First step", "priority": "high", "status": "in_progress"}},
	})
	initial := h.waitKind(idle+1, "plan")

	h.agent.update(map[string]any{"sessionUpdate": "plan"})
	h.agent.update(map[string]any{"sessionUpdate": "plan", "entries": nil})
	h.agent.update(map[string]any{"sessionUpdate": "plan", "entries": map[string]any{}})
	h.agent.update(map[string]any{"sessionUpdate": "plan", "entries": []any{nil}})
	h.agent.update(map[string]any{
		"sessionUpdate": "plan",
		"entries":       []any{map[string]any{"content": "Mixed step", "priority": "low", "status": "pending"}, nil},
	})
	// An entry that omits or nulls content, priority or status is incomplete.
	h.agent.update(map[string]any{"sessionUpdate": "plan", "entries": []any{map[string]any{"priority": "low", "status": "pending"}}})
	h.agent.update(map[string]any{"sessionUpdate": "plan", "entries": []any{map[string]any{"content": "No priority", "priority": nil, "status": "pending"}}})
	h.agent.update(map[string]any{
		"sessionUpdate": "plan",
		"entries": []any{
			map[string]any{"content": "Complete step", "priority": "low", "status": "pending"},
			map[string]any{"content": "No status", "priority": "low"},
		},
	})
	h.agent.update(map[string]any{"sessionUpdate": "plan", "entries": []any{}})
	h.agent.update(map[string]any{
		"sessionUpdate": "plan",
		"entries":       []any{map[string]any{"content": "Next step", "priority": "medium", "status": "pending"}},
	})
	last := h.waitFor(initial+1, "next plan", func(e *sandcrewv1.BridgeEvent) bool {
		entries := e.GetPlan().GetEntries()
		return len(entries) == 1 && entries[0].GetContent() == "Next step"
	})

	events := h.events()[initial : last+1]
	wantKinds := []string{"plan", "bridge_error", "bridge_error", "bridge_error", "bridge_error", "bridge_error", "bridge_error", "bridge_error", "bridge_error", "plan", "plan"}
	if got := kinds(events); !slices.Equal(got, wantKinds) {
		t.Fatalf("plan update events %v, want %v", got, wantKinds)
	}
	if entries := events[0].GetPlan().GetEntries(); len(entries) != 1 || entries[0].GetContent() != "First step" {
		t.Fatalf("initial plan entries %v, want First step", entries)
	}
	for _, event := range events[1:9] {
		if got := event.GetBridgeError().GetKind(); got != sandcrewv1.BridgeErrorKind_BRIDGE_ERROR_KIND_ACP_PROTOCOL_ERROR {
			t.Fatalf("bridge error kind %s, want ACP_PROTOCOL_ERROR", got)
		}
	}
	if entries := events[9].GetPlan().GetEntries(); len(entries) != 0 {
		t.Fatalf("plan entries after empty update %v, want none", entries)
	}
	h.checkLog()
}

func TestToolCallUpdatesRejectMalformedLocations(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	h.run()
	idle := h.waitIdle()
	h.agent.update(map[string]any{
		"sessionUpdate": "tool_call", "toolCallId": "t1", "title": "Edit",
		"locations": []any{map[string]any{"path": "/w/a.go", "line": 3}},
	})
	initial := h.waitKind(idle+1, "tool_call")

	h.agent.update(map[string]any{"sessionUpdate": "tool_call", "toolCallId": "t2", "title": "Edit", "locations": []any{nil}})
	h.agent.update(map[string]any{
		"sessionUpdate": "tool_call_update", "toolCallId": "t1",
		"locations": []any{map[string]any{"path": "/w/b.go"}, nil},
	})
	h.agent.update(map[string]any{"sessionUpdate": "tool_call_update", "toolCallId": "t1", "locations": []any{map[string]any{"line": 4}}})
	h.agent.update(map[string]any{"sessionUpdate": "tool_call_update", "toolCallId": "t1", "locations": []any{map[string]any{"path": nil}}})
	h.agent.update(map[string]any{"sessionUpdate": "agent_message_chunk", "content": map[string]any{"type": "text", "text": "after"}})
	last := h.waitFor(initial+1, "message after malformed locations", func(e *sandcrewv1.BridgeEvent) bool {
		return e.GetAgentMessageChunk().GetContent().GetText() == "after"
	})

	events := h.events()[initial : last+1]
	wantKinds := []string{"tool_call", "bridge_error", "bridge_error", "bridge_error", "bridge_error", "agent_message_chunk"}
	if got := kinds(events); !slices.Equal(got, wantKinds) {
		t.Fatalf("tool call location events %v, want %v", got, wantKinds)
	}
	if locations := events[0].GetToolCall().GetLocations(); len(locations) != 1 || locations[0].GetPath() != "/w/a.go" || locations[0].GetLine() != 3 {
		t.Fatalf("tool call locations %v, want /w/a.go:3 kept", locations)
	}
	for _, event := range events[1:5] {
		if got := event.GetBridgeError().GetKind(); got != sandcrewv1.BridgeErrorKind_BRIDGE_ERROR_KIND_ACP_PROTOCOL_ERROR {
			t.Fatalf("bridge error kind %s, want ACP_PROTOCOL_ERROR", got)
		}
	}
	h.checkLog()
}

func TestChunkUpdatesRejectMissingContentType(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	h.run()
	idle := h.waitIdle()
	h.agent.update(map[string]any{"sessionUpdate": "agent_message_chunk", "content": map[string]any{"text": "no type"}})
	h.agent.update(map[string]any{"sessionUpdate": "agent_message_chunk", "content": map[string]any{"type": nil, "text": "null type"}})
	h.agent.update(map[string]any{"sessionUpdate": "agent_thought_chunk", "content": map[string]any{"type": "", "text": "empty type"}})
	h.agent.update(map[string]any{
		"sessionUpdate": "tool_call",
		"toolCallId":    "t1",
		"title":         "nested",
		"content":       []any{map[string]any{"type": "content", "content": map[string]any{"type": "", "text": "nested"}}},
	})
	h.agent.update(map[string]any{"sessionUpdate": "agent_message_chunk", "content": map[string]any{"type": "image", "data": "AA==", "mimeType": "image/png"}})
	last := h.waitFor(idle+1, "image control", func(e *sandcrewv1.BridgeEvent) bool {
		return e.GetAgentMessageChunk().GetContent().GetUnsupported() != ""
	})

	events := h.events()[idle+1 : last+1]
	wantKinds := []string{"bridge_error", "bridge_error", "bridge_error", "bridge_error", "agent_message_chunk"}
	if got := kinds(events); !slices.Equal(got, wantKinds) {
		t.Fatalf("chunk update events %v, want %v", got, wantKinds)
	}
	for _, event := range events[:4] {
		if got := event.GetBridgeError().GetKind(); got != sandcrewv1.BridgeErrorKind_BRIDGE_ERROR_KIND_ACP_PROTOCOL_ERROR {
			t.Fatalf("bridge error kind %s, want ACP_PROTOCOL_ERROR", got)
		}
	}
	h.checkLog()
}

func TestResourceLinkUpdatesRejectMissingURIAndName(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	h.run()
	idle := h.waitIdle()
	h.agent.update(map[string]any{
		"sessionUpdate": "tool_call",
		"toolCallId":    "t1",
		"title":         "kept",
		"content":       []any{map[string]any{"type": "content", "content": map[string]any{"type": "text", "text": "kept"}}},
	})
	h.agent.update(map[string]any{
		"sessionUpdate": "tool_call_update",
		"toolCallId":    "t1",
		"content":       []any{map[string]any{"type": "content", "content": map[string]any{"type": "resource_link", "name": "no uri"}}},
	})
	h.agent.update(map[string]any{"sessionUpdate": "agent_message_chunk", "content": map[string]any{"type": "resource_link", "uri": "file:///w/a.go", "name": nil}})
	h.agent.update(map[string]any{"sessionUpdate": "agent_message_chunk", "content": map[string]any{"type": "text", "text": "after"}})
	last := h.waitFor(idle+1, "text control", func(e *sandcrewv1.BridgeEvent) bool {
		return e.GetAgentMessageChunk().GetContent().GetText() == "after"
	})

	events := h.events()[idle+1 : last+1]
	wantKinds := []string{"tool_call", "bridge_error", "bridge_error", "agent_message_chunk"}
	if got := kinds(events); !slices.Equal(got, wantKinds) {
		t.Fatalf("resource link update events %v, want %v", got, wantKinds)
	}
	for _, event := range events[1:3] {
		if got := event.GetBridgeError().GetKind(); got != sandcrewv1.BridgeErrorKind_BRIDGE_ERROR_KIND_ACP_PROTOCOL_ERROR {
			t.Fatalf("bridge error kind %s, want ACP_PROTOCOL_ERROR", got)
		}
	}
	h.checkLog()
}

func TestToolCallUpdatesRejectMissingTerminalID(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	h.run()
	idle := h.waitIdle()
	h.agent.update(map[string]any{
		"sessionUpdate": "tool_call",
		"toolCallId":    "tool-1",
		"title":         "terminal",
		"content":       []any{map[string]any{"type": "terminal", "terminalId": "term-1"}},
	})
	for _, content := range []any{
		[]any{map[string]any{"type": "terminal"}},
		[]any{map[string]any{"type": "terminal", "terminalId": nil}},
		[]any{map[string]any{"type": "terminal", "terminalId": 42}},
		[]any{map[string]any{"type": "terminal", "terminalId": "term-2"}, map[string]any{"type": "terminal", "terminalId": nil}},
	} {
		h.agent.update(map[string]any{"sessionUpdate": "tool_call", "toolCallId": "tool-2", "title": "terminal", "content": content})
		h.agent.update(map[string]any{"sessionUpdate": "tool_call_update", "toolCallId": "tool-1", "content": content})
	}
	h.agent.update(map[string]any{
		"sessionUpdate": "tool_call_update",
		"toolCallId":    "tool-1",
		"content":       []any{map[string]any{"type": "terminal", "terminalId": "term-3"}},
	})
	last := h.waitKind(idle+1, "tool_call_update")

	events := h.events()[idle+1 : last+1]
	wantKinds := []string{"tool_call"}
	for range 8 {
		wantKinds = append(wantKinds, "bridge_error")
	}
	wantKinds = append(wantKinds, "tool_call_update")
	if got := kinds(events); !slices.Equal(got, wantKinds) {
		t.Fatalf("terminal update events %v, want %v", got, wantKinds)
	}
	if got := events[0].GetToolCall().GetContent()[0].GetTerminal().GetTerminalId(); got != "term-1" {
		t.Fatalf("initial terminal id %q, want term-1", got)
	}
	for _, event := range events[1:9] {
		if got := event.GetBridgeError().GetKind(); got != sandcrewv1.BridgeErrorKind_BRIDGE_ERROR_KIND_ACP_PROTOCOL_ERROR {
			t.Fatalf("bridge error kind %s, want ACP_PROTOCOL_ERROR", got)
		}
	}
	if got := events[9].GetToolCallUpdate().GetContent().GetItems()[0].GetTerminal().GetTerminalId(); got != "term-3" {
		t.Fatalf("final terminal id %q, want term-3", got)
	}
	h.checkLog()
}

func TestRestartContinuesTheLog(t *testing.T) {
	h := newHarness(t)
	h.run()
	idle := h.waitIdle()
	input := prompt("first")
	id := h.write(input)
	end := h.waitKind(h.waitAccepted(idle, id), "turn_ended")
	h.waitState(end, sandcrewv1.AgentActivity_AGENT_ACTIVITY_IDLE)
	if code := h.stop(); code != ExitAgentExited {
		t.Fatalf("exit code %d", code)
	}
	last := h.events()[len(h.events())-1]
	if last.GetAgentExited().GetSignal() != "terminated" {
		t.Fatalf("last event %v, want agent_exited", last)
	}
	h.checkLog()

	// A new bridge process on the same state directory.
	h2 := &harness{t: t, stateDir: h.stateDir, stdout: &syncBuffer{}, cfg: h.cfg}
	h2.agent = newFakeAgent(t)
	h2.cfg.Stdout = h2.stdout
	h2.cfg.StartAgent = func(_ context.Context, launch Launch) (agent.Agent, error) {
		return agent.NewACPAgent(h2.agent, agent.ACPOptions{Handler: launch.Handler}), nil
	}
	h2.write(input)
	h2.run()
	h2.waitIdle()
	first := h2.events()[0]
	if first.GetHello() == nil || first.GetSequence() != last.GetSequence()+1 {
		t.Fatalf("first event after restart %v, want hello with sequence %d", first, last.GetSequence()+1)
	}
	deadline := time.Now().Add(5 * time.Second)
	for slices.Contains(inboxFiles(t, h.stateDir), id+".json") {
		if time.Now().After(deadline) {
			t.Fatal("the repeated input was not deleted")
		}
		time.Sleep(2 * time.Millisecond)
	}
	for _, e := range h2.events() {
		if e.GetInputAccepted() != nil || e.GetInputRejected() != nil {
			t.Fatalf("the restarted bridge handled a logged input again: %v", e)
		}
	}
	data, _ := os.ReadFile(filepath.Join(h.stateDir, EventsFileName))
	if !strings.HasSuffix(string(data), h2.stdout.String()) || !strings.HasPrefix(string(data), h.stdout.String()) {
		t.Fatal("the restarted bridge did not append to the log")
	}
}

// failingFile fails every write after the first n lines.
type failingFile struct {
	mu     sync.Mutex
	file   *os.File
	writes int
	limit  int
}

func (f *failingFile) Write(p []byte) (int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.writes >= f.limit {
		return 0, errors.New("disk full")
	}
	f.writes++
	return f.file.Write(p)
}
func (f *failingFile) Sync() error  { return f.file.Sync() }
func (f *failingFile) Close() error { return f.file.Close() }

func TestBadUTF8InRawJSONKeepsTheSession(t *testing.T) {
	h := newHarness(t)
	h.run()
	idle := h.waitIdle()
	h.write(prompt("bad-utf8"))
	end := h.waitKind(idle, "turn_ended")
	h.waitState(end, sandcrewv1.AgentActivity_AGENT_ACTIVITY_IDLE)
	events := h.events()[idle+1:]
	want := []string{
		"input_accepted", "user_message_chunk", "session_state",
		"tool_call", "tool_call_update", "agent_thought_chunk", "unknown_update", "agent_message_chunk",
		"turn_ended", "session_state",
	}
	if got := kinds(events); !slices.Equal(got, want) {
		t.Fatalf("events %v, want %v", got, want)
	}
	if got := events[3].GetToolCall().GetRawOutput(); got != "{\"out\":\"a\ufffdb\"}" {
		t.Fatalf("raw output %q", got)
	}
	if got := events[4].GetToolCallUpdate().GetRawInput(); got != "\"x\ufffdy\"" {
		t.Fatalf("raw input %q", got)
	}
	if !strings.Contains(events[5].GetAgentThoughtChunk().GetContent().GetUnsupported(), "\ufffd") ||
		!strings.Contains(events[6].GetUnknownUpdate().GetRawJson(), "\ufffd") {
		t.Fatalf("unsupported %v, unknown %v", events[5], events[6])
	}
	if events[7].GetAgentMessageChunk().GetContent().GetText() != "after" {
		t.Fatalf("after chunk %v", events[7])
	}
	if code := h.stop(); code == ExitEventLogFailed {
		t.Fatalf("exit code %d", code)
	}
}

func TestEventLogFailureStopsTheBridge(t *testing.T) {
	h := newHarness(t)
	var file *failingFile
	h.cfg.OpenEventLog = func(path string) (eventlog.File, error) {
		f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
		if err != nil {
			return nil, err
		}
		file = &failingFile{file: f, limit: 1 << 30}
		return file, nil
	}
	h.agent.killDelay = 100 * time.Millisecond
	h.run()
	idle := h.waitIdle()
	file.mu.Lock()
	file.limit = file.writes
	file.mu.Unlock()
	id := h.write(prompt("hello"))
	if code := h.wait(); code != ExitEventLogFailed {
		t.Fatalf("exit code %d, want %d", code, ExitEventLogFailed)
	}
	// The acceptance is not in the log, so the file stays for the next
	// bridge process.
	if files := inboxFiles(t, h.stateDir); !slices.Contains(files, id+".json") {
		t.Fatalf("inbox files %v, want the unlogged input %s", files, id)
	}
	events := h.events()
	last := events[len(events)-1]
	if last.GetBridgeError().GetKind() != sandcrewv1.BridgeErrorKind_BRIDGE_ERROR_KIND_EVENT_LOG_WRITE_FAILED || last.GetSequence() != events[idle].GetSequence() {
		t.Fatalf("last event %v, want EVENT_LOG_WRITE_FAILED with the last logged sequence %d", last, events[idle].GetSequence())
	}
	// Run waits for the stop of the agent before it returns.
	select {
	case <-h.agent.exited:
	default:
		t.Fatal("Run returned before the agent process ended")
	}
}

// countingAgent counts the Start and Stop calls of the wrapped agent.
type countingAgent struct {
	agent.Agent
	starts atomic.Int32
	stops  atomic.Int32
}

func (a *countingAgent) Start(ctx context.Context, cwd string) (agent.Info, error) {
	a.starts.Add(1)
	return a.Agent.Start(ctx, cwd)
}

func (a *countingAgent) Stop() {
	a.stops.Add(1)
	a.Agent.Stop()
}

// TestEventLogFailureDuringAgentConstructionStopsTheAdapter covers a fatal
// append that happens while StartAgent runs, before the adapter is published.
func TestEventLogFailureDuringAgentConstructionStopsTheAdapter(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.cfg.OpenEventLog = func(path string) (eventlog.File, error) {
		f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
		if err != nil {
			return nil, err
		}
		// hello and session_state succeed; the next append fails.
		return &failingFile{file: f, limit: 2}, nil
	}
	var wrapped *countingAgent
	h.cfg.StartAgent = func(_ context.Context, launch Launch) (agent.Agent, error) {
		wrapped = &countingAgent{Agent: agent.NewACPAgent(h.agent, agent.ACPOptions{Handler: launch.Handler, ClientInfo: launch.ClientInfo, AuthMethodID: launch.AuthMethodID})}
		// The adapter's reader reports an event while it is being constructed.
		launch.Handler.ProtocolError(errors.New("early agent output"))
		return wrapped, nil
	}
	h.agent.killDelay = 100 * time.Millisecond
	h.run()
	if code := h.wait(); code != ExitEventLogFailed {
		t.Fatalf("exit code %d, want %d", code, ExitEventLogFailed)
	}
	if n := wrapped.starts.Load(); n != 0 {
		t.Fatalf("Start called %d times, want 0", n)
	}
	if n := wrapped.stops.Load(); n != 1 {
		t.Fatalf("Stop called %d times, want 1", n)
	}
	select {
	case <-wrapped.Done():
	default:
		t.Fatal("Run returned before the adapter ended")
	}
	failures := 0
	for _, e := range h.events() {
		if e.GetBridgeError().GetKind() == sandcrewv1.BridgeErrorKind_BRIDGE_ERROR_KIND_EVENT_LOG_WRITE_FAILED {
			failures++
		}
	}
	if failures != 1 {
		t.Fatalf("%d EVENT_LOG_WRITE_FAILED events, want 1", failures)
	}
}

// Every BridgeEvent case except credential_update reaches the log in some
// test of this file; this test keeps the list of cases in sync with the
// schema, so a new case needs a mapping and a test.
func TestEveryEventCaseIsKnown(t *testing.T) {
	known := []string{
		"hello", "input_accepted", "input_rejected", "user_message_chunk", "agent_message_chunk", "agent_thought_chunk",
		"tool_call", "tool_call_update", "plan", "permission_request", "permission_response", "turn_ended", "mode_changed",
		"config_options", "session_state", "bridge_error", "agent_exited", "credential_update", "unknown_update", "agent_ready",
	}
	fields := (&sandcrewv1.BridgeEvent{}).ProtoReflect().Descriptor().Oneofs().ByName("event").Fields()
	var schema []string
	for i := 0; i < fields.Len(); i++ {
		schema = append(schema, string(fields.Get(i).Name()))
	}
	slices.Sort(schema)
	slices.Sort(known)
	if !slices.Equal(schema, known) {
		t.Fatalf("event cases %v, known %v", schema, known)
	}
}
