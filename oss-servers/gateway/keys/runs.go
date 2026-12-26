// SPDX-License-Identifier: Apache-2.0

package keys

import (
	"cmp"
	"math"
	"slices"
	"time"

	"github.com/delinoio/mono/oss-servers/gateway/schema"
)

// Runtime identifies a registered webhook destination. It is never a URL
// supplied to an HTTP client by the agent.
type Run struct {
	ID, Workspace, KeyID, ParentID, Runtime string
	Caps
	Usage                             Caps
	StartedAt, StoppedAt, ConfirmedAt time.Time
	StoppedBy, ConfirmedBy            string
}

type Event struct {
	RunID, RequestID, Kind, Failure string
	At                              time.Time
	DurationMS, Tokens, MicroUSD    int64
}

type Outcome string

func (Outcome) EnumValues() []string { return schema.Names(Success, Failure, Blocked) }

const (
	Success Outcome = "success"
	Failure Outcome = "failed"
	Blocked Outcome = "blocked"
)

type Tool struct {
	RunID, RequestID, CallID, Name, Rule string
	Outcome                              Outcome
	DurationMS                           int64
	At                                   time.Time
}

type Trace struct {
	Runs     []Run
	Timeline []Event
	Tools    []Tool
	Usage    Caps
}

type Stop struct {
	RunIDs, Runtimes []string
}

func (s *State) start(workspace, keyID, parentID, runtime string, caps Caps, now time.Time) (*Run, error) {
	a, err := s.Inspect(workspace, keyID, parentID, now)
	if err != nil || a.KeyID != keyID {
		return nil, ErrDenied
	}
	if err := caps.validate(); err != nil {
		return nil, err
	}
	r := &Run{ID: newID(now), Workspace: workspace, KeyID: keyID, ParentID: parentID, Runtime: runtime, Caps: caps, StartedAt: now}
	if s.Runs == nil {
		s.Runs = make(map[string]*Run)
	}
	s.Runs[r.ID] = r
	return r, nil
}

// subtree returns parents before children. Edges cannot cross workspaces.
func (s *State) subtree(workspace, id string) ([]string, error) {
	root := s.Runs[id]
	if root == nil || root.Workspace != workspace {
		return nil, ErrDenied
	}
	children := map[string][]string{}
	for _, r := range s.Runs {
		if r.Workspace == workspace && r.KeyID == root.KeyID {
			children[r.ParentID] = append(children[r.ParentID], r.ID)
		}
	}
	ids := []string{id}
	for i := 0; i < len(ids); i++ {
		if len(ids) > len(s.Runs) {
			return nil, ErrInvalid
		}
		list := children[ids[i]]
		slices.Sort(list)
		ids = append(ids, list...)
	}
	return ids, nil
}

// Stop freezes the whole tree in the same transaction used to remove queued
// work. The caller requests upstream cancellation and notifies the registered
// runtimes after commit. Confirmation is a separate management operation.
func (s *State) Stop(actor, workspace, id string, now time.Time) (Stop, error) {
	ids, err := s.subtree(workspace, id)
	if err != nil || actor == "" {
		return Stop{}, ErrDenied
	}
	stopped := map[string]bool{}
	var result Stop
	for _, id := range ids {
		r := s.Runs[id]
		if !r.StoppedAt.IsZero() {
			continue
		}
		stopped[id] = true
		r.StoppedAt = now
		r.StoppedBy = actor
		result.RunIDs = append(result.RunIDs, id)
		result.Runtimes = append(result.Runtimes, r.Runtime)
	}
	for _, k := range s.Keys {
		if k.Workspace == workspace && stopped[k.RunID] && k.RevokedAt.IsZero() {
			k.RevokedAt = now
		}
	}
	return result, nil
}

