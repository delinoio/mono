// SPDX-License-Identifier: FSL-1.1-ALv2

// Package assistant owns the state of one user's assistant. All changes to
// State run inside the API's owner transaction, including worker transitions.
package assistant

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/delinoio/mono/go/uuidv7"
)

var (
	ErrInvalid  = errors.New("invalid assistant request")
	ErrNotFound = errors.New("assistant item not found")
	ErrConflict = errors.New("assistant state changed")
	ErrBusy     = fmt.Errorf("assistant request queue is full: %w", ErrConflict)
	ErrState    = fmt.Errorf("action is disallowed in the current task state: %w", ErrConflict)
)

const (
	active     = "active"
	paused     = "paused"
	stopped    = "stopped"
	completed  = "completed"
	maxText    = 8192
	maxSources = 24
	maxTasks   = 128
	maxTurns   = 64
)

type Settings struct {
	Proactive                                          bool
	Topics                                             []string
	MaxConcurrent, DailyModelTurns, DailyResearchTurns int
	QuietStart, QuietEnd                               int
	TimeZone                                           string
}

type Execution struct {
	OrganizationID, RunnerProfileID, Vendor string
}

func (e Execution) canonical() Execution {
	e.OrganizationID = strings.ToLower(e.OrganizationID)
	e.RunnerProfileID = strings.ToLower(e.RunnerProfileID)
	return e
}

type Message struct {
	ID, Role, Text string
	MemoryIDs      []string
	CreatedAt      time.Time
}

type Record struct {
	At                       time.Time
	Event, Detail, SessionID string
}

type Task struct {
	ID, Condition, Status, LastResult, BlockedReason, SessionID string
	MemoryIDs                                                   []string
	LastCheck, LastSuccess, NextCheck, Deadline, CreatedAt      time.Time
	CheckCount                                                  int
	History                                                     []Record

	Kind     taskKind
	Interval time.Duration
	LastKey  string
	Revision uint64
	Warned   bool
}

type taskKind string

const (
	monitor  taskKind = "monitor"
	once     taskKind = "once"
	reminder taskKind = "reminder"
)

type Briefing struct {
	ID, TaskID, Text, Evidence string
	Urgent, Read               bool
	CreatedAt                  time.Time
	MemoryIDs                  []string
	Key                        string
	ReleaseAt                  time.Time
}

type State struct {
	Messages  []Message
	Tasks     []Task
	Briefings []Briefing
	Settings  Settings
	Execution Execution

	Turns                     []turn
	Cleanup                   []cleanup
	NextResearch              time.Time
	BudgetDay                 string
	ModelTurns, ResearchTurns int
}

type operation string

const (
	plan     operation = "plan"
	recall   operation = "recall"
	check    operation = "check"
	research operation = "research"
)

type turn struct {
	ID, TaskID, Text, Query string
	Operation               operation
	MemoryIDs               []string
	Next                    time.Time
	// Frozen before first dispatch. Never reconstruct a prompt after an
	// ambiguous create response or reuse its key for another request.
	Execution            Execution
	Prompt, SessionID    string
	Revisions            map[string]uint64
	Started, RequestedAt time.Time
	LastProblem          string
}

type cleanup struct {
	OrganizationID, SessionID, RequestID string
	Next                                 time.Time
}

func NewState() State {
	return State{Settings: Settings{DailyModelTurns: 50, DailyResearchTurns: 2, MaxConcurrent: 2, TimeZone: "UTC"}}
}

func validText(s string, limit int) bool {
	return strings.TrimSpace(s) != "" && len(s) <= limit && !strings.ContainsRune(s, 0) && utf8.ValidString(s)
}

func clip(s string, limit int) string {
	if len(s) <= limit {
		return s
	}
	for limit > 0 && !utf8.RuneStart(s[limit]) {
		limit--
	}
	return s[:limit]
}

