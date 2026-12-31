// SPDX-License-Identifier: Apache-2.0

package bridge

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/delinoio/mono/cmds/sandcrew-bridge/internal/eventlog"
	sandcrewv1 "github.com/delinoio/mono/protos/delino/sandcrew/v1"
)

// checkpointedEventFile tracks how much of the event log would survive a
// crash that loses the writes since the last successful sync.
type checkpointedEventFile struct {
	*os.File
	mu     sync.Mutex
	offset int64
	synced int64
	fail   bool
}

func (f *checkpointedEventFile) Write(p []byte) (int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	n, err := f.File.Write(p)
	f.offset += int64(n)
	return n, err
}

func (f *checkpointedEventFile) Sync() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.fail {
		return errors.New("injected event log sync failure")
	}
	if err := f.File.Sync(); err != nil {
		return err
	}
	f.synced = f.offset
	return nil
}

func useCheckpointedEventFile(h *harness) *checkpointedEventFile {
	log := &checkpointedEventFile{}
	h.cfg.OpenEventLog = func(path string) (eventlog.File, error) {
		file, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
		if err != nil {
			return nil, err
		}
		log.File = file
		return log, nil
	}
	return log
}

func TestCancelAcceptanceSurvivesAStalledPromptCrash(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	stdin, _ := useStalledPrompt(h, 30*time.Millisecond)
	log := useCheckpointedEventFile(h)
	h.run()
	idle := h.waitIdle()
	active := h.write(prompt("stalled"))
	waitEntered(t, stdin)
	// Make the prompt's acceptance durable before submitting the cancel.
	if err := log.Sync(); err != nil {
		t.Fatal(err)
	}
	cancel := h.write(cancelTurnInput())
	accepted := h.waitAccepted(idle, cancel)

	// Keep only the bytes that would survive a crash at acceptance. Let the
	// first bridge exit before restoring that checkpoint on disk.
	log.mu.Lock()
	synced := log.synced
	log.mu.Unlock()
	h.agent.exit(9, "")
	if code := h.wait(); code != ExitAgentExited {
		t.Fatalf("exit code %d, want %d", code, ExitAgentExited)
	}
	h.waitInboxFile(active, true)
	if err := os.Truncate(filepath.Join(h.stateDir, EventsFileName), synced); err != nil {
		t.Fatal(err)
	}

	h2 := h.restart()
	h2.cfg.OpenEventLog = nil
	h2.run()
	restarted := h2.waitIdle()
	h2.waitInboxFile(active, false)
	probe := h2.write(prompt("after restart"))
	h2.waitAccepted(restarted, probe)
	h2.waitReceived("received after restart")
	if offset := h.events()[accepted].GetLogEndOffset(); uint64(synced) < offset {
		t.Fatalf("cancel acceptance reached stdout at offset %d, with only %d bytes synced", offset, synced)
	}
}

func TestCancelAcceptanceSyncFailureStopsBridge(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	stdin, _ := useStalledPrompt(h, 30*time.Millisecond)
	log := useCheckpointedEventFile(h)
	h.run()
	idle := h.waitIdle()
	active := h.write(prompt("stalled"))
	waitEntered(t, stdin)
	queued := h.write(prompt("queued"))
	prior := h.waitFor(idle, "prompt_queued", func(e *sandcrewv1.BridgeEvent) bool {
		return e.GetPromptQueued().GetInputId() == queued
	})

	log.mu.Lock()
	log.fail = true
	log.mu.Unlock()
	cancel := h.write(cancelTurnInput())
	result := h.waitFor(prior+1, "cancel acceptance or event log failure", func(e *sandcrewv1.BridgeEvent) bool {
		return e.GetInputAccepted().GetInputId() == cancel ||
			e.GetBridgeError().GetKind() == sandcrewv1.BridgeErrorKind_BRIDGE_ERROR_KIND_EVENT_LOG_WRITE_FAILED
	})
	events := h.events()
	if event := events[result]; event.GetInputAccepted() != nil ||
		event.GetSequence() != events[prior].GetSequence() ||
		event.GetLogEndOffset() != events[prior].GetLogEndOffset() {
		t.Fatalf("cancel produced %v, want a stdout-only failure at the last appended event", event)
	}
	if code := h.wait(); code != ExitEventLogFailed {
		t.Fatalf("exit code %d, want %d", code, ExitEventLogFailed)
	}
	h.waitInboxFile(cancel, true)
	h.waitInboxFile(active, true)
	h.waitInboxFile(queued, true)
	if methods, _, _, _, _ := h.agent.snapshot(); slices.Contains(methods, "session/cancel") {
		t.Fatalf("agent methods %v after acceptance sync failed", methods)
	}
}

