// SPDX-License-Identifier: Apache-2.0

package bridge

import (
	"bytes"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"google.golang.org/protobuf/encoding/protojson"

	"github.com/delinoio/mono/cmds/sandcrew-bridge/internal/eventlog"
	"github.com/delinoio/mono/cmds/sandcrew-bridge/internal/inbox"
	"github.com/delinoio/mono/go/uuidv7"
	sandcrewv1 "github.com/delinoio/mono/protos/delino/sandcrew/v1"
)

func TestInputsAreDeliveredAtMostOnce(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	var logs syncBuffer
	h.cfg.Logger = slog.New(slog.NewJSONHandler(&logs, nil))
	h.run()
	idle := h.waitIdle()

	const marker = "synthetic-inbox-parse-marker"
	malformed, _ := uuidv7.NewString()
	h.writeRaw(malformed+".json", []byte(`{"prompt":"`+marker+`"}`))
	h.waitRejected(idle, malformed, sandcrewv1.InputRejectionReason_INPUT_REJECTION_REASON_MALFORMED)
	diagnostics := logs.String()
	if strings.Contains(diagnostics, marker) || !strings.Contains(diagnostics, malformed) ||
		!strings.Contains(diagnostics, "malformed inbox file: invalid protobuf JSON") {
		t.Fatal("expected a fixed parse diagnostic with the input ID and without the malformed token")
	}

	large, _ := uuidv7.NewString()
	h.writeRaw(large+".json", bytes.Repeat([]byte(" "), 1<<20+1))
	h.waitRejected(idle, large, sandcrewv1.InputRejectionReason_INPUT_REJECTION_REASON_MALFORMED)

	unsupported := h.write(&sandcrewv1.BridgeInput{})
	h.waitRejected(idle, unsupported, sandcrewv1.InputRejectionReason_INPUT_REJECTION_REASON_UNSUPPORTED)

	mismatched, _ := uuidv7.NewString()
	other, _ := uuidv7.NewString()
	data, _ := protojson.Marshal(&sandcrewv1.BridgeInput{InputId: other, Input: &sandcrewv1.BridgeInput_Prompt{Prompt: &sandcrewv1.PromptInput{Text: "x"}}})
	h.writeRaw(mismatched+".json", data)
	h.waitRejected(idle, mismatched, sandcrewv1.InputRejectionReason_INPUT_REJECTION_REASON_MALFORMED)

	empty := h.write(prompt(""))
	h.waitRejected(idle, empty, sandcrewv1.InputRejectionReason_INPUT_REJECTION_REASON_MALFORMED)

	// Other names are ignored and stay.
	h.writeRaw("notes.txt", []byte("x"))
	h.writeRaw("not-a-uuid.json", []byte("{}"))

	input := prompt("once")
	id := h.write(input)
	end := h.waitKind(h.waitAccepted(idle, id), "turn_ended")
	h.waitState(end, sandcrewv1.AgentActivity_AGENT_ACTIVITY_IDLE)
	before := len(h.events())
	// A repeated write of the same input is deleted without an event.
	h.write(input)
	deadline := time.Now().Add(5 * time.Second)
	for slices.Contains(inboxFiles(t, h.stateDir), id+".json") {
		if time.Now().After(deadline) {
			t.Fatal("the repeated input was not deleted")
		}
		time.Sleep(2 * time.Millisecond)
	}
	if after := len(h.events()); after != before {
		t.Fatalf("a repeated input wrote %v", kinds(h.events()[before:]))
	}
	files := inboxFiles(t, h.stateDir)
	slices.Sort(files)
	if !slices.Equal(files, []string{"not-a-uuid.json", "notes.txt"}) {
		t.Fatalf("inbox files %v", files)
	}
	h.checkLog()
}

