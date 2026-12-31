// SPDX-License-Identifier: FSL-1.1-ALv2

package api

import (
	"encoding/json"
	"os"
	"testing"
	"time"

	v1 "github.com/delinoio/mono/protos/delino/sandflow/v1"
	"github.com/delinoio/mono/servers/sandflow-api/internal/engine"
)

func TestWorkerState(t *testing.T) {
	t.Parallel()
	now := time.Unix(1720000000, 123456789).UTC()
	run, err := engine.NewRun("run", "workflow", engine.Definition{Mode: engine.ModeGoal, Source: "Read <file>"}, json.RawMessage(`{"number":123456789012345678901234567890}`), "old", now)
	if err != nil {
		t.Fatal(err)
	}
	step := &run.Steps[0]
	step.ID = "step"
	step.Attempts[0].ID = "attempt"
	step.Attempts[0].SessionID = "session"
	step.Attempts[0].State = json.RawMessage(`{"Cursor":4,"Started":false,"Text":""}`)
	step.WakeAt, run.WakeAt = &now, &now
	step.Status, run.Status = engine.StatusWaiting, engine.StatusWaiting
	raw, _, err := encode(execution{Run: run, OrganizationID: "org", RunnerProfileID: "profile", Vendor: v1.Vendor_VENDOR_OPENAI_CODEX, MemoryRevision: 7})
	if err != nil {
		t.Fatal(err)
	}
	fixture, err := os.ReadFile("../../worker/testdata/continuation.txt")
	if err != nil || string(raw)+"\n" != string(fixture) {
		t.Fatalf("Go execution format changed: %v", err)
	}
}
