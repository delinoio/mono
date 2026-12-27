// SPDX-License-Identifier: Apache-2.0

package bridge

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	sandcrewv1 "github.com/delinoio/mono/protos/delino/sandcrew/v1"
)

// replaceWithDirectory makes the credential path unreadable: a directory is
// no regular file, so a check reports a read failure.
func replaceWithDirectory(t *testing.T, authFile string) {
	t.Helper()
	if err := os.Remove(authFile); err != nil {
		t.Error(err)
	}
	if err := os.Mkdir(authFile, 0o700); err != nil {
		t.Error(err)
	}
}

func isCredentialWatchFailed(e *sandcrewv1.BridgeEvent) bool {
	return e.GetBridgeError().GetKind() == sandcrewv1.BridgeErrorKind_BRIDGE_ERROR_KIND_CREDENTIAL_WATCH_FAILED
}

// TestFinalCredentialCheckReportsAFailedRead covers the check before
// agent_exited. It writes CREDENTIAL_WATCH_FAILED when it starts a failing
// period, and nothing more when the watcher reported that period already.
func TestFinalCredentialCheckReportsAFailedRead(t *testing.T) {
	t.Parallel()

	const refreshed = `{"tokens":"final-failure-secret"}`
	tests := []struct {
		name string
		// beforePrompt runs in the test before the exit prompt is written.
		beforePrompt func(t *testing.T, h *harness, idle int, authFile string)
		// beforeExit runs in the adapter right before it exits, after the
		// watcher was stopped.
		beforeExit func(t *testing.T, authFile string)
		want       int
	}{
		{
			name: "first failure of the period",
			beforeExit: func(t *testing.T, authFile string) {
				replaceWithDirectory(t, authFile)
			},
			want: 1,
		},
		{
			name: "failure that the watcher reported",
			beforePrompt: func(t *testing.T, h *harness, idle int, authFile string) {
				replaceWithDirectory(t, authFile)
				h.waitFor(idle, "CREDENTIAL_WATCH_FAILED", isCredentialWatchFailed)
			},
			want: 1,
		},
		{
			name: "failure after a successful check",
			beforePrompt: func(t *testing.T, h *harness, idle int, authFile string) {
				replaceWithDirectory(t, authFile)
				h.waitFor(idle, "CREDENTIAL_WATCH_FAILED", isCredentialWatchFailed)
				if err := os.Remove(authFile); err != nil {
					t.Error(err)
				}
				writeAuth(t, authFile, refreshed)
				h.waitFor(idle, "credential_update 1", func(e *sandcrewv1.BridgeEvent) bool {
					return e.GetCredentialUpdate().GetRevision() == 1
				})
			},
			beforeExit: func(t *testing.T, authFile string) {
				replaceWithDirectory(t, authFile)
			},
			want: 2,
		},
		{
			name: "missing file",
			beforeExit: func(t *testing.T, authFile string) {
				if err := os.Remove(authFile); err != nil {
					t.Error(err)
				}
			},
			want: 0,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			h := newHarness(t, codexAuthJSON)
			// Only the notification path and the first check run.
			h.cfg.CredentialInterval = time.Hour
			authFile := filepath.Join(h.stateDir, "codex-home", "auth.json")
			// A running watcher must not see the change that only the final
			// check is meant to see.
			stopWatching := stoppableCredentialWatcher(t, h)
			h.agent.beforeExit = func() {
				stopWatching()
				if tt.beforeExit != nil {
					tt.beforeExit(t, authFile)
				}
			}
			h.run()
			idle := h.waitIdle()
			if tt.beforePrompt != nil {
				tt.beforePrompt(t, h, idle, authFile)
			}
			h.write(prompt("exit"))
			if code := h.wait(); code != ExitAgentExited {
				t.Fatalf("exit code %d", code)
			}
			events := h.events()
			_, exited := credentialUpdates(events)
			if exited < 0 {
				t.Fatalf("no agent_exited: %v", kinds(events))
			}
			failures := 0
			for i, e := range events {
				if !isCredentialWatchFailed(e) {
					continue
				}
				failures++
				if i > exited {
					t.Fatalf("CREDENTIAL_WATCH_FAILED after agent_exited: %v", kinds(events))
				}
			}
			if failures != tt.want {
				t.Fatalf("%d CREDENTIAL_WATCH_FAILED events, want %d: %v", failures, tt.want, kinds(events))
			}
			h.checkLog()
		})
	}
}
