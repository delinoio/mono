// SPDX-License-Identifier: Apache-2.0

package bridge

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/delinoio/mono/cmds/sandcrew-bridge/internal/agent"
	"github.com/delinoio/mono/cmds/sandcrew-bridge/internal/eventlog"
	acp "github.com/delinoio/mono/go/byoa/acp/wire"
	sandcrewv1 "github.com/delinoio/mono/protos/delino/sandcrew/v1"
)

// restart returns a harness for a new bridge process on the state directory
// of h, with a new fake agent. Every bridge start creates a new agent session.
func (h *harness) restart() *harness {
	h.t.Helper()
	h2 := &harness{t: h.t, stateDir: h.stateDir, stdout: &syncBuffer{}, cfg: h.cfg}
	h2.agent = newFakeAgent(h.t)
	h2.cfg.Stdout = h2.stdout
	h2.cfg.StartAgent = func(_ context.Context, launch Launch) (agent.Agent, error) {
		return agent.NewACPAgent(h2.agent, agent.ACPOptions{Handler: launch.Handler}), nil
	}
	return h2
}

// seedEvent appends event to the event log of the state directory before the
// bridge starts, as an earlier bridge process that ended right after it.
func seedEvent(t *testing.T, stateDir string, event *sandcrewv1.BridgeEvent) {
	t.Helper()
	log, err := eventlog.Open(filepath.Join(stateDir, EventsFileName), eventlog.Options{})
	if err != nil {
		t.Fatal(err)
	}
	if err := log.Append(event); err != nil {
		t.Fatal(err)
	}
	if err := log.Close(); err != nil {
		t.Fatal(err)
	}
}

func acceptedEvent(id string) *sandcrewv1.BridgeEvent {
	return &sandcrewv1.BridgeEvent{Event: &sandcrewv1.BridgeEvent_InputAccepted{InputAccepted: &sandcrewv1.InputAccepted{InputId: id}}}
}

func (h *harness) waitInboxFile(id string, present bool) {
	h.t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for slices.Contains(inboxFiles(h.t, h.stateDir), id+".json") != present {
		if time.Now().After(deadline) {
			h.t.Fatalf("inbox file of %s present = %v, want %v", id, !present, present)
		}
		time.Sleep(2 * time.Millisecond)
	}
}

func (h *harness) waitReceived(want ...string) {
	h.t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !slices.Equal(h.agent.promptOrderSnapshot(), want) {
		if time.Now().After(deadline) {
			h.t.Fatalf("agent prompts = %v, want %v", h.agent.promptOrderSnapshot(), want)
		}
		time.Sleep(2 * time.Millisecond)
	}
}

func countAccepted(events []*sandcrewv1.BridgeEvent, id string) int {
	n := 0
	for _, e := range events {
		if e.GetInputAccepted().GetInputId() == id {
			n++
		}
	}
	return n
}

func consumedIDs(t *testing.T, stateDir string) []string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(stateDir, ConsumedFileName))
	if err != nil {
		t.Fatal(err)
	}
	return strings.Fields(string(data))
}

