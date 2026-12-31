// SPDX-License-Identifier: Apache-2.0

package bridge

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/delinoio/mono/cmds/sandcrew-bridge/internal/agent"
	sandcrewv1 "github.com/delinoio/mono/protos/delino/sandcrew/v1"
)

func TestPromptResultRequiresStopReason(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		prompt string
		reason sandcrewv1.StopReason
	}{
		{"null result", sandcrewv1.StopReason_STOP_REASON_UNSPECIFIED},
		{"missing stop reason", sandcrewv1.StopReason_STOP_REASON_UNSPECIFIED},
		{"null stop reason", sandcrewv1.StopReason_STOP_REASON_UNSPECIFIED},
		{"empty stop reason", sandcrewv1.StopReason_STOP_REASON_UNSPECIFIED},
		{"valid stop reason", sandcrewv1.StopReason_STOP_REASON_END_TURN},
	} {
		t.Run(tc.prompt, func(t *testing.T) {
			t.Parallel()

			h := newHarness(t)
			h.run()
			idle := h.waitIdle()
			h.write(prompt(tc.prompt))
			working := h.waitState(idle+1, sandcrewv1.AgentActivity_AGENT_ACTIVITY_WORKING)
			end := h.waitKind(working+1, "turn_ended")
			nextIdle := h.waitState(end+1, sandcrewv1.AgentActivity_AGENT_ACTIVITY_IDLE)
			events := h.events()
			want := []string{"turn_ended", "session_state"}
			if tc.reason == sandcrewv1.StopReason_STOP_REASON_UNSPECIFIED {
				want = append([]string{"bridge_error"}, want...)
			}
			if got := kinds(events[working+1 : nextIdle+1]); !slices.Equal(got, want) {
				t.Fatalf("events after WORKING = %v, want %v", got, want)
			}
			if tc.reason == sandcrewv1.StopReason_STOP_REASON_UNSPECIFIED {
				diagnostic := events[working+1].GetBridgeError()
				if diagnostic.GetKind() != sandcrewv1.BridgeErrorKind_BRIDGE_ERROR_KIND_ACP_PROTOCOL_ERROR ||
					diagnostic.GetMessage() != "session/prompt failed: the request failed" {
					t.Fatalf("unexpected bridge error: %v", diagnostic)
				}
			}
			if got := events[end].GetTurnEnded().GetStopReason(); got != tc.reason {
				t.Fatalf("stop reason = %s, want %s", got, tc.reason)
			}
			h.checkLog()
		})
	}
}

// TestFailedPromptReplyIsReportedOnce checks that a malformed reply, which the
// connection reports itself, and a JSON-RPC error reply each yield one protocol
// error before the turn ends.
func TestFailedPromptReplyIsReportedOnce(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		prompt  string
		message string
	}{
		{"reply without outcome", "acp: response to request "},
		{"reply without jsonrpc", "acp: message without jsonrpc 2.0"},
		{"reply with wrong jsonrpc", "acp: message without jsonrpc 2.0"},
		{"error reply", "session/prompt failed: JSON-RPC error -32603"},
	} {
		t.Run(tc.prompt, func(t *testing.T) {
			t.Parallel()

			h := newHarness(t)
			h.run()
			idle := h.waitIdle()
			h.write(prompt(tc.prompt))
			working := h.waitState(idle+1, sandcrewv1.AgentActivity_AGENT_ACTIVITY_WORKING)
			end := h.waitKind(working+1, "turn_ended")
			nextIdle := h.waitState(end+1, sandcrewv1.AgentActivity_AGENT_ACTIVITY_IDLE)
			events := h.events()
			want := []string{"bridge_error", "turn_ended", "session_state"}
			if got := kinds(events[working+1 : nextIdle+1]); !slices.Equal(got, want) {
				t.Fatalf("events after WORKING = %v, want %v", got, want)
			}
			diagnostic := events[working+1].GetBridgeError()
			if diagnostic.GetKind() != sandcrewv1.BridgeErrorKind_BRIDGE_ERROR_KIND_ACP_PROTOCOL_ERROR ||
				!strings.HasPrefix(diagnostic.GetMessage(), tc.message) {
				t.Fatalf("unexpected bridge error: %v", diagnostic)
			}
			h.checkLog()
		})
	}
}

