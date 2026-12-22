// SPDX-License-Identifier: FSL-1.1-ALv2

package store

import (
	"encoding/json"
	"errors"
	"os"
	"testing"
)

// The hook sees the exact content of each agent.json write before the file
// changes, and an error from it keeps the previous file.
func TestAgentWriteHookObservesAndFailsWrites(t *testing.T) {
	st, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	var seen [][]byte
	sentinel := errors.New("injected agent write failure")
	restore := st.SetAgentWriteHookForTest(func(data []byte) error {
		seen = append(seen, append([]byte(nil), data...))
		if len(seen) > 1 {
			return sentinel
		}
		return nil
	})
	if _, err := st.UpdateAgent(func(a *AgentState) error { a.APIURL = "https://first.example"; return nil }); err != nil {
		t.Fatal(err)
	}
	if len(seen) != 1 {
		t.Fatalf("write attempts after the first update: %d", len(seen))
	}
	var observed AgentState
	if err := json.Unmarshal(seen[0], &observed); err != nil || observed.APIURL != "https://first.example" {
		t.Fatalf("observed content: %+v %v", observed, err)
	}
	onDisk, err := os.ReadFile(st.Path(AgentFile))
	if err != nil || string(onDisk) != string(seen[0]) {
		t.Fatalf("saved file differs from the observed write: %q %v", onDisk, err)
	}

	if _, err := st.UpdateAgent(func(a *AgentState) error { a.APIURL = "https://second.example"; return nil }); !errors.Is(err, sentinel) {
		t.Fatalf("second update error: %v", err)
	}
	if len(seen) != 2 {
		t.Fatalf("write attempts after the rejected update: %d", len(seen))
	}
	a, err := st.LoadAgent()
	if err != nil || a.APIURL != "https://first.example" {
		t.Fatalf("a rejected write changed the saved state: %+v %v", a, err)
	}

	// Removing the hook restores the plain write.
	restore()
	if _, err := st.UpdateAgent(func(a *AgentState) error { a.APIURL = "https://third.example"; return nil }); err != nil {
		t.Fatal(err)
	}
	if len(seen) != 2 {
		t.Fatalf("the removed hook still observed a write: %d", len(seen))
	}
}

// A hook belongs to one Store.
func TestAgentWriteHookIsPerStore(t *testing.T) {
	hooked, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	other, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	sentinel := errors.New("injected agent write failure")
	t.Cleanup(hooked.SetAgentWriteHookForTest(func([]byte) error { return sentinel }))
	if _, err := hooked.UpdateAgent(func(*AgentState) error { return nil }); !errors.Is(err, sentinel) {
		t.Fatalf("hooked store: %v", err)
	}
	if _, err := other.UpdateAgent(func(*AgentState) error { return nil }); err != nil {
		t.Fatalf("other store: %v", err)
	}
}