// TestRestartDeliversPromptAcceptedBeforeItsEffect covers the bridge ending
// between the input_accepted event of an idle prompt and its session/prompt:
// the next bridge process delivers the prompt once and without a second
// input_accepted, and a repeated write of it afterwards delivers nothing.
func TestRestartDeliversPromptAcceptedBeforeItsEffect(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	input := prompt("lost between acceptance and delivery")
	input.InputId = "01950000-0000-7000-8000-000000000001"
	h.write(input)
	seedEvent(t, h.stateDir, acceptedEvent(input.InputId))

	h.run()
	h.waitIdle()
	h.waitReceived("received lost between acceptance and delivery")
	h.waitInboxFile(input.InputId, false)
	started := h.waitFor(0, "user_message_chunk", func(e *sandcrewv1.BridgeEvent) bool {
		return e.GetUserMessageChunk().GetContent().GetText() == "lost between acceptance and delivery"
	})
	if got := h.events()[started].GetUserMessageChunk().GetPromptInputId(); got != input.InputId {
		t.Fatalf("recovered prompt has inbox input ID %q", got)
	}
	if n := countAccepted(h.events(), input.InputId); n != 0 {
		t.Fatalf("the restarted bridge wrote %d input_accepted events for a recovered prompt", n)
	}
	h.waitKind(0, "turn_ended")
	if got := consumedIDs(t, h.stateDir); !slices.Equal(got, []string{input.InputId}) {
		t.Fatalf("consumed prompts = %v", got)
	}
	if code := h.stop(); code != ExitAgentExited {
		t.Fatalf("exit code %d", code)
	}

	// The effect occurred: a repeated write of the input delivers nothing.
	h3 := h.restart()
	h3.write(input)
	h3.run()
	h3.waitIdle()
	h3.waitInboxFile(input.InputId, false)
	time.Sleep(50 * time.Millisecond)
	if got := h3.agent.promptOrderSnapshot(); len(got) != 0 {
		t.Fatalf("the repeated input reached the agent again: %v", got)
	}
	for _, e := range h3.events() {
		if e.GetInputAccepted() != nil || e.GetUserMessageChunk() != nil {
			t.Fatalf("the repeated input had an effect: %v", e)
		}
	}
}

// TestRestartDeliversQueuedPrompt covers the bridge stopping while a prompt
// waits for the active turn. The prompt written to the agent is not delivered
// again; the queued one is.
func TestRestartDeliversQueuedPrompt(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.run()
	idle := h.waitIdle()
	first := h.write(prompt("wait"))
	h.waitState(idle, sandcrewv1.AgentActivity_AGENT_ACTIVITY_WORKING)
	h.waitReceived("received wait")
	h.waitInboxFile(first, false)
	queued := h.write(prompt("queued across the restart"))
	h.waitAccepted(idle, queued)
	// The queued prompt is accepted, but not written to the agent.
	time.Sleep(30 * time.Millisecond)
	if !slices.Contains(inboxFiles(t, h.stateDir), queued+".json") {
		t.Fatal("the bridge removed the file of a queued prompt")
	}
	if code := h.stop(); code != ExitAgentExited {
		t.Fatalf("exit code %d", code)
	}
	if !slices.Contains(inboxFiles(t, h.stateDir), queued+".json") {
		t.Fatal("the bridge removed the file of a queued prompt at shutdown")
	}
	h.checkLog()

	h2 := h.restart()
	h2.run()
	h2.waitIdle()
	h2.waitReceived("received queued across the restart")
	h2.waitInboxFile(queued, false)
	h2.waitKind(0, "turn_ended")
	if got := h2.agent.promptOrderSnapshot(); !slices.Equal(got, []string{"received queued across the restart"}) {
		t.Fatalf("prompts of the restarted agent = %v", got)
	}
	events := h2.events()
	if n := countAccepted(events, queued) + countAccepted(events, first); n != 0 {
		t.Fatalf("the restarted bridge wrote %d input_accepted events again", n)
	}
	if got := consumedIDs(t, h.stateDir); !slices.Equal(got, []string{first, queued}) {
		t.Fatalf("consumed prompts = %v, want %v", got, []string{first, queued})
	}
	if code := h2.stop(); code != ExitAgentExited {
		t.Fatalf("exit code %d", code)
	}
}

