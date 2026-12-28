// SPDX-License-Identifier: Apache-2.0

package routing

import (
	"net/http"
	"strconv"
	"strings"
	"time"
)

// BlockReason explains why a credential is out of selection.
type BlockReason string

const (
	BlockThrottled    BlockReason = "throttled"
	BlockUnauthorized BlockReason = "unauthorized"
	BlockExhausted    BlockReason = "exhausted"
)

const (
	defaultCooldown = time.Minute
	// maxProviderWait bounds a recovery time that a provider supplies.
	maxProviderWait = 24 * time.Hour
	// maxThrottleBackoff and maxExhaustedBackoff bound the exponential backoff
	// without a provider time. A longer configured KeyCooldown wins.
	maxThrottleBackoff  = time.Hour
	maxExhaustedBackoff = 6 * time.Hour
	// exhaustedFactor makes the first exhausted block longer than a throttle.
	exhaustedFactor = 10
	// trialWindow keeps other requests away from an exhausted credential while
	// one trial runs. It matches the default total timeout of an attempt.
	trialWindow = 2 * time.Minute
)

// block explains the entry of a credential in KeyBlockedUntil, which stays the
// authority for selection. It outlives the exclusion so that consecutive
// refusals back off, and ends with a success. An entry without a reason marks
// a replaced credential.
type block struct {
	Reason BlockReason `json:",omitempty"`
	// At is when the current episode started. Only an attempt that started
	// later is evidence about the state of the credential after the block.
	At time.Time
	// Strikes counts consecutive episodes for the same reason.
	Strikes int `json:",omitempty"`
	// Guessed means that the provider named no recovery time. Reported means
	// that the vendor's usage report set the block.
	Guessed  bool `json:",omitempty"`
	Reported bool `json:",omitempty"`
	// Trial means that the report's refusal ended and only the window of one
	// trial remains.
	Trial bool `json:",omitempty"`
	// Held is a refusal beneath a longer block that a usage report can end. No
	// report ends the refusal, so it applies again after such a report.
	Held *held `json:",omitempty"`
}

// Block is the active exclusion of one credential.
type Block struct {
	Reason BlockReason
	Until  time.Time
}

// Block reports the active exclusion with its reason. It is nil when the
// credential is available or an older version recorded no reason.
func (s *State) Block(c Candidate, now time.Time) *Block {
	until := s.Cooldown(c, now)
	reason := s.KeyBlocks[c.keyID()].Reason
	if until == nil || reason == "" {
		return nil
	}
	return &Block{Reason: reason, Until: *until}
}

// ReplaceCredential ends the exclusion after an operator stores a new secret.
// Attempts with the previous secret can still be running, so keep the time to
// ignore their refusals.
func (s *State) ReplaceCredential(c Candidate, now time.Time) {
	delete(s.KeyBlockedUntil, c.keyID())
	if s.KeyBlocks == nil {
		s.KeyBlocks = map[string]block{}
	}
	s.KeyBlocks[c.keyID()] = block{At: now}
}

// BeginTrial admits one request after an exhausted block ends. Call it in the
// transaction that selects the candidate. The trial decides the next state: a
// success ends the block and another refusal extends the backoff. A trial with
// no such result, for example a disconnect, permits the next one after the
// window.
func (s *State) BeginTrial(c Candidate, now time.Time) {
	s.beginProviderTrial(c, now)
	key := c.keyID()
	until, found := s.KeyBlockedUntil[key]
	if found && s.KeyBlocks[key].Reason == BlockExhausted && !now.Before(until) {
		s.KeyBlockedUntil[key] = now.Add(trialWindow)
		if b := s.KeyBlocks[key]; b.Reported {
			b.Trial = true
			s.KeyBlocks[key] = b
		}
	}
}

// beginProviderTrial takes the only trial of an unhealthy provider model once
// its wait has passed. Plan keeps every other request away until the trial
// reports, ends or times out.
func (s *State) beginProviderTrial(c Candidate, now time.Time) {
	h, ok := s.Providers[c.providerID()]
	if !ok || !h.Unhealthy || now.Before(h.waitUntil()) {
		return
	}
	h.TrialAt = now
	s.Providers[c.providerID()] = h
}

