// SPDX-License-Identifier: FSL-1.1-ALv2

package engine

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/delinoio/mono/go/uuidv7"
)

func fresh(t *testing.T, mode Mode) *Run {
	t.Helper()
	r, err := NewRun("run", "workflow", Definition{Mode: mode, Source: "goal", Constraints: "stay in scope"}, json.RawMessage(`{"ticket":2}`), "past", time.Unix(1000, 0).UTC())
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func restored(t *testing.T, r *Run) *Run {
	t.Helper()
	b, err := json.Marshal(r)
	if err != nil {
		t.Fatal(err)
	}
	var decoded Run
	if err := json.Unmarshal(b, &decoded); err != nil {
		t.Fatal(err)
	}
	return &decoded
}

func answer(t *testing.T, r *Run, step int, action Action, value string) {
	t.Helper()
	if err := r.Intervene(action, r.Steps[step].ID, json.RawMessage(value), r.UpdatedAt); err != nil {
		t.Fatal(err)
	}
	*r = *restored(t, r)
}

func step(t *testing.T, r *Run, kind Kind, status Status) *Step {
	t.Helper()
	s := Step{Kind: kind, Name: "Check"}
	if err := s.start(r.UpdatedAt); err != nil {
		t.Fatal(err)
	}
	s.Status = status
	if status == StatusPaused {
		s.Error = "unknown result"
		a := s.latest()
		a.DeviceID, a.Error, a.EndedAt = "host", s.Error, &r.UpdatedAt
	}
	r.Steps = append(r.Steps, s)
	r.schedule(r.UpdatedAt)
	return &r.Steps[len(r.Steps)-1]
}

func TestRetryPreservesCompletedSiblingsAndAttemptIdentity(t *testing.T) {
	t.Parallel()
	r := fresh(t, ModeTypeScript)
	r.Steps[0].finish(r.UpdatedAt, json.RawMessage(`{"steps":[]}`))
	step(t, r, KindCommand, StatusRunning).finish(r.UpdatedAt, json.RawMessage("1"))
	failed := step(t, r, KindCommand, StatusPaused)
	failed.latest().Output = json.RawMessage(`{"exitCode":1}`)
	id, first := failed.ID, failed.latest().ID
	if err := r.Intervene(ActionRetry, r.Steps[1].ID, nil, r.UpdatedAt); err == nil {
		t.Fatal("retried successful sibling")
	}
	answer(t, r, 2, ActionRetry, "")
	retry := r.Steps[2]
	if r.Status != StatusRunning || r.Steps[1].Status != StatusSucceeded || len(r.Steps[1].Attempts) != 1 || retry.ID != id || len(retry.Attempts) != 2 || retry.Attempts[0].ID != first || string(retry.Attempts[0].Output) != `{"exitCode":1}` || retry.latest().ID == first || !uuidv7.Valid(retry.latest().ID) || retry.latest().EndedAt != nil {
		t.Fatalf("unexpected retry %+v", r)
	}
}

func TestWaitsAndStaleSignals(t *testing.T) {
	t.Parallel()
	r := fresh(t, ModeTypeScript)
	r.Steps[0].finish(r.UpdatedAt, json.RawMessage(`{"steps":[]}`))
	step(t, r, KindSleep, StatusRunning).finish(r.UpdatedAt, json.RawMessage("null"))
	step(t, r, KindApproval, StatusWaiting)
	step(t, r, KindEvent, StatusWaiting)
	if err := r.Intervene(ActionApprove, r.Steps[3].ID, nil, r.UpdatedAt); err == nil {
		t.Fatal("event accepted an approval")
	}
	answer(t, r, 2, ActionReject, "")
	if err := r.Intervene(ActionApprove, r.Steps[2].ID, nil, r.UpdatedAt); err == nil {
		t.Fatal("repeated approval accepted")
	}
	answer(t, r, 3, ActionEvent, `{"value":22}`)
	if r.Status != StatusRunning || string(r.Steps[2].Result) != "false" || string(r.Steps[3].Result) != `{"value":22}` {
		t.Fatal("unexpected wait outcomes")
	}
	answer(t, r, 0, ActionCancel, "")
	if r.Status != StatusCancelled || r.Intervene(ActionCancel, "", nil, r.UpdatedAt) == nil {
		t.Fatal("cancel was not terminal")
	}
}

func TestManualResolutionPreservesFailureWithoutRedispatch(t *testing.T) {
	t.Parallel()
	const verified = `{"exitCode":0,"stdout":"verified","stderr":""}`
	r := fresh(t, ModeTypeScript)
	r.Steps[0].finish(r.UpdatedAt, json.RawMessage(`{"steps":[]}`))
	step(t, r, KindCommand, StatusPaused)
	for _, bad := range []string{
		`{"exitCode":1,"stdout":"","stderr":""}`,
		`{"exitCode":0,"stdout":null,"stderr":""}`,
		`{"exitCode":0,"stdout":"","stderr":"","owner":"another"}`,
		`{"sessionId":"","text":"verified"}`,
	} {
		if err := r.Intervene(ActionResolve, r.Steps[1].ID, json.RawMessage(bad), r.UpdatedAt); err == nil {
			t.Fatalf("accepted %s", bad)
		}
	}
	answer(t, r, 1, ActionResolve, verified)
	attempts := r.Steps[1].Attempts
	if len(attempts) != 2 || attempts[0].Manual || attempts[0].Error != "unknown result" || !attempts[1].Manual || attempts[1].DeviceID != "" || attempts[1].EndedAt == nil {
		t.Fatalf("lost manual provenance %+v", attempts)
	}
	if r.Status != StatusRunning || string(r.Steps[1].Result) != verified || string(attempts[1].Output) != verified {
		t.Fatal("manual resolution did not save the result for replay")
	}
}

func TestResolveCannotFabricateSessionsOrControllerDecisions(t *testing.T) {
	t.Parallel()
	valid := json.RawMessage(`{"sessionId":"","text":"verified"}`)
	if !validResolution(KindAgent, valid) || validResolution(KindAgent, json.RawMessage(`{"sessionId":"someone","text":"verified"}`)) {
		t.Fatal("invalid manual agent results")
	}
	for _, kind := range []Kind{KindApproval, KindEvent, KindManager, KindScript, KindSleep} {
		if validResolution(kind, valid) {
			t.Errorf("owner could resolve %s with an agent result", kind)
		}
	}
}

func TestManagerFailureRetryStartsFreshWithEvidence(t *testing.T) {
	t.Parallel()
	r := fresh(t, ModeGoal)
	r.Steps[0].finish(r.UpdatedAt, json.RawMessage(`{"steps":[]}`))
	r.ManagerSessionID = "stale"
	r.ManagerState = json.RawMessage(`{"Cursor":3}`)
	step(t, r, KindAgent, StatusPaused)
	const result = `{"sessionId":"","text":"manual note"}`
	answer(t, r, 1, ActionResolve, result)
	step(t, r, KindManager, StatusPaused)
	answer(t, r, 2, ActionRetry, "")
	if r.ManagerSessionID != "" || len(r.ManagerState) != 0 || !r.Steps[1].latest().Manual || string(r.Steps[1].Result) != result || r.Status != StatusRunning {
		t.Fatal("reused failed session or lost manual evidence")
	}
}