func TestRestartReportsRecoveredPromptQueuedBeforeCancel(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	active := prompt("block")
	active.InputId = "01950000-0000-7000-8000-000000000001"
	recovered := prompt("recovered synthetic follow-up")
	recovered.InputId = "01950000-0000-7000-8000-000000000002"
	h.write(active)
	h.write(recovered)
	seedEvent(t, h.stateDir, acceptedEvent(recovered.InputId))

	h.run()
	queuedAt := h.waitFor(0, "prompt_queued", func(e *sandcrewv1.BridgeEvent) bool {
		return e.GetPromptQueued().GetInputId() == recovered.InputId
	})
	accepted := h.waitAccepted(queuedAt, h.write(cancelTurnInput()))
	if events := h.events(); !events[accepted].GetInputAccepted().GetDroppedQueuedPrompts() ||
		countAccepted(events, recovered.InputId) != 0 {
		t.Fatal("expected a queue entry and drop without a repeated input acceptance")
	}
	h.waitKind(accepted, "turn_ended")
	h.waitInboxFile(recovered.InputId, false)
}

// TestCancelTurnDropsQueuedPromptForGood checks that a prompt that
// cancel_turn dropped is not delivered after a restart.
func TestCancelTurnDropsQueuedPromptForGood(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.run()
	idle := h.waitIdle()
	active := h.write(prompt("block"))
	working := h.waitState(idle, sandcrewv1.AgentActivity_AGENT_ACTIVITY_WORKING)
	queued := h.write(prompt("dropped"))
	h.waitAccepted(working, queued)
	h.waitInboxFile(active, false)
	cancel := h.write(&sandcrewv1.BridgeInput{Input: &sandcrewv1.BridgeInput_CancelTurn{CancelTurn: &sandcrewv1.CancelTurnInput{}}})
	accepted := h.waitAccepted(working, cancel)
	h.waitKind(accepted, "turn_ended")
	h.waitInboxFile(queued, false)
	if code := h.stop(); code != ExitAgentExited {
		t.Fatalf("exit code %d", code)
	}
	// The drop is recorded before the acceptance of the cancel.
	data, err := os.ReadFile(filepath.Join(h.stateDir, ConsumedFileName))
	if err != nil {
		t.Fatal(err)
	}
	if want := "drop " + cancel + " " + active + " " + queued + " end"; !slices.Contains(strings.Split(string(data), "\n"), want) {
		t.Fatalf("consumed.log lacks %q:\n%s", want, data)
	}

	h2 := h.restart()
	h2.run()
	h2.waitIdle()
	time.Sleep(50 * time.Millisecond)
	if got := h2.agent.promptOrderSnapshot(); len(got) != 0 {
		t.Fatalf("a prompt that cancel_turn dropped reached the agent after a restart: %v", got)
	}
}

// TestRestartKeepsTheDropOfAnAcceptedCancel covers the bridge ending after it
// accepted a cancel_turn with an unwritten active prompt and dropped queued
// prompts. None of those prompts run in the next bridge process.
// A drop record of a cancel that the log does not hold is ignored.
func TestRestartKeepsTheDropOfAnAcceptedCancel(t *testing.T) {
	t.Parallel()
	const (
		active    = "01950000-0000-7000-8000-000000000010"
		droppedA  = "01950000-0000-7000-8000-000000000011"
		droppedB  = "01950000-0000-7000-8000-000000000012"
		cancel    = "01950000-0000-7000-8000-000000000013"
		lateAfter = "01950000-0000-7000-8000-000000000014"
	)
	for _, tt := range []struct {
		name           string
		cancelAccepted bool
		want           []string
	}{
		{name: "accepted cancel", cancelAccepted: true, want: []string{"received queued after the cancel"}},
		{name: "cancel not accepted", want: []string{"received active", "received dropped b", "received queued after the cancel"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			h := newHarness(t)
			for id, text := range map[string]string{active: "active", droppedA: "dropped a", droppedB: "dropped b", lateAfter: "queued after the cancel"} {
				input := prompt(text)
				input.InputId = id
				h.write(input)
				seedEvent(t, h.stateDir, acceptedEvent(id))
			}
			if tt.cancelAccepted {
				h.write(&sandcrewv1.BridgeInput{InputId: cancel, Input: &sandcrewv1.BridgeInput_CancelTurn{CancelTurn: &sandcrewv1.CancelTurnInput{}}})
				seedEvent(t, h.stateDir, acceptedEvent(cancel))
			}
			// The first queued prompt has a separate consume record. The
			// active and second queued prompts depend on the drop record.
			ledger := droppedA + "\ndrop " + cancel + " " + active + " " + droppedA + " " + droppedB + " end\n"
			if err := os.WriteFile(filepath.Join(h.stateDir, ConsumedFileName), []byte(ledger), 0o600); err != nil {
				t.Fatal(err)
			}

			h.run()
			h.waitIdle()
			h.waitReceived(tt.want...)
			for _, id := range []string{active, droppedA, droppedB, lateAfter} {
				h.waitInboxFile(id, false)
			}
			time.Sleep(30 * time.Millisecond)
			if got := h.agent.promptOrderSnapshot(); !slices.Equal(got, tt.want) {
				t.Fatalf("prompts = %v, want %v", got, tt.want)
			}
		})
	}
}

