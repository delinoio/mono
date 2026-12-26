// SPDX-License-Identifier: FSL-1.1-ALv2

package assistant

import (
	"slices"
	"time"

	"github.com/delinoio/mono/go/uuidv7"
)

func validateSchedule(r result, now time.Time) error {
	if r.EveryMinutes != 0 && (r.EveryMinutes < 5 || r.EveryMinutes > 43200) {
		return ErrInvalid
	}
	if !r.Deadline.IsZero() && (!r.Deadline.After(now) || !r.Next.Before(r.Deadline)) {
		return ErrInvalid
	}
	if !r.Next.IsZero() && (r.Next.Year() > 9998 || r.Next.Before(now.Add(-24*time.Hour))) {
		return ErrInvalid
	}
	return nil
}

func (s *State) createTask(now time.Time, v turn, r result) error {
	if !validText(r.Condition, 2048) || validateSchedule(r, now) != nil {
		return ErrInvalid
	}
	switch r.Kind {
	case reminder:
		if r.Next.IsZero() {
			return ErrInvalid
		}
	case monitor:
		if r.EveryMinutes == 0 {
			r.EveryMinutes = 60
		}
	case once:
		if r.EveryMinutes != 0 {
			return ErrInvalid
		}
	default:
		return ErrInvalid
	}
	if len(s.Tasks) >= maxTasks {
		index := slices.IndexFunc(s.Tasks, func(t Task) bool { return t.Status == stopped || t.Status == completed })
		if index < 0 {
			return ErrConflict
		}
		s.Tasks = slices.Delete(s.Tasks, index, index+1)
	}
	id, err := uuidv7.NewString()
	if err != nil {
		return err
	}
	if r.Next.IsZero() {
		r.Next = now
	}
	t := Task{ID: id, Condition: r.Condition, MemoryIDs: v.MemoryIDs, Status: active, CreatedAt: now, NextCheck: r.Next,
		Deadline: r.Deadline, Interval: time.Duration(r.EveryMinutes) * time.Minute, Kind: r.Kind, Revision: 1}
	t.record(now, "created", r.Text)
	s.Tasks = append(s.Tasks, t)
	return nil
}

func (s *State) applyPlan(now time.Time, v turn, r result) error {
	switch r.Action {
	case "reply":
	case "recall":
		if !validText(r.Query, 256) {
			return ErrInvalid
		}
		return s.queue(turn{Operation: recall, Next: now, Text: v.Text, RequestedAt: v.RequestedAt, Query: r.Query, MemoryIDs: v.MemoryIDs})
	case "create":
		if err := s.createTask(now, v, r); err != nil {
			return err
		}
	case "pause", "resume", "edit", "stop":
		t := s.task(r.TaskID)
		revision, present := v.Revisions[r.TaskID]
		if t == nil || !present || revision != t.Revision {
			return ErrConflict
		}
		if r.Action == "edit" {
			if err := validateSchedule(r, now); err != nil {
				return err
			}
			if !t.Deadline.IsZero() && r.Deadline.IsZero() && !r.Next.Before(t.Deadline) {
				return ErrInvalid
			}
		}
		if _, err := s.change(r.TaskID, r.Action, r.Condition, now); err != nil {
			return err
		}
		if r.Action == "edit" {
			if !r.Next.IsZero() {
				t.NextCheck = r.Next
			}
			if r.EveryMinutes > 0 && t.Kind != once {
				t.Interval = time.Duration(r.EveryMinutes) * time.Minute
			}
			if !r.Deadline.IsZero() {
				t.Deadline = r.Deadline
			}
			if len(v.MemoryIDs) > 0 {
				t.MemoryIDs = v.MemoryIDs
			}
		}
	default:
		return ErrInvalid
	}
	return s.reply(now, r.Text, v.MemoryIDs)
}

func (s *State) gap(now time.Time, v turn, why string) error {
	if t := s.task(v.TaskID); t != nil {
		t.LastCheck = now
		t.BlockedReason = clip(why, 1024)
		t.NextCheck = now.Add(15 * time.Minute)
		t.record(now, "gap", why)
		return s.deadline(now, t)
	}
	if v.Operation == research {
		return nil
	}
	return s.reply(now, why, nil)
}

func (s *State) apply(now time.Time, v turn, r result) error {
	switch v.Operation {
	case plan:
		return s.applyPlan(now, v, r)
	case recall:
		return s.reply(now, r.Text, r.MemoryIDs)
	case research:
		if !s.researchEnabled() || r.Outcome != "notify" {
			return nil
		}
		return s.brief(now, Briefing{Text: r.Text, MemoryIDs: r.MemoryIDs, Evidence: r.Evidence, Key: resultKey(r.Key), Urgent: r.Urgent})
	case check:
		t := s.task(v.TaskID)
		if t == nil || t.Status != active {
			return nil
		}
		if !t.Deadline.IsZero() && !now.Before(t.Deadline) {
			return s.deadline(now, t)
		}
		if r.Outcome == "blocked" {
			return s.gap(now, v, r.Text)
		}
		t.LastCheck = now
		t.LastSuccess = now
		t.LastResult = r.Text
		t.BlockedReason = ""
		t.Warned = false
		t.record(now, r.Outcome, r.Text+" "+r.Evidence)
		if r.Outcome == "notify" {
			key := resultKey(r.Key)
			if key != t.LastKey {
				t.LastKey = key
				if err := s.brief(now, Briefing{Text: r.Text, Evidence: r.Evidence, TaskID: t.ID, MemoryIDs: r.MemoryIDs, Urgent: r.Urgent}); err != nil {
					return err
				}
			}
		}
		if t.Kind == once || r.Complete {
			t.Status = completed
			t.NextCheck = time.Time{}
			if t.Kind == once {
				return s.reply(now, r.Text, r.MemoryIDs)
			}
		} else {
			t.NextCheck = after(t.NextCheck, now, t.Interval)
		}
		return nil
	default:
		return ErrInvalid
	}
}
