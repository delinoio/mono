// SPDX-License-Identifier: Apache-2.0

package gateway

import (
	"math"
	"slices"
	"time"

	"github.com/delinoio/mono/oss-servers/gateway/identity"
	"github.com/delinoio/mono/oss-servers/gateway/metering"
	"github.com/delinoio/mono/oss-servers/gateway/monitor"
	"github.com/delinoio/mono/oss-servers/gateway/plans"
	"github.com/delinoio/mono/oss-servers/gateway/routing"
	"github.com/delinoio/mono/oss-servers/gateway/schema"
)

// accountStatus is the state of an owned account for its person.
type accountStatus string

const (
	accountActive accountStatus = "active"
	// accountWaiting serves again at a known time.
	accountWaiting accountStatus = "waiting_for_reset"
	// accountReconnect needs a new key, a new confirmation from the person, or
	// access of the person to the workspace.
	accountReconnect accountStatus = "reconnect_needed"
	// accountExhausted has no allowance, and the vendor named no recovery time.
	accountExhausted accountStatus = "exhausted"
	// accountUnknown was never used, and no vendor report exists.
	accountUnknown accountStatus = "unknown"
)

func (accountStatus) EnumValues() []string {
	return schema.Names(accountActive, accountWaiting, accountReconnect, accountExhausted, accountUnknown)
}

type accountUsage struct {
	Key, Owner string
	Providers  []string
	Pools      []string
	Status     accountStatus
	// Until is the known recovery time, or the next attempt after a guess.
	Until    *time.Time
	LastUsed *time.Time
	// IdleDays counts full days since the last use or the registration.
	IdleDays int
	// Details is null for the account of another person.
	Details *accountDetails
}

// accountDetails holds the plan and the spending. Only the owner sees them.
type accountDetails struct {
	// Plan holds the settings that the person entered or the vendor documents.
	Plan      *plans.Plan
	Windows   []plans.Reading
	FeeUSD    *string
	RenewsAt  *time.Time
	ExpiresAt *time.Time
	// Since is the start of the billing cycle, or 30 days ago without one.
	// ListValueUSD is the use through this gateway at list prices since then.
	// It is null when no request of the period had a list price.
	Since            time.Time
	ListValueUSD     *string
	UnpricedRequests int
	// Ratio is ListValueUSD divided by FeeUSD.
	Ratio *float64
	// ModelListAt is when the provider last listed its models for the present
	// key.
	ModelListAt *time.Time
}

type poolUsage struct {
	Name, Owner      string
	Strategy         poolStrategy
	Available, Total int
	// NextReset is the soonest end of a block, or the soonest reset of a plan
	// window of an available account.
	NextReset *time.Time
	// DepletedAt is when the present rate of use ends the allowance of all
	// accounts. A time in the past means that it should have ended already. It is
	// null when any window of an available account resets or a
	// blocked account recovers first, when data is missing, or when the allowances of several accounts
	// cannot be compared.
	DepletedAt *time.Time
}

type usageOverview struct {
	Accounts []accountUsage
	Pools    []poolUsage
}

func (s *state) accountStatus(ws string, c credential, now time.Time) (accountStatus, time.Time) {
	candidate := c.candidate(ws)
	block := s.Routing.Block(candidate, now)
	rejected := c.Usage.Poll.Revision == c.Revision && c.Usage.Poll.Rejected
	// The planner tries a failed secret reference again after a short wait. The
	// account still needs its person until an attempt succeeds.
	unread := !c.Status.Verified && !c.Status.LastAttempt.IsZero()
	if !s.ownerActive(ws, c) || rejected || unread ||
		!c.ExpiresAt.IsZero() && !now.Before(c.ExpiresAt) || block != nil && block.Reason == routing.BlockUnauthorized {
		return accountReconnect, time.Time{}
	}
	// An empty quota counter can outlast the block.
	at := s.Routing.Recovery(candidate, 0, now)
	if block != nil && block.Reason != routing.BlockThrottled && !s.Routing.RecoveryKnown(candidate, now) {
		return accountExhausted, at
	}
	if !at.IsZero() {
		return accountWaiting, at
	}
	if c.LastUsed.IsZero() && len(c.Usage.Reports) == 0 {
		return accountUnknown, time.Time{}
	}
	return accountActive, time.Time{}
}

