// SPDX-License-Identifier: Apache-2.0

package bridge

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/delinoio/mono/cmds/sandcrew-bridge/internal/install"
	acp "github.com/delinoio/mono/go/byoa/acp/wire"
	sandcrewv1 "github.com/delinoio/mono/protos/delino/sandcrew/v1"
)

func TestCredentialBaselineFailureIsReportedBeforeInstallationFailure(t *testing.T) {
	t.Parallel()

	h := newHarness(t, codexAuthJSON)
	authFile := filepath.Join(h.stateDir, "codex-home", "auth.json")
	if err := os.Chmod(authFile, 0o000); err != nil {
		t.Fatal(err)
	}
	if _, err := os.ReadFile(authFile); err == nil {
		t.Skip("the test process can read a file without read permissions")
	} else if !errors.Is(err, os.ErrPermission) {
		t.Fatal(err)
	}
	h.cfg.Install = func(context.Context, sandcrewv1.AgentVendor) (install.Result, error) {
		return install.Result{}, errors.New("installer failed")
	}

	h.run()
	if code := h.wait(); code != ExitStartFailed {
		t.Fatalf("exit code = %d, want %d", code, ExitStartFailed)
	}
	events := h.events()
	if got := kinds(events); !slices.Equal(got, []string{"hello", "session_state", "bridge_error", "bridge_error"}) {
		t.Fatalf("start events = %v", got)
	}
	if state := events[1].GetSessionState().GetState(); state != sandcrewv1.AgentActivity_AGENT_ACTIVITY_STARTING {
		t.Fatalf("first session state = %s, want STARTING", state)
	}
	if got := events[2].GetBridgeError().GetKind(); got != sandcrewv1.BridgeErrorKind_BRIDGE_ERROR_KIND_CREDENTIAL_WATCH_FAILED {
		t.Errorf("first error kind = %s, want CREDENTIAL_WATCH_FAILED", got)
	}
	if got := events[3].GetBridgeError().GetKind(); got != sandcrewv1.BridgeErrorKind_BRIDGE_ERROR_KIND_AGENT_INSTALL_FAILED {
		t.Errorf("terminal error kind = %s, want AGENT_INSTALL_FAILED", got)
	}
	h.checkLog()
}

// startEnd is how a start ends before the credential watcher runs.
type startEnd int

const (
	// startStopped: a bridge stop while the agent holds a call.
	startStopped startEnd = iota
	// startAdapterEnded: the adapter exits while it holds a call.
	startAdapterEnded
)