func TestPromptDuringTurnIsQueued(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.run()
	idle := h.waitIdle()
	first := h.write(prompt("wait"))
	h.waitState(idle, sandcrewv1.AgentActivity_AGENT_ACTIVITY_WORKING)
	// The agent holds the first response until release is closed.
	deadline := time.Now().Add(5 * time.Second)
	for len(h.agent.promptOrderSnapshot()) == 0 {
		if time.Now().After(deadline) {
			t.Fatal("the agent received no session/prompt")
		}
		time.Sleep(2 * time.Millisecond)
	}
	second := h.write(prompt("second"))
	accepted := h.waitAccepted(idle, second)
	h.waitFor(accepted, "prompt_queued", func(e *sandcrewv1.BridgeEvent) bool {
		return e.GetPromptQueued().GetInputId() == second
	})
	// The queued prompt is not sent before the first turn ends. Check the
	// requests of the agent, not the events: the bridge could send the
	// request early and emit its event later.
	time.Sleep(30 * time.Millisecond)
	if got, want := h.agent.promptOrderSnapshot(), []string{"received wait"}; !slices.Equal(got, want) {
		t.Fatalf("prompt order while the first turn is held = %v, want %v", got, want)
	}
	close(h.agent.release)
	firstEnd := h.waitKind(accepted, "turn_ended")
	secondChunk := h.waitFor(firstEnd, "second prompt", func(e *sandcrewv1.BridgeEvent) bool {
		return e.GetUserMessageChunk().GetContent().GetText() == "second"
	})
	if got := h.events()[secondChunk].GetUserMessageChunk().GetPromptInputId(); got != second {
		t.Fatalf("started input ID %q, want %q", got, second)
	}
	h.waitFor(secondChunk, "second answer", func(e *sandcrewv1.BridgeEvent) bool {
		return e.GetAgentMessageChunk().GetContent().GetText() == "echo: second"
	})
	secondEnd := h.waitKind(secondChunk, "turn_ended")
	h.waitState(secondEnd, sandcrewv1.AgentActivity_AGENT_ACTIVITY_IDLE)
	wantOrder := []string{"received wait", "completed wait", "received second"}
	if got := h.agent.promptOrderSnapshot(); !slices.Equal(got, wantOrder) {
		t.Fatalf("prompt order = %v, want %v", got, wantOrder)
	}
	// Between the turns the bridge stays WORKING: no IDLE before the
	// second turn starts.
	for _, e := range h.events()[firstEnd:secondChunk] {
		if e.GetSessionState().GetState() == sandcrewv1.AgentActivity_AGENT_ACTIVITY_IDLE {
			t.Fatal("IDLE between a turn and a queued prompt")
		}
	}
	h.waitAccepted(0, first)
	h.checkLog()
}

func TestMalformedPromptReplyStartsQueuedPrompt(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.run()
	idle := h.waitIdle()
	first := h.write(prompt("held reply without jsonrpc"))
	working := h.waitState(idle+1, sandcrewv1.AgentActivity_AGENT_ACTIVITY_WORKING)
	deadline := time.Now().Add(5 * time.Second)
	for len(h.agent.promptOrderSnapshot()) == 0 {
		if time.Now().After(deadline) {
			t.Fatal("the agent received no session/prompt")
		}
		time.Sleep(2 * time.Millisecond)
	}
	second := h.write(prompt("second"))
	accepted := h.waitAccepted(working, second)
	h.waitFor(accepted, "prompt_queued", func(e *sandcrewv1.BridgeEvent) bool {
		return e.GetPromptQueued().GetInputId() == second
	})
	time.Sleep(30 * time.Millisecond)
	if got, want := h.agent.promptOrderSnapshot(), []string{"received held reply without jsonrpc"}; !slices.Equal(got, want) {
		t.Fatalf("prompt order while the first turn is held = %v, want %v", got, want)
	}
	close(h.agent.release)
	firstEnd := h.waitKind(accepted, "turn_ended")
	secondChunk := h.waitFor(firstEnd+1, "second prompt", func(e *sandcrewv1.BridgeEvent) bool {
		return e.GetUserMessageChunk().GetContent().GetText() == "second"
	})
	if got := h.events()[secondChunk].GetUserMessageChunk().GetPromptInputId(); got != second {
		t.Fatalf("started input ID %q, want %q", got, second)
	}
	h.waitFor(secondChunk, "second answer", func(e *sandcrewv1.BridgeEvent) bool {
		return e.GetAgentMessageChunk().GetContent().GetText() == "echo: second"
	})
	secondEnd := h.waitKind(secondChunk, "turn_ended")
	h.waitState(secondEnd, sandcrewv1.AgentActivity_AGENT_ACTIVITY_IDLE)
	events := h.events()
	if reason := events[firstEnd].GetTurnEnded().GetStopReason(); reason != sandcrewv1.StopReason_STOP_REASON_UNSPECIFIED {
		t.Fatalf("first stop reason = %s, want unspecified", reason)
	}
	errorsSeen := 0
	for i, e := range events[:secondEnd+1] {
		if e.GetBridgeError() == nil {
			continue
		}
		errorsSeen++
		if i >= firstEnd {
			t.Fatalf("protocol error after the first turn ended: %v", e)
		}
		diagnostic := e.GetBridgeError()
		if diagnostic.GetKind() != sandcrewv1.BridgeErrorKind_BRIDGE_ERROR_KIND_ACP_PROTOCOL_ERROR ||
			diagnostic.GetMessage() != "acp: message without jsonrpc 2.0" {
			t.Fatalf("unexpected bridge error: %v", diagnostic)
		}
	}
	if errorsSeen != 1 {
		t.Fatalf("protocol error count = %d, want 1", errorsSeen)
	}
	for _, e := range events[firstEnd:secondChunk] {
		if e.GetSessionState().GetState() == sandcrewv1.AgentActivity_AGENT_ACTIVITY_IDLE {
			t.Fatal("IDLE between a turn and a queued prompt")
		}
	}
	if got, want := h.agent.promptOrderSnapshot(), []string{"received held reply without jsonrpc", "received second"}; !slices.Equal(got, want) {
		t.Fatalf("prompt order = %v, want %v", got, want)
	}
	h.waitAccepted(0, first)
	h.checkLog()
}

