// SPDX-License-Identifier: Apache-2.0

package bridge

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/delinoio/mono/cmds/sandcrew-bridge/internal/agent"
	"github.com/delinoio/mono/cmds/sandcrew-bridge/internal/eventlog"
	sandcrewv1 "github.com/delinoio/mono/protos/delino/sandcrew/v1"
)

// holdingFile runs hold before it writes the first line that contains marker.
type holdingFile struct {
	eventlog.File
	marker []byte
	hold   func()
	held   bool
}

func (f *holdingFile) Write(p []byte) (int, error) {
	if !f.held && bytes.Contains(p, f.marker) {
		f.held = true
		f.hold()
	}
	return f.File.Write(p)
}

// endAfterSessionNew makes the adapter exit with code 9 right after its
// session/new reply, and holds the bridge at the agent_ready event until the
// bridge observed that exit. whileHeld runs before the bridge continues.
func endAfterSessionNew(h *harness, whileHeld func()) {
	// The permission mode ASK is the current mode of the fake agent, so the
	// start sends no ACP call after session/new that could report the exit.
	h.agent.afterSessionNew = func() { h.agent.exit(9, "") }
	var adapter agent.Agent
	start := h.cfg.StartAgent
	h.cfg.StartAgent = func(ctx context.Context, launch Launch) (agent.Agent, error) {
		a, err := start(ctx, launch)
		adapter = a
		return a, err
	}
	h.cfg.OpenEventLog = func(path string) (eventlog.File, error) {
		file, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
		if err != nil {
			return nil, err
		}
		return &holdingFile{File: file, marker: []byte(`"agentReady"`), hold: func() {
			select {
			case <-adapter.Done():
			case <-time.After(5 * time.Second):
				h.t.Error("the bridge did not observe the adapter exit")
			}
			if whileHeld != nil {
				whileHeld()
			}
		}}, nil
	}
}

func askPermissions(_ *harness, start *sandcrewv1.BridgeStartConfig) {
	start.PermissionMode = sandcrewv1.PermissionMode_PERMISSION_MODE_ASK
}

// TestAdapterEndedBeforeFirstIdle ends the adapter after session/new with no
// further start call. The session was never ready: the bridge writes
// AGENT_START_FAILED, exits with the start failure code and writes neither
// IDLE nor agent_exited.
func TestAdapterEndedBeforeFirstIdle(t *testing.T) {
	t.Parallel()

	h := newHarness(t, askPermissions)
	endAfterSessionNew(h, nil)
	h.run()
	if code := h.wait(); code != ExitStartFailed {
		t.Fatalf("exit code %d, want %d; events: %v", code, ExitStartFailed, kinds(h.events()))
	}
	events := h.events()
	want := []string{"hello", "session_state", "agent_ready", "config_options", "mode_changed", "bridge_error"}
	if got := kinds(events); !slices.Equal(got, want) {
		t.Fatalf("events %v, want %v", got, want)
	}
	failure := events[len(events)-1].GetBridgeError()
	if failure.GetKind() != sandcrewv1.BridgeErrorKind_BRIDGE_ERROR_KIND_AGENT_START_FAILED || !strings.Contains(failure.GetMessage(), "before the session was ready") {
		t.Fatalf("bridge_error %v", failure)
	}
	methods, _, _, _, _ := h.agent.snapshot()
	if want := []string{"initialize", "session/new"}; !slices.Equal(methods, want) {
		t.Fatalf("ACP methods %v, want %v", methods, want)
	}
	h.checkLog()
}

// TestStopWithAdapterEndedBeforeFirstIdle keeps a bridge stop a stop when the
// adapter has also ended before the first IDLE.
func TestStopWithAdapterEndedBeforeFirstIdle(t *testing.T) {
	t.Parallel()

	h := newHarness(t, askPermissions)
	endAfterSessionNew(h, func() { h.cancel() })
	h.run()
	if code := h.wait(); code != ExitAgentExited {
		t.Fatalf("exit code %d, want %d; events: %v", code, ExitAgentExited, kinds(h.events()))
	}
	events := h.events()
	want := []string{"hello", "session_state", "agent_ready", "config_options", "mode_changed", "agent_exited"}
	if got := kinds(events); !slices.Equal(got, want) {
		t.Fatalf("events %v, want %v", got, want)
	}
	h.checkLog()
}

// TestAdapterEndsAfterFirstIdleWithoutStartCalls checks that a start with no
// ACP call after session/new still reaches IDLE with a live adapter, and that
// a later adapter exit stays an agent exit.
func TestAdapterEndsAfterFirstIdleWithoutStartCalls(t *testing.T) {
	t.Parallel()

	h := newHarness(t, askPermissions)
	h.run()
	h.waitIdle()
	h.agent.exit(9, "")
	if code := h.wait(); code != ExitAgentExited {
		t.Fatalf("exit code %d, want %d", code, ExitAgentExited)
	}
	want := []string{"hello", "session_state", "agent_ready", "config_options", "mode_changed", "session_state", "agent_exited"}
	if got := kinds(h.events()); !slices.Equal(got, want) {
		t.Fatalf("events %v, want %v", got, want)
	}
	h.checkLog()
}

// TestCredentialRefreshOfAdapterEndedBeforeFirstIdleIsReported keeps the
// credential_update of a refresh that the ended agent made during the start.
func TestCredentialRefreshOfAdapterEndedBeforeFirstIdleIsReported(t *testing.T) {
	t.Parallel()

	h := newHarness(t, codexAuthJSON, askPermissions)
	authFile := filepath.Join(h.stateDir, "codex-home", "auth.json")
	h.agent.onSessionNew = func() {
		if err := os.WriteFile(authFile, []byte(`{"tokens":"two"}`), 0o600); err != nil {
			t.Error(err)
		}
	}
	endAfterSessionNew(h, nil)
	h.run()
	if code := h.wait(); code != ExitStartFailed {
		t.Fatalf("exit code %d, want %d; events: %v", code, ExitStartFailed, kinds(h.events()))
	}
	events := h.events()
	got := kinds(events)
	if n := len(got); n < 2 || got[n-2] != "credential_update" || got[n-1] != "bridge_error" {
		t.Fatalf("events %v, want credential_update and then bridge_error last", got)
	}
	if revisions, _ := credentialUpdates(events); len(revisions) != 1 {
		t.Fatalf("credential_update revisions %v, want one", revisions)
	}
}
