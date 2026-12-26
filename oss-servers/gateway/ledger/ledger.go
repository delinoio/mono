// SPDX-License-Identifier: Apache-2.0

package ledger

import (
	"maps"
	"math"
	"slices"
	"strconv"
	"time"
)

type Reservation struct {
	Workspace string
	At        time.Time
	Candidate Candidate
	Uncertain bool
	// Dispatched reports that the current attempt started toward its provider.
	Dispatched bool `json:",omitempty"`
}

type AlertKind string

const (
	Threshold AlertKind = "threshold"
	Overage   AlertKind = "overage"
	Unpriced  AlertKind = "unknown_price"
	Unchecked AlertKind = "unverified"
)

type Alert struct {
	ID, Workspace, ScopeID string
	At                     time.Time
	Kind                   AlertKind
	Period                 Period
	Percent                int
	Used, Amount           int64
}

// State must only be accessed while holding the installation transaction.
// Request identifiers are generated internally, not chosen by clients.
type State struct {
	Accounts  map[string]*Account
	Active    map[string]Reservation
	Completed map[string]time.Time
	Queue     []Ticket
	Expired   map[string]time.Time
	Alerts    []Alert
}

func (s *State) check(r Request, c Candidate, now time.Time, ahead map[string]int64) error {
	if c.UnknownPrice && !r.AllowUnknownPrice {
		return ErrUnknownPrice
	}
	if c.Unverified && !r.AllowUnverified {
		return ErrVerification
	}
	var blocked error
	for _, scope := range c.Scopes {
		account := s.Accounts[scope.ID]
		if account == nil {
			account = &Account{}
		}
		switch err := account.check(scope.Limits, c, now, ahead[scope.ID]); err {
		case nil:
			// Virtual slots already protect concurrency. Preserve dispatch order
			// only where spending would also compete with a runnable peer.
			l := scope.Limits
			if ahead[scope.ID] > 0 && (l.Budget > 0 || l.Requests > 0 || l.Tokens > 0 || l.RPM > 0 || l.TPM > 0 ||
				slices.ContainsFunc(l.Windows, func(w Window) bool { return w.Action == Block })) {
				blocked = ErrCapacity
			}
		case ErrCapacity:
			blocked = err
		default:
			return err // A budget or rate denial must never wait for a slot.
		}
	}
	return blocked
}

// Preview returns the error with which Admit or Reroute would refuse each
// candidate now, if it were the only one. ErrCapacity means only a wait for an
// execution slot. It changes nothing.
func (s *State) Preview(r Request, now time.Time) []error {
	view := State{Accounts: s.Accounts}
	view.Queue = slices.DeleteFunc(slices.Clone(s.Queue), func(t Ticket) bool { return !now.Before(t.Until) })
	var ahead map[string]int64
	priority, priorityErr := r.priority(r.Queue)
	if old, active := s.Active[r.ID]; active {
		if priorityErr == nil {
			ahead = view.aheadOfReroute(r, old, priority, now)
		}
		// Reroute first releases the hold of the failed attempt.
		view.Accounts = s.released(r.ID, old)
	} else if priorityErr == nil && r.Queue.Enabled {
		position := slices.IndexFunc(view.Queue, func(t Ticket) bool { return t.Request.ID == r.ID })
		if position < 0 {
			position = len(view.Queue)
		}
		ahead = view.ahead(r, position, priority, now)
	}
	out := make([]error, len(r.Candidates))
	for i, c := range r.Candidates {
		out[i] = view.check(r, c, now, ahead)
	}
	return out
}

// release ends the hold of a request on one account.
func (a *Account) release(id string, old Reservation, limits Limits) {
	a.Requests--
	a.Running--
	a.PendingTokens -= old.Candidate.Tokens
	a.Reserved -= old.Candidate.Cost
	delete(a.Rates, id)
	for _, w := range limits.Windows {
		key, _, _ := w.bucket(old.At)
		b := a.Windows[key]
		b.Reserved -= old.Candidate.Cost
		b.Pending--
		a.Windows[key] = b
	}
}

// aheadOfReroute returns the virtual slots that a fallback leaves to waiting
// requests. It joins the queue order after its own priority. It keeps the
// capacity that it holds, so waiting requests go first only in other scopes.
func (s *State) aheadOfReroute(r Request, old Reservation, priority int, now time.Time) map[string]int64 {
	if !r.Queue.Enabled {
		return nil
	}
	ahead := s.ahead(r, len(s.Queue), priority, now)
	for _, scope := range old.Candidate.Scopes {
		delete(ahead, scope.ID)
	}
	return ahead
}

