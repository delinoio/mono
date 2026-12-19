// SPDX-License-Identifier: Apache-2.0

// Package ledger implements deterministic admission transitions. Callers load,
// mutate and commit State in one database transaction, then dispatch outside
// that transaction. No request bodies or credentials belong in this state.
package ledger

import (
	"errors"
	"math"
	"slices"
	"time"
	_ "time/tzdata" // Calendar budgets also run in minimal images without zoneinfo.
)

var (
	ErrInvalid      = errors.New("invalid admission policy or request")
	ErrUnknownPrice = errors.New("price unavailable")
	ErrVerification = errors.New("cannot verify or reserve budget")
	ErrBudget       = errors.New("budget exhausted")
	ErrLimit        = errors.New("request or token allowance exhausted")
	ErrRate         = errors.New("rate limit reached")
	ErrCapacity     = errors.New("no execution slot available")
	ErrPriority     = errors.New("priority not granted")
	ErrQueued       = errors.New("waiting for capacity")
	ErrExpired      = errors.New("queue deadline expired")
	ErrFull         = errors.New("queue full")
	ErrDuplicate    = errors.New("request already admitted")
	ErrInactive     = errors.New("request has no active reservation")
)

type Period string

const (
	Daily    Period = "daily"
	Weekly   Period = "weekly"
	Monthly  Period = "monthly"
	Lifetime Period = "lifetime"
)

type Action string

const (
	Block Action = "block"
	Warn  Action = "warn"
)

// Window resets at HH:MM in an IANA time zone. Weeks start on Monday.
// Amount is in micro-USD. A configured zero is an explicit zero balance.
type Window struct {
	Period          Period
	Amount          int64
	Reset, TimeZone string
	Action          Action
	Thresholds      []int // Percent of settled consumption.
}

// Limits uses zero for disabled scalar limits. Each scope may independently
// impose a lifetime Budget, Requests and Tokens as well as calendar windows.
type Limits struct {
	RPM, TPM, Concurrency    int64
	Requests, Tokens, Budget int64
	Windows                  []Window
}

func (l Limits) Validate() error {
	if min(l.RPM, l.TPM, l.Concurrency, l.Requests, l.Tokens, l.Budget) < 0 {
		return ErrInvalid
	}
	seen := make(map[Period]bool)
	for _, w := range l.Windows {
		if seen[w.Period] || w.Amount < 0 || w.Action != Block && w.Action != Warn {
			return ErrInvalid
		}
		seen[w.Period] = true
		if _, _, err := w.bounds(time.Time{}); err != nil {
			return err
		}
		thresholds := make(map[int]bool)
		for _, p := range w.Thresholds {
			if p < 1 || p > 100 || thresholds[p] {
				return ErrInvalid
			}
			thresholds[p] = true
		}
	}
	return nil
}

// Use calendar arithmetic so a 23 or 25 hour day is still a single window.
func (w Window) bounds(now time.Time) (time.Time, time.Time, error) {
	if w.TimeZone == "" || w.TimeZone == "Local" || len(w.Reset) != 5 {
		return time.Time{}, time.Time{}, ErrInvalid
	}
	loc, err := time.LoadLocation(w.TimeZone)
	if err != nil {
		return time.Time{}, time.Time{}, ErrInvalid
	}
	reset, err := time.Parse("15:04", w.Reset)
	if err != nil {
		return time.Time{}, time.Time{}, ErrInvalid
	}
	local := now.In(loc)
	year, month, day := local.Date()
	days, months := 0, 0
	switch w.Period {
	case Daily:
		days = 1
	case Weekly:
		day -= (int(local.Weekday()) + 6) % 7
		days = 7
	case Monthly:
		day = 1
		months = 1
	default:
		return time.Time{}, time.Time{}, ErrInvalid
	}
	// Rebuild each boundary from the configured wall clock, even if a DST
	// transition displaced the previous boundary into a different hour.
	boundary := func(n int) time.Time {
		return time.Date(year, month+time.Month(n*months), day+n*days, reset.Hour(), reset.Minute(), 0, 0, loc).UTC()
	}
	start := boundary(0)
	if now.Before(start) {
		return boundary(-1), start, nil
	}
	return start, boundary(1), nil
}

type Scope struct {
	// ID is globally namespaced by the caller, including the workspace for
	// tenant-local resources. A shared provider can have one global scope.
	ID     string
	Limits Limits
}

type Candidate struct {
	// Keep attribution with the active reservation across reroutes and crashes.
	Account                  string `json:",omitempty"`
	Scopes                   []Scope
	Cost, Tokens             int64
	UnknownPrice, Unverified bool
}

// Keep policy snapshots independent of mutable configuration. A rotation or
// an edit while work is waiting must not change a previously booked charge.
func (c Candidate) snapshot() Candidate {
	c.Scopes = slices.Clone(c.Scopes)
	for i := range c.Scopes {
		limits := &c.Scopes[i].Limits
		limits.Windows = slices.Clone(limits.Windows)
		for j, w := range limits.Windows {
			limits.Windows[j].Thresholds = slices.Clone(w.Thresholds)
		}
	}
	return c
}

type Request struct {
	ID, Workspace                      string
	Candidates                         []Candidate
	Queue                              QueuePolicy
	Priority                           string
	Granted                            []string
	AllowUnknownPrice, AllowUnverified bool
}

type Balance struct {
	Used, Reserved, Pending int64
	End                     time.Time
}

type Sample struct {
	At     time.Time
	Tokens int64
}

type Account struct {
	Used, Reserved, Tokens, PendingTokens, Requests, Running int64
	Windows                                                  map[string]Balance
	Rates                                                    map[string]Sample
}

// fits never adds potentially overflowing caller-controlled estimates.
func fits(limit, used, held, estimate int64) bool {
	return used <= limit && held <= limit-used && estimate <= limit-used-held
}

func (a Account) check(l Limits, c Candidate, now time.Time, ahead int64) error {
	if !fits(math.MaxInt64, a.Used, a.Reserved, c.Cost) || !fits(math.MaxInt64, a.Tokens, a.PendingTokens, c.Tokens) || a.Requests == math.MaxInt64 {
		return ErrVerification
	}
	if l.Budget > 0 && !fits(l.Budget, a.Used, a.Reserved, c.Cost) {
		return ErrBudget
	}
	if l.Requests > 0 && a.Requests >= l.Requests || l.Tokens > 0 && !fits(l.Tokens, a.Tokens, a.PendingTokens, c.Tokens) {
		return ErrLimit
	}
	for _, w := range l.Windows {
		key, _, err := w.bucket(now)
		if err != nil {
			return err
		}
		b := a.Windows[key]
		if w.Action == Block && !fits(w.Amount, b.Used, b.Reserved, c.Cost) {
			return ErrBudget
		}
	}
	if l.RPM > 0 || l.TPM > 0 {
		var count, tokens int64
		for _, r := range a.Rates {
			if r.At.After(now.Add(-time.Minute)) {
				count++
				tokens += r.Tokens
			}
		}
		if l.RPM > 0 && count >= l.RPM || l.TPM > 0 && !fits(l.TPM, tokens, 0, c.Tokens) {
			return ErrRate
		}
	}
	if l.Concurrency > 0 && a.Running+ahead >= l.Concurrency {
		return ErrCapacity
	}
	return nil
}

func (w Window) bucket(now time.Time) (string, time.Time, error) {
	start, end, err := w.bounds(now)
	return string(w.Period) + "/" + start.Format(time.RFC3339), end, err
}
