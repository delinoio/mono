// SPDX-License-Identifier: Apache-2.0

package ledger

import (
	"encoding/json"
	"fmt"
	"math"
	"slices"
	"sync"
	"testing"
	"time"
)

var now = time.Date(2026, time.December, 19, 12, 0, 0, 0, time.UTC)

func request(id string, cost int64, scopes ...Scope) Request {
	return Request{ID: id, Workspace: "team-x", Candidates: []Candidate{{Cost: cost, Tokens: 5, Scopes: scopes}}}
}

func admit(t *testing.T, s *State, r Request, at time.Time, want error) int {
	t.Helper()
	i, err := s.Admit(r, at)
	if err != want {
		t.Fatalf("Admit(%q) = %v, want %v", r.ID, err, want)
	}
	return i
}

func settle(t *testing.T, s *State, id string, cost, tokens int64) {
	t.Helper()
	if err := s.Settle(id, cost, tokens, now); err != nil {
		t.Fatal(err)
	}
}

func restart(t *testing.T, s State) State {
	t.Helper()
	raw, err := json.Marshal(s)
	if err != nil {
		t.Fatal(err)
	}
	var out State
	if err = json.Unmarshal(raw, &out); err != nil {
		t.Fatal(err)
	}
	return out
}

func TestConcurrentScopesAndOverage(t *testing.T) {
	t.Parallel()
	const dollar = 1_000_000
	workspace := Scope{"workspace", Limits{Budget: 100 * dollar}}
	var s State
	// Transactions must serialize a whole admission, not each scope.
	var transaction sync.Mutex
	var clients sync.WaitGroup
	for _, key := range []string{"key-a", "key-b"} {
		clients.Go(func() {
			transaction.Lock()
			defer transaction.Unlock()
			r := request(key, 60*dollar, Scope{key, Limits{Budget: 80 * dollar}}, workspace)
			_, err := s.Admit(r, now)
			if err != nil && err != ErrBudget {
				t.Errorf("unexpected error %v", err)
			}
		})
	}
	clients.Wait()
	if len(s.Accounts) != 2 || len(s.Active) != 1 || s.Accounts["workspace"].Reserved != 60*dollar {
		t.Fatal(s)
	}
	for id := range s.Active {
		settle(t, &s, id, 110*dollar, 10)
		if err := s.Settle(id, 1, 1, now); err != ErrInactive {
			t.Fatal(err)
		}
		admit(t, &s, request(id, 1, workspace), now, ErrDuplicate)
	}
	a := s.Accounts["workspace"]
	if a.Used != 110*dollar || a.Reserved != 0 || a.Running != 0 || len(s.Alerts) != 2 {
		t.Fatal(a, s.Alerts)
	}
	admit(t, &s, request("new", 1, workspace), now, ErrBudget)
}

func TestAncestorAndTokenLimits(t *testing.T) {
	t.Parallel()
	var s State
	root := Scope{"root", Limits{Budget: 5, Requests: 4, Tokens: 20}}
	for i, cost := range []int64{2, 1, 1} {
		id := fmt.Sprint(i)
		r := request(id, cost, root)
		if i > 0 {
			r.Candidates[0].Scopes = append(r.Candidates[0].Scopes, Scope{id, Limits{Budget: 2}})
		}
		admit(t, &s, r, now, nil)
		settle(t, &s, id, cost, 5)
	}
	admit(t, &s, request("four", 2, root), now, ErrBudget)
	tooMany := request("large", 1, root)
	tooMany.Candidates[0].Tokens = 6
	admit(t, &s, tooMany, now, ErrLimit)
	admit(t, &s, request("four", 1, root), now, nil)
	admit(t, &s, request("five", 0, root), now, ErrLimit)
}

