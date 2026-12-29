// SPDX-License-Identifier: FSL-1.1-ALv2

package assistant

import (
	"crypto/sha256"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/delinoio/mono/go/uuidv7"
)

const (
	// Leave room for a message even when every monitor is due.
	backgroundQueueLimit = maxTurns - 1
	pollInterval         = 5 * time.Second
	retryInterval        = time.Minute
	researchInterval     = 6 * time.Hour
	warningWindow        = time.Hour
)

func (s *State) hasTaskTurn(id string) bool {
	return slices.ContainsFunc(s.Turns, func(t turn) bool { return t.TaskID == id })
}

func (s *State) researchEnabled() bool {
	return s.Settings.Proactive && s.Settings.DailyResearchTurns > 0 && s.Settings.DailyModelTurns > 0
}

// NextWake returns zero when the worker has no outstanding obligations.
func (s *State) NextWake() time.Time {
	var next time.Time
	include := func(at time.Time) {
		if at.IsZero() {
			at = time.Unix(1, 0).UTC()
		}
		if next.IsZero() || at.Before(next) {
			next = at
		}
	}
	for _, c := range s.Cleanup {
		include(c.Next)
	}
	for _, t := range s.Turns {
		include(t.Next)
	}
	for _, b := range s.Briefings {
		if !b.Read && !b.ReleaseAt.IsZero() {
			include(b.ReleaseAt)
		}
	}
	if s.researchEnabled() {
		include(s.NextResearch)
	}
	for _, t := range s.Tasks {
		if t.Status != active {
			continue
		}
		if !s.hasTaskTurn(t.ID) {
			include(t.NextCheck)
		}
		if !t.Deadline.IsZero() {
			include(t.Deadline)
			if !t.Warned && t.BlockedReason != "" {
				include(t.Deadline.Add(-warningWindow))
			}
		}
	}
	return next
}

func (s Settings) quietUntil(now time.Time) time.Time {
	if s.QuietStart == s.QuietEnd {
		return time.Time{}
	}
	loc, err := time.LoadLocation(s.TimeZone)
	if err != nil {
		loc = time.UTC
	}
	here := now.In(loc)
	h := here.Hour()
	if s.QuietStart < s.QuietEnd {
		if h < s.QuietStart || h >= s.QuietEnd {
			return time.Time{}
		}
	} else if h < s.QuietStart && h >= s.QuietEnd {
		return time.Time{}
	}
	day := here.Day()
	if h >= s.QuietEnd {
		day++
	}
	end := time.Date(here.Year(), here.Month(), day, s.QuietEnd, 0, 0, 0, loc)
	// A skipped hour at the spring transition can round backwards.
	if !end.After(here) {
		end = here.Add(time.Hour)
	}
	return end.UTC()
}

func resultKey(text string) string {
	return fmt.Sprintf("%x", sha256.Sum256([]byte(strings.ToLower(strings.Join(strings.Fields(text), " ")))))
}

func (s *State) brief(now time.Time, b Briefing) error {
	if b.Key != "" {
		for _, prev := range s.Briefings {
			if b.Key == prev.Key && b.TaskID == prev.TaskID {
				return nil
			}
		}
	}
	id, err := uuidv7.NewString()
	if err != nil {
		return err
	}
	b.ID = id
	b.CreatedAt = now
	b.Text = clip(b.Text, maxText)
	b.Evidence = clip(b.Evidence, 2048)
	if b.Urgent {
		b.ReleaseAt = s.Settings.quietUntil(now)
		b.Urgent = b.ReleaseAt.IsZero()
	}
	s.Briefings = append(s.Briefings, b)
	if len(s.Briefings) > 256 {
		s.Briefings = s.Briefings[1:]
	}
	if task := s.task(b.TaskID); task != nil {
		task.record(now, "briefing", b.Text)
	}
	return nil
}

func (s *State) deadline(now time.Time, t *Task) error {
	if t.Deadline.IsZero() {
		return nil
	}
	if !now.Before(t.Deadline) {
		s.cancel(func(v turn) bool { return v.TaskID == t.ID }, now)
		t.Status = completed
		t.NextCheck = time.Time{}
		t.record(now, "expired", t.Condition)
		if t.BlockedReason != "" {
			return s.brief(now, Briefing{TaskID: t.ID, Text: "I could not check this request before its deadline passed.", Evidence: t.BlockedReason, Urgent: true, MemoryIDs: t.MemoryIDs})
		}
	} else if !t.Warned && t.BlockedReason != "" && !t.Deadline.After(now.Add(warningWindow)) {
		t.Warned = true
		return s.brief(now, Briefing{TaskID: t.ID, Text: "This deadline is close and I still cannot check the request.", Evidence: t.BlockedReason, Urgent: true, MemoryIDs: t.MemoryIDs})
	}
	return nil
}

