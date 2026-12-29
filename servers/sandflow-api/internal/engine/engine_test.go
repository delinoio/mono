// SPDX-License-Identifier: FSL-1.1-ALv2

package engine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/delinoio/mono/go/uuidv7"
	"github.com/delinoio/mono/servers/sandflow-api/internal/sje"
)

type executorFunc func(Request) Response

func (f executorFunc) Execute(_ context.Context, r Request) (Response, error) {
	return f(r), nil
}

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

// Every turn crosses the same JSON boundary as a worker restart.
func turn(t *testing.T, r *Run, f executorFunc) {
	t.Helper()
	now := r.UpdatedAt
	if r.WakeAt != nil && now.Before(*r.WakeAt) {
		now = *r.WakeAt
	}
	if f == nil {
		f = func(req Request) Response { t.Errorf("unexpected %s dispatch", req.Kind); return Response{} }
	}
	if err := r.Advance(t.Context(), f, now); err != nil {
		t.Fatal(err)
	}
	*r = *restored(t, r)
}

func answer(t *testing.T, r *Run, step int, action Action, value string) {
	t.Helper()
	if err := r.Intervene(action, r.Steps[step].ID, json.RawMessage(value), r.UpdatedAt); err != nil {
		t.Fatal(err)
	}
	*r = *restored(t, r)
}

func decisionBody(body string) executorFunc {
	return func(Request) Response { return Response{Output: json.RawMessage(body)} }
}

func TestReplayAndRetryPreserveInvocationIdentity(t *testing.T) {
	r := fresh(t, ModeTypeScript)
	turn(t, r, decisionBody(`{"steps":[
		{"ordinal":1,"name":"Build","kind":"command","payload":{"command":["first"]}},
		{"ordinal":2,"name":"Build","kind":"command","payload":{"command":["second"]},"group":"batch","parent":1},
		{"ordinal":3,"name":"Build","kind":"command","payload":{"command":["third"]},"group":"batch","parent":1}]}`))
	if len(r.Steps) != 4 || r.Steps[2].ParentID != r.Steps[1].ID || r.Steps[2].GroupID != r.Steps[3].GroupID {
		t.Fatalf("incorrect batch %#v", r.Steps)
	}
	if r.Steps[1].ID == r.Steps[2].ID || !uuidv7.Valid(r.Steps[1].ID) {
		t.Fatal("step identity must not be derived from its name")
	}
	retried := r.Steps[2]
	turn(t, r, func(req Request) Response {
		if req.StepID == retried.ID {
			return Response{DeviceID: "device-1", Error: "failed", Output: json.RawMessage(`{"exitCode":1}`)}
		}
		return Response{Output: json.RawMessage(`1`)}
	})
	if r.Status != StatusPaused || r.Steps[1].Status != StatusSucceeded || r.Steps[3].Status != StatusSucceeded {
		t.Fatalf("wrong failure state %+v", r)
	}
	turn(t, r, nil)
	if err := r.Intervene(ActionRetry, r.Steps[3].ID, nil, r.UpdatedAt); err == nil {
		t.Fatal("retried successful sibling")
	}
	answer(t, r, 2, ActionRetry, "")
	turn(t, r, func(req Request) Response {
		if req.StepID != retried.ID || req.AttemptID == retried.latest().ID || !uuidv7.Valid(req.AttemptID) {
			t.Errorf("wrong retry identity %+v", req)
		}
		return Response{DeviceID: "device-2", Output: json.RawMessage("2")}
	})
	attempts := r.Steps[2].Attempts
	if len(attempts) != 2 || attempts[0].DeviceID != "device-1" || attempts[1].DeviceID != "device-2" || attempts[0].EndedAt == nil || attempts[1].EndedAt == nil || string(attempts[0].Output) != `{"exitCode":1}` {
		t.Fatalf("lost attempts %+v", attempts)
	}
	turn(t, r, nil)
	turn(t, r, func(req Request) Response {
		var replay sje.Request
		if req.Kind != KindScript || json.Unmarshal(req.Payload, &replay) != nil || len(replay.History) != 3 || replay.History[1].Step.Ordinal != 2 || replay.History[1].Step.Parent != 1 || string(replay.History[1].Result) != "2" {
			t.Errorf("unexpected replay %+v", replay)
		} else if !replay.History[0].MoreInBatch || !replay.History[1].MoreInBatch || replay.History[2].MoreInBatch {
			t.Error("parallel replay lost the batch boundary")
		}
		return Response{Output: json.RawMessage(`{"done":true,"output":{"ok":true}}`)}
	})
	if r.Status != StatusSucceeded || string(r.Output) != `{"ok":true}` {
		t.Fatal("missing terminal output")
	}
}