// closingAfterWrite is an agent whose process ends right after the write of
// the session/prompt: InputClosed is true when sent runs, as for an agent that
// exits or a bridge that starts to stop after the agent received the prompt.
type closingAfterWrite struct {
	agent.Agent
	closed atomic.Bool
}

func (a *closingAfterWrite) Prompt(ctx context.Context, text string, sent func(bool), complete func(string, error)) {
	a.Agent.Prompt(ctx, text, func(written bool) {
		a.closed.Store(true)
		sent(written)
	}, complete)
}

func (a *closingAfterWrite) InputClosed() bool { return a.closed.Load() || a.Agent.InputClosed() }

// TestPromptIsConsumedWhenTheAgentClosesAfterTheWrite checks that the write
// outcome decides, not the liveness of the agent when the write callback runs.
func TestPromptIsConsumedWhenTheAgentClosesAfterTheWrite(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	start := h.cfg.StartAgent
	h.cfg.StartAgent = func(ctx context.Context, launch Launch) (agent.Agent, error) {
		a, err := start(ctx, launch)
		if err != nil {
			return nil, err
		}
		return &closingAfterWrite{Agent: a}, nil
	}
	h.run()
	idle := h.waitIdle()
	id := h.write(prompt("delivered, then the agent closed"))
	h.waitState(idle, sandcrewv1.AgentActivity_AGENT_ACTIVITY_WORKING)
	h.waitInboxFile(id, false)
	h.waitReceived("received delivered, then the agent closed")
	h.stop()
	if got := consumedIDs(t, h.stateDir); !slices.Equal(got, []string{id}) {
		t.Fatalf("consumed prompts = %v, want %v", got, []string{id})
	}
	// A restart delivers nothing again.
	h2 := h.restart()
	h2.run()
	h2.waitIdle()
	time.Sleep(50 * time.Millisecond)
	if got := h2.agent.promptOrderSnapshot(); len(got) != 0 {
		t.Fatalf("a delivered prompt reached the agent again: %v", got)
	}
}

// unwrittenPrompt is an agent whose session/prompt write fails.
type unwrittenPrompt struct{ agent.Agent }

func (unwrittenPrompt) Prompt(_ context.Context, _ string, sent func(bool), complete func(string, error)) {
	sent(false)
	complete("", acp.ErrClosed)
}