func (s *State) schedule(now time.Time) error {
	for i := range s.Briefings {
		b := &s.Briefings[i]
		if !b.Read && !b.ReleaseAt.IsZero() && !b.ReleaseAt.After(now) {
			b.ReleaseAt = s.Settings.quietUntil(now)
			b.Urgent = b.ReleaseAt.IsZero()
		}
	}
	for i := range s.Tasks {
		t := &s.Tasks[i]
		if t.Status != active {
			continue
		}
		if err := s.deadline(now, t); err != nil {
			return err
		}
		if t.Status != active || t.NextCheck.After(now) || s.hasTaskTurn(t.ID) {
			continue
		}
		if t.Kind == reminder {
			if err := s.brief(now, Briefing{TaskID: t.ID, Text: t.Condition, Evidence: "Scheduled reminder", Urgent: true, MemoryIDs: t.MemoryIDs}); err != nil {
				return err
			}
			t.LastCheck = now
			t.LastSuccess = now
			t.LastResult = t.Condition
			t.CheckCount++
			if t.Interval > 0 {
				t.NextCheck = after(t.NextCheck, now, t.Interval)
			} else {
				t.NextCheck = time.Time{}
				t.Status = completed
			}
			continue
		}
		if len(s.Turns) >= backgroundQueueLimit {
			t.NextCheck = now.Add(retryInterval)
			continue
		}
		if err := s.queue(turn{TaskID: t.ID, Operation: check, Text: t.Condition, MemoryIDs: t.MemoryIDs, Next: now}); err != nil {
			return err
		}
	}
	if s.researchEnabled() && !s.NextResearch.After(now) {
		s.NextResearch = now.Add(researchInterval)
		if len(s.Turns) < backgroundQueueLimit && !slices.ContainsFunc(s.Turns, func(v turn) bool { return v.Operation == research }) {
			if err := s.queue(turn{Operation: research, Text: strings.Join(s.Settings.Topics, " "), Next: now}); err != nil {
				return err
			}
		}
	}
	return nil
}

// Skip missed repetitions. Replaying each one would send obsolete reminders.
func after(planned, now time.Time, every time.Duration) time.Time {
	if planned.IsZero() || every <= 0 {
		return now.Add(time.Hour)
	}
	return now.Add(every - now.Sub(planned)%every)
}

func (s *State) blocked(now time.Time, v *turn, why string, until time.Time) error {
	v.Next = until
	if v.LastProblem == why {
		if t := s.task(v.TaskID); t != nil {
			t.NextCheck = until
		}
		return nil
	}
	v.LastProblem = why
	if t := s.task(v.TaskID); t != nil {
		if t.BlockedReason != why {
			t.record(now, "gap", why)
		}
		t.BlockedReason = why
		t.LastCheck = now
		t.NextCheck = until
		return s.deadline(now, t)
	}
	if v.Operation != research {
		return s.reply(now, why, nil)
	}
	return nil
}

func (v turn) background() bool { return v.Operation == check || v.Operation == research }

// Reserve once under the owner lock. Retries of the same session do not
// consume more turns. External work starts only after this update commits.
func (s *State) reserve(now time.Time) ([]turn, error) {
	if err := s.schedule(now); err != nil {
		return nil, err
	}
	day := now.UTC().Format(time.DateOnly)
	if day > s.BudgetDay {
		s.ModelTurns = 0
		s.ResearchTurns = 0
		s.BudgetDay = day
	}
	free := s.Settings.MaxConcurrent
	// Leave one slot for conversation, including a recall requested by the
	// planner. A single-slot owner can still run background work when idle.
	backgroundFree := max(1, free-1)
	planning := false
	for _, v := range s.Turns {
		if v.Started.IsZero() && s.Settings.MaxConcurrent == 1 && !v.background() && !v.Next.After(now) {
			backgroundFree = 0
		}
		if !v.Started.IsZero() {
			free--
			if v.background() {
				backgroundFree--
			}
			if v.Operation == plan {
				planning = true
			}
		}
	}
	var ready []turn
	for i := range s.Turns {
		v := &s.Turns[i]
		if v.Next.After(now) {
			continue
		}
		if v.Started.IsZero() {
			if free <= 0 || len(s.Cleanup) >= maxTurns || planning && v.Operation == plan ||
				v.background() && backgroundFree <= 0 {
				v.Next = now.Add(pollInterval)
				continue
			}
			if s.Execution == (Execution{}) {
				if err := s.blocked(now, v, "Connect an execution device and a model to continue.", now.Add(time.Hour)); err != nil {
					return nil, &turnFailure{id: v.ID, cause: err}
				}
				continue
			}
			if s.ModelTurns >= s.Settings.DailyModelTurns || v.Operation == research && s.ResearchTurns >= s.Settings.DailyResearchTurns {
				if err := s.blocked(now, v, "The daily turn limit has been reached.", now.UTC().Truncate(24*time.Hour).Add(24*time.Hour)); err != nil {
					return nil, &turnFailure{id: v.ID, cause: err}
				}
				continue
			}
			v.Started = now
			v.Execution = s.Execution
			if v.background() {
				backgroundFree--
			}
			free--
			s.ModelTurns++
			if v.Operation == plan {
				planning = true
			}
			if v.Operation == research {
				s.ResearchTurns++
			}
			if t := s.task(v.TaskID); t != nil {
				t.CheckCount++
				t.SessionID = ""
				t.LastCheck = now
				t.record(now, "delegated", t.Condition)
			}
		}
		v.Next = now.Add(pollInterval)
		ready = append(ready, *v)
	}
	return ready, nil
}
