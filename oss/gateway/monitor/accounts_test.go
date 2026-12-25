// SPDX-License-Identifier: Apache-2.0

package monitor

import (
	"math"
	"testing"
	"time"
)

func TestAccountRulesWithAndWithoutDestination(t *testing.T) {
	t.Setenv("WEBHOOKS", `[{"Workspace":"w","Name":"ops","URL":"https://hooks.example.org","Secret":"0123456789abcdef0123456789abcdef"}]`)
	now := time.Now().UTC()
	var s State
	cfg := Config{Rules: []Rule{
		{Name: "sent", Kind: PoolCapacity, Threshold: 50, Destination: "ops", MaxAttempts: 3},
		{Name: "kept", Kind: PoolCapacity, Threshold: 50},
		{Name: "runout", Kind: PoolCapacity, Metric: Depletion, Threshold: 6},
		{Name: "key", Kind: CredentialState, Threshold: 7, Destination: "ops", MaxAttempts: 1},
	}}
	if err := cfg.Validate("w"); err != nil {
		t.Fatal(err)
	}
	w := s.workspace("w")
	w.Config = cfg
	if !s.Watches("w", Renewal, PoolCapacity) || s.Watches("w", Renewal) || s.Watches("other", PoolCapacity) {
		t.Fatal("wrong rules")
	}
	count := func(deliveries, alerts int) {
		t.Helper()
		if len(w.Deliveries) != deliveries || len(w.Alerts) != alerts {
			t.Fatalf("%d deliveries and %d alerts, want %d and %d", len(w.Deliveries), len(w.Alerts), deliveries, alerts)
		}
	}
	s.NotifyPool("w", "p", 49, math.Inf(1), now)
	count(0, 0)
	s.NotifyPool("w", "p", 50, math.Inf(1), now)
	s.NotifyPool("w", "p", 100, 7, now.Add(time.Second))
	count(1, 1)
	s.NotifyPool("w", "p", 0, 6, now.Add(2*time.Second))
	count(1, 2)
	// The pool recovered in between, so the same problem is a new event.
	s.NotifyPool("w", "p", 50, math.Inf(1), now.Add(3*time.Second))
	count(2, 3)
	s.NotifyRejected("w", "a", true, now)
	s.NotifyRejected("w", "a", true, now)
	s.NotifyDays("w", CredentialState, "a", time.Time{}, now)
	s.NotifyDays("w", CredentialState, "a", now.AddDate(0, 0, 8), now)
	count(3, 3)
	s.NotifyDays("w", CredentialState, "a", now.AddDate(0, 0, 7), now)
	count(4, 3)
	// The expired key stays registered. The purge does not repeat the alert.
	for day := range 80 {
		at := now.AddDate(0, 0, day)
		s.NotifyDays("w", CredentialState, "a", now.AddDate(0, 0, 7), at)
		w.purge(at)
		s.NotifyDays("w", CredentialState, "a", now.AddDate(0, 0, 7), at)
	}
	if len(w.Deliveries) != 4 {
		t.Fatal("repeated the alert for one date", len(w.Deliveries))
	}
	if e := w.Deliveries[3].Event; e.Observed != 7 || e.Rule.Kind != CredentialState {
		t.Fatalf("%+v", e)
	}
}