// released returns the accounts as they are after a request gave up the hold
// of a failed attempt to move to another route. It changes nothing.
func (s *State) released(id string, old Reservation) map[string]*Account {
	accounts := maps.Clone(s.Accounts)
	for _, scope := range old.Candidate.Scopes {
		a := *s.Accounts[scope.ID]
		a.Windows, a.Rates = maps.Clone(a.Windows), maps.Clone(a.Rates)
		sample, sampled := a.Rates[id]
		a.release(id, old, scope.Limits)
		// The provider and the credential received a dispatched attempt, so it
		// stays in their rate window. The other scopes count the client
		// request, which the next reservation counts again.
		if sampled && old.Dispatched && slices.Contains(old.Candidate.Upstream, scope.ID) {
			a.Rates[attemptKey(a.Rates, id)] = sample
		}
		accounts[scope.ID] = &a
	}
	return accounts
}

// attemptKey returns an unused rate sample key for a finished attempt. The key
// of the request ID belongs to the attempt that holds the reservation.
func attemptKey(rates map[string]Sample, id string) string {
	for n := 1; ; n++ {
		key := id + "/" + strconv.Itoa(n)
		if _, used := rates[key]; !used {
			return key
		}
	}
}

func (s *State) choose(r Request, now time.Time, ahead map[string]int64) (int, error) {
	var reason error
	for i, c := range r.Candidates {
		err := s.check(r, c, now, ahead)
		if err == nil {
			return i, nil
		}
		// If even one route passed every non-capacity test it may wait.
		if reason == nil || err == ErrCapacity {
			reason = err
		}
	}
	return -1, reason
}

func (r Request) validate() error {
	if r.ID == "" || r.Workspace == "" || len(r.Candidates) == 0 {
		return ErrInvalid
	}
	if err := r.Queue.Validate(); err != nil {
		return err
	}
	for _, c := range r.Candidates {
		if c.Cost < 0 || c.Tokens < 0 || len(c.Scopes) == 0 {
			return ErrInvalid
		}
		seen := make(map[string]bool)
		for _, scope := range c.Scopes {
			if scope.ID == "" || seen[scope.ID] || scope.Limits.Validate() != nil {
				return ErrInvalid
			}
			seen[scope.ID] = true
		}
	}
	return nil
}

func (s *State) reserve(id string, res Reservation) {
	if s.Accounts == nil {
		s.Accounts = make(map[string]*Account)
	}
	if s.Active == nil {
		s.Active = make(map[string]Reservation)
	}
	s.Active[id] = res
	c := res.Candidate
	for _, scope := range c.Scopes {
		a := s.Accounts[scope.ID]
		if a == nil {
			a = &Account{Rates: make(map[string]Sample), Windows: make(map[string]Balance)}
			s.Accounts[scope.ID] = a
		}
		a.Running++
		a.Requests++
		a.PendingTokens += c.Tokens
		a.Reserved += c.Cost
		a.Rates[id] = Sample{At: res.At, Tokens: c.Tokens}
		for _, w := range scope.Limits.Windows {
			key, end, _ := w.bucket(res.At)
			b := a.Windows[key]
			b.End = end
			b.Reserved += c.Cost
			b.Pending++
			a.Windows[key] = b
		}
	}
}

func (s *State) dispatch(r Request, i int, now time.Time) {
	c := r.Candidates[i]
	s.reserve(r.ID, Reservation{Workspace: r.Workspace, At: now, Candidate: c.snapshot()})
	if c.UnknownPrice {
		s.Alerts = append(s.Alerts, Alert{ID: r.ID, Workspace: r.Workspace, At: now, Kind: Unpriced})
	}
	if c.Unverified {
		s.Alerts = append(s.Alerts, Alert{ID: r.ID, Workspace: r.Workspace, At: now, Kind: Unchecked})
	}
}

// MarkDispatched records that the current attempt of a request goes to its
// provider. Commit it before the first upstream byte.
func (s *State) MarkDispatched(id string) error {
	res, ok := s.Active[id]
	if !ok || res.Uncertain {
		return ErrInactive
	}
	res.Dispatched = true
	s.Active[id] = res
	return nil
}

// Reroute atomically moves the logical hold on a known-safe retry. The
// caller must supply only fresh, permitted, untried candidates. A failed
// transfer leaves the prior reservation active for the caller to settle.
// A dispatched attempt stays in the rate window of its upstream scopes.
// A fallback never waits: it fails when the queue order gives the capacity to a
// waiting request.
func (s *State) Reroute(r Request, now time.Time) (int, error) {
	old, ok := s.Active[r.ID]
	if !ok || old.Uncertain || old.Workspace != r.Workspace {
		return -1, ErrInactive
	}
	if err := r.validate(); err != nil {
		return -1, err
	}
	priority, err := r.priority(r.Queue)
	if err != nil {
		return -1, err
	}
	s.expire(now)
	// Order the waiting requests while the failed attempt still holds its slots.
	ahead := s.aheadOfReroute(r, old, priority, now)
	view := State{Accounts: s.released(r.ID, old)}
	i, err := view.choose(r, now, ahead)
	if err != nil {
		return -1, err
	}
	s.Accounts = view.Accounts
	s.dispatch(r, i, now)
	return i, nil
}

