// SPDX-License-Identifier: Apache-2.0

// Package ratelimit limits the rate of actions for each key in the memory of one
// process.
package ratelimit

import (
	"sync"
	"time"

	"golang.org/x/time/rate"
)

// maxKeys bounds the memory. A full table first drops the keys that are back at
// their full burst, because a new entry gives them the same result. When none
// is, it drops every key.
const maxKeys = 100_000

// Rate allows Burst actions at once and refills them evenly over Period. A zero
// value allows nothing.
type Rate struct {
	Burst  int
	Period time.Duration
}

// Limiter holds a token bucket for each key.
type Limiter struct {
	rate Rate
	now  func() time.Time

	mu      sync.Mutex
	buckets map[string]*rate.Limiter
}

// New returns a limiter that reads the time from now.
func New(r Rate, now func() time.Time) *Limiter {
	return &Limiter{rate: r, now: now, buckets: map[string]*rate.Limiter{}}
}

// Allow takes one action from the key and reports whether it was available.
func (l *Limiter) Allow(key string) bool {
	if l.rate.Burst <= 0 || l.rate.Period <= 0 {
		return false
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	bucket, ok := l.buckets[key]
	if !ok {
		if len(l.buckets) >= maxKeys {
			l.evict(now)
		}
		bucket = rate.NewLimiter(rate.Limit(float64(l.rate.Burst)/l.rate.Period.Seconds()), l.rate.Burst)
		l.buckets[key] = bucket
	}
	return bucket.AllowN(now, 1)
}

func (l *Limiter) evict(now time.Time) {
	for key, bucket := range l.buckets {
		if bucket.TokensAt(now) >= float64(l.rate.Burst) {
			delete(l.buckets, key)
		}
	}
	if len(l.buckets) >= maxKeys {
		clear(l.buckets)
	}
}
