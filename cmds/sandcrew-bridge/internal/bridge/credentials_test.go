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
	"testing"
	"time"

	"github.com/delinoio/mono/cmds/sandcrew-bridge/internal/credwatch"
	sandcrewv1 "github.com/delinoio/mono/protos/delino/sandcrew/v1"
)

func codexAuthJSON(h *harness, start *sandcrewv1.BridgeStartConfig) {
	start.Vendor = sandcrewv1.AgentVendor_AGENT_VENDOR_OPENAI_CODEX
	start.CredentialKind = sandcrewv1.VendorCredentialKind_VENDOR_CREDENTIAL_KIND_CODEX_AUTH_JSON
	h.cfg.Environ = []string{"PATH=/usr/bin"}
	dir := filepath.Join(h.stateDir, "codex-home")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		h.t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "auth.json"), []byte(`{"tokens":"one"}`), 0o600); err != nil {
		h.t.Fatal(err)
	}
}

func TestCodexAuthJSONChangesProduceCredentialUpdates(t *testing.T) {
	t.Parallel()
	h := newHarness(t, codexAuthJSON)
	var diagnostics syncBuffer
	h.cfg.Logger = slog.New(slog.NewJSONHandler(&diagnostics, nil))
	h.agent.modes = []string{"read-only", "workspace-write", "agent", "agent-full-access"}
	h.agent.currentMode = "agent"
	h.run()
	idle := h.waitIdle()
	if mode := h.events()[idle-1].GetModeChanged(); mode.GetCurrentModeId() != "agent-full-access" {
		t.Fatalf("codex auto-approve mode %v", mode)
	}
	launch := h.launches[0]
	if !slices.Contains(launch.Env, "CODEX_HOME="+filepath.Join(h.stateDir, "codex-home")) || launch.AuthMethodID != "" {
		t.Fatalf("codex launch %+v", launch)
	}
	authFile := filepath.Join(h.stateDir, "codex-home", "auth.json")
	waitForRevision := func(revision uint64) {
		t.Helper()
		h.waitFor(idle, fmt.Sprintf("credential_update %d", revision), func(e *sandcrewv1.BridgeEvent) bool {
			return e.GetCredentialUpdate().GetRevision() == revision
		})
	}
	if err := os.WriteFile(authFile, []byte(`{"tokens":"two"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	waitForRevision(1)
	// The same content with a new modification time is no change.
	now := time.Now().Add(time.Minute)
	if err := os.Chtimes(authFile, now, now); err != nil {
		t.Fatal(err)
	}
	time.Sleep(30 * time.Millisecond)
	// Keep a partial write visible across multiple native poll ticks.
	const firstPart = `{"tokens":"synthetic-partial`
	const secondPart = `-complete"}`
	auth, err := os.OpenFile(authFile, os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	defer auth.Close()
	if _, err := auth.WriteString(firstPart); err != nil {
		t.Fatal(err)
	}
	time.Sleep(6 * h.cfg.CredentialInterval)
	for _, event := range h.events() {
		if event.GetCredentialUpdate().GetRevision() > 1 {
			t.Fatal("the bridge published a revision during the partial write")
		}
	}
	if _, err := auth.WriteString(secondPart); err != nil {
		t.Fatal(err)
	}
	if err := auth.Close(); err != nil {
		t.Fatal(err)
	}
	waitForRevision(2)
	time.Sleep(6 * h.cfg.CredentialInterval)
	var updates []*sandcrewv1.BridgeEvent
	for _, e := range h.events() {
		if e.GetCredentialUpdate() != nil {
			updates = append(updates, e)
		}
	}
	if len(updates) != 2 {
		t.Fatalf("credential updates %v, want 2", updates)
	}
	for _, e := range updates {
		if e.GetCredentialUpdate().GetKind() != sandcrewv1.VendorCredentialKind_VENDOR_CREDENTIAL_KIND_CODEX_AUTH_JSON || e.GetSequence() != h.events()[idle].GetSequence() {
			t.Fatalf("credential_update %v", e)
		}
	}
	if strings.Contains(diagnostics.String(), "synthetic-partial") {
		t.Fatal("bridge diagnostics contain auth.json content")
	}
	if strings.Contains(h.stdout.String(), "tokens") || strings.Contains(h.stdout.String(), "synthetic-partial") {
		t.Fatal("stdout contains auth.json content")
	}
	h.checkLog()
}

func TestCodexAuthJSONRefreshDuringStartIsReported(t *testing.T) {
	t.Parallel()
	h := newHarness(t, codexAuthJSON)
	// The interval check does not run in this test.
	h.cfg.CredentialInterval = time.Hour
	authFile := filepath.Join(h.stateDir, "codex-home", "auth.json")
	h.agent.onSessionNew = func() {
		if err := os.WriteFile(authFile, []byte(`{"tokens":"refreshed"}`), 0o600); err != nil {
			t.Error(err)
		}
	}
	h.run()
	h.waitIdle()
	h.waitFor(0, "credential_update 1", func(e *sandcrewv1.BridgeEvent) bool {
		return e.GetCredentialUpdate().GetRevision() == 1
	})
	h.checkLog()
}

// credentialUpdates returns the revisions of the credential_update events on
// stdout and the index of agent_exited, or -1 when it is missing.
func credentialUpdates(events []*sandcrewv1.BridgeEvent) (revisions []uint64, exited int) {
	exited = -1
	for i, e := range events {
		if e.GetCredentialUpdate() != nil {
			revisions = append(revisions, e.GetCredentialUpdate().GetRevision())
		}
		if e.GetAgentExited() != nil {
			exited = i
		}
	}
	return revisions, exited
}

// TestCodexAuthJSONExitFlushesTheLastCredentialChange covers a refresh that
// finishes right before the adapter exits and that the watcher has not
// published.
func TestCodexAuthJSONExitFlushesTheLastCredentialChange(t *testing.T) {
	t.Parallel()

	const refreshed = `{"tokens":"exit-flush-secret-two"}`
	const refreshedAgain = `{"tokens":"exit-flush-secret-three"}`
	tests := []struct {
		name string
		// before runs in the adapter right before it exits.
		before func(t *testing.T, h *harness, authFile string)
		// beforePrompt runs in the test before the exit prompt is written.
		beforePrompt func(t *testing.T, h *harness, idle int, authFile string)
		want         []uint64
		// flushed reports that the exit publishes the last revision of want.
		flushed bool
		// stopped stops the watcher before the exit write also when the
		// exit publishes nothing, so only the exit check can see the write.
		stopped bool
	}{
		{
			name: "change at exit",
			before: func(t *testing.T, _ *harness, authFile string) {
				writeAuth(t, authFile, refreshed)
			},
			want:    []uint64{1},
			flushed: true,
		},
		{
			name: "empty file of an interrupted rewrite",
			before: func(t *testing.T, _ *harness, authFile string) {
				writeAuth(t, authFile, "")
			},
			want:    nil,
			stopped: true,
		},
		{
			name: "incomplete JSON object",
			before: func(t *testing.T, _ *harness, authFile string) {
				writeAuth(t, authFile, `{"tokens":"exit-flush-secret-tw`)
			},
			want:    nil,
			stopped: true,
		},
		{
			name: "announced revision then an interrupted rewrite",
			beforePrompt: func(t *testing.T, h *harness, idle int, authFile string) {
				writeAuth(t, authFile, refreshed)
				h.waitFor(idle, "credential_update 1", func(e *sandcrewv1.BridgeEvent) bool {
					return e.GetCredentialUpdate().GetRevision() == 1
				})
			},
			before: func(t *testing.T, _ *harness, authFile string) {
				writeAuth(t, authFile, "")
			},
			want:    []uint64{1},
			stopped: true,
		},
		{
			name: "unchanged content",
			before: func(t *testing.T, _ *harness, authFile string) {
				writeAuth(t, authFile, `{"tokens":"one"}`)
			},
			want: nil,
		},
		{
			name:   "no write",
			before: func(*testing.T, *harness, string) {},
			want:   nil,
		},
		{
			name: "deleted file",
			before: func(t *testing.T, _ *harness, authFile string) {
				removeCredential(t, authFile)
			},
			want: nil,
		},
		{
			name: "already announced revision",
			beforePrompt: func(t *testing.T, h *harness, idle int, authFile string) {
				writeAuth(t, authFile, refreshed)
				h.waitFor(idle, "credential_update 1", func(e *sandcrewv1.BridgeEvent) bool {
					return e.GetCredentialUpdate().GetRevision() == 1
				})
				// Let the watcher finish, so the exit sees a quiet file.
				time.Sleep(100 * time.Millisecond)
			},
			before: func(t *testing.T, _ *harness, authFile string) {
				writeAuth(t, authFile, refreshed)
			},
			want: []uint64{1},
		},
		{
			name: "announced revision then a new change at exit",
			beforePrompt: func(t *testing.T, h *harness, idle int, authFile string) {
				writeAuth(t, authFile, refreshed)
				h.waitFor(idle, "credential_update 1", func(e *sandcrewv1.BridgeEvent) bool {
					return e.GetCredentialUpdate().GetRevision() == 1
				})
			},
			before: func(t *testing.T, _ *harness, authFile string) {
				writeAuth(t, authFile, refreshedAgain)
			},
			want:    []uint64{1, 2},
			flushed: true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			h := newHarness(t, codexAuthJSON)
			// Only the notification path and the first check run.
			h.cfg.CredentialInterval = time.Hour
			var diagnostics syncBuffer
			h.cfg.Logger = slog.New(slog.NewJSONHandler(&diagnostics, nil))
			authFile := filepath.Join(h.stateDir, "codex-home", "auth.json")
			// A change that only the exit check must publish is written
			// after the watcher stopped. A running watcher can publish it
			// first: the adapter exit can take longer than the quiet period
			// (credwatch.Debounce), and a late notification of an earlier
			// write can end a quiet period right after this one.
			stopWatching := stoppableCredentialWatcher(t, h)
			if tt.before != nil {
				h.agent.beforeExit = func() {
					if tt.flushed || tt.stopped {
						stopWatching()
					}
					tt.before(t, h, authFile)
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
			revisions, exited := credentialUpdates(events)
			if !slices.Equal(revisions, tt.want) {
				t.Fatalf("credential_update revisions %v, want %v: %v", revisions, tt.want, kinds(events))
			}
			if exited != len(events)-1 {
				t.Fatalf("agent_exited is not the last event: %v", kinds(events))
			}
			if tt.flushed && events[exited-1].GetCredentialUpdate().GetRevision() != tt.want[len(tt.want)-1] {
				t.Fatalf("the last credential_update does not directly precede agent_exited: %v", kinds(events))
			}
			if out := h.stdout.String(); strings.Contains(out, "exit-flush-secret") || strings.Contains(diagnostics.String(), "exit-flush-secret") {
				t.Fatal("the bridge output contains auth.json content")
			}
			// checkLog fails when a credential_update entered the log.
			h.checkLog()
		})
	}
}

// stoppableCredentialWatcher returns a function that stops the credential
// watcher of h and waits until it can publish nothing more. The bridge sees
// the watcher as running until it stops it itself, so its exit check runs.
func stoppableCredentialWatcher(t *testing.T, h *harness) (stop func()) {
	request, stopped := make(chan struct{}), make(chan struct{})
	h.cfg.RunCredentialWatcher = func(ctx context.Context, w *credwatch.Watcher, handlers credwatch.Handlers) {
		runCtx, cancel := context.WithCancel(ctx)
		defer cancel()
		go func() {
			select {
			case <-request:
				cancel()
			case <-runCtx.Done():
			}
		}()
		w.Run(runCtx, handlers)
		close(stopped)
		<-ctx.Done()
	}
	return func() {
		close(request)
		select {
		case <-stopped:
		case <-time.After(5 * time.Second):
			t.Error("the credential watcher did not stop")
		}
	}
}

func writeAuth(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Error(err)
	}
}

func TestCodexAPIKeyAuthenticates(t *testing.T) {
	t.Parallel()
	h := newHarness(t, func(h *harness, start *sandcrewv1.BridgeStartConfig) {
		start.Vendor = sandcrewv1.AgentVendor_AGENT_VENDOR_OPENAI_CODEX
		start.CredentialKind = sandcrewv1.VendorCredentialKind_VENDOR_CREDENTIAL_KIND_API_KEY
	})
	h.run()
	h.waitIdle()
	_, authIDs, _, _, _ := h.agent.snapshot()
	if !slices.Equal(authIDs, []string{"api-key"}) {
		t.Fatalf("authenticate calls %v", authIDs)
	}
	if !slices.Contains(h.launches[0].Env, "CODEX_API_KEY="+testCredential) {
		t.Fatalf("codex environment %v", h.launches[0].Env)
	}
}
