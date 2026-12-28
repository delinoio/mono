// SPDX-License-Identifier: Apache-2.0

package gateway

import (
	"cmp"
	"context"
	"errors"
	"log/slog"
	"maps"
	"math"
	"reflect"
	"slices"
	"time"

	"github.com/delinoio/mono/oss-servers/gateway/catalog"
	"github.com/delinoio/mono/oss-servers/gateway/plans"
	"github.com/delinoio/mono/oss-servers/gateway/routing"
	"github.com/delinoio/mono/oss-servers/gateway/schema"
	"github.com/delinoio/mono/oss-servers/gateway/secrets"
)

// planUsage is what the gateway knows about the use of a plan.
type planUsage struct {
	Reports   []plans.Reading `json:",omitempty"`
	Estimates []plans.Reading `json:",omitempty"`
	Estimated time.Time       `json:",omitzero"`
	Poll      usagePoll       `json:",omitzero"`
	// ModelListAt is when the provider last listed its models for this key. A
	// new key starts without it.
	ModelListAt time.Time `json:",omitzero"`
}

// usagePoll is the claim of a vendor's usage API for one version of a key.
type usagePoll struct {
	Revision    string    `json:",omitempty"`
	LastAttempt time.Time `json:",omitzero"`
	Failures    int       `json:",omitempty"`
	// Rejected and NotCovered are the last answer to the key. A failure without
	// an answer keeps them.
	Rejected   bool `json:",omitempty"`
	NotCovered bool `json:",omitempty"`
}

const (
	usageInterval     = 5 * time.Minute
	idleUsageInterval = 30 * time.Minute
	// blockUsageDelay applies after a refusal, whose recovery time can be a guess.
	blockUsageDelay  = time.Minute
	maxUsageInterval = 6 * time.Hour
	uncoveredDelay   = 24 * time.Hour
	estimateInterval = time.Minute
)

// next returns the time of the next request to a vendor's usage API.
func (u usagePoll) next(used, blocked time.Time) time.Time {
	if u.NotCovered {
		return u.LastAttempt.Add(uncoveredDelay)
	}
	if u.Failures > 0 {
		wait := usageInterval
		for range min(u.Failures-1, 10) {
			wait *= 2
		}
		return u.LastAttempt.Add(min(wait, maxUsageInterval))
	}
	switch {
	case blocked.After(u.LastAttempt):
		return u.LastAttempt.Add(blockUsageDelay)
	case used.After(u.LastAttempt):
		return u.LastAttempt.Add(usageInterval)
	}
	return u.LastAttempt.Add(idleUsageInterval)
}

// use records that a request selected the credential. The usage record has the
// time when the request arrived, before any queue or fallback, so the window
// that the request belongs to begins there at the latest.
func (c credential) use(arrived, now time.Time) credential {
	c.LastUsed = now
	if c.Plan != nil {
		c.Starts = c.Plan.Use(c.Starts, now)
		for kind, at := range c.Starts {
			if arrived.Before(at) {
				c.Starts[kind] = arrived
			}
		}
	}
	return c
}

// began returns the start of the window of a reading.
func (c credential) began(r plans.Reading, now time.Time) time.Time {
	if c.Plan != nil {
		for _, w := range c.Plan.Windows {
			if w.Kind != r.Kind {
				continue
			}
			if from, to, known := c.Plan.Bounds(w, c.Starts, now); known && to.Equal(*r.ResetsAt) {
				return from
			}
			return w.Began(*r.ResetsAt)
		}
	}
	return plans.Window{Kind: r.Kind}.Began(*r.ResetsAt)
}

// allowance returns the limit of a window in micro-USD, or zero if it is unknown.
func (c credential) allowance(kind plans.Kind) float64 {
	if c.Plan != nil {
		for _, w := range c.Plan.Windows {
			if w.Kind == kind && w.LimitUSD != "" {
				return float64(plans.MicroUSD(w.LimitUSD))
			}
		}
	}
	return 0
}