func TestCalendarWindows(t *testing.T) {
	t.Parallel()
	daily := Window{Period: Daily, Amount: 10, Reset: "08:00", TimeZone: "Asia/Seoul", Action: Block, Thresholds: []int{80}}
	weekly := Window{Period: Weekly, Amount: 50, Reset: "08:00", TimeZone: "Asia/Seoul", Action: Block}
	monthly := Window{Period: Monthly, Amount: 150, Reset: "08:00", TimeZone: "Asia/Seoul", Action: Block}
	account := Scope{"key", Limits{Windows: []Window{daily, weekly, monthly}}}
	var s State
	admit(t, &s, request("first", 10, account), now, nil)
	next := time.Date(2026, 12, 19, 23, 0, 0, 0, time.UTC) // Sunday, 08:00 Seoul.
	admit(t, &s, request("more", 1, account), next.Add(-time.Second), ErrBudget)
	s.Prune(next)
	admit(t, &s, request("more", 10, account), next, nil)
	if err := s.Settle("first", 41, 7, next); err != nil {
		t.Fatal(err)
	}
	if len(s.Alerts) != 2 || s.Alerts[0].Kind != Threshold || s.Alerts[1].Kind != Overage {
		t.Fatal(s.Alerts)
	}
	if err := s.Settle("more", 10, 2, next); err != nil {
		t.Fatal(err)
	}
	admit(t, &s, request("weekly", 1, account), next, ErrBudget)
	monday := next.Add(24 * time.Hour)
	admit(t, &s, request("weekly", 1, account), monday, nil)
	if err := s.Settle("weekly", 99, 1, monday); err != nil {
		t.Fatal(err)
	}
	admit(t, &s, request("monthly", 1, account), monday.AddDate(0, 0, 7), ErrBudget)
	admit(t, &s, request("monthly", 1, account), time.Date(2027, 1, 1, 12, 0, 0, 0, time.UTC), nil)
}

func TestWarningAndDST(t *testing.T) {
	t.Parallel()
	w := Window{Period: Daily, Amount: 1, Reset: "00:00", TimeZone: "America/New_York", Action: Warn}
	for _, tc := range []struct {
		day   string
		hours int
	}{{"2026-03-08", 23}, {"2026-11-01", 25}} {
		date, err := time.Parse(time.DateOnly, tc.day)
		if err != nil {
			t.Fatal(err)
		}
		start, end, err := w.bounds(date.Add(12 * time.Hour))
		if err != nil || end.Sub(start) != time.Duration(tc.hours)*time.Hour {
			t.Fatal(start, end, err)
		}
	}
	var s State
	a := Scope{"scope", Limits{Windows: []Window{w}}}
	admit(t, &s, request("warn", 2, a), now, nil)
	settle(t, &s, "warn", 2, 5)
	admit(t, &s, request("still", 2, a), now, nil)
	if len(s.Alerts) != 1 || s.Alerts[0].Kind != Overage {
		t.Fatal(s.Alerts)
	}
}

func TestUnknownAndUnverifiedAreSeparate(t *testing.T) {
	t.Parallel()
	var s State
	r := request("unpriced", 0, Scope{"key", Limits{Concurrency: 1}})
	r.Candidates[0].UnknownPrice = true
	r.Candidates[0].Unverified = true
	admit(t, &s, r, now, ErrUnknownPrice)
	r.AllowUnknownPrice = true
	admit(t, &s, r, now, ErrVerification)
	r.AllowUnverified = true
	admit(t, &s, r, now, nil)
	if len(s.Alerts) != 2 {
		t.Fatal(s.Alerts)
	}
	if err := s.Uncertain(r.ID); err != nil {
		t.Fatal(err)
	}
	s.Prune(now.AddDate(0, 1, 0))
	s = restart(t, s)
	if _, err := s.Reroute(r, now); err != ErrInactive {
		t.Fatal(err)
	}
	if err := s.Uncertain(r.ID); err != nil {
		t.Fatal(err)
	}
	if a := s.Accounts["key"]; a.Running != 0 || a.PendingTokens != 5 {
		t.Fatal(a)
	}
	settle(t, &s, r.ID, 42, 9)
	if a := s.Accounts["key"]; a.Running != 0 || a.Used != 42 || a.Tokens != 9 {
		t.Fatal(a)
	}
}

func TestReroute(t *testing.T) {
	t.Parallel()
	shared := Scope{"workspace", Limits{Budget: 10, Concurrency: 1, RPM: 1}}
	var s State
	r := request("try", 9, shared, Scope{"provider1", Limits{Concurrency: 1}})
	admit(t, &s, r, now, nil)
	fallback := request("try", 11, shared, Scope{"provider2", Limits{Concurrency: 1}})
	if _, err := s.Reroute(fallback, now); err != ErrBudget {
		t.Fatal(err)
	}
	if s.Accounts["workspace"].Reserved != 9 || s.Accounts["provider1"].Running != 1 {
		t.Fatal(s.Accounts)
	}
	fallback.Candidates[0].Cost = 10
	if _, err := s.Reroute(fallback, now); err != nil {
		t.Fatal(err)
	}
	if s.Accounts["provider1"].Running != 0 || s.Accounts["provider2"].Running != 1 {
		t.Fatal(s.Accounts)
	}
	settle(t, &s, r.ID, 3, 2)
	a := s.Accounts["workspace"]
	if a.Used != 3 || a.Reserved != 0 || a.Requests != 1 || a.Tokens != 2 {
		t.Fatal(a)
	}
}

