// SPDX-License-Identifier: Apache-2.0

package routing

import (
	"cmp"
	"errors"
	"math"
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
	KeyBlocks       map[string]block `json:",omitempty"`
	Quotas          map[string]Quota
}

// ValidState checks persisted routing decisions before the installation starts.
func (s *State) ValidState() bool {
	for _, p := range s.Sessions {
		if p.Route == "" || p.Account == "" || p.Model == "" || p.At.IsZero() {
			return false
		}
	}
	for _, h := range s.Providers {
		if h.Unhealthy && h.NextTrial.IsZero() {
			return false
		}
	}
	for key, until := range s.KeyBlockedUntil {
		if until.IsZero() || s.KeyBlocks[key].Reason == "" {
			return false
		}
	}
	for key, b := range s.KeyBlocks {
		if b.Reason != "" && s.KeyBlockedUntil[key].IsZero() {
			return false
		}
	}
	for _, q := range s.Quotas {
		if q.Requests != nil && q.RequestsReset.IsZero() || q.Tokens != nil && q.TokensReset.IsZero() {
			return false
		}
	}
	return true
}

type Outcome string

const (
	Success      Outcome = "success"
	Failure      Outcome = "failure"
	Timeout      Outcome = "timeout"
	Unauthorized Outcome = "unauthorized"
	Throttled    Outcome = "throttled"
	// Exhausted means that the provider reports no balance, quota or
	// subscription for the credential.
	Exhausted Outcome = "exhausted"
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
	// Strikes counts the consecutive episodes of an unhealthy model: the first
	// failure threshold and each failed trial. It sets the length of the wait.
	Strikes int `json:",omitempty"`
	// BlockedAt is when the current wait started. Only an attempt that started
	// later is evidence about the model after the exclusion.
	BlockedAt time.Time `json:",omitzero"`
	// NextTrial is the earliest time at which one request may test an unhealthy
	// model.
	NextTrial time.Time `json:",omitzero"`
	// TrialAt is when a request took the trial. Other requests stay away until
	// the trial reports or trialWindow passes.
	TrialAt time.Time `json:",omitzero"`
}

// waitUntil reports when an unhealthy model admits a request again, or zero.
func (h Health) waitUntil() time.Time {
	if !h.Unhealthy {
		return time.Time{}
	}
	at := h.NextTrial
	if !h.TrialAt.IsZero() {
		if until := h.TrialAt.Add(trialWindow); until.After(at) {
			at = until
		}
	}
	return at
}

// excluded reports whether the model is out of selection for now. A model
// that was unhealthy does not stay so forever: after the wait, one request may
// try it again.
func (h Health) excluded(now time.Time) bool {
	return now.Before(h.waitUntil())
}

// wait lengthens the wait after the first threshold and after each failed
// trial. It doubles from KeyCooldown to at most one hour, as for a throttled
// credential.
func (h *Health) wait(now time.Time, cfg HealthConfig) {
	h.Strikes++
	base := cfg.KeyCooldown
	if base <= 0 {
		base = defaultCooldown
	}
	h.BlockedAt, h.TrialAt = now, time.Time{}
	h.NextTrial = now.Add(backoff(base, max(base, maxThrottleBackoff), h.Strikes))
}

func (h Health) SuccessRate() float64 {
	if h.Attempts == 0 {
		return 0
	}
	return float64(h.Successes) / float64(h.Attempts)
}

