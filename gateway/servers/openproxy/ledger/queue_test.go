// SPDX-License-Identifier: Apache-2.0

package ledger

import (
	"testing"
	"time"
)

func job(id, priority string, scopes ...Scope) Request {
	r := request(id, 2, scopes...)
	r.Queue = QueuePolicy{Enabled: true, Depth: 3, MaxWaitSeconds: 5, Priorities: map[string]int{"urgent": 9}}
	r.Granted = []string{"urgent"}
	r.Priority = priority
	return r
}

func TestQueueOrderAndCapacity(t *testing.T) {
	var s State
	key := Scope{"key", Limits{Concurrency: 1, Budget: 9}}
	admit(t, &s, job("running", "", key), now, nil)
	bad := job("no-grant", "urgent", key)
	bad.Granted = nil
	admit(t, &s, bad, now, ErrPriority)
	a := job("early", "", key)
	b := job("late", "", key)
	urgent := job("important", "urgent", key)
	for _, r := range []Request{a, b, urgent} {
		admit(t, &s, r, now, ErrQueued)
	}
	admit(t, &s, job("fourth", "", key), now, ErrFull)
	s = restart(t, s)
	if len(s.Queue) != 3 || s.Accounts["key"].Reserved != 2 || s.Accounts["key"].Requests != 1 || s.Accounts["key"].Running != 1 {
		t.Fatal(s)
	}
	settle(t, &s, "running", 1, 1)
	admit(t, &s, a, now, ErrQueued)
	admit(t, &s, b, now, ErrQueued)
	admit(t, &s, urgent, now, nil)
	settle(t, &s, urgent.ID, 2, 1)
	admit(t, &s, b, now, ErrQueued)
	admit(t, &s, a, now, nil)
	s.Cancel(b.ID)
	if len(s.Queue) != 0 || len(s.Active) != 1 {
		t.Fatal(s)
	}
}

func TestQueueRechecksDenialsAndDeadline(t *testing.T) {
	var s State
	key := Scope{"key", Limits{Concurrency: 1}}
	admit(t, &s, job("running", "", key), now, nil)
	r := job("wait", "urgent", key)
	admit(t, &s, r, now, ErrQueued)
	r.Granted = nil
	admit(t, &s, r, now, ErrPriority)
	if len(s.Queue) != 0 {
		t.Fatal(s.Queue)
	}
	r = job("budget", "", key)
	admit(t, &s, r, now, ErrQueued)
	r.Candidates[0].Scopes = append(r.Candidates[0].Scopes, Scope{"customer", Limits{Budget: 1}})
	admit(t, &s, r, now, ErrBudget)
	if len(s.Queue) != 0 {
		t.Fatal(s.Queue)
	}
	r = job("timeout", "", key)
	admit(t, &s, r, now, ErrQueued)
	admit(t, &s, r, now.Add(4*time.Second), ErrQueued)
	s.Prune(now.Add(5 * time.Second))
	settle(t, &s, "running", 0, 0)
	admit(t, &s, r, now.Add(5*time.Second), ErrExpired)
	if len(s.Active) != 0 || len(s.Queue) != 0 {
		t.Fatal(s)
	}
}

func TestQueueSkipsBlockedPeersAndUsesAlternates(t *testing.T) {
	var s State
	a := Scope{"a", Limits{Concurrency: 1}}
	b := Scope{"b", Limits{Concurrency: 1}}
	admit(t, &s, job("a-running", "", a), now, nil)
	admit(t, &s, job("a-waiting", "urgent", a), now, ErrQueued)
	r := job("chooses-b", "", a)
	r.Candidates = append(r.Candidates, Candidate{Scopes: []Scope{b}})
	if i := admit(t, &s, r, now, nil); i != 1 {
		t.Fatal(i)
	}
	admit(t, &s, job("b-waiting", "", b), now, ErrQueued)
	settle(t, &s, r.ID, 0, 0)
	admit(t, &s, job("b-waiting", "", b), now, nil)
	if len(s.Queue) != 1 || s.Queue[0].Request.ID != "a-waiting" {
		t.Fatal(s.Queue)
	}
}

func TestQueueIsPerWorkspace(t *testing.T) {
	var s State
	shared := Scope{"provider", Limits{Concurrency: 1}}
	admit(t, &s, job("running", "", shared), now, nil)
	for _, workspace := range []string{"first", "second"} {
		r := job(workspace, "", shared)
		r.Workspace = workspace
		r.Queue.Depth = 1
		admit(t, &s, r, now, ErrQueued)
	}
	if len(s.Queue) != 2 || len(s.Active) != 1 {
		t.Fatal(s)
	}
}

func TestMultipleVacanciesRespectRunnableOrder(t *testing.T) {
	key := Scope{"key", Limits{Concurrency: 2, Budget: 4}}
	var s State
	for _, id := range []string{"one", "two"} {
		admit(t, &s, job(id, "", key), now, nil)
	}
	// A queue must not hold work that cannot afford the current reservation.
	admit(t, &s, job("low", "", key), now, ErrBudget)
	key.Limits.Budget = 6
	admit(t, &s, job("low", "", key), now, ErrQueued)
	admit(t, &s, job("high", "urgent", key), now, ErrQueued)
	settle(t, &s, "one", 2, 0)
	settle(t, &s, "two", 2, 0)
	admit(t, &s, job("low", "", key), now, ErrQueued)
	admit(t, &s, job("high", "urgent", key), now, nil)
	admit(t, &s, job("low", "", key), now, ErrBudget)
	if len(s.Queue) != 0 {
		t.Fatal(s.Queue)
	}
}

func TestArrivalCannotSpendEarlierTicketBudget(t *testing.T) {
	var s State
	key := Scope{"key", Limits{Concurrency: 2, Budget: 6}}
	for _, id := range []string{"one", "two"} {
		admit(t, &s, job(id, "", key), now, nil)
	}
	admit(t, &s, job("waiting", "", key), now, ErrQueued)
	settle(t, &s, "one", 2, 0)
	settle(t, &s, "two", 2, 0)
	admit(t, &s, job("new", "", key), now, ErrQueued)
	admit(t, &s, job("waiting", "", key), now, nil)
	admit(t, &s, job("new", "", key), now, ErrBudget)
}

func TestIndependentQueueVacancies(t *testing.T) {
	var s State
	shared := Scope{"workspace", Limits{}}
	a, b := Scope{"a", Limits{Concurrency: 1, Budget: 5}}, Scope{"b", Limits{Concurrency: 1, Budget: 5}}
	for _, scope := range []Scope{a, b} {
		admit(t, &s, job(scope.ID, "", shared, scope), now, nil)
		admit(t, &s, job(scope.ID+"-wait", "", shared, scope), now, ErrQueued)
	}
	settle(t, &s, "a", 2, 0)
	settle(t, &s, "b", 2, 0)
	admit(t, &s, job("b-wait", "", shared, b), now, nil)
	admit(t, &s, job("a-wait", "", shared, a), now, nil)
}