// since returns when the present owner added the account. An account from before
// that record has only the time of its confirmation.
func (c credential) since() time.Time {
	if c.Registered.IsZero() && c.Attestation != nil {
		return c.Attestation.At
	}
	return c.Registered
}

// spent totals the use of an owned account at list prices since a time. It
// counts the requests without a list price separately. oldest is the first
// request of the total.
func (s *state) spent(ws string, c credential, from, now time.Time) (micros int64, unpriced int, oldest time.Time) {
	from = laterOf(from, c.since())
	for _, r := range s.Usage.Records[ws] {
		if r.ProviderKey != c.Name || r.Mock || r.At.Before(from) || r.At.After(now) {
			continue
		}
		if oldest.IsZero() || r.At.Before(oldest) {
			oldest = r.At
		}
		value, priced := r.ListValue()
		if !priced {
			unpriced++
			continue
		}
		if value > math.MaxInt64-micros {
			micros = math.MaxInt64
			continue
		}
		micros += value
	}
	return micros, unpriced, oldest
}

func laterOf(a, b time.Time) time.Time {
	if a.After(b) {
		return a
	}
	return b
}

// estimate measures each window of a plan from the use through this gateway.
func (s *state) estimate(ws string, c credential, now time.Time) []plans.Reading {
	if c.Plan == nil {
		return nil
	}
	var out []plans.Reading
	for _, w := range c.Plan.Windows {
		from, to, known := c.Plan.Bounds(w, c.Starts, now)
		if !known {
			continue
		}
		r := plans.Reading{Kind: w.Kind, Source: plans.Estimated, ObservedAt: now}
		if w.LimitUSD != "" || w.Anchor == plans.Rolling {
			micros, _, oldest := s.spent(ws, c, from, now)
			if w.LimitUSD != "" {
				percent := min(100, 100*float64(micros)/float64(plans.MicroUSD(w.LimitUSD)))
				r.PercentUsed = &percent
			}
			if w.Anchor == plans.Rolling {
				if oldest.IsZero() {
					continue // Nothing is in use, so nothing resets.
				}
				to = oldest.Add(w.Kind.Length())
			}
		}
		to = to.UTC()
		r.ResetsAt = &to
		out = append(out, r)
	}
	return out
}

// readings returns the current state of each window. A vendor's report wins
// over an estimate until its window ends.
func (c credential) readings(now time.Time) []plans.Reading {
	var out []plans.Reading
	for _, list := range [][]plans.Reading{c.Usage.Reports, c.Usage.Estimates} {
		for _, r := range list {
			if r.Current(now) && !slices.ContainsFunc(out, func(o plans.Reading) bool { return o.Kind == r.Kind }) {
				out = append(out, r)
			}
		}
	}
	return out
}

// nextReset returns the soonest reset of a window that has allowance. spent
// reports a window without any left. A window without a known allowance has no
// percentage, so its reset says nothing about when the account recovers and
// never takes part. An estimate can be wrong, so these facts only order the
// accounts.
func (c credential) nextReset(now time.Time) (at time.Time, spent bool) {
	for _, r := range c.readings(now) {
		if r.PercentUsed == nil {
			continue
		}
		if r.Spent() {
			spent = true
			continue
		}
		at = routing.Sooner(at, *r.ResetsAt)
	}
	return at, spent
}

// firstReset returns the soonest reset of any window, also of a used-up one. The
// account can still serve then, because only a refusal of the vendor blocks it.
func (c credential) firstReset(now time.Time) (at time.Time) {
	for _, r := range c.readings(now) {
		at = routing.Sooner(at, *r.ResetsAt)
	}
	return at
}