func (s *state) accountDetails(ws string, c credential, now time.Time) *accountDetails {
	// Measure the windows now. The stored estimates can be one minute old.
	c.Usage.Estimates = s.estimate(ws, c, now)
	out := &accountDetails{Plan: c.Plan, Windows: append([]plans.Reading{}, c.readings(now)...), ExpiresAt: timeOrNil(c.ExpiresAt), ModelListAt: timeOrNil(c.Usage.ModelListAt), Since: now.AddDate(0, 0, -30)}
	fee := ""
	if p := c.Plan; p != nil {
		fee = p.FeeUSD
		if from, to, known := p.Billing(now); known {
			out.Since, out.RenewsAt = from.UTC(), timeOrNil(to.UTC())
		}
	}
	micros, unpriced, oldest := s.spent(ws, c, out.Since, now)
	out.UnpricedRequests = unpriced
	priced := micros > 0 || oldest.IsZero() || unpriced == 0
	if priced {
		value := metering.FormatUSD(micros)
		out.ListValueUSD = &value
	}
	if fee != "" {
		out.FeeUSD = &fee
		if cost := plans.MicroUSD(fee); cost > 0 && priced {
			ratio := math.Round(100*float64(micros)/float64(cost)) / 100
			out.Ratio = &ratio
		}
	}
	return out
}

// accountUsage reports the accounts and pools that the caller may see. Everyone
// sees their own accounts. A person who manages the workspace also sees the
// status of the others, without the plan, the windows and the spending.
func (s *state) accountUsage(actor, ws string, now time.Time) usageOverview {
	sp := s.space(ws)
	person := s.Identity.Person(actor)
	manages := s.Identity.Authorize(actor, ws, identity.Manage)
	out := usageOverview{Accounts: []accountUsage{}, Pools: []poolUsage{}}
	for _, c := range namedSettings(sp.Credentials) {
		own := c.Owner == person
		if c.Owner == "" || !own && !manages {
			continue
		}
		status, until := s.accountStatus(ws, c, now)
		row := accountUsage{Key: c.Name, Owner: c.Owner, Providers: c.providers(), Pools: []string{}, Status: status, Until: timeOrNil(until.UTC()), LastUsed: timeOrNil(c.LastUsed)}
		row.IdleDays = int(now.Sub(laterOf(c.LastUsed, c.Registered)) / (24 * time.Hour))
		for _, p := range namedSettings(sp.Config.Pools) {
			if slices.ContainsFunc(p.Members, func(m poolMember) bool { return m.Key == c.Name }) {
				row.Pools = append(row.Pools, p.Name)
			}
		}
		if own {
			row.Details = s.accountDetails(ws, c, now)
		}
		out.Accounts = append(out.Accounts, row)
	}
	for _, p := range namedSettings(sp.Config.Pools) {
		if p.Owner == person || manages {
			row := s.poolUsage(ws, p, now)
			if p.Owner != person {
				row.NextReset = nil
				row.DepletedAt = nil
			}
			out.Pools = append(out.Pools, row)
		}
	}
	return out
}

func (s *state) poolUsage(ws string, p pool, now time.Time) poolUsage {
	info := s.poolInfo(ws, p, now)
	out := poolUsage{Name: p.Name, Owner: p.Owner, Strategy: info.Strategy, Available: info.Available, Total: info.Total}
	var accounts []credential
	var next, recovery time.Time
	for i, m := range p.Members {
		c := s.space(ws).Credentials[m.Key]
		if !info.Accounts[i].Available {
			// A shorter window that resets first does not end the block.
			if at := info.Accounts[i].RetryAt; at != nil {
				next = routing.Sooner(next, *at)
			}
			if status, until := s.accountStatus(ws, c, now); status == accountWaiting {
				recovery = routing.Sooner(recovery, until)
			}
			continue
		}
		next = routing.Sooner(next, c.firstReset(now))
		accounts = append(accounts, c)
	}
	out.NextReset = timeOrNil(next.UTC())
	// Capacity returns with a blocked account before the others run out.
	if at := depletion(accounts, now); recovery.IsZero() || at.Before(recovery) {
		out.DepletedAt = timeOrNil(at)
	}
	return out
}

// minBurnTime ignores a rate from the first minutes of a window. One request
// would otherwise predict the end of a weekly allowance.
const minBurnTime = 30 * time.Minute

