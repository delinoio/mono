// SPDX-License-Identifier: Apache-2.0

// Package backoff computes jittered exponential reconnect delays.
package backoff

import (
	"context"
	"math"
	"math/rand/v2"
	"time"
)

// Backoff doubles the delay after each failure up to Max. A nonpositive Max
// leaves the delay uncapped, saturating at the largest duration. It is not
// safe for concurrent use.
type Backoff struct {
	Min, Max time.Duration
	cur      time.Duration
}

// Next returns the next delay: the current step with up to 20% jitter
// below it, never more than a positive Max.
func (b *Backoff) Next() time.Duration {
	if b.cur == 0 {
		// A negative Min has no delay, like a zero Min.
		b.cur = max(b.Min, 0)
		// Max also bounds the first step when it is positive and below Min.
		// A nonpositive Max keeps the previous behavior (no cap on the
		// first step).
		if b.Max > 0 && b.Max < b.Min {
			b.cur = b.Max
		}
	} else {
		// A nonpositive Max means no cap, so the step saturates at the
		// largest duration. Compare against half the limit so doubling
		// cannot overflow.
		limit := b.Max
		if limit <= 0 {
			limit = time.Duration(math.MaxInt64)
		}
		if b.cur > limit/2 {
			b.cur = limit
		} else {
			b.cur *= 2
		}
	}
	if b.cur == 0 {
		// A nonpositive Min has no delay to jitter.
		return 0
	}
	jitter := time.Duration(rand.Int64N(int64(b.cur)/5 + 1))
	return b.cur - jitter
}

// AtMax reports whether the latest unjittered step reached the positive Max.
// It returns false before the first Next and after Reset.
func (b *Backoff) AtMax() bool { return b.Max > 0 && b.cur >= b.Max }

// Reset starts again from Min.
func (b *Backoff) Reset() { b.cur = 0 }

// Sleep waits d or until ctx ends. A context that has already ended returns
// its error without waiting, including for a zero or short delay: the select
// below picks at random when both the context and the timer are ready, so
// the up-front check keeps the result deterministic.
func Sleep(ctx context.Context, d time.Duration) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}
