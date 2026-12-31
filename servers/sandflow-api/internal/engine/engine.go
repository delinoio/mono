// SPDX-License-Identifier: FSL-1.1-ALv2

package engine

import (
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/delinoio/mono/go/uuidv7"
)

const maxValue = 64 << 10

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
	s.Status, s.Result, s.WakeAt = StatusSucceeded, output, nil
	a := s.latest()
	a.EndedAt, a.Output, a.State = &now, output, nil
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

// SendEvent settles only waiters already present in this locked run.
func (r *Run) SendEvent(name, stepID string, value json.RawMessage, now time.Time) error {
	if r.Status == StatusSucceeded || r.Status == StatusCancelled || name == "" || len(value) > maxValue || !json.Valid(value) {
		return errors.New("invalid event or terminal run")
	}
	matched := false
	for i := range r.Steps {
		s := &r.Steps[i]
		if s.Kind != KindEvent || s.Status != StatusWaiting || stepID != "" && s.ID != stepID {
			continue
		}
		var payload struct{ Event string }
		if json.Unmarshal(s.Payload, &payload) == nil && payload.Event == name {
			s.finish(now, value)
			matched = true
		}
	}
	if !matched {
		return errors.New("no matching event waiter")
	}
	r.schedule(now)
	return nil
}