func TestRestartResumesPendingAttempt(t *testing.T) {
	r := fresh(t, ModeTypeScript)
	old := restored(t, r)
	id := r.Steps[0].latest().ID
	submit := func(req Request) Response {
		if req.AttemptID != id || len(req.State) != 0 {
			t.Errorf("resubmission id %+v", req)
		}
		return Response{SessionID: "sandbox", State: json.RawMessage(`{"offset":42}`), Pending: true}
	}
	turn(t, r, submit)
	// A crash loses the commit of a successful submission.
	turn(t, old, submit)
	if r.Status != StatusWaiting || r.WakeAt == nil {
		t.Fatal("did not schedule a poll")
	}
	if err := r.Advance(t.Context(), nil, r.WakeAt.Add(-time.Millisecond)); err != nil {
		t.Fatal(err)
	}
	turn(t, r, func(req Request) Response {
		if req.AttemptID != id || string(req.State) != `{"offset":42}` || req.SessionID != "sandbox" {
			t.Errorf("lost poll state %+v", req)
		}
		return Response{Output: json.RawMessage(`{"done":true,"output":null}`)}
	})
	if r.Status != StatusSucceeded || len(r.Steps[0].latest().State) != 0 {
		t.Fatal("pending state retained after completion")
	}
}

func TestWaitsAndStaleSignals(t *testing.T) {
	r := fresh(t, ModeTypeScript)
	turn(t, r, decisionBody(`{"steps":[
		{"ordinal":1,"kind":"sleep","name":"Delay","payload":{"ms":200}},
		{"ordinal":2,"kind":"approval","name":"Ship","payload":{"prompt":"Ship?"}},
		{"ordinal":3,"kind":"event","name":"Ready","payload":{"event":"Ready"}}]}`))
	if r.Status != StatusWaiting || r.WakeAt == nil || r.WakeAt.Sub(r.Steps[1].latest().StartedAt) != 200*time.Millisecond {
		t.Fatalf("missing sleep %+v", r.WakeAt)
	}
	turn(t, r, nil)
	if r.Status != StatusWaiting || r.WakeAt != nil || r.Steps[1].Status != StatusSucceeded {
		t.Fatal("timers did not settle correctly")
	}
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
	turn(t, r, nil)
	if r.Status != StatusCancelled || r.Intervene(ActionCancel, "", nil, r.UpdatedAt) == nil {
		t.Fatal("cancel was not terminal")
	}
}

func TestOnlyExplicitAutomaticRetry(t *testing.T) {
	r := fresh(t, ModeTypeScript)
	turn(t, r, decisionBody(`{"steps":[{"ordinal":1,"kind":"agent","name":"Task","payload":{"prompt":"Review"},"retries":1}]}`))
	fail := func(Request) Response { return Response{Error: "failed"} }
	turn(t, r, fail)
	if r.Status != StatusRunning || len(r.Steps[1].Attempts) != 2 {
		t.Fatal("missing retry")
	}
	turn(t, r, fail)
	if r.Status != StatusPaused || len(r.Steps[1].Attempts) != 2 {
		t.Fatal("exceeded retry budget")
	}
}