func TestCancelTurn(t *testing.T) {
	t.Parallel()
	h := newHarness(t, askMode)
	h.run()
	idle := h.waitIdle()
	cancelInput := func() string {
		return h.write(&sandcrewv1.BridgeInput{Input: &sandcrewv1.BridgeInput_CancelTurn{CancelTurn: &sandcrewv1.CancelTurnInput{}}})
	}
	h.waitRejected(idle, cancelInput(), sandcrewv1.InputRejectionReason_INPUT_REJECTION_REASON_NO_ACTIVE_TURN)

	// A blocked turn with a queued prompt.
	h.write(prompt("block"))
	working := h.waitState(idle, sandcrewv1.AgentActivity_AGENT_ACTIVITY_WORKING)
	queued := h.write(prompt("dropped"))
	queuedAt := h.waitFor(working, "prompt_queued", func(e *sandcrewv1.BridgeEvent) bool {
		return e.GetPromptQueued().GetInputId() == queued
	})
	accepted := h.waitAccepted(queuedAt, cancelInput())
	if !h.events()[accepted].GetInputAccepted().GetDroppedQueuedPrompts() {
		t.Fatal("cancel acceptance did not report the queue drop")
	}
	h.agent.waitCancelled(t)
	end := h.waitKind(accepted, "turn_ended")
	if reason := h.events()[end].GetTurnEnded().GetStopReason(); reason != sandcrewv1.StopReason_STOP_REASON_CANCELLED {
		t.Fatalf("stop reason %s", reason)
	}
	idle = h.waitState(end, sandcrewv1.AgentActivity_AGENT_ACTIVITY_IDLE)
	time.Sleep(30 * time.Millisecond)
	for _, e := range h.events()[accepted:] {
		if e.GetUserMessageChunk().GetContent().GetText() == "dropped" {
			t.Fatal("a queued prompt ran after cancel_turn")
		}
	}

	// A pending ASK-mode permission request is answered with cancelled.
	h.write(prompt("permission"))
	request := h.waitKind(idle, "permission_request")
	h.waitState(request, sandcrewv1.AgentActivity_AGENT_ACTIVITY_WAITING_FOR_PERMISSION)
	accepted = h.waitAccepted(request, cancelInput())
	response := h.waitKind(accepted, "permission_response")
	if resp := h.events()[response].GetPermissionResponse(); resp.GetOutcome() != sandcrewv1.PermissionOutcome_PERMISSION_OUTCOME_CANCELLED || resp.GetOptionId() != "" {
		t.Fatalf("permission_response %v", resp)
	}
	end = h.waitKind(response, "turn_ended")
	if reason := h.events()[end].GetTurnEnded().GetStopReason(); reason != sandcrewv1.StopReason_STOP_REASON_CANCELLED {
		t.Fatalf("stop reason %s", reason)
	}
	_, _, _, _, permissions := h.agent.snapshot()
	if fmt.Sprint(permissions) != "[map[outcome:map[outcome:cancelled]]]" {
		t.Fatalf("agent received %v", permissions)
	}
	h.checkLog()
}

