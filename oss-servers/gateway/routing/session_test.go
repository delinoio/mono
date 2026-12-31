// SPDX-License-Identifier: Apache-2.0

package routing

import (
	"encoding/json"
	"testing"
	"time"
)

func TestSessionStaysOnAccount(t *testing.T) {
	t.Parallel()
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

// The providers of an account can have different upstream IDs for one model.
func TestSessionKeepsAMappedModel(t *testing.T) {
	t.Parallel()
	req, a := fixture()
	base := a.Candidates[0]
	add := func(account, provider, model, requested string) Candidate {
		c := base
		c.Account, c.Key, c.Home, c.Provider, c.Model = account, account, account, provider, model
		c.Pooled = Pooled{Requested: requested, Order: len(a.Candidates)}
		if requested != "" {
			c.Pool = "mine"
		}
		return c
	}
	for name, tc := range map[string]struct {
		served, other Candidate
		sticky        bool
	}{
		"two IDs of a pool":     {add("two", "p1", "id-1", "main"), add("two", "p2", "id-2", "main"), true},
		"a pool after a route":  {add("two", "p1", "main", ""), add("two", "p2", "id-2", "main"), true},
		"a route after a pool":  {add("two", "p1", "id-1", "main"), add("two", "p2", "main", ""), true},
		"another model":         {add("two", "p1", "id-1", "main"), add("two", "p2", "id-2", "small"), false},
		"another direct model":  {add("two", "p1", "main", ""), add("two", "p2", "small", ""), false},
		"no model of the route": {add("two", "p1", "id-1", ""), add("two", "p2", "id-2", ""), false},
	} {
		var s State
		s.Success(req, tc.served, start)
		raw, err := json.Marshal(s)
		if err != nil {
			t.Fatal(err)
		}
		s = State{}
		if err := json.Unmarshal(raw, &s); err != nil {
			t.Fatal(err)
		}
		tc.other.Slot = 1
		a.Candidates = []Candidate{add("one", "p1", "id-1", "main"), tc.served, tc.other}
		s.Observe(tc.served, Failure, 0, start, HealthConfig{Failures: 1})
		a.Candidates[0].Provider = "p3" // Healthy, and before the account of the session.
		p, err := s.Plan(req, a, nil, start)
		if err != nil || p.Affinity != tc.sticky || (p.Routes[0].Account == "two") != tc.sticky {
			t.Errorf("%s: %v %+v", name, err, p.Routes)
		}
	}
	// A direct route has no pool model name. The account and model still match.
	s := State{Sessions: map[string]preference{req.sessionID(): {Route: "gone", At: start, Account: add("two", "p1", "", "").accountID(), Model: "id-2"}}}
	a.Candidates = []Candidate{add("one", "p3", "id-1", "main"), add("two", "p2", "id-2", "main")}
	if p, err := s.Plan(req, a, nil, start); err != nil || p.Routes[0].Account != "two" {
		t.Fatal(p, err)
	}
}

func TestSessionExpiry(t *testing.T) {
	t.Parallel()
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

func TestStoredSessionRequiresAccountAndModel(t *testing.T) {
	t.Parallel()
	req, a := fixture()
	var s State
	s.Success(req, a.Candidates[1], start)
	if !s.ValidState() {
		t.Fatal("rejected a current session")
	}
	for _, field := range []string{"Account", "Model"} {
		p := s.Sessions[req.sessionID()]
		if field == "Account" {
			p.Account = ""
		} else {
			p.Model = ""
		}
		invalid := State{Sessions: map[string]preference{req.sessionID(): p}}
		if invalid.ValidState() {
			t.Fatal("accepted session without", field)
		}
	}
}