func TestManagerDelegationAndMemory(t *testing.T) {
	for _, action := range []Action{ActionApprove, ActionReject} {
		t.Run(string(action), func(t *testing.T) {
			r := fresh(t, ModeGoal)
			turn(t, r, func(req Request) Response {
				if req.Kind != KindManager || req.SessionID != "" || !strings.Contains(string(req.Payload), "past") || !strings.Contains(string(req.Payload), "stay in scope") {
					t.Error("missing initial manager context")
				}
				return Response{SessionID: "manager", State: json.RawMessage(`{"cursor":4}`), Output: json.RawMessage(`{"steps":[{"kind":"agent","name":"Check","payload":{"prompt":"verify"}}]}`)}
			})
			if len(r.Steps) != 2 || !r.Steps[1].Gate || r.WakeAt != nil || !strings.Contains(string(r.Steps[1].Payload), "verify") {
				t.Fatal("expected explicit batch gate")
			}
			turn(t, r, nil)
			answer(t, r, 1, action, "")
			turn(t, r, nil)
			evidence := "false"
			if action == ActionApprove {
				evidence = "checked"
				turn(t, r, func(req Request) Response {
					if req.Kind != KindAgent || req.SessionID != "" || len(req.PreviousState) != 0 {
						t.Errorf("worker inherited manager state %+v", req)
					}
					return Response{SessionID: "worker", Output: json.RawMessage(`{"text":"checked"}`)}
				})
				turn(t, r, nil)
			}
			turn(t, r, func(req Request) Response {
				if req.Kind != KindManager || req.SessionID != "manager" || string(req.PreviousState) != `{"cursor":4}` || !strings.Contains(string(req.Payload), evidence) {
					t.Errorf("missing evidence or cursor %+v", req)
				}
				return Response{Output: json.RawMessage(`{"done":true,"output":"finished","memory":"new finding"}`)}
			})
			if r.Status != StatusSucceeded || r.Memory != "new finding" {
				t.Fatal("manager could not update memory")
			}
			next, err := NewRun("another", r.WorkflowID, r.Definition, nil, r.Memory, r.UpdatedAt)
			if err != nil || next.ManagerSessionID != "" || len(next.ManagerState) != 0 || len(next.Steps) != 1 {
				t.Fatal("cross-run manager session leak")
			}
		})
	}
}

func TestManagerInvalidDecisionHasNoPartialDispatch(t *testing.T) {
	for _, body := range []string{
		`{"done":true,"output":1,"memory":""}`,
		`{"done":true,"output":1,"memory":"bad\u0000memory"}`,
		`{"steps":[{"name":"foo","kind":"agent","payload":{"prompt":"test"}},{"kind":"manager","name":"other"}]}`,
		`{"steps":[{"kind":"command","name":"foo","payload":{"command":["echo"],"owner":"other"}}]}`,
		`{"done":true,"output":null,"allowDelegation":true}`,
		`{"steps":[]}`,
		`not json`,
	} {
		r := fresh(t, ModeGoal)
		r.Definition.AllowDelegation = true
		turn(t, r, decisionBody(body))
		if r.Status != StatusPaused || len(r.Steps) != 1 || r.Memory != "past" {
			t.Errorf("accepted %s", body)
		}
	}
}

func TestBoundedPollFairness(t *testing.T) {
	r := fresh(t, ModeGoal)
	r.Definition.AllowDelegation = true
	ops := make([]string, maxParallel+1)
	for i := range ops {
		ops[i] = fmt.Sprintf(`{"kind":"agent","name":"task-%d","payload":{"prompt":"review"}}`, i)
	}
	turn(t, r, decisionBody(`{"steps":[`+strings.Join(ops, ",")+`]}`))
	var count atomic.Int64
	pending := func(Request) Response { count.Add(1); return Response{Pending: true} }
	turn(t, r, pending)
	if count.Load() != maxParallel || r.Status != StatusRunning {
		t.Fatal("poll limit ignored")
	}
	r.UpdatedAt = r.UpdatedAt.Add(time.Minute)
	turn(t, r, pending)
	if r.Steps[len(r.Steps)-1].Status != StatusWaiting {
		t.Fatal("later steps starved")
	}
}

type failedTransport struct{}

func (failedTransport) Execute(context.Context, Request) (Response, error) {
	return Response{}, errors.New("private contents")
}