func TestRerouteKeepsTheRateOfDispatchedAttempts(t *testing.T) {
	t.Parallel()
	workspace := Scope{"workspace", Limits{RPM: 2}}
	upstream := func(id, provider, credential string) Request {
		r := request(id, 1, workspace, Scope{provider, Limits{RPM: 2}}, Scope{credential, Limits{RPM: 1}})
		r.Candidates[0].Upstream = []string{provider, credential}
		return r
	}
	samples := func(s *State, scope string) int { return len(s.Accounts[scope].Rates) }
	for _, sent := range []bool{false, true} {
		var s State
		admit(t, &s, upstream("try", "provider1", "key1"), now, nil)
		if sent {
			if err := s.MarkDispatched("try"); err != nil {
				t.Fatal(err)
			}
		}
		s = restart(t, s)
		if _, err := s.Reroute(upstream("try", "provider2", "key2"), now); err != nil {
			t.Fatal(err)
		}
		kept := 0
		if sent {
			kept = 1
		}
		if samples(&s, "workspace") != 1 || samples(&s, "provider1") != kept || samples(&s, "key1") != kept || samples(&s, "provider2") != 1 || s.Active["try"].Dispatched {
			t.Fatal(sent, s.Accounts, s.Active)
		}
		if a := s.Accounts["key1"]; a.Running != 0 || a.Requests != 0 || a.Reserved != 0 || a.PendingTokens != 0 {
			t.Fatal(a)
		}
		settle(t, &s, "try", 1, 1)
		var want error
		if sent {
			want = ErrRate
		}
		admit(t, &s, upstream("next", "provider1", "key1"), now.Add(time.Minute-time.Nanosecond), want)
		if sent {
			admit(t, &s, upstream("next", "provider1", "key1"), now.Add(time.Minute), nil)
		}
	}
}

// Another credential of the same provider shares the limit of the provider.
func TestRerouteCountsEachAttemptOnASharedProvider(t *testing.T) {
	t.Parallel()
	candidate := func(rpm int64, credential string) Request {
		r := request("try", 1, Scope{"provider", Limits{RPM: rpm}}, Scope{credential, Limits{}})
		r.Candidates[0].Upstream = []string{"provider", credential}
		return r
	}
	for _, rpm := range []int64{1, 3} {
		var s State
		admit(t, &s, candidate(rpm, "key1"), now, nil)
		if err := s.MarkDispatched("try"); err != nil {
			t.Fatal(err)
		}
		before, _ := json.Marshal(s)
		preview := s.Preview(candidate(rpm, "key2"), now)[0]
		_, err := s.Reroute(candidate(rpm, "key2"), now)
		if rpm == 1 {
			if after, _ := json.Marshal(s); preview != ErrRate || err != ErrRate || string(after) != string(before) {
				t.Fatal(preview, err, s)
			}
			continue
		}
		if preview != nil || err != nil {
			t.Fatal(preview, err)
		}
		if err := s.MarkDispatched("try"); err != nil {
			t.Fatal(err)
		}
		if _, err := s.Reroute(candidate(rpm, "key3"), now); err != nil {
			t.Fatal(err)
		}
		settle(t, &s, "try", 1, 9)
		var tokens int64
		for _, sample := range s.Accounts["provider"].Rates {
			tokens += sample.Tokens
		}
		// Two sent attempts keep their estimates. The last one has its usage.
		if len(s.Accounts["provider"].Rates) != 3 || tokens != 5+5+9 {
			t.Fatal(s.Accounts["provider"].Rates)
		}
	}
}

func TestPreviewMatchesTheAdmission(t *testing.T) {
	t.Parallel()
	shared := Scope{"workspace", Limits{Budget: 10, Concurrency: 1, RPM: 1, Windows: []Window{{Period: Daily, Amount: 10, Reset: "00:00", TimeZone: "UTC", Action: Block}}}}
	var s State
	r := request("try", 9, shared, Scope{"provider1", Limits{Concurrency: 1}})
	r.Candidates = append(r.Candidates, Candidate{Cost: 11, Scopes: []Scope{shared}}, Candidate{UnknownPrice: true, Scopes: []Scope{shared}})
	want := []error{nil, ErrBudget, ErrUnknownPrice}
	preview := func(r Request, want ...error) {
		t.Helper()
		before, _ := json.Marshal(s)
		got := s.Preview(r, now)
		if after, _ := json.Marshal(s); string(after) != string(before) {
			t.Fatal("the preview changed the state")
		}
		if !slices.Equal(got, want) {
			t.Fatalf("%v, want %v", got, want)
		}
	}
	preview(r, want...)
	admit(t, &s, r, now, nil)
	// The hold of the failed attempt does not refuse its own fallback.
	preview(r, want...)
	other := r
	other.ID = "other"
	preview(other, ErrBudget, ErrBudget, ErrUnknownPrice)
}

