// SPDX-License-Identifier: Apache-2.0

// Package backoff computes jittered exponential reconnect delays.
package backoff

import (
	"context"
	"math/rand/v2"
	"time"
)

// Backoff doubles the delay after each failure up to Max. It is not safe
// for concurrent use.
type Backoff struct {
	Min, Max time.Duration
	cur      time.Duration
}

// Next returns the next delay: the current step with up to 20% jitter
// below it, never more than Max.
func (b *Backoff) Next() time.Duration {
	if b.cur == 0 {
		b.cur = b.Min
		// Max also bounds the first step when it is positive and below Min.
		// A nonpositive Max keeps the previous behavior (no cap on the
		// first step).
		if b.Max > 0 && b.Max < b.Min {
			b.cur = b.Max
		}
	} else if b.cur > 0 && b.cur > b.Max/2 {
		// Cap the positive step before doubling can overflow.
		b.cur = b.Max
	} else {
		b.cur = min(b.cur*2, b.Max)
	}
	jitter := time.Duration(rand.Int64N(int64(b.cur)/5 + 1))
	return b.cur - jitter
}

// AtMax reports whether the latest unjittered step reached the positive Max.
// It returns false before the first Next and after Reset.
func (b *Backoff) AtMax() bool { return b.Max > 0 && b.cur >= b.Max }

// Reset starts again from Min.
func (b *Backoff) Reset() { b.cur = 0 }

// Sleep waits d or until ctx ends.
func Sleep(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}
