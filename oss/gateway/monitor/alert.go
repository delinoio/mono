// SPDX-License-Identifier: Apache-2.0

package monitor

import (
	"slices"
	"time"

	"github.com/google/uuid"
)

// maxAlerts bounds the recorded alerts of one workspace. The oldest go first.
const maxAlerts = 1000

// Alert is an event of a rule without a destination. The workspace reads it
// with monitor.get. It is never delivered, leased or replayed.
type Alert struct {
	Event    Event
	Recorded time.Time
}

// recordOnly reports whether the rule keeps its alerts in the workspace. Such
// a rule has no delivery, so it cannot set delivery attempts.
func (r Rule) recordOnly() bool { return r.Destination == "" && r.MaxAttempts == 0 }

// repeats reports whether next describes an event that the rule already raised.
func (e Event) repeats(rule Rule, next Event) bool {
	return e.Rule.Name == rule.Name && e.Rule.Kind == rule.Kind && e.Scope == next.Scope &&
		(rule.Kind == RuntimeStop || e.Start.Equal(next.Start))
}

func (w *Workspace) record(rule Rule, e Event, now time.Time) {
	if slices.ContainsFunc(w.Alerts, func(a Alert) bool { return a.Event.repeats(rule, e) }) {
		return
	}
	e.Rule = rule
	e.ID = uuid.Must(uuid.NewV7()).String()
	w.Alerts = append(w.Alerts, Alert{Event: e, Recorded: now})
	if extra := len(w.Alerts) - maxAlerts; extra > 0 {
		w.Alerts = slices.Delete(w.Alerts, 0, extra)
	}
}

func (w *Workspace) purgeAlerts(cutoff time.Time) {
	w.Alerts = slices.DeleteFunc(w.Alerts, func(a Alert) bool { return a.Recorded.Before(cutoff) })
}