// TestPromptStaysWhenTheWriteFailed checks that a prompt whose write failed is
// not consumed: the next bridge process delivers it without a second
// input_accepted.
func TestPromptStaysWhenTheWriteFailed(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	start := h.cfg.StartAgent
	h.cfg.StartAgent = func(ctx context.Context, launch Launch) (agent.Agent, error) {
		a, err := start(ctx, launch)
		if err != nil {
			return nil, err
		}
		return unwrittenPrompt{a}, nil
	}
	h.run()
	idle := h.waitIdle()
	id := h.write(prompt("the write failed"))
	h.waitAccepted(idle, id)
	h.waitKind(idle, "turn_ended")
	h.stop()
	if !slices.Contains(inboxFiles(t, h.stateDir), id+".json") {
		t.Fatal("the bridge removed the file of a prompt that was not written")
	}
	if data, err := os.ReadFile(filepath.Join(h.stateDir, ConsumedFileName)); err == nil && strings.Contains(string(data), id) {
		t.Fatalf("an unwritten prompt is consumed: %s", data)
	}

	h2 := h.restart()
	h2.run()
	h2.waitIdle()
	h2.waitReceived("received the write failed")
	h2.waitInboxFile(id, false)
	if n := countAccepted(h2.events(), id); n != 0 {
		t.Fatalf("the restarted bridge wrote %d input_accepted events again", n)
	}
}

// TestRestartKeepsRejectedInputsRejected checks that a logged rejection is not
// treated as an acceptance: the repeated file is deleted without an effect.
func TestRestartKeepsRejectedInputsRejected(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	input := prompt("rejected earlier")
	input.InputId = "01950000-0000-7000-8000-000000000002"
	h.write(input)
	seedEvent(t, h.stateDir, &sandcrewv1.BridgeEvent{Event: &sandcrewv1.BridgeEvent_InputRejected{InputRejected: &sandcrewv1.InputRejected{
		InputId: input.InputId,
		Reason:  sandcrewv1.InputRejectionReason_INPUT_REJECTION_REASON_MALFORMED,
	}}})

	h.run()
	h.waitIdle()
	h.waitInboxFile(input.InputId, false)
	time.Sleep(50 * time.Millisecond)
	if got := h.agent.promptOrderSnapshot(); len(got) != 0 {
		t.Fatalf("a rejected input reached the agent: %v", got)
	}
	for _, e := range h.events() {
		if e.GetInputAccepted() != nil || e.GetInputRejected() != nil || e.GetUserMessageChunk() != nil {
			t.Fatalf("the rejected input had an effect: %v", e)
		}
	}
}

// TestPromptLedgerIgnoresPartialLines checks the crash recovery of
// consumed.log: a last line without its newline is ignored and ended before
// the next ID.
func TestPromptLedgerIgnoresPartialLines(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), ConsumedFileName)
	const first = "01950000-0000-7000-8000-000000000003"
	const second = "01950000-0000-7000-8000-000000000004"
	const third = "01950000-0000-7000-8000-000000000005"
	if err := os.WriteFile(path, []byte(first+"\n01950000-0000-7000"), 0o600); err != nil {
		t.Fatal(err)
	}
	l := openPromptLedger(path, slog.New(slog.DiscardHandler))
	if !l.Consumed(first) || l.Consumed(second) {
		t.Fatal("the ledger did not read the complete line only")
	}
	l.Consume(second)
	l.Consume(third)
	l.Close()
	reread := openPromptLedger(path, slog.New(slog.DiscardHandler))
	defer reread.Close()
	for _, id := range []string{first, second, third} {
		if !reread.Consumed(id) {
			t.Fatalf("%s is not consumed after a reopen", id)
		}
	}
}

// TestPromptLedgerRepairsAPartialWrite checks that a failed append, which can
// leave a fragment of an ID, does not join the next ID to the fragment.
func TestPromptLedgerRepairsAPartialWrite(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), ConsumedFileName)
	const first = "01950000-0000-7000-8000-000000000006"
	const failed = "01950000-0000-7000-8000-000000000007"
	const next = "01950000-0000-7000-8000-000000000008"
	l := openPromptLedger(path, slog.New(slog.DiscardHandler))
	l.Consume(first)
	// The next append fails after it wrote a fragment: leave a fragment
	// behind and break the open file.
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString(failed[:12]); err != nil {
		t.Fatal(err)
	}
	f.Close()
	l.file.Close()
	l.Consume(failed)
	l.Consume(next)
	l.Close()

	reread := openPromptLedger(path, slog.New(slog.DiscardHandler))
	defer reread.Close()
	if !reread.Consumed(first) || !reread.Consumed(next) {
		t.Fatal("the ledger lost an ID that followed a failed append")
	}
}