// refreshEstimates keeps the estimates that the planner reads. It runs in the
// maintenance transaction, so that a request does not scan the usage records.
func (s *state) refreshEstimates(ws string, sp *space, now time.Time) {
	for name, c := range sp.Credentials {
		if c.Plan == nil || now.Before(c.Usage.Estimated.Add(estimateInterval)) {
			continue
		}
		c.Usage.Estimates, c.Usage.Estimated = s.estimate(ws, c, now), now
		sp.Credentials[name] = c
	}
}

// reporter returns the documented usage API of an account. The base URL of its
// provider must be the one of the vendor's preset.
func reporter(cfg settings, c credential) (plans.Reporter, bool) {
	for _, name := range c.providers() {
		if r, ok := catalog.UsageReporter(cfg.Providers[name].BaseURL); ok {
			return r, true
		}
	}
	return plans.Reporter{}, false
}

type usageSync struct {
	workspace, key string
	credential     credential
	reporter       plans.Reporter
}

func (j usageSync) current(s *state) (credential, bool) {
	sp := s.Spaces[j.workspace]
	if sp == nil {
		return credential{}, false
	}
	c, ok := sp.Credentials[j.key]
	if !ok || c.Revision != j.credential.Revision || c.Owner != j.credential.Owner || !s.backgroundCredential(j.workspace, c) {
		return credential{}, false
	}
	r, ok := reporter(sp.Config, c)
	return c, ok && r.URL == j.reporter.URL
}

// dueUsageSync finds the account whose usage report has waited the longest.
func (g *gateway) dueUsageSync(s *state, now time.Time) (usageSync, bool) {
	if g.cloud != nil && !g.cloud.Allowed(&s.Hybrid, now) {
		return usageSync{}, false
	}
	var selected usageSync
	var oldest time.Time
	found := false
	for _, ws := range slices.Sorted(maps.Keys(s.Spaces)) {
		sp := s.Spaces[ws]
		for _, name := range slices.Sorted(maps.Keys(sp.Credentials)) {
			c := sp.Credentials[name]
			if c.Owner == "" || !s.backgroundCredential(ws, c) {
				continue
			}
			r, ok := reporter(sp.Config, c)
			if !ok {
				continue
			}
			due := time.Time{}
			if c.Usage.Poll.Revision == c.Revision {
				due = c.Usage.Poll.next(c.LastUsed, s.Routing.BlockedAt(c.candidate(ws), now))
			}
			if now.Before(due) || found && !due.Before(oldest) {
				continue
			}
			selected, oldest, found = usageSync{ws, name, c, r}, due, true
		}
	}
	return selected, found
}

// syncPlanUsage reads one usage report. The claim commits before the request,
// so only one replica sends it, and no transaction is open during the I/O. The
// first result reports whether another account can be due.
func (g *gateway) syncPlanUsage(ctx context.Context) (bool, error) {
	now := time.Now().UTC()
	var job usageSync
	due := false
	if err := g.db.View(ctx, func(s *state) error { _, due = g.dueUsageSync(s, now); return nil }); err != nil || !due {
		return false, err
	}
	if err := g.db.Update(ctx, func(s *state) error {
		if job, due = g.dueUsageSync(s, now); due {
			c := job.credential
			if c.Usage.Poll.Revision != c.Revision {
				c.Usage.Poll = usagePoll{Revision: c.Revision}
			}
			// A replica that stops during the request leaves a failed attempt.
			c.Usage.Poll.LastAttempt = now
			c.Usage.Poll.Failures++
			s.Spaces[job.workspace].Credentials[job.key] = c
		}
		return nil
	}); err != nil || !due {
		return false, err
	}
	key, refresh := secrets.Resolve(ctx, g.key, job.workspace, job.key, job.reporter.URL, job.credential.Value)
	resolved := time.Now().UTC()
	var readings []plans.Reading
	err := plans.ErrUnavailable
	if refresh == nil {
		// A secret lookup can outlast the access of the owner, the key or the
		// policy lease of a Hybrid installation.
		if g.db.View(ctx, func(s *state) error {
			if _, ok := job.current(s); !ok || g.cloud != nil && !g.cloud.Allowed(&s.Hybrid, time.Now()) {
				return errDenied
			}
			return nil
		}) != nil {
			return true, nil
		}
		resolved = time.Now().UTC()
		readings, err = job.reporter.Fetch(ctx, g.client, key)
	}
	return true, g.db.Update(ctx, func(s *state) error {
		c, ok := job.current(s)
		if !ok || !c.Usage.Poll.LastAttempt.Equal(now) {
			return nil
		}
		finished := time.Now().UTC()
		c.Status.Record(resolved, refresh)
		poll := &c.Usage.Poll
		if !errors.Is(err, plans.ErrUnavailable) {
			poll.Rejected, poll.NotCovered = errors.Is(err, plans.ErrRejected), errors.Is(err, plans.ErrNotCovered)
		}
		if err == nil {
			poll.Failures = 0
			c.Usage.Reports = readings
			s.Routing.ApplyReport(c.candidate(job.workspace), blockedUntil(readings, finished), resolved, finished)
		}
		s.Spaces[job.workspace].Credentials[job.key] = c
		slog.InfoContext(ctx, "plan usage read", "workspace", job.workspace, "outcome", usageOutcome(err), "windows", len(readings))
		return nil
	})
}

