// SPDX-License-Identifier: Apache-2.0

package routing

import (
	"cmp"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// State is owned by the installation transaction, not by an individual replica.
type State struct {
	Sessions        map[string]preference
	Providers       map[string]Health
	KeyBlockedUntil map[string]time.Time
	Quotas          map[string]Quota
}

type Outcome string

const (
	Success      Outcome = "success"
	Failure      Outcome = "failure"
	Timeout      Outcome = "timeout"
	Unauthorized Outcome = "unauthorized"
	Throttled    Outcome = "throttled"
)

type HealthConfig struct {
	Failures, Recoveries       int
	ProbeInterval, KeyCooldown time.Duration
}

type Health struct {
	Namespace, Provider, Model                       string
	Attempts, Successes, Timeouts                    int64
	ConsecutiveFailures, ConsecutiveSuccesses        int
	Latency                                          time.Duration
	Unhealthy                                        bool
	LastObserved, LastProbe, IncidentAt, RecoveredAt time.Time
}

func (h Health) SuccessRate() float64 {
	if h.Attempts == 0 {
		return 0
	}
	return float64(h.Successes) / float64(h.Attempts)
}

func (c Candidate) keyID() string      { return id(c.Namespace, c.Provider, c.Account, c.Key) }
func (c Candidate) providerID() string { return id(c.Namespace, c.Provider, c.Model) }
func (c Candidate) quotaID() string {
	if c.QuotaGroup != "" {
		return id(c.Namespace, c.Provider, c.QuotaGroup)
	}
	return c.keyID()
}

func (s *State) Health(c Candidate) Health {
	return s.Providers[c.providerID()]
}

// ClaimProbe elects a single probe per provider/model interval when called
// within a transaction. Probe I/O runs after commit, even for unhealthy routes.
func (s *State) ClaimProbe(c Candidate, now time.Time, cfg HealthConfig) bool {
	if c.Mock || c.Disabled || c.Unverified || cfg.ProbeInterval <= 0 || now.Before(s.KeyBlockedUntil[c.keyID()]) {
		return false
	}
	h := s.Health(c)
	if !h.LastProbe.IsZero() && now.Before(h.LastProbe.Add(cfg.ProbeInterval)) {
		return false
	}
	h.LastProbe = now
	s.setHealth(c, h)
	return true
}

func (s *State) setHealth(c Candidate, h Health) {
	if s.Providers == nil {
		s.Providers = map[string]Health{}
	}
	h.Namespace, h.Provider, h.Model = c.Namespace, c.Provider, c.Model
	s.Providers[c.providerID()] = h
}

// Observe accepts both completed probes and actual attempts. Key failures
// must never count toward the provider's outage threshold.
func (s *State) Observe(c Candidate, result Outcome, latency time.Duration, now time.Time, cfg HealthConfig) {
	switch result {
	case Unauthorized, Throttled:
		if s.KeyBlockedUntil == nil {
			s.KeyBlockedUntil = map[string]time.Time{}
		}
		cooldown := cfg.KeyCooldown
		if cooldown <= 0 {
			cooldown = time.Minute
		}
		s.KeyBlockedUntil[c.keyID()] = now.Add(cooldown)
		return
	case Success, Failure, Timeout:
	default:
		return
	}
	h := s.Health(c)
	h.LastObserved = now
	h.Attempts++
	// Incremental mean avoids overflowing a running duration total.
	h.Latency += (max(0, latency) - h.Latency) / time.Duration(h.Attempts)
	if result == Success {
		// Plan and ClaimProbe never admit a key during its cooldown, so a
		// success observed while the cooldown is active came from an attempt
		// admitted before a concurrent attempt established it. That success
		// does not show that the limit has reset. Drop only expired entries.
		if key := c.keyID(); !now.Before(s.KeyBlockedUntil[key]) {
			delete(s.KeyBlockedUntil, key)
		}
		h.Successes++
		h.ConsecutiveFailures = 0
		h.ConsecutiveSuccesses++
		if h.Unhealthy && h.ConsecutiveSuccesses >= max(1, cfg.Recoveries) {
			h.Unhealthy = false
			h.RecoveredAt = now
		}
	} else {
		if result == Timeout {
			h.Timeouts++
		}
		h.ConsecutiveSuccesses = 0
		h.ConsecutiveFailures++
		threshold := cfg.Failures
		if threshold <= 0 {
			threshold = 3
		}
		if !h.Unhealthy && h.ConsecutiveFailures >= threshold {
			h.Unhealthy = true
			h.IncidentAt = now
			h.RecoveredAt = time.Time{}
		}
	}
	s.setHealth(c, h)
}

// A nil counter is unknown, never equivalent to zero. Expired counters
// become unknown until a provider supplies a fresh observation.
type Quota struct {
	Requests, Tokens                       *int64
	RequestsReset, TokensReset, ObservedAt time.Time
}

func current(n *int64, reset, now time.Time) *int64 {
	if n == nil || (!reset.IsZero() && !now.Before(reset)) {
		return nil
	}
	value := *n
	return &value
}

func (s *State) Quota(c Candidate, now time.Time) Quota {
	q := s.Quotas[c.quotaID()]
	q.Requests = current(q.Requests, q.RequestsReset, now)
	q.Tokens = current(q.Tokens, q.TokensReset, now)
	return q
}

func (q Quota) exhausted(tokens int64) bool {
	return (q.Requests != nil && *q.Requests <= 0) ||
		(q.Tokens != nil && (*q.Tokens <= 0 || *q.Tokens < tokens))
}

func headroom(n *int64) int64 {
	if n == nil {
		return -1
	}
	return *n
}

func compareQuota(a, b Quota) int {
	return cmp.Or(cmp.Compare(headroom(b.Requests), headroom(a.Requests)),
		cmp.Compare(headroom(b.Tokens), headroom(a.Tokens)))
}

// Consume pessimistically accounts for concurrent dispatches sharing one
// quota. Call once under the admission lock after choosing a route.
func (s *State) Consume(c Candidate, tokens int64, now time.Time) error {
	q := s.Quota(c, now)
	if tokens < 0 || q.exhausted(tokens) {
		return errors.New("quota unavailable")
	}
	if q.Requests != nil {
		*q.Requests--
	}
	if q.Tokens != nil {
		*q.Tokens -= tokens
	}
	if q.Requests != nil || q.Tokens != nil {
		s.Quotas[c.quotaID()] = q
	}
	return nil
}

func readCounter(h http.Header, unit string, now time.Time) (*int64, time.Time) {
	for _, prefix := range []string{"X-Ratelimit-", "Anthropic-Ratelimit-"} {
		remaining, reset := "Remaining-"+unit, "Reset-"+unit
		if strings.HasPrefix(prefix, "Anthropic") {
			remaining, reset = unit+"-Remaining", unit+"-Reset"
		}
		n, err := strconv.ParseInt(h.Get(prefix+remaining), 10, 64)
		if err != nil || n < 0 {
			continue
		}
		value := h.Get(prefix + reset)
		if d, err := time.ParseDuration(value); err == nil && d >= 0 {
			return &n, now.Add(d)
		}
		if t, err := time.Parse(time.RFC3339, value); err == nil {
			return &n, t
		}
		return &n, time.Time{}
	}
	return nil, time.Time{}
}

// A provider snapshot can predate concurrent local reservations. Within
// each active window headers can tighten the remaining allowance, but
// only expiry can replenish it. Keep a known reset if a header omits it.
func reconcileCounter(remaining *int64, reset time.Time, observed *int64, next time.Time) (*int64, time.Time) {
	if observed == nil {
		return remaining, reset
	}
	if remaining != nil {
		*observed = min(*remaining, *observed)
		if !reset.IsZero() {
			next = reset
		}
	}
	return observed, next
}

func (s *State) UpdateQuota(c Candidate, h http.Header, now time.Time) {
	requests, rr := readCounter(h, "Requests", now)
	tokens, tr := readCounter(h, "Tokens", now)
	if requests == nil && tokens == nil {
		return
	}
	q := s.Quota(c, now)
	if now.Before(q.ObservedAt) {
		return
	}
	q.Requests, q.RequestsReset = reconcileCounter(q.Requests, q.RequestsReset, requests, rr)
	q.Tokens, q.TokensReset = reconcileCounter(q.Tokens, q.TokensReset, tokens, tr)
	q.ObservedAt = now
	if s.Quotas == nil {
		s.Quotas = map[string]Quota{}
	}
	s.Quotas[c.quotaID()] = q
}

// Cooldown reports the current key exclusion without changing admission state.
func (s *State) Cooldown(c Candidate, now time.Time) *time.Time {
	until := s.KeyBlockedUntil[c.keyID()]
	if !now.Before(until) {
		return nil
	}
	return &until
}