// Record accepts late usage after a stop. Only final request events count
// toward usage, so retries, waits and failed routes cannot double charge.
func (s *State) Record(workspace, runID string, event Event) error {
	r := s.Runs[runID]
	if r == nil || r.Workspace != workspace {
		return ErrDenied
	}
	if event.RequestID == "" || event.At.IsZero() || event.Tokens < 0 || event.MicroUSD < 0 || event.DurationMS < 0 {
		return ErrInvalid
	}
	switch event.Kind {
	case "request":
		for _, prev := range s.Events[runID] {
			if prev.Kind == "request" && prev.RequestID == event.RequestID {
				return ErrConflict
			}
		}
		// Retain cumulative usage after detailed events age out. Validate the
		// full chain before changing counters so errors cannot partially debit.
		var lineage []*Run
		for id := runID; id != ""; {
			parent := s.Runs[id]
			if parent == nil || parent.Workspace != workspace || parent.KeyID != r.KeyID || len(lineage) >= len(s.Runs) {
				return ErrDenied
			}
			u := parent.Usage
			if u.Requests == math.MaxInt64 || u.Tokens > math.MaxInt64-event.Tokens || u.MicroUSD > math.MaxInt64-event.MicroUSD {
				return ErrInvalid
			}
			lineage = append(lineage, parent)
			id = parent.ParentID
		}
		for _, parent := range lineage {
			parent.Usage.Requests++
			parent.Usage.Tokens += event.Tokens
			parent.Usage.MicroUSD += event.MicroUSD
		}
	case "queued", "attempt", "fallback", "retry":
	default:
		return ErrInvalid
	}
	event.RunID = runID
	if s.Events == nil {
		s.Events = make(map[string][]Event)
	}
	s.Events[runID] = append(s.Events[runID], event)
	return nil
}

func (s *State) recordTool(workspace string, tool Tool, now time.Time) (Tool, error) {
	r := s.Runs[tool.RunID]
	if r == nil || r.Workspace != workspace {
		return Tool{}, ErrDenied
	}
	switch {
	case tool.Name == "":
		return Tool{}, schema.New(ErrInvalid, "/Name", "A tool call needs the tool name.", "")
	case tool.CallID == "":
		return Tool{}, schema.New(ErrInvalid, "/CallID", "A tool call needs its call ID.", "")
	case tool.DurationMS < 0:
		return Tool{}, schema.New(ErrInvalid, "/DurationMS", "The duration must not be negative.", "")
	}
	switch tool.Outcome {
	case Blocked:
		if tool.Rule == "" {
			return Tool{}, schema.New(ErrInvalid, "/Rule", "A blocked call needs the rule that blocked it.", "")
		}
	case Success, Failure:
	default:
		return Tool{}, schema.OneOf(ErrInvalid, "/Outcome", tool.Outcome)
	}
	if !slices.ContainsFunc(s.Events[tool.RunID], func(e Event) bool { return e.RequestID == tool.RequestID }) {
		return Tool{}, ErrDenied
	}
	for _, prev := range s.Tools[tool.RunID] {
		if prev.CallID == tool.CallID && prev.RequestID == tool.RequestID {
			return Tool{}, ErrConflict
		}
	}
	tool.At = now
	if s.Tools == nil {
		s.Tools = make(map[string][]Tool)
	}
	s.Tools[tool.RunID] = append(s.Tools[tool.RunID], tool)
	return tool, nil
}

func (s *State) trace(workspace, id string) (Trace, error) {
	ids, err := s.subtree(workspace, id)
	if err != nil {
		return Trace{}, err
	}
	trace := Trace{Usage: s.Runs[id].Usage}
	for _, id := range ids {
		trace.Runs = append(trace.Runs, *s.Runs[id])
		trace.Timeline = append(trace.Timeline, s.Events[id]...)
		trace.Tools = append(trace.Tools, s.Tools[id]...)
	}
	slices.SortStableFunc(trace.Timeline, func(a, b Event) int { return cmp.Or(a.At.Compare(b.At), cmp.Compare(a.RequestID, b.RequestID)) })
	slices.SortStableFunc(trace.Tools, func(a, b Tool) int { return a.At.Compare(b.At) })
	return trace, nil
}

// PurgeBefore removes old telemetry after the caller verifies that associated
// requests are no longer active or unsettled. It never changes ledger balances.
func (s *State) PurgeBefore(before time.Time, protected func(string) bool) {
	for id, events := range s.Events {
		s.Events[id] = slices.DeleteFunc(events, func(e Event) bool { return e.At.Before(before) && !protected(e.RequestID) })
	}
	for id, tools := range s.Tools {
		s.Tools[id] = slices.DeleteFunc(tools, func(t Tool) bool { return t.At.Before(before) && !protected(t.RequestID) })
	}
}
