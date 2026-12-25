// SPDX-License-Identifier: Apache-2.0

package routing

import (
	"encoding/json"
	"testing"
	"time"
)

func TestSessionStaysOnAccount(t *testing.T) {
	req, a := fixture()
	base := a.Candidates[0]
	base.Provider = "pool"
	add := func(account, model string, priority int) Candidate {
		c := base
		c.Account, c.Key, c.Model, c.Priority = account, account, model, priority
		return c
	}
	one, two := add("one", "main", 0), add("two", "main", 1)
	a.Candidates = []Candidate{one, two, add("one", "small", 2), add("two", "small", 3)}
	var s State
	first := func(now time.Time) (Candidate, bool) {
		t.Helper()
		p, err := s.Plan(req, a, nil, now)
		if err != nil {
			t.Fatal(err)
		}
		return p.Routes[0], p.Affinity
	}
	if c, sticky := first(start); c.Account != "one" || sticky {
		t.Fatal(c, sticky)
	}
	// The second account served the request after a fallback.
	s.Success(req, two, start)
	if c, sticky := first(start.Add(time.Hour)); c.Account != "two" || c.Model != "main" || !sticky {
		t.Fatal(c, sticky)
	}
	// A rule changes the model but not the account.
	a.Rules = []Rule{{Name: "cheap", Task: "title", Model: "small"}}
	req.Task = "title"
	if c, sticky := first(start.Add(time.Hour)); c.Account != "two" || c.Model != "small" || !sticky {
		t.Fatal(c, sticky)
	}
	req.Task = ""
	// Without the session model on this account, the configured order decides.
	s.Observe(two, Throttled, 0, start.Add(time.Hour), HealthConfig{KeyCooldown: time.Minute})
	if c, sticky := first(start.Add(time.Hour)); c.Account != "one" || c.Model != "main" || sticky {
		t.Fatal(c, sticky)
	}
	a.Candidates = append(a.Candidates[:1:1], a.Candidates[2:]...)
	if c, sticky := first(start.Add(2 * time.Hour)); c.Account != "one" || c.Model != "main" || sticky {
		t.Fatal(c, sticky)
	}
	// Another key of the same account keeps the session.
	spare := two
	spare.Key, spare.Priority = "spare", 9
	a.Candidates, a.Rules = []Candidate{one, spare}, nil
	if c, sticky := first(start.Add(2 * time.Hour)); c.Key != "spare" || !sticky {
		t.Fatal(c, sticky)
	}
	other := req
	other.Session = "another"
	if p, err := s.Plan(other, a, nil, start.Add(2*time.Hour)); err != nil || p.Affinity {
		t.Fatal("affinity crossed sessions", err)
	}
}

func TestSessionExpiry(t *testing.T) {
	req, a := fixture()
	var s State
	s.Success(req, a.Candidates[1], start)
	if p, err := s.Plan(req, a, nil, start.Add(sessionIdle)); err != nil || !p.Affinity {
		t.Fatal(p, err)
	}
	late := start.Add(sessionIdle + time.Second)
	if p, err := s.Plan(req, a, nil, late); err != nil || p.Affinity {
		t.Fatal(p, err)
	}
	s.PruneSessions(start.Add(sessionIdle))
	if len(s.Sessions) != 1 {
		t.Fatal("removed an active session")
	}
	s.PruneSessions(late)
	if len(s.Sessions) != 0 {
		t.Fatal("retained an idle session")
	}
}

func TestLegacySessionPreference(t *testing.T) {
	req, a := fixture()
	raw, _ := json.Marshal(map[string]any{"Sessions": map[string]any{req.sessionID(): map[string]any{"Route": a.Candidates[1].routeID(), "At": start}}})
	var s State
	if err := json.Unmarshal(raw, &s); err != nil {
		t.Fatal(err)
	}
	if p, err := s.Plan(req, a, nil, start); err != nil || !p.Affinity || p.Routes[0].Provider != a.Candidates[1].Provider {
		t.Fatal(p, err)
	}
	a.Candidates[1].Key = "rotated"
	if p, err := s.Plan(req, a, nil, start); err != nil || p.Affinity {
		t.Fatal(p, err)
	}
}
