// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build linux || darwin

package ops_test

import (
	"encoding/json"
	"io"
	"log/slog"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/ops"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/store"
)

// startDispatcher starts a dispatcher on a state directory whose execs.json
// holds content; nil leaves the file absent. It returns the file after the
// start attempt.
func startDispatcher(t *testing.T, content []byte, now time.Time) ([]byte, error) {
	t.Helper()
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if content != nil {
		if err := os.WriteFile(st.Path(store.ExecsFile), content, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	d, startErr := ops.New(nil, st, ops.Options{
		Now:    func() time.Time { return now },
		Logger: slog.New(slog.NewJSONHandler(io.Discard, nil)),
	})
	if startErr == nil {
		d.Close()
	}
	got, err := os.ReadFile(st.Path(store.ExecsFile))
	if err != nil {
		t.Fatal(err)
	}
	return got, startErr
}

func TestNewKeepsNullExecRecords(t *testing.T) {
	t.Parallel()
	got, err := startDispatcher(t, []byte("null\n"), time.Now())
	if err == nil || !strings.Contains(err.Error(), "expected an exec record array, got null") {
		t.Fatalf("start with null exec records: %v", err)
	}
	if string(got) != "null\n" {
		t.Fatalf("execs.json changed: %q", got)
	}
}

func TestNewStartsWithoutExecRecords(t *testing.T) {
	t.Parallel()
	for name, content := range map[string][]byte{"missing file": nil, "empty array": []byte("[]\n")} {
		t.Run(name, func(t *testing.T) {
			got, err := startDispatcher(t, content, time.Now())
			if err != nil || strings.TrimSpace(string(got)) != "[]" {
				t.Fatalf("execs.json %q, error %v", got, err)
			}
		})
	}
}

func TestNewKeepsRetainedExecRecords(t *testing.T) {
	t.Parallel()
	now := time.Now()
	content, err := json.Marshal([]map[string]any{
		{"exec_id": "retained", "id_time": now.Add(-time.Minute)},
		{"exec_id": "expired", "id_time": now.Add(-time.Hour)},
	})
	if err != nil {
		t.Fatal(err)
	}
	got, err := startDispatcher(t, content, now)
	if err != nil {
		t.Fatal(err)
	}
	var records []struct {
		ExecID string `json:"exec_id"`
	}
	if err := json.Unmarshal(got, &records); err != nil {
		t.Fatal(err)
	}
	if len(records) != 1 || records[0].ExecID != "retained" {
		t.Fatalf("records after start: %+v", records)
	}
}