func (s *State) Configure(settings Settings, execution Execution) error {
	if settings.MaxConcurrent < 1 || settings.MaxConcurrent > 8 || settings.DailyModelTurns < 0 || settings.DailyModelTurns > 1000 ||
		settings.DailyResearchTurns < 0 || settings.DailyResearchTurns > 1000 || settings.QuietStart < 0 || settings.QuietStart > 23 ||
		settings.QuietEnd < 0 || settings.QuietEnd > 23 || len(settings.Topics) > 20 || len(settings.TimeZone) > 128 {
		return ErrInvalid
	}
	if settings.TimeZone == "" {
		settings.TimeZone = "UTC"
	}
	if _, err := time.LoadLocation(settings.TimeZone); err != nil {
		return ErrInvalid
	}
	for _, topic := range settings.Topics {
		if !validText(topic, 256) {
			return ErrInvalid
		}
	}
	if execution != (Execution{}) && (!uuidv7.Valid(execution.OrganizationID) || !uuidv7.Valid(execution.RunnerProfileID) ||
		(execution.Vendor != "CODEX" && execution.Vendor != "CLAUDE")) {
		return ErrInvalid
	}
	execution = execution.canonical()
	now := time.Now().UTC()
	// Do not dispatch an earlier pending request into a newly
	// selected workspace, or send further requests to the old workspace.
	if s.Execution != (Execution{}) && execution != s.Execution.canonical() {
		hasChat := slices.ContainsFunc(s.Turns, func(v turn) bool { return v.Operation == plan || v.Operation == recall })
		s.cancel(func(turn) bool { return true }, now)
		for i := range s.Tasks {
			t := &s.Tasks[i]
			if t.Status == active && t.Kind != reminder {
				t.Revision++
				t.Status = paused
				t.BlockedReason = "The execution profile changed. Review this request before resuming."
				t.record(now, "paused", t.BlockedReason)
			}
		}
		if hasChat {
			if err := s.reply(now, "The execution profile changed. Please resend any pending questions for this organization.", nil); err != nil {
				return err
			}
		}
	}
	if settings.DailyModelTurns == 0 {
		s.cancel(func(v turn) bool { return !v.Started.IsZero() && v.Operation == check }, now)
	}
	for i := range s.Briefings {
		b := &s.Briefings[i]
		if b.Read || b.ReleaseAt.IsZero() {
			continue
		}
		b.ReleaseAt = settings.quietUntil(now)
		b.Urgent = b.ReleaseAt.IsZero()
	}
	researchChanged := settings.Proactive != s.Settings.Proactive || !slices.Equal(settings.Topics, s.Settings.Topics)
	if researchChanged || settings.DailyResearchTurns == 0 || settings.DailyModelTurns == 0 {
		s.cancel(func(t turn) bool { return t.Operation == research }, now)
		s.NextResearch = now
	}
	for i := range s.Turns {
		t := &s.Turns[i]
		if t.Started.IsZero() {
			t.Next = now
		}
	}
	s.Settings = settings
	s.Execution = execution
	return nil
}

func (s *State) SendMessage(requestID, text string, memoryIDs []string) (Message, error) {
	if !uuidv7.Valid(requestID) || !validText(text, maxText) || len(memoryIDs) > maxSources {
		return Message{}, ErrInvalid
	}
	requestID = strings.ToLower(requestID)
	memoryIDs = slices.Clone(memoryIDs)
	for i, id := range memoryIDs {
		memoryIDs[i] = strings.ToLower(id)
		if !uuidv7.Valid(id) || slices.Contains(memoryIDs[:i], memoryIDs[i]) {
			return Message{}, ErrInvalid
		}
	}
	for _, m := range s.Messages {
		if m.ID == requestID {
			if m.Role != "user" || m.Text != text || !slices.Equal(m.MemoryIDs, memoryIDs) {
				return Message{}, ErrConflict
			}
			return m, nil
		}
	}
	now := time.Now().UTC()
	m := Message{ID: requestID, Role: "user", Text: text, MemoryIDs: memoryIDs, CreatedAt: now}
	if err := s.queue(turn{Operation: plan, RequestedAt: now, Text: text, MemoryIDs: m.MemoryIDs, Next: now}); err != nil {
		return Message{}, err
	}
	s.appendMessage(m)
	return m, nil
}

func (s *State) queue(t turn) error {
	if len(s.Turns) >= maxTurns {
		return ErrBusy
	}
	id, err := uuidv7.NewString()
	if err != nil {
		return err
	}
	t.ID = id
	s.Turns = append(s.Turns, t)
	return nil
}

func (s *State) appendMessage(m Message) {
	s.Messages = append(s.Messages, m)
	if len(s.Messages) > 512 {
		s.Messages = s.Messages[1:]
	}
}

