// SPDX-License-Identifier: Apache-2.0

package bridge

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/delinoio/mono/cmds/sandcrew-bridge/internal/agent"
	"github.com/delinoio/mono/cmds/sandcrew-bridge/internal/eventlog"
	sandcrewv1 "github.com/delinoio/mono/protos/delino/sandcrew/v1"
)

// gatedWriter forwards to out until block is set; then every write waits for
// release, like a full stdout pipe that nobody reads.
type gatedWriter struct {
	out     *syncBuffer
	block   atomic.Bool
	release chan struct{}
}

func (g *gatedWriter) Write(p []byte) (int, error) {
	if g.block.Load() {
		<-g.release
		return 0, os.ErrClosed
	}
	return g.out.Write(p)
}

// TestShutdownWithBlockedStdout stops the bridge while its stdout does not
// drain: from the first line (hello) on, and after the session is idle. The
// stop must end with exit code 0 and keep the event log complete.
func TestShutdownWithBlockedStdout(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name        string
		blockAtOnce bool
		wantExited  bool
	}{
		{name: "before the adapter launch", blockAtOnce: true},
		{name: "after idle", wantExited: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			h := newHarness(t)
			gate := &gatedWriter{out: h.stdout, release: make(chan struct{})}
			defer close(gate.release)
			h.cfg.Stdout = gate
			gate.block.Store(tt.blockAtOnce)
			h.run()
			events := filepath.Join(h.stateDir, EventsFileName)
			if tt.blockAtOnce {
				waitForFile(t, events, "hello")
			} else {
				h.waitIdle()
				gate.block.Store(true)
			}
			started := time.Now()
			if code := h.stop(); code != ExitAgentExited {
				t.Fatalf("exit code %d, want %d", code, ExitAgentExited)
			}
			if elapsed := time.Since(started); elapsed > 5*time.Second {
				t.Fatalf("shutdown took %v with a blocked stdout", elapsed)
			}
			data, err := os.ReadFile(events)
			if err != nil {
				t.Fatal(err)
			}
			if got := strings.Contains(string(data), `"agentExited"`); got != tt.wantExited {
				t.Fatalf("events.jsonl holds agent_exited = %v, want %v:\n%s", got, tt.wantExited, data)
			}
		})
	}
}

// TestEventLogFailureWithBlockedStdoutStopsTheBridge combines a failing event
// log with a stdout that nobody reads and a run context that stays active.
// The bounded diagnostic wait must not hold the fatal signal: the bridge
// stops the adapter once and exits with code 3 before the gate opens.
func TestEventLogFailureWithBlockedStdoutStopsTheBridge(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	gate := &gatedWriter{out: h.stdout, release: make(chan struct{})}
	defer close(gate.release)
	h.cfg.Stdout = gate
	var file *failingFile
	h.cfg.OpenEventLog = func(path string) (eventlog.File, error) {
		f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
		if err != nil {
			return nil, err
		}
		file = &failingFile{file: f, limit: 1 << 30}
		return file, nil
	}
	var wrapped *countingAgent
	h.cfg.StartAgent = func(_ context.Context, launch Launch) (agent.Agent, error) {
		wrapped = &countingAgent{Agent: agent.NewACPAgent(h.agent, agent.ACPOptions{Handler: launch.Handler, ClientInfo: launch.ClientInfo, AuthMethodID: launch.AuthMethodID})}
		return wrapped, nil
	}
	h.agent.killDelay = 100 * time.Millisecond
	h.run()
	h.waitIdle()
	gate.block.Store(true)
	file.mu.Lock()
	file.limit = file.writes
	file.mu.Unlock()
	id := h.write(prompt("hello"))
	started := time.Now()
	// The run context is never canceled here, and the gate stays closed.
	if code := h.wait(); code != ExitEventLogFailed {
		t.Fatalf("exit code %d, want %d", code, ExitEventLogFailed)
	}
	if elapsed := time.Since(started); elapsed > 8*time.Second {
		t.Fatalf("the event log failure took %v to stop the bridge", elapsed)
	}
	if n := wrapped.stops.Load(); n != 1 {
		t.Fatalf("Stop called %d times, want 1", n)
	}
	if files := inboxFiles(t, h.stateDir); !slices.Contains(files, id+".json") {
		t.Fatalf("inbox files %v, want the unlogged input %s", files, id)
	}
	data, err := os.ReadFile(filepath.Join(h.stateDir, EventsFileName))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), "EVENT_LOG_WRITE_FAILED") {
		t.Fatalf("the diagnostic entered the event log:\n%s", data)
	}
	if got := strings.Count(h.stdout.String(), sandcrewv1.BridgeErrorKind_BRIDGE_ERROR_KIND_EVENT_LOG_WRITE_FAILED.String()); got != 0 {
		t.Fatalf("a blocked stdout received %d diagnostics", got)
	}
}

func waitForFile(t *testing.T, path, substring string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if data, err := os.ReadFile(path); err == nil && strings.Contains(string(data), substring) {
			return
		}
		time.Sleep(2 * time.Millisecond)
	}
	t.Fatalf("%s did not hold %q", path, substring)
}