// EndTrial releases the trial of an unhealthy provider model when its attempt
// ends without evidence about the model, for example after a client
// cancellation or a client error. Without it the next trial waits for
// trialWindow.
func (s *State) EndTrial(c Candidate) {
	if h, ok := s.Providers[c.providerID()]; ok && !h.TrialAt.IsZero() {
		h.TrialAt = time.Time{}
		s.Providers[c.providerID()] = h
	}
}

func (s *State) refuse(c Candidate, reason BlockReason, header http.Header, started, now time.Time, cfg HealthConfig) {
	key := c.keyID()
	b, known := s.KeyBlocks[key]
	fresh := !known || started.After(b.At)
	if known && !fresh && b.Reason == "" {
		return // The operator replaced the credential after this attempt started.
	}
	next := block{Reason: reason, At: now, Strikes: 1, Guessed: providerWait(reason, header, now) == 0}
	if b.Reason == reason {
		next.Strikes = b.Strikes
		// Concurrent attempts that started before the block belong to the same
		// episode. Counting each one would multiply the backoff.
		if fresh {
			next.Strikes++
		}
	}
	until := now.Add(cooldown(reason, next.Strikes, header, now, cfg))
	end := s.KeyBlockedUntil[key]
	// A usage report refuses every request until its reset, so a refusal of a
	// later attempt cannot end that block earlier either.
	underReport := b.Reported && !b.Trial && now.Before(end)
	if !fresh || underReport {
		if !until.After(end) {
			switch {
			case b.replaceable() && !next.replaceable():
				b.hold(next, until)
			case fresh:
				// A report requested before this refusal says nothing about it.
				b.At = now
			default:
				return
			}
			s.KeyBlocks[key] = b
			return
		}
		if next.replaceable() {
			next.Held = b.Held
			// A longer guess still covers the report's refusal.
			next.Reported = underReport
			if !b.replaceable() {
				next.hold(b, end)
			}
		}
		if !fresh {
			next.At = b.At
		}
	}
	if s.KeyBlockedUntil == nil {
		s.KeyBlockedUntil = map[string]time.Time{}
	}
	if s.KeyBlocks == nil {
		s.KeyBlocks = map[string]block{}
	}
	s.KeyBlockedUntil[key], s.KeyBlocks[key] = until, next
}

// recover handles a success. An attempt that was admitted before a concurrent
// attempt established the block does not show that the limit has reset, so it
// drops only an expired entry from an older version. A model listing succeeds
// without balance, so a probe confirms only that the credential is accepted.
func (s *State) recover(c Candidate, probe bool, started, now time.Time) {
	key := c.keyID()
	b, known := s.KeyBlocks[key]
	switch {
	case !known:
		if !now.Before(s.KeyBlockedUntil[key]) {
			delete(s.KeyBlockedUntil, key)
		}
	case !started.After(b.At), b.Reason == "", probe && b.Reason != BlockUnauthorized:
	default:
		delete(s.KeyBlockedUntil, key)
		delete(s.KeyBlocks, key)
	}
}

// providerWait returns the wait that the provider named, or zero.
func providerWait(reason BlockReason, header http.Header, now time.Time) time.Duration {
	switch reason {
	case BlockThrottled:
		return throttleWait(header, now)
	case BlockExhausted:
		return retryAfter(header, now)
	}
	return 0
}

func cooldown(reason BlockReason, strikes int, header http.Header, now time.Time, cfg HealthConfig) time.Duration {
	base := cfg.KeyCooldown
	if base <= 0 {
		base = defaultCooldown
	}
	if wait := providerWait(reason, header, now); wait > 0 {
		return wait
	}
	switch reason {
	case BlockThrottled:
		return backoff(base, max(base, maxThrottleBackoff), strikes)
	case BlockExhausted:
		limit := max(base, maxExhaustedBackoff)
		if base < limit {
			base *= exhaustedFactor
		}
		return backoff(base, limit, strikes)
	}
	return base
}

func backoff(base, limit time.Duration, strikes int) time.Duration {
	for ; strikes > 1 && base < limit; strikes-- {
		base *= 2
	}
	return min(base, limit)
}