func TestFirstCancelSyncsBothLogParents(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	stdin, _ := useStalledPrompt(h, 30*time.Millisecond)
	log := useCheckpointedEventFile(h)
	cancel := cancelTurnInput()
	cancel.InputId = "01950000-0000-7000-8000-000000000021"
	var mu sync.Mutex
	syncs := make(map[string]int)
	h.cfg.syncLogParent = func(path string) error {
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		name := filepath.Base(path)
		mu.Lock()
		syncs[name]++
		mu.Unlock()
		switch name {
		case ConsumedFileName:
			if !bytes.Contains(data, []byte("drop "+cancel.InputId+" ")) {
				t.Errorf("prompt ledger did not contain the drop when its parent was synced")
			}
			events, err := os.ReadFile(filepath.Join(h.stateDir, EventsFileName))
			if err != nil {
				return err
			}
			if bytes.Contains(events, []byte(cancel.InputId)) {
				t.Errorf("cancel acceptance was appended before the prompt ledger's parent was synced")
			}
		case EventsFileName:
			log.mu.Lock()
			synced := log.synced
			log.mu.Unlock()
			if synced < int64(len(data)) {
				t.Errorf("event log had %d bytes synced when its parent was synced, want %d", synced, len(data))
			}
		default:
			t.Errorf("unexpected log path %s", path)
		}
		return nil
	}
	h.run()
	idle := h.waitIdle()
	active := h.write(prompt("stalled"))
	waitEntered(t, stdin)
	h.waitAccepted(idle, h.write(cancel))
	mu.Lock()
	ledgerSyncs, eventSyncs := syncs[ConsumedFileName], syncs[EventsFileName]
	mu.Unlock()

	h.agent.exit(9, "")
	if code := h.wait(); code != ExitAgentExited {
		t.Fatalf("exit code %d, want %d", code, ExitAgentExited)
	}
	h.waitInboxFile(active, true)
	// Model a crash that preserves the event log but loses the ledger name
	// if the bridge had not synced the directory before acknowledging.
	if ledgerSyncs == 0 {
		if err := os.Remove(filepath.Join(h.stateDir, ConsumedFileName)); err != nil {
			t.Fatal(err)
		}
	}
	h2 := h.restart()
	h2.cfg.OpenEventLog = nil
	h2.cfg.syncLogParent = nil
	h2.run()
	h2.waitIdle()
	h2.waitInboxFile(active, false)
	h2.write(prompt("after restart"))
	h2.waitReceived("received after restart")
	if ledgerSyncs != 1 || eventSyncs != 1 {
		t.Fatalf("parent sync calls at acceptance: prompt ledger %d, event log %d, want one each", ledgerSyncs, eventSyncs)
	}
}

func TestCancelRetriesPromptLedgerParentSync(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	stdin, _ := useStalledPrompt(h, 30*time.Millisecond)
	var mu sync.Mutex
	attempts := 0
	h.cfg.syncLogParent = func(path string) error {
		if filepath.Base(path) == ConsumedFileName {
			mu.Lock()
			defer mu.Unlock()
			attempts++
			if attempts == 1 {
				return errors.New("injected prompt ledger parent sync failure")
			}
		}
		return nil
	}
	h.run()
	idle := h.waitIdle()
	h.write(prompt("stalled"))
	waitEntered(t, stdin)
	queued := h.write(prompt("queued"))
	h.waitAccepted(idle, queued)
	cancel := h.write(cancelTurnInput())
	result := h.waitFor(idle, "disposition of cancel_turn "+cancel, func(e *sandcrewv1.BridgeEvent) bool {
		return e.GetInputAccepted().GetInputId() == cancel || e.GetInputRejected().GetInputId() == cancel
	})
	event := h.events()[result]
	if rejected := event.GetInputRejected(); rejected == nil || rejected.GetReason() != sandcrewv1.InputRejectionReason_INPUT_REJECTION_REASON_UNSPECIFIED {
		t.Fatalf("cancel produced %v, want rejection after the parent sync failed", event)
	}
	h.waitInboxFile(queued, true)
	// A failed sync leaves the file visible, but its name still needs a sync.
	if _, err := os.Stat(filepath.Join(h.stateDir, ConsumedFileName)); err != nil {
		t.Fatal(err)
	}
	h.waitAccepted(result, h.write(cancelTurnInput()))
	h.waitInboxFile(queued, false)
	mu.Lock()
	got := attempts
	mu.Unlock()
	if got != 2 {
		t.Fatalf("prompt ledger parent sync attempts = %d, want 2", got)
	}
}
