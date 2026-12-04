// SPDX-License-Identifier: FSL-1.1-ALv2

package layers_test

import (
	"context"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"

	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/servers/sandrun-api/internal/agent/claude"
	"github.com/delinoio/mono/servers/sandrun-api/internal/agent/cursor"
	"github.com/delinoio/mono/servers/sandrun-api/internal/agent/cursor/cursorfake"
	"github.com/delinoio/mono/servers/sandrun-api/internal/api"
	"github.com/delinoio/mono/servers/sandrun-api/internal/layers"
)

// TestAgentWatcherDrainDoesNotBlockUnrelatedWatchers holds the drain of one
// organization's Claude orchestrator, which ignores SIGTERM until the test
// releases it, and checks that the watcher sync keeps its ordinary cadence:
// a Cursor integration that another organization adds during the drain gets
// its watcher before the release. The drained integration gets a replacement
// profile during the drain; its second orchestrator starts only after the
// first one ended, so the integration never has two watchers.
func TestAgentWatcherDrainDoesNotBlockUnrelatedWatchers(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("requires Unix processes and signals")
	}
	script := filepath.Join(t.TempDir(), "claude")
	if err := os.WriteFile(script, []byte(`#!/bin/sh
trap '
  : > "$SANDRUN_SPAWN_SOCKET.term"
  while [ ! -f "$SANDRUN_SPAWN_SOCKET.release" ]; do sleep 0.02; done
  exit 0
' TERM
: > "$SANDRUN_SPAWN_SOCKET.ready"
while :; do sleep 0.02; done
`), 0o755); err != nil {
		t.Fatal(err)
	}
	started := make(chan string, 4)
	fake := cursorfake.New(t, cursorKey, "sandrun-pool")
	w := newAgentWorld(t, layers.Options{
		Cursor: cursor.Options{BaseURL: fake.Server.URL, RelistInterval: time.Hour},
		Claude: claude.Options{
			ClaudePath: script, HookPath: claudeHookPath, StopTimeout: 30 * time.Second,
			Start: func(spec claude.ProcessSpec) (claude.Process, error) {
				p, err := claude.ExecStart(spec)
				if err == nil {
					for _, entry := range spec.Env {
						if socket, ok := strings.CutPrefix(entry, "SANDRUN_SPAWN_SOCKET="); ok {
							started <- socket
							break
						}
					}
				}
				return p, err
			},
		},
	})
	other := &agentWorld{workWorld: &workWorld{world: &world{env: w.env, fake: w.fake, l: w.l, org: w.env.NewOrg("bob")}, osOrg: api.NewID()}}
	w.fake.AddOrg(other.osOrg, ownsandKey('b'))
	if _, err := other.setLink(other.org.Admin, other.osOrg, ownsandKey('b')); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	waitFile := func(path string) {
		t.Helper()
		eventually(t, filepath.Base(path), func() bool {
			_, err := os.Stat(path)
			return err == nil
		})
	}
	waitSocket := func() string {
		t.Helper()
		select {
		case socket := <-started:
			t.Cleanup(func() { _ = os.WriteFile(socket+".release", nil, 0o600) })
			waitFile(socket + ".ready")
			return socket
		case <-ctx.Done():
			t.Fatal("orchestrator did not start")
			return ""
		}
	}
	socketOpen := func(socket string) bool {
		conn, err := net.DialTimeout("unix", socket, time.Second)
		if err != nil {
			return false
		}
		_ = conn.Close()
		return true
	}

	claudeID := w.createIntegration(t, &sandrunv1.CreateAgentIntegrationRequest{
		Vendor: sandrunv1.AgentVendor_AGENT_VENDOR_CLAUDE_CODE, Name: "claude",
		Settings:    &sandrunv1.CreateAgentIntegrationRequest_ClaudeCode{ClaudeCode: &sandrunv1.ClaudeCodeSettings{}},
		Credentials: &sandrunv1.CreateAgentIntegrationRequest_ClaudeCodeCredentials{ClaudeCodeCredentials: &sandrunv1.ClaudeCodeCredentials{EnvironmentKey: claudeEnvKey}},
	})
	profileID := w.createProfile(t, agentProfileProto("claude-agents", claudeID, sandrunv1.GuestOs_GUEST_OS_LINUX, time.Hour))
	first := waitSocket()

	// Deleting the last profile drains the watcher; the orchestrator holds
	// the drain until the test releases it.
	if _, err := w.env.User(w.org.Admin).Profile.DeleteRunnerProfile(ctx, connect.NewRequest(&sandrunv1.DeleteRunnerProfileRequest{
		OrganizationId: w.org.ID, RunnerProfileId: profileID,
	})); err != nil {
		t.Fatal(err)
	}
	waitFile(first + ".term")

	// The integration is eligible again while its old watcher still drains.
	w.createProfile(t, agentProfileProto("claude-agents-again", claudeID, sandrunv1.GuestOs_GUEST_OS_LINUX, time.Hour))

	// An unrelated organization adds an eligible Cursor integration during the
	// drain. Its watcher starts on the ordinary cadence, before the release.
	cursorID := other.createIntegration(t, &sandrunv1.CreateAgentIntegrationRequest{
		Vendor: sandrunv1.AgentVendor_AGENT_VENDOR_CURSOR, Name: "cursor",
		Settings:    &sandrunv1.CreateAgentIntegrationRequest_Cursor{Cursor: &sandrunv1.CursorSettings{PoolName: "sandrun-pool"}},
		Credentials: &sandrunv1.CreateAgentIntegrationRequest_CursorCredentials{CursorCredentials: &sandrunv1.CursorCredentials{ServiceAccountApiKey: cursorKey}},
	})
	other.createProfile(t, agentProfileProto("cursor-agents", cursorID, sandrunv1.GuestOs_GUEST_OS_LINUX, time.Hour))
	eventually(t, "the Cursor stream during the Claude drain", func() bool { return fake.Streams() == 1 })
	if _, err := os.Stat(first + ".release"); err == nil {
		t.Fatal("the drain ended before the test released it")
	}
	if !socketOpen(first) {
		t.Fatal("the first orchestrator ended before the release")
	}

	// The replacement for the draining integration waits for its done.
	stays(t, "no second orchestrator during the drain", func() bool {
		select {
		case <-started:
			return false
		default:
			return true
		}
	})

	if err := os.WriteFile(first+".release", nil, 0o600); err != nil {
		t.Fatal(err)
	}
	second := waitSocket()
	if second == first {
		t.Fatal("the replacement reuses the drained orchestrator's socket")
	}
	if socketOpen(first) {
		t.Fatal("the drained orchestrator's hook socket is open after its release")
	}
	stays(t, "one Claude orchestrator and one Cursor stream", func() bool {
		select {
		case <-started:
			return false
		default:
			return fake.Streams() == 1
		}
	})
}