func (c Candidate) keyID() string      { return id(c.Namespace, c.home(), c.Account, c.Key) }
func (c Candidate) providerID() string { return id(c.Namespace, c.Provider, c.Model) }
func (c Candidate) quotaID() string {
	if c.QuotaGroup != "" {
		return id(c.Namespace, c.home(), c.QuotaGroup)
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

// Observe accepts actual attempts. Key failures must never count toward the
// provider's outage threshold.
func (s *State) Observe(c Candidate, result Outcome, latency time.Duration, now time.Time, cfg HealthConfig) {
	s.observe(c, result, nil, false, latency, now, cfg)
}

// ObserveResponse also reads the recovery time from the response headers.
func (s *State) ObserveResponse(c Candidate, result Outcome, header http.Header, latency time.Duration, now time.Time, cfg HealthConfig) {
	s.observe(c, result, header, false, latency, now, cfg)
}

// ObserveProbe accepts a completed health probe.
func (s *State) ObserveProbe(c Candidate, result Outcome, header http.Header, latency time.Duration, now time.Time, cfg HealthConfig) {
	s.observe(c, result, header, true, latency, now, cfg)
}

func (s *State) observe(c Candidate, result Outcome, header http.Header, probe bool, latency time.Duration, now time.Time, cfg HealthConfig) {
	started := now.Add(-max(0, latency))
	switch result {
	case Unauthorized:
		s.refuse(c, BlockUnauthorized, header, started, now, cfg)
		s.EndTrial(c)
		return
	case Throttled:
		s.refuse(c, BlockThrottled, header, started, now, cfg)
		s.EndTrial(c)
		return
	case Exhausted:
		s.refuse(c, BlockExhausted, header, started, now, cfg)
		s.EndTrial(c)
		return
	case Success, Failure, Timeout:
	default:
		return
	}
	h := s.Health(c)
	// An attempt that started after the exclusion is the answer to a trial.
	trial := h.Unhealthy && !probe && started.After(h.BlockedAt)
	if trial {
		h.TrialAt = time.Time{}
	}
	h.LastObserved = now
	h.Attempts++
	// Incremental mean avoids overflowing a running duration total.
	h.Latency += (max(0, latency) - h.Latency) / time.Duration(h.Attempts)
	if result == Success {
		s.recover(c, probe, started)
		h.Successes++
		h.ConsecutiveFailures = 0
		h.ConsecutiveSuccesses++
		if h.Unhealthy && h.ConsecutiveSuccesses >= max(1, cfg.Recoveries) {
			h.Unhealthy = false
			h.RecoveredAt = now
			h.Strikes, h.BlockedAt, h.NextTrial, h.TrialAt = 0, time.Time{}, time.Time{}, time.Time{}
		} else if h.Unhealthy {
			// The route needs more successes: the next trial does not wait for a
			// new cooldown.
			h.NextTrial = now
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
		switch {
		case !h.Unhealthy && h.ConsecutiveFailures >= threshold:
			h.Unhealthy = true
			h.IncidentAt = now
			h.RecoveredAt = time.Time{}
			h.Strikes = 0
			h.wait(now, cfg)
		case trial:
			// A failed trial extends the wait. A probe never does, and an
			// attempt from before the exclusion belongs to the same episode.
			h.wait(now, cfg)
		}
	}
	s.setHealth(c, h)
}

// A nil counter is unknown, never equivalent to zero. Expired counters
// become unknown until a provider supplies a fresh observation. An assumed
// reset ends counterWindow after the observation because the provider gave no
// usable time.
type Quota struct {
	Requests, Tokens                         *int64
	RequestsReset, TokensReset, ObservedAt   time.Time
	RequestsResetAssumed, TokensResetAssumed bool `json:",omitempty"`
}

const (
	// counterWindow bounds a counter without a usable reset. Providers count
	// requests and tokens per minute.
	counterWindow = time.Minute
	// maxCounterSeconds separates a bare number of seconds from an epoch time.
	maxCounterSeconds = 31 * 24 * time.Hour
)

func current(n *int64, reset, now time.Time) *int64 {
	if n == nil || !now.Before(reset) {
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

// quotaFor returns the counters that limit a request of this kind.
func (s *State) quotaFor(c Candidate, tokens TokenQuota, now time.Time) Quota {
	q := s.Quota(c, now)
	if tokens == SeparateTokenQuota {
		q.Tokens = nil
	}
	return q
}

func (q Quota) exhausted(tokens int64) bool {
	return (q.Requests != nil && *q.Requests <= 0) ||
		(q.Tokens != nil && (*q.Tokens <= 0 || *q.Tokens < tokens))
}

// ErrQuota reports that concurrent work used the remaining provider quota.
var ErrQuota = errors.New("quota unavailable")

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
		return ErrQuota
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

// ConsumeRequest is Consume for a request with SeparateTokenQuota. It takes
// one request and leaves the token counter as it is, even when that is empty.
func (s *State) ConsumeRequest(c Candidate, now time.Time) error {
	q := s.Quota(c, now)
	if q.Requests == nil {
		return nil
	}
	if *q.Requests <= 0 {
		return ErrQuota
	}
	*q.Requests--
	s.Quotas[c.quotaID()] = q
	return nil
}

// seconds reads a bare number of seconds up to limit. It rejects larger
// numbers, such as an epoch time, instead of guessing their unit.
func seconds(value string, limit time.Duration) (time.Duration, bool) {
	n, err := strconv.ParseFloat(value, 64)
	if err != nil || math.IsNaN(n) || n < 0 || n > limit.Seconds() {
		return 0, false
	}
	return time.Duration(n * float64(time.Second)), true
}

func readCounter(h http.Header, unit string, now time.Time) (n *int64, reset time.Time, assumed bool) {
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
		// Azure OpenAI documents a bare number of seconds.
		if d, ok := seconds(value, maxCounterSeconds); ok {
			return &n, now.Add(d), false
		}
		if d, err := time.ParseDuration(value); err == nil && d >= 0 {
			return &n, now.Add(d), false
		}
		if t, err := time.Parse(time.RFC3339, value); err == nil {
			return &n, t, false
		}
		return &n, now.Add(counterWindow), true
	}
	return nil, time.Time{}, false
}

// A provider snapshot can predate concurrent local reservations. Within
// each active window headers can tighten the remaining allowance, but
// only expiry can replenish it. Keep a known reset if a header omits it, and
// replace an assumed reset only with a known one, so that steady traffic
// cannot extend the assumed window.
func reconcileCounter(remaining *int64, reset time.Time, assumed bool, observed *int64, next time.Time, nextAssumed bool) (*int64, time.Time, bool) {
	if observed == nil {
		return remaining, reset, assumed
	}
	if remaining != nil {
		*observed = min(*remaining, *observed)
		if !assumed || nextAssumed {
			next, nextAssumed = reset, assumed
		}
	}
	return observed, next, nextAssumed
}

func (s *State) UpdateQuota(c Candidate, h http.Header, now time.Time) {
	requests, rr, ra := readCounter(h, "Requests", now)
	tokens, tr, ta := readCounter(h, "Tokens", now)
	if requests == nil && tokens == nil {
		return
	}
	q := s.Quota(c, now)
	if now.Before(q.ObservedAt) {
		return
	}
	q.Requests, q.RequestsReset, q.RequestsResetAssumed = reconcileCounter(q.Requests, q.RequestsReset, q.RequestsResetAssumed, requests, rr, ra)
	q.Tokens, q.TokensReset, q.TokensResetAssumed = reconcileCounter(q.Tokens, q.TokensReset, q.TokensResetAssumed, tokens, tr, ta)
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