func TestInboxReadFailureRetriesInOrder(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("file mode bits do not control read access on Windows")
	}

	h := newHarness(t)
	var logs syncBuffer
	h.cfg.Logger = slog.New(slog.NewJSONHandler(&logs, nil))
	first := prompt("first after retry")
	first.InputId = "0190f3c4-0000-7000-8000-000000000001"
	second := prompt("second after retry")
	second.InputId = "0190f3c4-0000-7000-8000-000000000002"
	h.write(second)
	h.write(first)
	path := filepath.Join(h.stateDir, InboxDirName, first.InputId+".json")
	if err := os.Chmod(path, 0); err != nil {
		t.Fatal(err)
	}
	if _, err := os.ReadFile(path); !errors.Is(err, os.ErrPermission) {
		t.Skipf("test needs a file mode that denies read access, got %v", err)
	}

	h.run()
	deadline := time.Now().Add(5 * time.Second)
	for !strings.Contains(logs.String(), "inbox read failed; will retry") {
		if time.Now().After(deadline) {
			t.Fatal("the bridge did not report the inbox read failure")
		}
		time.Sleep(2 * time.Millisecond)
	}
	for _, e := range h.events() {
		if e.GetInputAccepted() != nil || e.GetInputRejected() != nil {
			t.Fatalf("the blocked scan recorded a terminal input event: %v", e)
		}
	}
	if files := inboxFiles(t, h.stateDir); !slices.Equal(files, []string{first.InputId + ".json", second.InputId + ".json"}) {
		t.Fatalf("blocked inbox files = %v, want both files", files)
	}
	h.checkLog()

	if err := os.Chmod(path, 0o600); err != nil {
		t.Fatal(err)
	}
	accepted := h.waitAccepted(h.waitAccepted(0, first.InputId)+1, second.InputId)
	reply := h.waitFor(accepted, "second prompt reply", func(e *sandcrewv1.BridgeEvent) bool {
		return e.GetAgentMessageChunk().GetContent().GetText() == "echo: second after retry"
	})
	h.waitState(h.waitKind(reply, "turn_ended"), sandcrewv1.AgentActivity_AGENT_ACTIVITY_IDLE)
	if code := h.stop(); code != ExitAgentExited {
		t.Fatalf("bridge exit code %d, want %d", code, ExitAgentExited)
	}
	var ids, prompts []string
	for _, e := range h.events() {
		if id := e.GetInputAccepted().GetInputId(); id != "" {
			ids = append(ids, id)
		}
		if e.GetInputRejected() != nil {
			t.Fatalf("the bridge rejected an input after recovery: %v", e)
		}
		if chunk := e.GetUserMessageChunk(); chunk != nil {
			prompts = append(prompts, chunk.GetContent().GetText())
		}
	}
	if !slices.Equal(ids, []string{first.InputId, second.InputId}) ||
		!slices.Equal(prompts, []string{"first after retry", "second after retry"}) {
		t.Fatalf("accepted IDs = %v, applied prompts = %v, want both once in input order", ids, prompts)
	}
	if files := inboxFiles(t, h.stateDir); len(files) != 0 {
		t.Fatalf("inbox files after recovery = %v, want none", files)
	}
	h.checkLog()
}