func usageOutcome(err error) string {
	switch {
	case err == nil:
		return "success"
	case errors.Is(err, plans.ErrRejected):
		return "rejected"
	case errors.Is(err, plans.ErrNotCovered):
		return "not_covered"
	}
	return "unavailable"
}

func blockedUntil(readings []plans.Reading, now time.Time) time.Time {
	var until time.Time
	for _, r := range readings {
		if r.Source == plans.Official && r.Blocks && r.Current(now) {
			until = laterOf(until, *r.ResetsAt)
		}
	}
	return until
}

// completePlan adds the documented facts of the vendor. The first provider can
// have another base URL than the preset that describes the plan.
func (c credential) completePlan(cfg settings, p plans.Plan) plans.Plan {
	for _, name := range c.providers() {
		if complete := catalog.CompletePlan(cfg.Providers[name].BaseURL, p); !reflect.DeepEqual(complete, p) {
			return complete
		}
	}
	return p
}

// setPlan applies the plan part of an input. An empty plan removes it.
func (c *credential) setPlan(cfg settings, p *plans.Plan, expires *time.Time, now time.Time) error {
	if (p != nil || expires != nil) && c.Owner == "" {
		return invalid("/OwnAccount", "Only your own account can have a plan or an expiry.", "Set OwnAccount to true if the account belongs to you and the provider's terms allow this use.")
	}
	if expires != nil {
		c.ExpiresAt = *expires
	}
	switch {
	case p == nil:
		return nil
	case p.Empty():
		c.Plan, c.Starts, c.Usage.Estimates = nil, nil, nil
		return nil
	}
	if err := p.Validate(); err != nil {
		return schema.At(errInvalid, "/Plan", err)
	}
	complete := c.completePlan(cfg, *p)
	c.Plan = &complete
	// Keep the start of each window that the previous plan also had. The account
	// can already be in use, and its last use is the best known start of a new
	// window.
	if !c.LastUsed.IsZero() {
		c.Starts = complete.Use(c.Starts, c.LastUsed)
	}
	c.Usage.Estimates, c.Usage.Estimated = nil, time.Time{}
	return nil
}

// compareResets orders accounts by the soonest reset. Accounts without a known
// window follow, and accounts without allowance come last.
func compareResets(a, b accountChoice) int {
	rank := func(c accountChoice) int {
		switch {
		case c.Spent:
			return 2
		case c.ResetsAt == nil:
			return 1
		}
		return 0
	}
	if v := cmp.Compare(rank(a), rank(b)); v != 0 {
		return v
	}
	if a.ResetsAt != nil && b.ResetsAt != nil {
		return a.ResetsAt.Compare(*b.ResetsAt)
	}
	return 0
}
