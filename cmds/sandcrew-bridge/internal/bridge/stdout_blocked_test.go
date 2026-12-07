// SPDX-License-Identifier: Apache-2.0

package bridge

import (
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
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