func TestTransportErrorIsNotExposed(t *testing.T) {
	r := fresh(t, ModeGoal)
	if err := r.Advance(t.Context(), failedTransport{}, r.UpdatedAt); err != nil {
		t.Fatal(err)
	}
	if r.Status != StatusPaused || strings.Contains(r.Error, "private contents") {
		t.Fatal("unsafe transport failure")
	}
}

func TestManualResolutionPreservesFailureWithoutRedispatch(t *testing.T) {
	const verified = `{"exitCode":0,"stdout":"verified","stderr":""}`
	r := fresh(t, ModeTypeScript)
	turn(t, r, decisionBody(`{"steps":[{"ordinal":1,"name":"Publish","kind":"command","payload":{"command":["publish"]}}]}`))
	turn(t, r, func(Request) Response { return Response{Error: "unknown result", DeviceID: "host"} })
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
	turn(t, r, nil)
	turn(t, r, func(req Request) Response {
		var script sje.Request
		if req.Kind != KindScript || json.Unmarshal(req.Payload, &script) != nil || len(script.History) != 1 || string(script.History[0].Result) != verified {
			t.Errorf("unexpected replay %+v", script)
		}
		return Response{Output: json.RawMessage(`{"done":true,"output":"complete"}`)}
	})
	if r.Status != StatusSucceeded {
		t.Fatal("replacement did not complete the workflow")
	}
}

func TestResolveCannotFabricateSessionsOrControllerDecisions(t *testing.T) {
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
	r := fresh(t, ModeGoal)
	r.Definition.AllowDelegation = true
	turn(t, r, func(Request) Response {
		return Response{SessionID: "stale", State: json.RawMessage(`{"cursor":3}`), Output: json.RawMessage(`{"steps":[{"name":"Next","kind":"agent","payload":{"prompt":"go"}}]}`)}
	})
	turn(t, r, func(Request) Response { return Response{Error: "unknown"} })
	answer(t, r, 1, ActionResolve, `{"sessionId":"","text":"manual note"}`)
	turn(t, r, nil)
	turn(t, r, decisionBody(`{"invalid":true}`))
	answer(t, r, 2, ActionRetry, "")
	turn(t, r, func(req Request) Response {
		if req.Kind != KindManager || req.SessionID != "" || len(req.PreviousState) != 0 || !strings.Contains(string(req.Payload), "manual note") || !strings.Contains(string(req.Payload), "owner_supplied") {
			t.Errorf("failed session reused or missing evidence %+v", req)
		}
		return Response{Output: json.RawMessage(`{"done":true,"output":true}`)}
	})
	if r.Status != StatusSucceeded {
		t.Fatal(r.Status)
	}
}

func TestManagerPromptKeepsEveryLatestBatchResultWithinPreviewBudget(t *testing.T) {
	r := fresh(t, ModeGoal)
	r.ManagerSessionID = "manager"
	r.Steps = []Step{{Kind: KindManager, Attempts: []Attempt{{}}}}
	for i := 0; i < 128; i++ {
		r.Steps = append(r.Steps, Step{
			Kind: KindAgent, Name: fmt.Sprintf("step-%03d-%s", i, strings.Repeat("a&<b", 60)),
			Result: json.RawMessage(`"` + strings.Repeat("x", 20<<10) + `"`), Attempts: []Attempt{{}},
		})
	}
	r.Steps = append(r.Steps, Step{Kind: KindManager, Attempts: []Attempt{{}}})

	var context map[string]json.RawMessage
	prompt := r.prompt()
	if err := json.Unmarshal([]byte(prompt[strings.Index(prompt, "\n{")+1:]), &context); err != nil {
		t.Fatal(err)
	}
	var results []managerEvidence
	if err := json.Unmarshal(context["latest_results_newest_first"], &results); err != nil {
		t.Fatal(err)
	}
	if len(results) != 128 {
		t.Fatalf("prompt included %d latest results, want all 128", len(results))
	}
	for i, result := range results {
		if result.Name != fmt.Sprintf("step-%03d-%s", 127-i, strings.Repeat("a&<b", 60)) {
			t.Fatalf("result %d has name %q", i, result.Name)
		}
	}
	if total := evidenceBudgetSize(results); total > 128<<10 {
		t.Fatalf("serialized evidence used %d bytes, over 128 KiB", total)
	}
}