func boundedWait(d time.Duration) time.Duration {
	if d <= 0 {
		return 0
	}
	return min(max(d, time.Second), maxProviderWait)
}

// retryAfter reads both forms of RFC 9110: seconds and an HTTP date.
func retryAfter(h http.Header, now time.Time) time.Duration {
	value := strings.TrimSpace(h.Get("Retry-After"))
	if n, err := strconv.ParseFloat(value, 64); err == nil {
		if n >= maxProviderWait.Seconds() {
			return maxProviderWait
		}
		d, _ := seconds(value, maxProviderWait)
		return boundedWait(d)
	}
	if t, err := http.ParseTime(value); err == nil {
		return boundedWait(t.Sub(now))
	}
	return 0
}

// throttleWait prefers Retry-After. Otherwise it uses the reset of a counter
// that the provider reports as empty, then the millisecond epoch time that
// OpenRouter documents for X-RateLimit-Reset.
func throttleWait(h http.Header, now time.Time) time.Duration {
	if wait := retryAfter(h, now); wait > 0 {
		return wait
	}
	var wait time.Duration
	for _, unit := range []string{"Requests", "Tokens"} {
		n, reset, assumed := readCounter(h, unit, now)
		if n != nil && *n == 0 && !assumed {
			wait = max(wait, reset.Sub(now))
		}
	}
	if wait <= 0 {
		const firstPlausible = 1_000_000_000_000 // 2001 in milliseconds.
		if ms, err := strconv.ParseInt(h.Get("X-Ratelimit-Reset"), 10, 64); err == nil && ms >= firstPlausible {
			wait = time.UnixMilli(ms).Sub(now)
		}
	}
	return boundedWait(wait)
}

// Recovery reports when a throttled, exhausted or out-of-quota candidate can
// be selected again for a request of the given size. It is zero when no such
// limit applies, or when the provider rejected the credential itself.
func (s *State) Recovery(c Candidate, tokens int64, now time.Time) time.Time {
	return s.recovery(c, tokens, SharedTokenQuota, now)
}

// RecoveryFor is Recovery for the kind of token quota that req uses.
func (s *State) RecoveryFor(req Request, c Candidate, tokens int64, now time.Time) time.Time {
	return s.recovery(c, tokens, req.TokenQuota, now)
}

func (s *State) recovery(c Candidate, tokens int64, quota TokenQuota, now time.Time) time.Time {
	var at time.Time
	if until := s.Cooldown(c, now); until != nil {
		b := s.Block(c, now)
		if b == nil || b.Reason == BlockUnauthorized {
			return time.Time{}
		}
		at = *until
	}
	q := s.quotaFor(c, quota, now)
	if q.Requests != nil && *q.Requests <= 0 && q.RequestsReset.After(at) {
		at = q.RequestsReset
	}
	if q.Tokens != nil && (*q.Tokens <= 0 || *q.Tokens < tokens) && q.TokensReset.After(at) {
		at = q.TokensReset
	}
	return at
}

// RetryAt reports when the candidate becomes eligible if time alone separates
// it from this request. It is zero if any other rule excludes the candidate.
func (s *State) RetryAt(req Request, c Candidate, p Policy, now time.Time) time.Time {
	if !p.permitsIP(req.IP) {
		return time.Time{}
	}
	for _, reason := range s.reasons(req, c, p, now) {
		if reason != reasonKeyBlocked && reason != reasonQuota && reason != reasonUnhealthy {
			return time.Time{}
		}
	}
	at := s.RecoveryFor(req, c, req.Input+req.Output, now)
	if wait := s.Health(c).waitUntil(); wait.After(at) && now.Before(wait) {
		at = wait
	}
	return at
}

// RetryAt reports the soonest recovery among the denied candidates.
func (p Plan) RetryAt() time.Time {
	var at time.Time
	for _, d := range p.Denied {
		at = Sooner(at, d.RetryAt)
	}
	return at
}

// Sooner returns the earlier known time.
func Sooner(a, b time.Time) time.Time {
	if a.IsZero() || !b.IsZero() && b.Before(a) {
		return b
	}
	return a
}
