// SPDX-License-Identifier: FSL-1.1-ALv2

package engine

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/delinoio/mono/go/uuidv7"
)

const (
	pollInterval = 2 * time.Second
	maxParallel  = 8
	maxValue     = 64 << 10
)

func NewRun(id, workflowID string, def Definition, input json.RawMessage, memory string, now time.Time) (*Run, error) {
	if len(input) == 0 {
		input = json.RawMessage("null")
	}
	if id == "" || workflowID == "" || (def.Mode != ModeTypeScript && def.Mode != ModeGoal) ||
		strings.TrimSpace(def.Source) == "" || len(def.Source) > 128<<10 || len(def.Constraints) > 16<<10 ||
		len(input) > maxValue || !json.Valid(input) || !validMemory(memory) {
		return nil, errors.New("invalid workflow definition, input or memory")
	}
	r := &Run{
		ID: id, WorkflowID: workflowID, Definition: def, Input: input, Memory: memory,
		Status: StatusRunning, CreatedAt: now, UpdatedAt: now,
	}
	if err := r.controller(now); err != nil {
		return nil, err
	}
	return r, nil
}

func validMemory(memory string) bool {
	return len(memory) <= maxValue && !strings.ContainsRune(memory, 0)
}

func (r *Run) controller(now time.Time) error {
	step := Step{Kind: KindScript, Name: "Run TypeScript"}
	if r.Definition.Mode == ModeGoal {
		step.Kind, step.Name = KindManager, "Plan next steps"
	}
	if err := step.start(now); err != nil {
		return err
	}
	r.Steps = append(r.Steps, step)
	return nil
}

func (s *Step) start(now time.Time) error {
	var err error
	if s.ID == "" {
		s.ID, err = uuidv7.NewString()
		if err != nil {
			return err
		}
	}
	id, err := uuidv7.NewString()
	if err != nil {
		return err
	}
	s.Status, s.Error, s.WakeAt = StatusRunning, "", nil
	s.Attempts = append(s.Attempts, Attempt{ID: id, StartedAt: now})
	return nil
}

func (s *Step) latest() *Attempt {
	return &s.Attempts[len(s.Attempts)-1]
}

func (s *Step) finish(now time.Time, output json.RawMessage) {
	if len(output) == 0 {
		output = json.RawMessage("null")
	}
	s.Status, s.Result, s.WakeAt = StatusSucceeded, output, nil
	a := s.latest()
	a.EndedAt, a.Output, a.State = &now, output, nil
}

func (s *Step) fail(now time.Time, reason string) error {
	a := s.latest()
	a.EndedAt, a.Error, a.State = &now, reason, nil
	s.Status, s.Error, s.WakeAt = StatusPaused, reason, nil
	if len(s.Attempts) <= s.Retries {
		return s.start(now)
	}
	return nil
}

// A manual resolution must match the SDK result type. Never allow it to
// invent a SandCrew session, authorize a proposal or change replay history.
func validResolution(kind Kind, value json.RawMessage) bool {
	var fields map[string]json.RawMessage
	if len(value) > maxValue || json.Unmarshal(value, &fields) != nil {
		return false
	}
	text := func(name string) *string {
		var s *string
		if json.Unmarshal(fields[name], &s) != nil {
			return nil
		}
		return s
	}
	switch kind {
	case KindCommand:
		return len(fields) == 3 && string(fields["exitCode"]) == "0" && text("stdout") != nil && text("stderr") != nil
	case KindAgent:
		body, session := text("text"), text("sessionId")
		return len(fields) == 2 && body != nil && strings.TrimSpace(*body) != "" && session != nil && *session == ""
	}
	return false
}

// Intervene accepts one owner action. Step IDs prevent a stale answer to a
// repeated event or approval name from settling a later invocation.
func (r *Run) Intervene(action Action, stepID string, value json.RawMessage, now time.Time) error {
	if r.Status == StatusSucceeded || r.Status == StatusCancelled {
		return errors.New("run has ended")
	}
	if action == ActionCancel {
		r.Status, r.UpdatedAt, r.WakeAt = StatusCancelled, now, nil
		for i := range r.Steps {
			step := &r.Steps[i]
			if step.Status == StatusRunning || step.Status == StatusWaiting {
				step.Status, step.WakeAt = StatusCancelled, nil
				step.latest().EndedAt = &now
			}
		}
		return nil
	}
	for i := range r.Steps {
		s := &r.Steps[i]
		if s.ID != stepID {
			continue
		}
		switch {
		case action == ActionResolve && r.Status == StatusPaused && s.Status == StatusPaused && validResolution(s.Kind, value):
			if err := s.start(now); err != nil {
				return err
			}
			s.latest().Manual = true
			s.finish(now, value)
		case action == ActionRetry && r.Status == StatusPaused && s.Status == StatusPaused:
			if err := s.start(now); err != nil {
				return err
			}
			if s.Kind == KindManager {
				// A failed turn may leave unread messages in the old session.
				r.ManagerSessionID, r.ManagerState = "", nil
			}
		case s.Kind == KindApproval && s.Status == StatusWaiting && (action == ActionApprove || action == ActionReject):
			if action == ActionApprove {
				s.finish(now, json.RawMessage("true"))
			} else {
				s.finish(now, json.RawMessage("false"))
			}
		case action == ActionEvent && s.Kind == KindEvent && s.Status == StatusWaiting:
			if len(value) > maxValue || !json.Valid(value) {
				return errors.New("event needs a JSON value of at most 64 KiB")
			}
			s.finish(now, value)
		default:
			return errors.New("action does not match step state")
		}
		r.schedule(now)
		return nil
	}
	return errors.New("unknown step")
}

