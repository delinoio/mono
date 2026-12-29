// SPDX-License-Identifier: Apache-2.0

package bridge

import (
	"bytes"
	"context"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/delinoio/mono/cmds/sandcrew-bridge/internal/agent"
	sandcrewv1 "github.com/delinoio/mono/protos/delino/sandcrew/v1"
)

// stalledPromptProcess is the process of the fake agent whose stdin holds the
// first session/prompt write until release, like a full pipe to the adapter.
// The transport stays open while the write waits.
type stalledPromptProcess struct {
	agent.Process
	stdin *stalledStdin
}

func (p stalledPromptProcess) Stdin() io.WriteCloser { return p.stdin }

type stalledStdin struct {
	io.WriteCloser
	// entered is closed when the held write starts.
	entered chan struct{}
	release chan struct{}
	closed  chan struct{}

	mu          sync.Mutex
	held        bool
	releaseOnce sync.Once
	closeOnce   sync.Once
}

func newStalledProcess(p agent.Process) stalledPromptProcess {
	return stalledPromptProcess{Process: p, stdin: &stalledStdin{
		WriteCloser: p.Stdin(),
		entered:     make(chan struct{}),
		release:     make(chan struct{}),
		closed:      make(chan struct{}),
	}}
}

func (s *stalledStdin) Write(p []byte) (int, error) {
	if bytes.Contains(p, []byte(`"session/prompt"`)) {
		s.mu.Lock()
		first := !s.held
		s.held = true
		s.mu.Unlock()
		if first {
			close(s.entered)
			select {
			case <-s.release:
			case <-s.closed:
				return 0, io.ErrClosedPipe
			}
		}
	}
	return s.WriteCloser.Write(p)
}

func (s *stalledStdin) Close() error {
	s.closeOnce.Do(func() { close(s.closed) })
	return s.WriteCloser.Close()
}

func (s *stalledStdin) releaseWrite() { s.releaseOnce.Do(func() { close(s.release) }) }

// useStalledPrompt makes the first session/prompt write of h stall and
// shortens the wait of cancel_turn for it.
func useStalledPrompt(h *harness, wait time.Duration) (*stalledStdin, *syncBuffer) {
	process := newStalledProcess(h.agent)
	h.cfg.StartAgent = func(_ context.Context, launch Launch) (agent.Agent, error) {
		h.launches = append(h.launches, launch)
		return agent.NewACPAgent(process, agent.ACPOptions{Handler: launch.Handler, ClientInfo: launch.ClientInfo, AuthMethodID: launch.AuthMethodID}), nil
	}
	h.cfg.PromptSentTimeout = wait
	var logs syncBuffer
	h.cfg.Logger = slog.New(slog.NewJSONHandler(&logs, nil))
	return process.stdin, &logs
}

func cancelTurnInput() *sandcrewv1.BridgeInput {
	return &sandcrewv1.BridgeInput{Input: &sandcrewv1.BridgeInput_CancelTurn{CancelTurn: &sandcrewv1.CancelTurnInput{}}}
}

func waitForLog(t *testing.T, logs *syncBuffer, text string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !strings.Contains(logs.String(), text) {
		if time.Now().After(deadline) {
			t.Fatalf("the bridge did not log %q", text)
		}
		time.Sleep(2 * time.Millisecond)
	}
}

func waitEntered(t *testing.T, stdin *stalledStdin) {
	t.Helper()
	select {
	case <-stdin.entered:
	case <-time.After(5 * time.Second):
		t.Fatal("the bridge did not write session/prompt")
	}
}

// TestCancelSurvivesAStalledPromptWrite expires the wait of cancel_turn while
// the session/prompt write is stalled on an open transport. The write then
// finishes: the agent must see the prompt followed by one cancel, without a
// second cancel input, and the queued prompt must not run.
func TestCancelSurvivesAStalledPromptWrite(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	stdin, logs := useStalledPrompt(h, 30*time.Millisecond)
	h.run()
	idle := h.waitIdle()

	h.write(prompt("block"))
	working := h.waitState(idle, sandcrewv1.AgentActivity_AGENT_ACTIVITY_WORKING)
	waitEntered(t, stdin)
	h.waitAccepted(working, h.write(prompt("dropped")))
	accepted := h.waitAccepted(working, h.write(cancelTurnInput()))
	waitForLog(t, logs, "session/cancel follows the prompt")

	// The write still waits: the agent received nothing of the turn, and the
	// turn is still active.
	time.Sleep(50 * time.Millisecond)
	methods, _, _, _, _ := h.agent.snapshot()
	if slices.Contains(methods, "session/prompt") || slices.Contains(methods, "session/cancel") {
		t.Fatalf("agent methods %v while the prompt write stalls", methods)
	}
	for _, e := range h.events()[accepted:] {
		if e.GetTurnEnded() != nil {
			t.Fatalf("the turn ended while the prompt write stalls: %v", e)
		}
	}

	stdin.releaseWrite()
	end := h.waitKind(accepted, "turn_ended")
	if reason := h.events()[end].GetTurnEnded().GetStopReason(); reason != sandcrewv1.StopReason_STOP_REASON_CANCELLED {
		t.Fatalf("stop reason %s", reason)
	}
	h.waitState(end, sandcrewv1.AgentActivity_AGENT_ACTIVITY_IDLE)
	requireNoDroppedPrompt(t, h)
	methods, _, _, _, _ = h.agent.snapshot()
	if got, want := methods[slices.Index(methods, "session/prompt"):], []string{"session/prompt", "session/cancel"}; !slices.Equal(got, want) {
		t.Fatalf("agent methods after the stall = %v, want %v", got, want)
	}
	h.checkLog()
}