// Uncertain releases execution slots without discarding the outstanding
// liability. The request cannot be rerouted. Reconcile later with Settle.
func (s *State) Uncertain(id string) error {
	res, ok := s.Active[id]
	if !ok {
		return ErrInactive
	}
	if !res.Uncertain {
		for _, scope := range res.Candidate.Scopes {
			s.Accounts[scope.ID].Running--
		}
		res.Uncertain = true
		s.Active[id] = res
	}
	return nil
}

func (s *State) alerts(base Alert, prior int64, thresholds []int) {
	for _, p := range thresholds {
		// ceil(amount * p / 100) without overflowing a micro-USD amount.
		cut := base.Amount/100*int64(p) + (base.Amount%100*int64(p)+99)/100
		if prior < cut && base.Used >= cut {
			base.Kind = Threshold
			base.Percent = p
			s.Alerts = append(s.Alerts, base)
		}
	}
	if prior <= base.Amount && base.Used > base.Amount {
		base.Kind = Overage
		base.Percent = 0
		s.Alerts = append(s.Alerts, base)
	}
}

// Settle charges actual usage, including overages, to the original windows.
// Pass zero for known unbilled failures. Never infer zero from unknown usage.
func (s *State) Settle(id string, cost, tokens int64, now time.Time) error {
	return s.SettleWithBudgets(id, cost, tokens, now, nil)
}

// Settled describes one budget balance after a settlement. Window identifies
// the calendar window that the original reservation was charged to and is
// empty for the lifetime budget. End is the window end and is zero for the
// lifetime budget.
type Settled struct {
	Scope        string
	Period       Period
	Window       string
	End          time.Time
	Used, Amount int64
}

// SettleWithBudgets reports every settled balance to the transaction owner,
// independently of any ledger-specific threshold or overage alerts. A late
// settlement reports the balance of its original window, not the window that
// is current at settlement time.
func (s *State) SettleWithBudgets(id string, cost, tokens int64, now time.Time, observe func(Settled)) error {
	if cost < 0 || tokens < 0 {
		return ErrInvalid
	}
	res, ok := s.Active[id]
	if !ok {
		return ErrInactive
	}
	c := res.Candidate
	for _, scope := range c.Scopes {
		a := s.Accounts[scope.ID]
		if !fits(math.MaxInt64, a.Used, a.Reserved-c.Cost, cost) || !fits(math.MaxInt64, a.Tokens, a.PendingTokens-c.Tokens, tokens) {
			return ErrVerification
		}
	}
	for _, scope := range c.Scopes {
		a := s.Accounts[scope.ID]
		if !res.Uncertain {
			a.Running--
		}
		a.PendingTokens -= c.Tokens
		a.Tokens += tokens
		a.Reserved -= c.Cost
		a.Used += cost
		if _, ok := a.Rates[id]; ok {
			a.Rates[id] = Sample{At: res.At, Tokens: tokens}
		}
		alert := Alert{ID: id, Workspace: res.Workspace, ScopeID: scope.ID, At: now}
		if scope.Limits.Budget > 0 {
			alert.Amount = scope.Limits.Budget
			alert.Period = Lifetime
			alert.Used = a.Used
			s.alerts(alert, a.Used-cost, nil)
			if observe != nil {
				observe(Settled{Scope: scope.ID, Period: Lifetime, Used: alert.Used, Amount: alert.Amount})
			}
		}
		for _, w := range scope.Limits.Windows {
			key, end, _ := w.bucket(res.At)
			b := a.Windows[key]
			b.End = end
			b.Reserved -= c.Cost
			b.Pending--
			b.Used += cost
			a.Windows[key] = b
			alert.Amount = w.Amount
			alert.Period = w.Period
			alert.Used = b.Used
			s.alerts(alert, b.Used-cost, w.Thresholds)
			if observe != nil {
				observe(Settled{Scope: scope.ID, Period: w.Period, Window: key, End: end, Used: b.Used, Amount: w.Amount})
			}
		}
	}
	delete(s.Active, id)
	if s.Completed == nil {
		s.Completed = make(map[string]time.Time)
	}
	s.Completed[id] = now
	return nil
}