// schedule combines independent timers. A run with only unresolved owner
// inputs has no timestamp, so workers do not poll it.
func (r *Run) schedule(now time.Time) {
	r.UpdatedAt, r.WakeAt, r.Error = now, nil, ""
	if r.Status == StatusSucceeded || r.Status == StatusCancelled {
		return
	}
	ready, waiting := false, false
	for i := range r.Steps {
		s := &r.Steps[i]
		switch s.Status {
		case StatusPaused:
			r.Status, r.Error, r.WakeAt = StatusPaused, s.Error, nil
			return
		case StatusRunning:
			ready = true
		case StatusWaiting:
			waiting = true
			if s.WakeAt != nil && (r.WakeAt == nil || s.WakeAt.Before(*r.WakeAt)) {
				r.WakeAt = s.WakeAt
			}
		}
	}
	if ready || !waiting {
		r.Status, r.WakeAt = StatusRunning, nil
	} else {
		r.Status = StatusWaiting
	}
}

// Advance never dispatches a newly allocated attempt within the same turn.
// A lost commit can therefore replay an Execute call with its original ID.
// On a non-nil error the caller must discard the in-memory run.
func (r *Run) Advance(ctx context.Context, executor Executor, now time.Time) error {
	if r.Status != StatusRunning && (r.Status != StatusWaiting || r.WakeAt == nil || r.WakeAt.After(now)) {
		return nil
	}
	var indexes []int
	for i := range r.Steps {
		s := &r.Steps[i]
		if s.Status == StatusWaiting && s.WakeAt != nil && !s.WakeAt.After(now) {
			if s.Kind == KindSleep {
				s.finish(now, nil)
				continue
			}
			indexes = append(indexes, i)
		} else if s.Status == StatusRunning {
			indexes = append(indexes, i)
		}
	}
	if len(indexes) == 0 {
		r.schedule(now)
		if r.Status != StatusRunning {
			return nil
		}
		last := r.Steps[len(r.Steps)-1]
		if last.Gate && string(last.Result) == "true" {
			// The preceding manager's immutable decision is precisely the
			// batch presented to the owner when the gate was created.
			return r.dispatchApproved(now)
		}
		return r.controller(now)
	}
	// Prioritize first submissions, then poll the oldest deadlines first.
	// Otherwise one full group of slow calls could starve every later step.
	slices.SortStableFunc(indexes, func(i, j int) int {
		a, b := r.Steps[i].WakeAt, r.Steps[j].WakeAt
		if a == nil && b == nil {
			return 0
		}
		if a == nil {
			return -1
		}
		if b == nil {
			return 1
		}
		return a.Compare(*b)
	})
	indexes = indexes[:min(len(indexes), maxParallel)]
	responses := make([]Response, len(indexes))
	started := time.Now()
	ended := make([]time.Time, len(indexes))
	pollCtx, cancel := context.WithTimeout(ctx, 40*time.Second)
	defer cancel()
	var workers sync.WaitGroup
	for j, i := range indexes {
		workers.Go(func() {
			req := r.request(&r.Steps[i])
			resp, err := executor.Execute(pollCtx, req)
			ended[j] = now.Add(time.Since(started))
			if err != nil {
				resp = Response{Error: "The executor could not complete this attempt."}
			}
			responses[j] = resp
		})
	}
	workers.Wait()
	if err := ctx.Err(); err != nil {
		return err
	}
	for j, i := range indexes {
		if err := r.consume(i, responses[j], ended[j]); err != nil {
			return err
		}
	}
	r.schedule(now.Add(time.Since(started)))
	return nil
}

func (r *Run) consume(index int, resp Response, now time.Time) error {
	step := &r.Steps[index]
	attempt := step.latest()
	if resp.SessionID != "" {
		attempt.SessionID = resp.SessionID
	}
	if resp.DeviceID != "" {
		attempt.DeviceID = resp.DeviceID
	}
	if len(resp.State) > 5<<20 || (len(resp.State) > 0 && !json.Valid(resp.State)) ||
		(len(resp.Output) > 0 && !json.Valid(resp.Output)) {
		resp = Response{Error: "The executor returned invalid state or output."}
	}
	if resp.Error == "" && resp.Pending {
		wake := now.Add(pollInterval)
		step.WakeAt, step.Status, attempt.State = &wake, StatusWaiting, resp.State
		return nil
	}
	attempt.Output = resp.Output
	if resp.Error == "" && (step.Kind == KindManager || step.Kind == KindScript) {
		// Validate all proposed work before exposing any of it to Execute.
		// A successful turn can append to Steps and invalidate step.
		return r.applyDecision(step, resp, now)
	}
	if resp.Error != "" {
		slog.Warn("sandflow_attempt_failed", "run_id", r.ID, "step_id", step.ID, "attempt_id", attempt.ID, "kind", step.Kind)
		return step.fail(now, resp.Error)
	}
	step.finish(now, resp.Output)
	return nil
}
