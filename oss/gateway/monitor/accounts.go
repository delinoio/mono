// SPDX-License-Identifier: Apache-2.0

package monitor

import (
	"math"
	"slices"
	"time"
)

// Watches reports whether a workspace has a rule of one of the kinds, so that a
// caller can skip work without an effect.
func (s *State) Watches(workspace string, kinds ...Kind) bool {
	w := s.Workspaces[workspace]
	return w != nil && slices.ContainsFunc(w.Config.Rules, func(r Rule) bool { return slices.Contains(kinds, r.Kind) })
}

// NotifyPool evaluates the capacity of an account pool. unavailable is the
// percentage of its accounts that cannot serve. depletion is the number of hours
// until it is expected to run out, or infinity.
func (s *State) NotifyPool(workspace, pool string, unavailable, depletion float64, now time.Time) {
	s.notify(workspace, PoolCapacity, pool, func(r Rule) (float64, bool) {
		if r.Metric == Depletion {
			return depletion, !math.IsInf(depletion, 0) && depletion <= r.Threshold
		}
		return unavailable, unavailable >= r.Threshold
	}, time.Time{}, now)
}

// NotifyRejected reports whether an account waits for a person, for example
// because the vendor rejected its key. The threshold has no effect.
func (s *State) NotifyRejected(workspace, account string, rejected bool, now time.Time) {
	s.notify(workspace, CredentialState, account+"/rejected", func(Rule) (float64, bool) { return 0, rejected }, time.Time{}, now)
}

// NotifyDays evaluates the days before a key expires or a plan renews. Each date
// has its own latch, so the next cycle raises a new alert. Stop one day before
// the purge removes the latch of a past date. A key can stay registered long
// after its expiry, and the same date would otherwise raise another alert.
func (s *State) NotifyDays(workspace string, kind Kind, account string, due, now time.Time) {
	if due.IsZero() || now.Sub(due) > latchRetention-24*time.Hour {
		return
	}
	days := due.Sub(now).Hours() / 24
	s.notify(workspace, kind, account+"/"+due.UTC().Format(time.DateOnly), func(r Rule) (float64, bool) { return days, days <= r.Threshold }, due, now)
}