// passedProjection is how long a projected end in the past stays valid after the
// last measurement. The next report of an account in use comes much earlier.
const passedProjection = 2 * idleUsageInterval

// depletion projects when no account has allowance, if the pool continues at the
// mean rate of the present windows. The accounts share the work, so add their
// rates and what remains. Percentages of different allowances cannot be added,
// so several accounts need a known allowance in USD. Each kind of window can end
// first. The result is zero when data is missing, or when any window resets
// before that, because the rate and the allowance after a reset are not known.
func depletion(accounts []credential, now time.Time) time.Time {
	var soonest, reset time.Time
	for _, kind := range []plans.Kind{plans.FiveHour, plans.Daily, plans.Weekly, plans.Monthly} {
		soonest = routing.Sooner(soonest, depletionOf(kind, accounts, now))
	}
	for _, c := range accounts {
		reset = routing.Sooner(reset, c.firstReset(now))
	}
	if !soonest.Before(reset) {
		return time.Time{}
	}
	return soonest
}

// depletionOf projects one kind of window. A report stays in use until its
// window ends, so its rate covers only the time until the measurement, and the
// projection starts there. A later read of the same reports has the same result.
func depletionOf(kind plans.Kind, accounts []credential, now time.Time) time.Time {
	type share struct {
		remaining, rate float64
		at              time.Time
	}
	var shares []share
	var rate, measured float64
	var latest time.Time
	for _, c := range accounts {
		list := c.readings(now)
		i := slices.IndexFunc(list, func(r plans.Reading) bool { return r.Kind == kind && r.PercentUsed != nil })
		if i < 0 {
			return time.Time{} // This window does not limit the account.
		}
		r := list[i]
		elapsed := r.ObservedAt.Sub(c.began(r, now))
		if elapsed < minBurnTime {
			return time.Time{}
		}
		allowance := float64(1)
		if len(accounts) > 1 {
			if allowance = c.allowance(kind); allowance == 0 {
				return time.Time{}
			}
		}
		one := share{allowance * (100 - *r.PercentUsed), allowance * *r.PercentUsed / elapsed.Hours(), r.ObservedAt}
		shares = append(shares, one)
		rate += one.rate
		measured += one.remaining
		latest = laterOf(latest, one.at)
	}
	if rate <= 0 {
		return time.Time{}
	}
	// Continue the older reports to the time of the latest one.
	var remaining float64
	for _, one := range shares {
		remaining += max(0, one.remaining-one.rate*latest.Sub(one.at).Hours())
	}
	// A window of 32 days is the longest one. Larger values can overflow.
	hours := min(remaining/rate, 1000)
	at := latest.Add(time.Duration(hours * float64(time.Hour))).UTC().Truncate(time.Second)
	// The accounts still serve long after the projected end, so it was wrong. A
	// measured end stays true until the window resets.
	if measured > 0 && !now.Before(at) && now.Sub(latest) > passedProjection {
		return time.Time{}
	}
	return at
}

// notifyAccounts evaluates the alert rules about pools and owned accounts.
func (s *state) notifyAccounts(ws string, sp *space, now time.Time) {
	if s.Monitor.Watches(ws, monitor.PoolCapacity) {
		for _, p := range sp.Config.Pools {
			if len(p.Members) == 0 {
				continue
			}
			u := s.poolUsage(ws, p, now)
			hours := math.Inf(1)
			if u.DepletedAt != nil {
				hours = max(0, u.DepletedAt.Sub(now).Hours())
			}
			s.Monitor.NotifyPool(ws, p.Name, 100*float64(u.Total-u.Available)/float64(u.Total), hours, now)
		}
	}
	if !s.Monitor.Watches(ws, monitor.CredentialState, monitor.Renewal) {
		return
	}
	for _, c := range sp.Credentials {
		if c.Owner == "" {
			continue
		}
		status, _ := s.accountStatus(ws, c, now)
		s.Monitor.NotifyRejected(ws, c.Name, status == accountReconnect, now)
		s.Monitor.NotifyDays(ws, monitor.CredentialState, c.Name, c.ExpiresAt, now)
		if c.Plan != nil {
			if _, renews, known := c.Plan.Billing(now); known {
				s.Monitor.NotifyDays(ws, monitor.Renewal, c.Name, renews, now)
			}
		}
	}
}