func TestManagerPromptDetectsSerializedOverflowOnFastPath(t *testing.T) {
	r := fresh(t, ModeGoal)
	r.Steps = []Step{{Kind: KindManager, Attempts: []Attempt{{}}}}
	for i := 0; i < 128; i++ {
		name := strings.Repeat("&", 130) + strings.Repeat("a", 126)
		if err := sje.Validate(sje.Step{Ordinal: i + 1, Kind: "agent", Name: name, Payload: json.RawMessage(`{"prompt":"work"}`)}); err != nil {
			t.Fatalf("escaped name failed validation: %v", err)
		}
		r.Steps = append(r.Steps, Step{
			Kind: KindAgent, Name: name, Result: json.RawMessage(`"` + strings.Repeat("x", 128) + `"`), Attempts: []Attempt{{}},
		})
	}
	r.Steps = append(r.Steps, Step{Kind: KindManager, Attempts: []Attempt{{}}})

	var context map[string]json.RawMessage
	prompt := r.prompt()
	if err := json.Unmarshal([]byte(prompt[strings.Index(prompt, "\n{")+1:]), &context); err != nil {
		t.Fatal(err)
	}
	var results []managerEvidence
	if err := json.Unmarshal(context["latest_results_newest_first"], &results); err != nil {
		t.Fatal(err)
	}
	if len(results) != 128 {
		t.Fatalf("prompt included %d latest results, want 128", len(results))
	}
	for _, result := range results {
		if result.NameTruncated || result.Name != strings.Repeat("&", 130)+strings.Repeat("a", 126) {
			t.Fatal("short-result overflow changed a name")
		}
	}
	if total := evidenceBudgetSize(results); total > 128<<10 {
		t.Fatalf("serialized evidence used %d bytes, over 128 KiB", total)
	}
}

func TestManagerPromptBoundsNamesWhenNamesAloneExceedBudget(t *testing.T) {
	r := fresh(t, ModeGoal)
	r.Steps = []Step{{Kind: KindManager, Attempts: []Attempt{{}}}}
	name := strings.Repeat("\x01", 256)
	if err := sje.Validate(sje.Step{Ordinal: 1, Kind: "agent", Name: name, Payload: json.RawMessage(`{"prompt":"work"}`)}); err != nil {
		t.Fatalf("control-character name failed validation: %v", err)
	}
	for i := 0; i < 128; i++ {
		r.Steps = append(r.Steps, Step{Kind: KindAgent, Name: name, Result: json.RawMessage(`"ok"`), Attempts: []Attempt{{}}})
	}
	r.Steps = append(r.Steps, Step{Kind: KindManager, Attempts: []Attempt{{}}})

	var context map[string]json.RawMessage
	prompt := r.prompt()
	if err := json.Unmarshal([]byte(prompt[strings.Index(prompt, "\n{")+1:]), &context); err != nil {
		t.Fatal(err)
	}
	var results []managerEvidence
	if err := json.Unmarshal(context["latest_results_newest_first"], &results); err != nil {
		t.Fatal(err)
	}
	if len(results) != 128 {
		t.Fatalf("prompt included %d latest results, want 128", len(results))
	}
	for _, result := range results {
		if !result.NameTruncated || !strings.HasSuffix(result.Name, "…") {
			t.Fatal("oversized name was not visibly truncated")
		}
	}
	if total := evidenceBudgetSize(results); total > 128<<10 {
		t.Fatalf("serialized evidence used %d bytes, over 128 KiB", total)
	}
}