func TestShutdownStopsAdmissionDuringInboxScan(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	h.agent.currentMode = "bypassPermissions"
	h.agent.holdMethod = "session/set_mode"
	h.agent.methodHeld = make(chan struct{})
	mode := h.write(&sandcrewv1.BridgeInput{
		InputId: "0190f3c4-0000-7000-8000-000000000001",
		Input:   &sandcrewv1.BridgeInput_SetMode{SetMode: &sandcrewv1.SetModeInput{Target: &sandcrewv1.SetModeInput_ModeId{ModeId: "plan"}}},
	})
	pending := prompt("pending at shutdown")
	pending.InputId = "0190f3c4-0000-7000-8000-000000000002"
	h.write(pending)

	h.run()
	select {
	case <-h.agent.methodHeld:
	case <-time.After(5 * time.Second):
		t.Fatal("the mode call did not reach the adapter")
	}
	h.waitAccepted(0, mode)
	if code := h.stop(); code != ExitAgentExited {
		t.Fatalf("bridge exit code %d, want %d", code, ExitAgentExited)
	}
	for _, e := range h.events() {
		if e.GetInputAccepted().GetInputId() == pending.InputId || e.GetInputRejected().GetInputId() == pending.InputId {
			t.Fatalf("the pending prompt got a terminal event during shutdown: %v", e)
		}
	}
	methods, _, _, _, _ := h.agent.snapshot()
	if slices.Contains(methods, "session/prompt") {
		t.Fatalf("the pending prompt reached the adapter during shutdown: %v", methods)
	}
	if files := inboxFiles(t, h.stateDir); !slices.Equal(files, []string{pending.InputId + ".json"}) {
		t.Fatalf("inbox files = %v, want only the unhandled prompt", files)
	}
	h.checkLog()
}

func TestInputsAreHandledInInputIDOrder(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	// Write the files before the bridge starts, newest ID first.
	var ids []string
	for range 3 {
		id, _ := uuidv7.NewString()
		ids = append(ids, id)
		time.Sleep(2 * time.Millisecond)
	}
	for i := len(ids) - 1; i >= 0; i-- {
		in := prompt(fmt.Sprintf("p%d", i))
		in.InputId = ids[i]
		h.write(in)
	}
	h.run()
	h.waitIdle()
	for i := range ids {
		h.waitAccepted(0, ids[i])
	}
	var accepted []string
	for _, e := range h.events() {
		if id := e.GetInputAccepted().GetInputId(); id != "" {
			accepted = append(accepted, id)
		}
	}
	if !slices.Equal(accepted, ids) {
		t.Fatalf("accepted order %v, want %v", accepted, ids)
	}
}

// awaitInitialInboxScan writes a malformed sentinel input before the bridge
// starts and waits for its rejection. Only the initial scan can handle the
// sentinel, because polling is disabled. The scan lists the inbox before it
// applies any file, so an input written after the rejection is not part of
// that scan: only a notification can deliver it.
func awaitInitialInboxScan(h *harness) int {
	h.t.Helper()
	sentinel, err := uuidv7.NewString()
	if err != nil {
		h.t.Fatal(err)
	}
	h.writeRaw(sentinel+".json", []byte("{"))
	h.run()
	h.waitIdle()
	return h.waitRejected(0, sentinel, sandcrewv1.InputRejectionReason_INPUT_REJECTION_REASON_MALFORMED)
}

func TestInboxNotificationsDeliverInputs(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	// Without notifications the bridge would not read the inbox again
	// after its first read.
	h.cfg.PollInterval = time.Hour
	h.cfg.FallbackPollInterval = time.Hour
	scanned := awaitInitialInboxScan(h)
	id := h.write(prompt("notified"))
	accepted := h.waitAccepted(scanned, id)
	answer := h.waitFor(accepted, "answer", func(e *sandcrewv1.BridgeEvent) bool {
		return e.GetAgentMessageChunk().GetContent().GetText() == "echo: notified"
	})
	h.waitState(h.waitKind(answer, "turn_ended"), sandcrewv1.AgentActivity_AGENT_ACTIVITY_IDLE)
	h.checkLog()
}