// TestCredentialRefreshOfAnEarlyEndedStartIsReported covers a refresh that the
// agent makes while the start still runs, so before the credential watcher
// runs, when the start then ends by a bridge stop or an ended adapter.
func TestCredentialRefreshOfAnEarlyEndedStartIsReported(t *testing.T) {
	t.Parallel()

	const refreshed = `{"tokens":"start-flush-secret-two"}`
	codexModes := func(h *harness) {
		h.agent.modes = []string{"read-only", "workspace-write", "agent", "agent-full-access"}
		h.agent.currentMode = "agent"
	}
	startMode := func(mode sandcrewv1.PermissionMode) harnessOption {
		return func(_ *harness, start *sandcrewv1.BridgeStartConfig) { start.PermissionMode = mode }
	}
	configOption := func(h *harness, start *sandcrewv1.BridgeStartConfig) {
		// The agent is in its auto-approve mode already, so the option call
		// is the only start configuration call.
		h.agent.currentMode = "agent-full-access"
		start.ConfigOptions = []*sandcrewv1.ConfigOptionSelection{{ConfigOptionId: "model", ValueId: "opus"}}
	}
	refresh := func(t *testing.T, authFile string) { writeAuth(t, authFile, refreshed) }

	tests := []struct {
		name   string
		method string
		end    startEnd
		setup  []harnessOption
		change func(t *testing.T, authFile string)
		// announced reports that the exit publishes revision 1.
		announced bool
	}{
		{name: "stop during initialize", method: acp.MethodInitialize, end: startStopped, change: refresh, announced: true},
		{name: "stop during session/new", method: acp.MethodSessionNew, end: startStopped, change: refresh, announced: true},
		{name: "stop during session/set_mode", method: acp.MethodSessionSetMode, end: startStopped, change: refresh, announced: true},
		{name: "stop during session/set_config_option", method: acp.MethodSessionSetConfig, end: startStopped, setup: []harnessOption{configOption}, change: refresh, announced: true},
		{name: "stop during the read-only switch", method: acp.MethodSessionSetMode, end: startStopped, setup: []harnessOption{startMode(sandcrewv1.PermissionMode_PERMISSION_MODE_READ_ONLY)}, change: refresh, announced: true},
		{name: "adapter ends during session/new", method: acp.MethodSessionNew, end: startAdapterEnded, change: refresh, announced: true},
		{name: "adapter ends during session/set_mode", method: acp.MethodSessionSetMode, end: startAdapterEnded, change: refresh, announced: true},
		{name: "adapter ends during session/set_config_option", method: acp.MethodSessionSetConfig, end: startAdapterEnded, setup: []harnessOption{configOption}, change: refresh, announced: true},
		{name: "adapter ends during the read-only switch", method: acp.MethodSessionSetMode, end: startAdapterEnded, setup: []harnessOption{startMode(sandcrewv1.PermissionMode_PERMISSION_MODE_READ_ONLY)}, change: refresh, announced: true},
		{name: "no change", method: acp.MethodInitialize, end: startStopped, change: func(*testing.T, string) {}},
		{name: "unchanged content", method: acp.MethodInitialize, end: startStopped, change: func(t *testing.T, authFile string) {
			writeAuth(t, authFile, `{"tokens":"one"}`)
		}},
		{name: "deleted file", method: acp.MethodInitialize, end: startStopped, change: func(t *testing.T, authFile string) {
			if err := os.Remove(authFile); err != nil {
				t.Error(err)
			}
		}},
		{name: "incomplete file", method: acp.MethodInitialize, end: startAdapterEnded, change: func(t *testing.T, authFile string) {
			writeAuth(t, authFile, `{"tokens":"start-flush-secret-tw`)
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			setup := append([]harnessOption{codexAuthJSON, func(h *harness, _ *sandcrewv1.BridgeStartConfig) {
				codexModes(h)
				h.agent.holdMethod = tt.method
				h.agent.methodHeld = make(chan struct{})
			}}, tt.setup...)
			h := newHarness(t, setup...)
			var diagnostics syncBuffer
			h.cfg.Logger = slog.New(slog.NewJSONHandler(&diagnostics, nil))
			h.run()
			select {
			case <-h.agent.methodHeld:
			case <-time.After(5 * time.Second):
				t.Fatalf("the agent did not receive %s", tt.method)
			}
			tt.change(t, filepath.Join(h.stateDir, "codex-home", "auth.json"))

			wantCode, last := ExitAgentExited, "agent_exited"
			if tt.end == startStopped {
				h.cancel()
			} else {
				wantCode, last = ExitStartFailed, "bridge_error"
				h.agent.exit(9, "")
			}
			if code := h.wait(); code != wantCode {
				t.Fatalf("exit code %d, want %d; events: %v", code, wantCode, kinds(h.events()))
			}
			events := h.events()
			got := kinds(events)
			if got[len(got)-1] != last {
				t.Fatalf("events %v, want %s last", got, last)
			}
			if tt.end == startAdapterEnded {
				if kind := events[len(events)-1].GetBridgeError().GetKind(); kind != sandcrewv1.BridgeErrorKind_BRIDGE_ERROR_KIND_AGENT_START_FAILED {
					t.Fatalf("bridge_error kind %v", kind)
				}
			}
			var want []uint64
			if tt.announced {
				want = []uint64{1}
				if got[len(got)-2] != "credential_update" {
					t.Fatalf("events %v, want credential_update directly before %s", got, last)
				}
			}
			if revisions, _ := credentialUpdates(events); !slices.Equal(revisions, want) {
				t.Fatalf("credential_update revisions %v, want %v: %v", revisions, want, got)
			}
			if slices.ContainsFunc(events, func(e *sandcrewv1.BridgeEvent) bool {
				return e.GetBridgeError().GetKind() == sandcrewv1.BridgeErrorKind_BRIDGE_ERROR_KIND_OPTION_REJECTED
			}) {
				t.Fatalf("events %v, want no OPTION_REJECTED", got)
			}
			if out := h.stdout.String(); strings.Contains(out, "start-flush-secret") || strings.Contains(diagnostics.String(), "start-flush-secret") {
				t.Fatal("the bridge output contains auth.json content")
			}
			// checkLog fails when a credential_update entered the log.
			h.checkLog()
		})
	}
}

// TestCredentialRefreshAnnouncedByTheWatcherIsNotRepeatedAtStop checks that the
// final check of a stop adds nothing to a refresh from the start that the
// running watcher already announced.
func TestCredentialRefreshAnnouncedByTheWatcherIsNotRepeatedAtStop(t *testing.T) {
	t.Parallel()

	h := newHarness(t, codexAuthJSON)
	authFile := filepath.Join(h.stateDir, "codex-home", "auth.json")
	h.agent.onSessionNew = func() { writeAuth(t, authFile, `{"tokens":"two"}`) }
	h.run()
	h.waitIdle()
	h.waitKind(0, "credential_update")
	if code := h.stop(); code != ExitAgentExited {
		t.Fatalf("exit code %d, want %d", code, ExitAgentExited)
	}
	events := h.events()
	if revisions, exited := credentialUpdates(events); !slices.Equal(revisions, []uint64{1}) || exited != len(events)-1 {
		t.Fatalf("events %v, want one credential_update and agent_exited last", kinds(events))
	}
}
