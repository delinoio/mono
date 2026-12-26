// SPDX-License-Identifier: Apache-2.0

package gateway

import (
	"cmp"
	"maps"
	"slices"
	"time"
)

// maxUnboundedAudit limits each of the two kinds of audit entries that a caller
// can create as often as it wants: calls without an actor, and refused calls of
// an authenticated actor. They have separate limits, so that anonymous traffic
// cannot remove the denials of known actors. Age alone removes all other
// entries.
const maxUnboundedAudit = 1000

// refusalCount is the total of the refused calls with one action and outcome.
// It includes the entries that the limit removed. Action names and outcome
// codes are fixed sets, so the number of totals is bounded.
type refusalCount struct {
	ID    string
	At    time.Time
	Count uint64
}

// anonymous reports a call that the gateway could not attribute to an actor.
// Every such call was refused, because a successful sign-in records its actor.
func (a audit) anonymous() bool { return a.Actor == "" }

// refused reports a refused call of an authenticated actor.
func (a audit) refused() bool { return a.Actor != "" && a.Rejected }

// recordAudit appends the entry of a management call and applies the limits.
func (s *state) recordAudit(entry audit, limit int) {
	if entry.Rejected {
		if s.Refusals == nil {
			s.Refusals = map[string]map[string]refusalCount{}
		}
		if s.Refusals[entry.Action] == nil {
			s.Refusals[entry.Action] = map[string]refusalCount{}
		}
		total := s.Refusals[entry.Action][entry.Outcome]
		if total.ID == "" {
			total.ID = newID()
		}
		total.At, total.Count = entry.At, total.Count+1
		s.Refusals[entry.Action][entry.Outcome] = total
	}
	s.Audit = append(s.Audit, entry)
	s.boundAudit(limit)
}

// boundAudit keeps the newest entries of each limited kind.
func (s *state) boundAudit(limit int) {
	for _, limited := range []func(audit) bool{audit.anonymous, audit.refused} {
		excess := -limit
		for _, entry := range s.Audit {
			if limited(entry) {
				excess++
			}
		}
		if excess <= 0 {
			continue
		}
		// Entries are in the order of their recording, so the first are oldest.
		s.Audit = slices.DeleteFunc(s.Audit, func(entry audit) bool {
			if excess > 0 && limited(entry) {
				excess--
				return true
			}
			return false
		})
	}
}

// expireAudit removes entries and totals that are older than the retention.
func (s *state) expireAudit(before time.Time, limit int) {
	s.Audit = slices.DeleteFunc(s.Audit, func(a audit) bool { return a.At.Before(before) })
	for action, outcomes := range s.Refusals {
		maps.DeleteFunc(outcomes, func(_ string, total refusalCount) bool { return total.At.Before(before) })
		if len(outcomes) == 0 {
			delete(s.Refusals, action)
		}
	}
	// This also applies the limits to the entries of an earlier version.
	s.boundAudit(limit)
}

// refusalRows presents the totals as audit entries with a Count, ordered by
// action and outcome. At is the time of the latest call.
func (s *state) refusalRows() []audit {
	var rows []audit
	for action, outcomes := range s.Refusals {
		for outcome, total := range outcomes {
			rows = append(rows, audit{ID: total.ID, At: total.At, Action: action, Outcome: outcome, Count: total.Count})
		}
	}
	slices.SortFunc(rows, func(a, b audit) int {
		return cmp.Or(cmp.Compare(a.Action, b.Action), cmp.Compare(a.Outcome, b.Outcome))
	})
	return rows
}

func (g *gateway) auditBound() int {
	return cmp.Or(g.auditLimit, maxUnboundedAudit)
}