func TestInboxRecoversAfterTheWatchedDirectoryIsReplaced(t *testing.T) {
	t.Parallel()
	// Workaround scope: Windows only. The directory watch there follows the
	// renamed directory and reports no event, so only the regular scan
	// finds the input in the new directory (see
	// inbox.skipWhereRenamingTheWatchedDirectoryIsSilent). Remove the skip
	// when fsnotify reports the rename of a watched directory on Windows.
	if runtime.GOOS == "windows" {
		t.Skip("Windows keeps the directory watch after a rename and reports no event")
	}
	h := newHarness(t)
	var logs syncBuffer
	h.cfg.Logger = slog.New(slog.NewJSONHandler(&logs, nil))
	// Neither the fallback scan nor the initial scan can deliver the
	// input: only the recovery after the loss of the watch does.
	h.cfg.PollInterval = 20 * time.Millisecond
	h.cfg.FallbackPollInterval = time.Hour
	scanned := awaitInitialInboxScan(h)
	inboxDir := filepath.Join(h.stateDir, InboxDirName)
	if err := os.Rename(inboxDir, filepath.Join(h.stateDir, "inbox-replaced")); err != nil {
		t.Fatal(err)
	}
	// writeRaw creates the new inbox directory.
	id := h.write(prompt("after the replacement"))
	accepted := h.waitAccepted(scanned, id)
	// A file written after the recovery reaches the bridge as well.
	second := h.write(prompt("second"))
	h.waitAccepted(accepted, second)
	h.waitFor(accepted, "answer", func(e *sandcrewv1.BridgeEvent) bool {
		return e.GetAgentMessageChunk().GetContent().GetText() == "echo: after the replacement"
	})
	if !strings.Contains(logs.String(), "inbox notifications were lost") {
		t.Errorf("no warning for the lost watch in the log:\n%s", logs.String())
	}
	h.checkLog()
}

func TestInboxWithoutNotificationsMissesInputsAfterTheInitialScan(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.cfg.PollInterval = time.Hour
	h.cfg.FallbackPollInterval = time.Hour
	h.cfg.NotifyInbox = func(*inbox.Inbox) (*inbox.Notifier, error) {
		return nil, errors.New("notifications are not available")
	}
	scanned := awaitInitialInboxScan(h)
	id := h.write(prompt("missed"))
	time.Sleep(200 * time.Millisecond)
	for _, e := range h.events()[scanned:] {
		if e.GetInputAccepted().GetInputId() == id {
			t.Fatalf("the input was handled without notifications or polling: %v", e)
		}
	}
	if !slices.Contains(inboxFiles(t, h.stateDir), id+".json") {
		t.Fatal("the input file was removed without notifications or polling")
	}
}

func TestInboxSetupFailure(t *testing.T) {
	t.Parallel()
	startupEvents := []string{"hello", "session_state", "agent_ready", "config_options", "mode_changed", "mode_changed"}
	cases := []struct {
		name string
		fail bool
		code ExitCode
		kind sandcrewv1.BridgeErrorKind
	}{
		{"working event log", false, ExitStartFailed, sandcrewv1.BridgeErrorKind_BRIDGE_ERROR_KIND_AGENT_START_FAILED},
		{"failed event log", true, ExitEventLogFailed, sandcrewv1.BridgeErrorKind_BRIDGE_ERROR_KIND_EVENT_LOG_WRITE_FAILED},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			h := newHarness(t)
			if err := os.WriteFile(filepath.Join(h.stateDir, InboxDirName), nil, 0o600); err != nil {
				t.Fatal(err)
			}
			if tc.fail {
				h.cfg.OpenEventLog = func(path string) (eventlog.File, error) {
					f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
					if err != nil {
						return nil, err
					}
					return &failingFile{file: f, limit: len(startupEvents)}, nil
				}
			}
			h.agent.killDelay = 100 * time.Millisecond
			h.run()
			if code := h.wait(); code != tc.code {
				t.Fatalf("exit code %d, want %d", code, tc.code)
			}
			select {
			case <-h.agent.exited:
			default:
				t.Fatal("Run returned before the agent process ended")
			}
			events := h.events()
			if got := kinds(events); !slices.Equal(got, append(slices.Clone(startupEvents), "bridge_error")) {
				t.Fatalf("events %v, want startup events followed by bridge_error", got)
			}
			if kind := events[len(startupEvents)].GetBridgeError().GetKind(); kind != tc.kind {
				t.Fatalf("bridge_error kind %s, want %s", kind, tc.kind)
			}
			if !tc.fail {
				h.checkLog()
			}
		})
	}
}