// TestCancelDoesNotApplyToTheNextTurn checks the cancel of a stalled write
// against a later prompt: a prompt that arrives after the cancel is queued
// behind the canceled turn and starts after it. The cancel must reach the
// canceled turn only, so the later turn ends with end_turn.
func TestCancelDoesNotApplyToTheNextTurn(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	stdin, logs := useStalledPrompt(h, 30*time.Millisecond)
	h.run()
	idle := h.waitIdle()

	h.write(prompt("block"))
	working := h.waitState(idle, sandcrewv1.AgentActivity_AGENT_ACTIVITY_WORKING)
	waitEntered(t, stdin)
	accepted := h.waitAccepted(working, h.write(cancelTurnInput()))
	waitForLog(t, logs, "session/cancel follows the prompt")
	h.waitAccepted(working, h.write(prompt("next")))

	stdin.releaseWrite()
	end := h.waitKind(accepted, "turn_ended")
	if reason := h.events()[end].GetTurnEnded().GetStopReason(); reason != sandcrewv1.StopReason_STOP_REASON_CANCELLED {
		t.Fatalf("stop reason %s", reason)
	}
	second := h.waitKind(end+1, "turn_ended")
	if reason := h.events()[second].GetTurnEnded().GetStopReason(); reason != sandcrewv1.StopReason_STOP_REASON_END_TURN {
		t.Fatalf("the later turn ended with %s, want end_turn", reason)
	}
	h.waitState(second, sandcrewv1.AgentActivity_AGENT_ACTIVITY_IDLE)
	methods, _, _, _, _ := h.agent.snapshot()
	want := []string{"session/prompt", "session/cancel", "session/prompt"}
	if got := methods[slices.Index(methods, "session/prompt"):]; !slices.Equal(got, want) {
		t.Fatalf("agent methods = %v, want %v", got, want)
	}
	h.checkLog()
}

// TestCancelAfterTheWriteFinishedInTime keeps the order of a cancel whose
// prompt write finishes before the wait expires.
func TestCancelAfterTheWriteFinishedInTime(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	stdin, logs := useStalledPrompt(h, time.Minute)
	h.run()
	idle := h.waitIdle()

	h.write(prompt("block"))
	working := h.waitState(idle, sandcrewv1.AgentActivity_AGENT_ACTIVITY_WORKING)
	waitEntered(t, stdin)
	h.waitAccepted(working, h.write(prompt("dropped")))
	accepted := h.waitAccepted(working, h.write(cancelTurnInput()))
	stdin.releaseWrite()
	end := h.waitKind(accepted, "turn_ended")
	if reason := h.events()[end].GetTurnEnded().GetStopReason(); reason != sandcrewv1.StopReason_STOP_REASON_CANCELLED {
		t.Fatalf("stop reason %s", reason)
	}
	h.waitState(end, sandcrewv1.AgentActivity_AGENT_ACTIVITY_IDLE)
	requireNoDroppedPrompt(t, h)
	methods, _, _, _, _ := h.agent.snapshot()
	if got, want := methods[slices.Index(methods, "session/prompt"):], []string{"session/prompt", "session/cancel"}; !slices.Equal(got, want) {
		t.Fatalf("agent methods = %v, want %v", got, want)
	}
	if strings.Contains(logs.String(), "session/cancel follows the prompt") {
		t.Fatal("the wait expired although the write finished in time")
	}
	h.checkLog()
}