func TestManagerFreshPromptCountsOmittedEarlierResults(t *testing.T) {
	r := fresh(t, ModeGoal)
	r.Steps = []Step{{Kind: KindManager, Attempts: []Attempt{{}}}}
	for i := 0; i < 4; i++ {
		r.Steps = append(r.Steps, Step{Kind: KindAgent, Name: fmt.Sprintf("older-%d", i), Result: json.RawMessage(`"` + strings.Repeat("o", 20<<10) + `"`), Attempts: []Attempt{{}}})
	}
	r.Steps = append(r.Steps, Step{Kind: KindManager, Attempts: []Attempt{{}}})
	for i := 0; i < 10; i++ {
		r.Steps = append(r.Steps, Step{Kind: KindCommand, Name: fmt.Sprintf("latest-%d", i), Result: json.RawMessage(`"` + strings.Repeat("n", 20<<10) + `"`), Attempts: []Attempt{{}}})
	}
	r.Steps = append(r.Steps, Step{Kind: KindManager, Attempts: []Attempt{{}}})

	var context map[string]json.RawMessage
	prompt := r.prompt()
	if err := json.Unmarshal([]byte(prompt[strings.Index(prompt, "\n{")+1:]), &context); err != nil {
		t.Fatal(err)
	}
	var omitted int
	if err := json.Unmarshal(context["omitted_earlier_results"], &omitted); err != nil {
		t.Fatalf("missing omitted earlier count: %v", err)
	}
	if omitted != 4 {
		t.Fatalf("omitted %d earlier results, want 4", omitted)
	}
	var latest []struct {
		Name string `json:"name"`
	}
	if err := json.Unmarshal(context["latest_results_newest_first"], &latest); err != nil {
		t.Fatal(err)
	}
	if len(latest) != 10 || latest[0].Name != "latest-9" || latest[9].Name != "latest-0" {
		t.Fatalf("latest batch missing or out of order: %#v", latest)
	}
}

func TestManagerFreshPromptUsesRemainingBudgetForEarlierResults(t *testing.T) {
	r := fresh(t, ModeGoal)
	r.Steps = []Step{{Kind: KindManager, Attempts: []Attempt{{}}}}
	for i := 0; i < 9; i++ {
		r.Steps = append(r.Steps, Step{Kind: KindAgent, Name: fmt.Sprintf("older-%d", i), Result: json.RawMessage(`"` + strings.Repeat("o", 20<<10) + `"`), Attempts: []Attempt{{}}})
	}
	r.Steps = append(r.Steps, Step{Kind: KindManager, Attempts: []Attempt{{}}})
	for i := 0; i < 2; i++ {
		r.Steps = append(r.Steps, Step{Kind: KindCommand, Name: fmt.Sprintf("latest-%d", i), Result: json.RawMessage(`"ok"`), Attempts: []Attempt{{}}})
	}
	r.Steps = append(r.Steps, Step{Kind: KindManager, Attempts: []Attempt{{}}})

	var context map[string]json.RawMessage
	prompt := r.prompt()
	if err := json.Unmarshal([]byte(prompt[strings.Index(prompt, "\n{")+1:]), &context); err != nil {
		t.Fatal(err)
	}
	var latest []struct {
		Name string `json:"name"`
	}
	if err := json.Unmarshal(context["latest_results_newest_first"], &latest); err != nil {
		t.Fatal(err)
	}
	if len(latest) <= 2 || latest[0].Name != "latest-1" || latest[1].Name != "latest-0" {
		t.Fatalf("remaining budget was not used for earlier results: %#v", latest)
	}
	var omitted int
	if err := json.Unmarshal(context["omitted_earlier_results"], &omitted); err != nil || omitted == 0 {
		t.Fatalf("earlier omitted results were not counted: count=%d err=%v", omitted, err)
	}
}

func TestManagerPromptSmallBatchKeepsLegacyShape(t *testing.T) {
	r := fresh(t, ModeGoal)
	r.Steps = []Step{
		{Kind: KindAgent, Name: "small", Result: json.RawMessage(`"ok"`), Attempts: []Attempt{{}}},
		{Kind: KindManager, Attempts: []Attempt{{}}},
	}
	if got, want := r.prompt(), managerProtocol+`{"constraints":"stay in scope","goal":"goal","input":{"ticket":2},"latest_results_newest_first":[{"kind":"agent","name":"small","result":"ok"}],"workflow_memory":"past"}`; got != want {
		t.Fatalf("small batch prompt changed\ngot:  %s\nwant: %s", got, want)
	}
}