func TestPromptLedgerReadsDropRecords(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), ConsumedFileName)
	const (
		cancelOK   = "01950000-0000-7000-8000-000000000020"
		cancelNo   = "01950000-0000-7000-8000-000000000021"
		cancelTorn = "01950000-0000-7000-8000-000000000022"
		a          = "01950000-0000-7000-8000-000000000023"
		b          = "01950000-0000-7000-8000-000000000024"
		c          = "01950000-0000-7000-8000-000000000025"
	)
	l := openPromptLedger(path, slog.New(slog.DiscardHandler))
	l.RecordDrop(cancelOK, []string{a})
	l.RecordDrop(cancelNo, []string{b})
	l.RecordDrop(cancelOK, nil)
	l.Close()
	// A torn record has no end token and counts for nothing.
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString("drop " + cancelTorn + " " + c); err != nil {
		t.Fatal(err)
	}
	f.Close()

	reread := openPromptLedger(path, slog.New(slog.DiscardHandler))
	defer reread.Close()
	for _, id := range []string{a, b, c} {
		if reread.Consumed(id) {
			t.Fatalf("%s is consumed before the drops are applied", id)
		}
	}
	reread.ApplyDrops(func(id string) bool { return id == cancelOK || id == cancelTorn })
	if !reread.Consumed(a) || reread.Consumed(b) || reread.Consumed(c) {
		t.Fatalf("drops applied wrongly: a=%v b=%v c=%v", reread.Consumed(a), reread.Consumed(b), reread.Consumed(c))
	}
}

// TestPromptLedgerReadsALargeDropRecord checks that a drop record of a
// cancel_turn with a long queue, which is longer than the 64 KiB token limit
// of a bufio.Scanner, is read in full, and that the records around it
// survive: a record that the bridge wrote must always be readable.
func TestPromptLedgerReadsALargeDropRecord(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), ConsumedFileName)
	const (
		before = "01950000-0000-7000-8000-000000000030"
		after  = "01950000-0000-7000-8000-000000000031"
		cancel = "01950000-0000-7000-8000-000000000032"
	)
	// 2,000 IDs of 36 bytes and a space each: about 74 KB, over 64 KiB.
	dropped := make([]string, 0, 2000)
	for i := range 2000 {
		dropped = append(dropped, fmt.Sprintf("01950000-0000-7000-8000-%012d", 1000+i))
	}
	l := openPromptLedger(path, slog.New(slog.DiscardHandler))
	l.Consume(before)
	l.RecordDrop(cancel, dropped)
	l.Consume(after)
	l.Close()
	if info, err := os.Stat(path); err != nil || info.Size() <= 64*1024 {
		t.Fatalf("the record must exceed the old token limit: %v %v", info, err)
	}

	reread := openPromptLedger(path, slog.New(slog.DiscardHandler))
	defer reread.Close()
	if reread.unreadable {
		t.Fatal("the ledger is unreadable after a large drop record")
	}
	if !reread.Consumed(before) || !reread.Consumed(after) {
		t.Fatal("the ledger lost an ID around the large drop record")
	}
	if reread.Consumed(dropped[0]) {
		t.Fatal("a dropped prompt is consumed before the drop is applied")
	}
	reread.ApplyDrops(func(id string) bool { return id == cancel })
	for _, id := range []string{dropped[0], dropped[1000], dropped[len(dropped)-1]} {
		if !reread.Consumed(id) {
			t.Fatalf("%s of the large drop record is not consumed", id)
		}
	}
	if reread.Consumed("01950000-0000-7000-8000-999999999999") {
		t.Fatal("an unrelated prompt counts as consumed")
	}
}