// TestRestartAfterAStalledPromptWrite closes the transport before the prompt
// can reach the adapter. Only a prompt without an accepted cancel can run in
// the next bridge process.
func TestRestartAfterAStalledPromptWrite(t *testing.T) {
	t.Parallel()

	for _, tt := range []struct {
		name   string
		cancel bool
		queue  bool
		want   []string
	}{
		{name: "uncanceled", want: []string{"received stalled", "received after restart"}},
		{name: "canceled", cancel: true, want: []string{"received after restart"}},
		{name: "canceled with queued prompt", cancel: true, queue: true, want: []string{"received after restart"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			h := newHarness(t)
			stdin, logs := useStalledPrompt(h, 30*time.Millisecond)
			h.run()
			idle := h.waitIdle()

			active := h.write(prompt("stalled"))
			working := h.waitState(idle, sandcrewv1.AgentActivity_AGENT_ACTIVITY_WORKING)
			waitEntered(t, stdin)
			var queued string
			if tt.queue {
				queued = h.write(prompt("dropped"))
				h.waitAccepted(working, queued)
			}
			if tt.cancel {
				h.waitAccepted(working, h.write(cancelTurnInput()))
				waitForLog(t, logs, "session/cancel follows the prompt")
			}

			h.agent.exit(9, "")
			if code := h.wait(); code != ExitAgentExited {
				t.Fatalf("exit code %d, want %d", code, ExitAgentExited)
			}
			methods, _, _, _, _ := h.agent.snapshot()
			if slices.Contains(methods, "session/cancel") || slices.Contains(methods, "session/prompt") {
				t.Fatalf("agent methods %v after the transport closed", methods)
			}
			h.waitInboxFile(active, true)
			h.checkLog()

			h2 := h.restart()
			h2.run()
			restarted := h2.waitIdle()
			// A later prompt confirms that the restarted bridge scanned the
			// inbox and is still accepting work.
			h2.waitInboxFile(active, false)
			if tt.queue {
				h2.waitInboxFile(queued, false)
			}
			accepted := h2.waitAccepted(restarted, h2.write(prompt("after restart")))
			started := h2.waitFor(accepted, "after restart prompt", func(e *sandcrewv1.BridgeEvent) bool {
				return e.GetUserMessageChunk().GetContent().GetText() == "after restart"
			})
			h2.waitKind(started+1, "turn_ended")
			if got := h2.agent.promptOrderSnapshot(); !slices.Equal(got, tt.want) {
				t.Fatalf("agent prompts = %v, want %v", got, tt.want)
			}
			if n := countAccepted(h2.events(), active); n != 0 {
				t.Fatalf("the restarted bridge wrote %d input_accepted events for the active prompt", n)
			}
		})
	}
}

func TestCancelWithAnUnavailablePromptLedger(t *testing.T) {
	t.Parallel()

	for _, tt := range []struct {
		name          string
		failAtStartup bool
	}{
		{name: "append failure"},
		{name: "unreadable at startup", failAtStartup: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			h := newHarness(t)
			stdin, _ := useStalledPrompt(h, 30*time.Millisecond)
			path := filepath.Join(h.stateDir, ConsumedFileName)
			blockLedger := func() {
				if err := os.Mkdir(path, 0o700); err != nil {
					t.Fatal(err)
				}
			}
			if tt.failAtStartup {
				blockLedger()
			}
			h.run()
			idle := h.waitIdle()
			if !tt.failAtStartup {
				blockLedger()
			}

			active := h.write(prompt("stalled"))
			waitEntered(t, stdin)
			queued := h.write(prompt("queued"))
			h.waitAccepted(idle, queued)
			cancel := h.write(cancelTurnInput())
			index := h.waitFor(idle, "disposition of cancel_turn "+cancel, func(e *sandcrewv1.BridgeEvent) bool {
				return e.GetInputAccepted().GetInputId() == cancel || e.GetInputRejected().GetInputId() == cancel
			})
			event := h.events()[index]
			if rejected := event.GetInputRejected(); rejected == nil || rejected.GetReason() != sandcrewv1.InputRejectionReason_INPUT_REJECTION_REASON_UNSPECIFIED {
				t.Fatalf("cancel_turn disposition with an unavailable ledger = %v, want rejection", event)
			}
			h.waitInboxFile(cancel, false)

			h.agent.exit(9, "")
			if code := h.wait(); code != ExitAgentExited {
				t.Fatalf("exit code %d, want %d", code, ExitAgentExited)
			}
			h.waitInboxFile(active, true)
			h.waitInboxFile(queued, true)
			h.checkLog()
			if err := os.Remove(path); err != nil {
				t.Fatal(err)
			}

			// The cancellation was rejected. Recovery can deliver both prompts
			// when the storage is available again.
			h2 := h.restart()
			h2.run()
			h2.waitReceived("received stalled", "received queued")
			h2.waitInboxFile(active, false)
			h2.waitInboxFile(queued, false)
		})
	}
}

func requireNoDroppedPrompt(t *testing.T, h *harness) {
	t.Helper()
	time.Sleep(30 * time.Millisecond)
	for _, e := range h.events() {
		if e.GetUserMessageChunk().GetContent().GetText() == "dropped" {
			t.Fatal("a queued prompt ran after cancel_turn")
		}
	}
	if order := h.agent.promptOrderSnapshot(); slices.Contains(order, "received dropped") {
		t.Fatalf("the agent received the dropped prompt: %v", order)
	}
}