func TestPreviewCountsTheQueue(t *testing.T) {
	t.Parallel()
	var s State
	key := Scope{"key", Limits{Concurrency: 1}}
	admit(t, &s, job("running", "", key), now, nil)
	admit(t, &s, job("early", "", key), now, ErrQueued)
	settle(t, &s, "running", 1, 1)
	late := job("late", "", key)
	if got := s.Preview(late, now); got[0] != ErrCapacity {
		t.Fatal("took the slot of a waiting request", got)
	}
	if got := s.Preview(job("early", "", key), now); got[0] != nil {
		t.Fatal(got)
	}
	if got := s.Preview(job("urgent", "urgent", key), now); got[0] != nil {
		t.Fatal(got)
	}
	// The admission first removes an expired request.
	if got := s.Preview(late, now.Add(time.Minute)); got[0] != nil {
		t.Fatal(got)
	}
}

func TestRateIndependentOfSlots(t *testing.T) {
	t.Parallel()
	for _, l := range []Limits{{RPM: 1}, {TPM: 8}} {
		var s State
		account := Scope{"key", l}
		admit(t, &s, request("first", 1, account), now, nil)
		settle(t, &s, "first", 0, 4)
		r := request("next", 1, account)
		r.Queue = QueuePolicy{Enabled: true, Depth: 2, MaxWaitSeconds: 10}
		admit(t, &s, r, now.Add(time.Minute-time.Nanosecond), ErrRate)
		if len(s.Queue) > 0 {
			t.Fatal(s.Queue)
		}
		admit(t, &s, r, now.Add(time.Minute), nil)
	}
}

func TestInvalidAndOverflow(t *testing.T) {
	t.Parallel()
	var s State
	for _, l := range []Limits{{Budget: -1}, {Windows: []Window{{Period: Daily, Action: Block}}}, {Windows: []Window{{Period: Weekly, TimeZone: "UTC", Reset: "00:00", Action: Warn, Thresholds: []int{101}}}}} {
		admit(t, &s, request("invalid", 1, Scope{"key", l}), now, ErrInvalid)
	}
	a := Scope{"key", Limits{}}
	admit(t, &s, request("dup", 1, a, a), now, ErrInvalid)
	admit(t, &s, request("big", math.MaxInt64, a), now, nil)
	admit(t, &s, request("small", 1, a), now, ErrVerification)
}

func TestZeroEstimatePreservesOriginalPolicy(t *testing.T) {
	t.Parallel()
	w := Window{Period: Daily, Amount: 10, Reset: "01:00", TimeZone: "UTC", Action: Block, Thresholds: []int{50}}
	key := Scope{"key", Limits{Windows: []Window{w}}}
	var s State
	admit(t, &s, request("first", 2, key), now, nil)
	settle(t, &s, "first", 2, 1)
	r := request("second", 0, key)
	admit(t, &s, r, now, nil)
	r.Candidates[0].Scopes[0].Limits.Windows[0].Reset = "11:00"
	r.Candidates[0].Scopes[0].Limits.Windows[0].Thresholds[0] = 80
	later := now.Add(24 * time.Hour)
	s.Prune(later)
	s = restart(t, s)
	if err := s.Settle("second", 3, 2, later); err != nil {
		t.Fatal(err)
	}
	if len(s.Alerts) != 1 || s.Alerts[0].Percent != 50 || s.Alerts[0].Used != 5 {
		t.Fatal(s.Alerts)
	}
	s.Prune(later)
	if len(s.Accounts["key"].Windows) != 0 {
		t.Fatal(s.Accounts["key"])
	}
}

func TestRerouteRechecksWindowsAndRollback(t *testing.T) {
	t.Parallel()
	w := Window{Period: Daily, Amount: 4, Reset: "01:00", TimeZone: "UTC", Action: Block}
	key := Scope{"key", Limits{Windows: []Window{w}}}
	var s State
	admit(t, &s, request("transfer", 3, key), now, nil)
	for _, cost := range []int64{5, 4} {
		_, err := s.Reroute(request("transfer", cost, key), now)
		if cost == 5 && err != ErrBudget || cost == 4 && err != nil {
			t.Fatal(err)
		}
		admit(t, &s, request("another", 2, key), now, ErrBudget)
	}
	settle(t, &s, "transfer", 1, 1)
	admit(t, &s, request("another", 3, key), now, nil)
}
