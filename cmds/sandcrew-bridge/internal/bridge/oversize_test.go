// SPDX-License-Identifier: Apache-2.0

package bridge

import (
	"encoding/json"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/delinoio/mono/cmds/sandcrew-bridge/internal/eventlog"
	sandcrewv1 "github.com/delinoio/mono/protos/delino/sandcrew/v1"
)

// checkLineLimit fails the test when a line of the event log or of stdout is
// longer than the line limit of the collector. checkLog then proves that
// stdout and the log hold the same lines with contiguous sequence numbers.
func (h *harness) checkLineLimit() {
	h.t.Helper()
	h.checkLog()
	stdoutLogged, logLines := h.loggedLines()
	longest := 0
	for i, line := range slices.Concat(stdoutLogged, logLines) {
		if len(line) > eventlog.MaxLineBytes {
			h.t.Fatalf("line %d has %d bytes, limit %d", i, len(line), eventlog.MaxLineBytes)
		}
		longest = max(longest, len(line))
	}
	h.t.Logf("%d log lines, longest line %d bytes, limit %d bytes", len(logLines), longest, eventlog.MaxLineBytes)
}

// waitTurnEnded waits until the only turn of the test ended and the session
// is idle again. It scans stdout as text instead of decoding every event
// again at each poll, because the events of these tests have several
// megabytes and the race detector slows a decode down.
func (h *harness) waitTurnEnded() {
	h.t.Helper()
	deadline := time.Now().Add(60 * time.Second)
	for time.Now().Before(deadline) {
		out := h.stdout.String()
		last := out[strings.LastIndex(strings.TrimSuffix(out, "\n"), "\n")+1:]
		if strings.Count(out, `"turnEnded"`) == 1 && strings.Contains(last, `"sessionState":{"state":"AGENT_ACTIVITY_IDLE"}`) {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	h.t.Fatal("the turn did not end")
}

func TestOversizeEventsAreBoundedBeforeTheyAreLogged(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.run()
	idle := h.waitIdle()
	h.write(prompt("oversize output"))
	h.waitTurnEnded()
	events := h.events()[idle+1:]
	want := []string{
		"input_accepted", "user_message_chunk", "session_state",
		"tool_call", "tool_call_update", "agent_message_chunk", "agent_thought_chunk", "agent_message_chunk",
		"turn_ended", "session_state",
	}
	if got := kinds(events); !slices.Equal(got, want) {
		t.Fatalf("events %v, want %v", got, want)
	}
	// A tool call below the limit stays unchanged.
	if got := events[3].GetToolCall().GetRawInput(); got != `{"cmd":"cat big"}` {
		t.Fatalf("raw input %q", got)
	}
	update := events[4].GetToolCallUpdate()
	if update.GetToolCallId() != "big-1" || update.GetStatus() != sandcrewv1.ToolCallStatus_TOOL_CALL_STATUS_COMPLETED {
		t.Fatalf("tool call update identity %v", update.GetToolCallId())
	}
	// The JSON text of the output becomes a small valid JSON object.
	if got := update.GetRawOutput(); got != `{"sandcrew_truncated":{"original_bytes":3145738}}` {
		t.Fatalf("raw output %q", got)
	}
	text := update.GetContent().GetItems()[0].GetBlock().GetText()
	if !strings.HasPrefix(text, "bbbb") || !strings.HasSuffix(text, "bytes omitted]") || len(text) > 1<<20+64 {
		t.Fatalf("tool content has %d bytes, ends %q", len(text), text[max(0, len(text)-40):])
	}
	// A cut keeps whole characters: the text is valid UTF-8.
	message := events[5].GetAgentMessageChunk().GetContent().GetText()
	if !strings.HasPrefix(message, "\u00e9\u00e9") || !strings.HasSuffix(message, "bytes omitted]") {
		t.Fatalf("agent message %d bytes", len(message))
	}
	// Control characters grow to six bytes each in JSON, so only a smaller
	// cap than the first one fits the line.
	thought := events[6].GetAgentThoughtChunk().GetContent().GetText()
	if !strings.HasSuffix(thought, "bytes omitted]") || len(thought) >= 1<<20 {
		t.Fatalf("agent thought %d bytes", len(thought))
	}
	if events[7].GetAgentMessageChunk().GetContent().GetText() != "after" {
		t.Fatalf("after chunk %v", events[7])
	}
	if code := h.stop(); code == ExitEventLogFailed {
		t.Fatalf("exit code %d", code)
	}
	h.checkLineLimit()
}

func TestUnboundableEventBecomesAProtocolError(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.run()
	idle := h.waitIdle()
	h.write(prompt("oversize unboundable event"))
	h.waitTurnEnded()
	events := h.events()[idle+1:]
	want := []string{
		"input_accepted", "user_message_chunk", "session_state",
		"bridge_error", "agent_message_chunk", "turn_ended", "session_state",
	}
	if got := kinds(events); !slices.Equal(got, want) {
		t.Fatalf("events %v, want %v", got, want)
	}
	failure := events[3].GetBridgeError()
	if failure.GetKind() != sandcrewv1.BridgeErrorKind_BRIDGE_ERROR_KIND_ACP_PROTOCOL_ERROR || failure.GetMessage() != "agent event exceeded the event line limit" {
		t.Fatalf("bridge error %v", failure)
	}
	if code := h.stop(); code == ExitEventLogFailed {
		t.Fatalf("exit code %d", code)
	}
	h.checkLineLimit()
}

// The warning of a dropped event names the original line size, which the
// operator needs to see how far over the limit the event was. The record holds
// no event content.
func TestDroppedEventWarningIncludesTheOriginalLineSize(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	var logs syncBuffer
	h.cfg.Logger = slog.New(slog.NewJSONHandler(&logs, nil))
	h.run()
	h.waitIdle()
	h.write(prompt("oversize unboundable event"))
	h.waitTurnEnded()
	h.stop()
	var records []map[string]any
	for _, line := range strings.Split(strings.TrimSpace(logs.String()), "\n") {
		var record map[string]any
		if err := json.Unmarshal([]byte(line), &record); err != nil {
			t.Fatalf("log line %q: %v", line, err)
		}
		if record["error_kind"] == "EVENT_LINE_TOO_LONG" {
			records = append(records, record)
		}
	}
	if len(records) != 1 {
		t.Fatalf("%d EVENT_LINE_TOO_LONG records, want 1", len(records))
	}
	record := records[0]
	original, ok := record["original_line_bytes"].(float64)
	if !ok || original <= eventlog.MaxLineBytes {
		t.Fatalf("original_line_bytes = %v, want a number over %d", record["original_line_bytes"], eventlog.MaxLineBytes)
	}
	if record["event_kind"] != "plan" || record["line_limit_bytes"] != float64(eventlog.MaxLineBytes) {
		t.Fatalf("record %v", record)
	}
	if _, ok := record["sequence"]; ok {
		t.Fatalf("a dropped event has no sequence, record %v", record)
	}
}

// In ASK mode, a permission request whose event cannot fit the line limit even
// when bounded is never published, so nobody can answer it. The bridge must
// settle it as cancelled, without a waiting state, a pending request or a
// permission_response, and the turn ends without a cancel_turn input. The same
// holds in AUTO_APPROVE, which still allows the request but records no
// response for an unpublished request.
func TestUnpublishablePermissionRequestDoesNotWaitForAnAnswer(t *testing.T) {
	t.Parallel()
	for name, mode := range map[string]harnessOption{"ask": askMode, "auto-approve": nil} {
		t.Run(name, func(t *testing.T) {
			var options []harnessOption
			if mode != nil {
				options = append(options, mode)
			}
			h := newHarness(t, options...)
			h.run()
			idle := h.waitIdle()
			h.write(prompt("oversize permission"))
			h.waitTurnEnded()
			events := h.events()[idle+1:]
			want := []string{
				"input_accepted", "user_message_chunk", "session_state",
				"bridge_error", "turn_ended", "session_state",
			}
			if got := kinds(events); !slices.Equal(got, want) {
				t.Fatalf("events %v, want %v", got, want)
			}
			if events[3].GetBridgeError().GetMessage() != "agent event exceeded the event line limit" {
				t.Fatalf("bridge error %v", events[3])
			}
			wantOutcome := "[map[outcome:map[outcome:cancelled]]]"
			if mode == nil {
				wantOutcome = "[map[outcome:map[optionId:once outcome:selected]]]"
			}
			_, _, _, _, permissions := h.agent.snapshot()
			if got := fmt.Sprint(permissions); got != wantOutcome {
				t.Fatalf("agent received %s, want %s", got, wantOutcome)
			}
			if code := h.stop(); code == ExitEventLogFailed {
				t.Fatalf("exit code %d", code)
			}
			h.checkLineLimit()
		})
	}
}