// TestDuplicateCancelTurnEndsOnlyTheActivePrompt checks that the fake ACP
// agent receives a repeated session/cancel for the active prompt and that the
// repeat does not leak into the next prompt.
func TestDuplicateCancelTurnEndsOnlyTheActivePrompt(t *testing.T) {
	t.Parallel()
	h := newHarness(t, askMode)
	h.run()
	idle := h.waitIdle()
	cancelInput := func() string {
		return h.write(&sandcrewv1.BridgeInput{Input: &sandcrewv1.BridgeInput_CancelTurn{CancelTurn: &sandcrewv1.CancelTurnInput{}}})
	}
	countMethods := func(method string) int {
		methods, _, _, _, _ := h.agent.snapshot()
		return len(slices.DeleteFunc(slices.Clone(methods), func(m string) bool { return m != method }))
	}
	requireStillActive := func(from int, reason string) {
		t.Helper()
		time.Sleep(100 * time.Millisecond)
		for _, e := range h.events()[from:] {
			if e.GetTurnEnded() != nil {
				t.Fatalf("%s: %v", reason, e)
			}
		}
	}

	// The first prompt ends only after the fake receives two cancels, so the
	// bridge accepts and forwards the second one while the turn is active.
	h.write(prompt(blockUntilTwoCancelsPrompt))
	working := h.waitState(idle, sandcrewv1.AgentActivity_AGENT_ACTIVITY_WORKING)
	h.waitAccepted(working, cancelInput())
	h.agent.waitCancelled(t)
	requireStillActive(working, "the first prompt ended after one cancel")
	h.waitAccepted(working, cancelInput())
	end := h.waitKind(working, "turn_ended")
	if reason := h.events()[end].GetTurnEnded().GetStopReason(); reason != sandcrewv1.StopReason_STOP_REASON_CANCELLED {
		t.Fatalf("stop reason %s", reason)
	}
	if got := countMethods("session/cancel"); got != 2 {
		t.Fatalf("the first prompt received %d session/cancel notifications, want 2", got)
	}
	idle = h.waitState(end, sandcrewv1.AgentActivity_AGENT_ACTIVITY_IDLE)

	// The next prompt stays pending: the earlier cancels must not end it.
	h.write(prompt("block"))
	working = h.waitState(idle, sandcrewv1.AgentActivity_AGENT_ACTIVITY_WORKING)
	requireStillActive(working, "the second prompt ended without its own cancel")
	cancelsBefore := countMethods("session/cancel")
	accepted := h.waitAccepted(working, cancelInput())
	end = h.waitKind(accepted, "turn_ended")
	if reason := h.events()[end].GetTurnEnded().GetStopReason(); reason != sandcrewv1.StopReason_STOP_REASON_CANCELLED {
		t.Fatalf("stop reason %s", reason)
	}
	if got := countMethods("session/cancel"); got <= cancelsBefore {
		t.Fatalf("the second prompt ended without a new session/cancel (%d, was %d)", got, cancelsBefore)
	}
	h.checkLog()
}

// slowPrompt delays the start of each prompt, like a goroutine that the
// scheduler runs late.
type slowPrompt struct{ agent.Agent }

func (s slowPrompt) Prompt(ctx context.Context, text string, sent func(bool), complete func(string, error)) {
	go func() {
		time.Sleep(50 * time.Millisecond)
		s.Agent.Prompt(ctx, text, sent, complete)
	}()
}

func TestCancelInTheSameScanFollowsThePrompt(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	start := h.cfg.StartAgent
	h.cfg.StartAgent = func(ctx context.Context, launch Launch) (agent.Agent, error) {
		a, err := start(ctx, launch)
		if err != nil {
			return nil, err
		}
		return slowPrompt{a}, nil
	}
	// Both files wait in the inbox, so one scan handles them.
	h.write(prompt("block"))
	h.write(&sandcrewv1.BridgeInput{Input: &sandcrewv1.BridgeInput_CancelTurn{CancelTurn: &sandcrewv1.CancelTurnInput{}}})
	h.run()
	end := h.waitKind(0, "turn_ended")
	if reason := h.events()[end].GetTurnEnded().GetStopReason(); reason != sandcrewv1.StopReason_STOP_REASON_CANCELLED {
		t.Fatalf("stop reason %s", reason)
	}
	methods, _, _, _, _ := h.agent.snapshot()
	promptAt, cancelAt := slices.Index(methods, "session/prompt"), slices.Index(methods, "session/cancel")
	if promptAt < 0 || cancelAt < promptAt {
		t.Fatalf("agent methods %v: session/cancel must follow session/prompt", methods)
	}
	h.waitState(end, sandcrewv1.AgentActivity_AGENT_ACTIVITY_IDLE)
	h.checkLog()
}