func (s *State) reply(now time.Time, text string, ids []string) error {
	id, err := uuidv7.NewString()
	if err != nil {
		return err
	}
	s.appendMessage(Message{ID: id, Role: "lino", CreatedAt: now, Text: clip(text, maxText), MemoryIDs: ids})
	return nil
}

func (s *State) task(id string) *Task {
	for i := range s.Tasks {
		if s.Tasks[i].ID == id {
			return &s.Tasks[i]
		}
	}
	return nil
}

func (t *Task) record(now time.Time, event, detail string) {
	t.History = append(t.History, Record{At: now, Event: event, Detail: clip(detail, 512), SessionID: t.SessionID})
	if len(t.History) > 40 {
		t.History = t.History[1:]
	}
}

func (s *State) cancel(matches func(turn) bool, now time.Time) {
	s.Turns = slices.DeleteFunc(s.Turns, func(t turn) bool {
		if !matches(t) {
			return false
		}
		if t.SessionID != "" {
			s.Cleanup = append(s.Cleanup, cleanup{OrganizationID: t.Execution.OrganizationID, SessionID: t.SessionID, Next: now})
		} else if t.Prompt != "" {
			// Creation might have succeeded. Retain only the request key,
			// never the canceled prompt or the owner's deleted evidence.
			s.Cleanup = append(s.Cleanup, cleanup{OrganizationID: t.Execution.OrganizationID, RequestID: t.ID, Next: now})
		}
		return true
	})
}

func (s *State) UpdateTask(id, action, condition string) (Task, error) {
	return s.change(id, action, condition, time.Now().UTC())
}

func (s *State) change(id, action, condition string, now time.Time) (Task, error) {
	t := s.task(id)
	if t == nil {
		return Task{}, ErrNotFound
	}
	if action == "stop" && t.Status == stopped {
		return *t, nil
	}
	if t.Status != active && t.Status != paused {
		return Task{}, ErrState
	}
	switch action {
	case "pause":
		t.Status = paused
	case "resume":
		if t.Status != paused {
			return Task{}, ErrState
		}
		t.Status = active
		if t.NextCheck.Before(now) {
			t.NextCheck = now
		}
	case "stop":
		t.Status = stopped
		t.NextCheck = time.Time{}
	case "edit":
		if !validText(condition, 2048) {
			return Task{}, ErrInvalid
		}
		t.Condition = condition
		t.LastKey = ""
		if t.Kind != reminder {
			t.NextCheck = now
		}
	default:
		return Task{}, ErrInvalid
	}
	t.Revision++
	t.BlockedReason = ""
	t.Warned = false
	t.record(now, action, t.Condition)
	s.cancel(func(v turn) bool { return v.TaskID == id }, now)
	return *t, nil
}

func (s *State) MarkRead(id string) error {
	for i := range s.Briefings {
		if s.Briefings[i].ID == id {
			s.Briefings[i].Read = true
			return nil
		}
	}
	return ErrNotFound
}

// MemoryChanged wakes existing watches on an explicit source. A correction
// alone cannot create a new task, or turn on proactive review.
func (s *State) MemoryChanged(id string) {
	now := time.Now().UTC()
	id = strings.ToLower(id)
	for i := range s.Tasks {
		t := &s.Tasks[i]
		if t.Status != active || t.Kind != monitor || !slices.Contains(t.MemoryIDs, id) {
			continue
		}
		s.cancel(func(v turn) bool { return v.TaskID == t.ID }, now)
		t.NextCheck = now
		t.record(now, "source_updated", "A linked source changed.")
	}
	if s.researchEnabled() {
		s.NextResearch = now
	}
}

// MemoryDeleted invalidates outstanding answers based on missing evidence.
// Keep the history, and require the user to resume a dependent watch.
func (s *State) MemoryDeleted(id string) {
	now := time.Now().UTC()
	id = strings.ToLower(id)
	s.cancel(func(v turn) bool { return slices.Contains(v.MemoryIDs, id) }, now)
	for i := range s.Tasks {
		t := &s.Tasks[i]
		if !slices.Contains(t.MemoryIDs, id) {
			continue
		}
		t.MemoryIDs = slices.DeleteFunc(slices.Clone(t.MemoryIDs), func(source string) bool { return source == id })
		if t.Status != active && t.Status != paused {
			continue
		}
		t.Revision++
		t.Status = paused
		t.BlockedReason = "A source was deleted. Review the condition before resuming."
		t.record(now, "source_deleted", t.BlockedReason)
	}
}
