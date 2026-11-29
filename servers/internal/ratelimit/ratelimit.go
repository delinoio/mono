// SPDX-License-Identifier: FSL-1.1-ALv2

// Package ratelimit holds in-memory token bucket limiters keyed by string.
// Each server that uses this package runs as one replica, so the in-memory
// limits apply to the whole service.
package ratelimit

import (
	"math"
	"slices"
	"sync"
	"time"

	"golang.org/x/time/rate"
)

// maxKeys bounds the number of tracked keys. When it is reached, buckets
// that are full again are dropped; if none is, the oldest half is dropped,
// which forgets some limits instead of growing without bound.
const maxKeys = 100_000

// Limiter is a token bucket per key: rate tokens per second up to burst.
type Limiter struct {
	rate  float64
	burst int
	now   func() time.Time

	mu      sync.Mutex
	buckets map[string]*bucket
}

type bucket struct {
	lim  *rate.Limiter
	last time.Time
}

// New returns a limiter with a burst of burst tokens and a refill rate of
// r tokens per second for each key.
func New(r float64, burst int, now func() time.Time) *Limiter {
	if now == nil {
		now = time.Now
	}
	return &Limiter{rate: r, burst: burst, now: now, buckets: map[string]*bucket{}}
}

// Allow takes n tokens from the bucket for key. A denial reports the delay
// needed to refill the missing tokens, rounded up to whole milliseconds.
func (l *Limiter) Allow(key string, n int) (bool, time.Duration) {
	l.mu.Lock()
	defer l.mu.Unlock()
	_, ok, retry := l.takeLocked(key, n)
	return ok, retry
}

// Reserve takes one token from key's bucket. If no token is available, it
// returns a retry delay and a no-op refund. The refund returns the token at
// most once, and only to the bucket that supplied it.
func (l *Limiter) Reserve(key string) (ok bool, retry time.Duration, refund func()) {
	l.mu.Lock()
	defer l.mu.Unlock()
	b, ok, retry := l.takeLocked(key, 1)
	if !ok {
		return false, retry, func() {}
	}
	refunded := false
	return true, 0, func() {
		l.mu.Lock()
		defer l.mu.Unlock()
		if refunded || l.buckets[key] != b {
			return
		}
		refunded = true
		now := l.now()
		// x/time/rate has no refund method for a charge that has already
		// taken effect. A negative charge credits one token. Reapplying the
		// burst clamps the balance after the credit.
		b.lim.AllowN(now, -1)
		b.lim.SetBurstAt(now, l.burst)
	}
}

func (l *Limiter) takeLocked(key string, n int) (*bucket, bool, time.Duration) {
	now := l.now()
	b, ok := l.buckets[key]
	if !ok {
		if len(l.buckets) >= maxKeys {
			l.evictLocked(now)
		}
		b = &bucket{lim: rate.NewLimiter(rate.Limit(l.rate), l.burst)}
		l.buckets[key] = b
	}
	b.last = now
	if b.lim.AllowN(now, n) {
		return b, true, 0
	}
	return b, false, l.retryDelay(float64(n) - b.lim.TokensAt(now))
}

// Peek reports whether key has at least one token, without taking it. It
// is used for limits that count only failures: the caller peeks before the
// check and takes a token with Allow only when the check fails.
func (l *Limiter) Peek(key string) (bool, time.Duration) {
	l.mu.Lock()
	defer l.mu.Unlock()
	b, ok := l.buckets[key]
	if !ok {
		return true, 0
	}
	tokens := b.lim.TokensAt(l.now())
	if tokens >= 1 {
		return true, 0
	}
	return false, l.retryDelay(1 - tokens)
}

func (l *Limiter) retryDelay(missing float64) time.Duration {
	return time.Duration(math.Ceil(missing/l.rate*1000)) * time.Millisecond
}

func (l *Limiter) evictLocked(now time.Time) {
	for key, b := range l.buckets {
		if b.lim.TokensAt(now) >= float64(l.burst) {
			delete(l.buckets, key)
		}
	}
	if len(l.buckets) < maxKeys {
		return
	}
	// Drop the buckets with the oldest last-attempt time. Sorting is O(n log n)
	// but runs only when the cap is hit with no refilled bucket to reclaim.
	type entry struct {
		key  string
		last time.Time
	}
	entries := make([]entry, 0, len(l.buckets))
	for key, b := range l.buckets {
		entries = append(entries, entry{key: key, last: b.last})
	}
	slices.SortFunc(entries, func(a, b entry) int { return a.last.Compare(b.last) })
	for _, e := range entries[:maxKeys/2] {
		delete(l.buckets, e.key)
	}
}
