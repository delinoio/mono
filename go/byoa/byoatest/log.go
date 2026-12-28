// SPDX-License-Identifier: Apache-2.0

package byoatest

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"strings"
	"sync"
	"testing"
)

// ProcessLog keeps the log of a driver, so that a test can check the events of
// its agent processes.
type ProcessLog struct {
	mu     sync.Mutex
	buffer bytes.Buffer
}

// Write implements io.Writer.
func (l *ProcessLog) Write(data []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buffer.Write(data)
}

// Log returns a logger that writes to l.
func (l *ProcessLog) Log() *slog.Logger { return slog.New(slog.NewJSONHandler(l, nil)) }

// Expect checks that the log has process events, that the start and the end of
// each process are there, and that each event has this version. An empty
// version is the value for an unknown one, so the attribute must also exist
// then.
func (l *ProcessLog) Expect(t *testing.T, version string) {
	t.Helper()
	l.mu.Lock()
	defer l.mu.Unlock()
	events := map[string]int{}
	for line := range strings.Lines(l.buffer.String()) {
		var entry map[string]any
		if err := json.Unmarshal([]byte(line), &entry); err != nil {
			t.Fatal(err)
		}
		message, _ := entry["msg"].(string)
		if message != "agent_process_started" && message != "agent_process_ended" {
			continue
		}
		events[message]++
		if got, ok := entry["version"]; !ok || got != version {
			t.Errorf("%s: version = %v, want %q", message, got, version)
		}
	}
	if started := events["agent_process_started"]; started == 0 || started != events["agent_process_ended"] {
		t.Errorf("process events = %v", events)
	}
}
