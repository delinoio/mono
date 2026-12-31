// SPDX-License-Identifier: Apache-2.0

package backoff

import (
	"math"
	"testing"
	"time"
)

func TestBackoffBounds(t *testing.T) {
	t.Parallel()
	b := Backoff{Min: time.Second, Max: 5 * time.Second}
	prevMax := time.Duration(0)
	for i := range 10 {
		d := b.Next()
		if d > 5*time.Second || d < 800*time.Millisecond {
			t.Fatalf("step %d delay %v", i, d)
		}
		prevMax = max(prevMax, d)
	}
	if prevMax < 4*time.Second {
		t.Fatalf("delay never grew: %v", prevMax)
	}
	b.Reset()
	if d := b.Next(); d > time.Second {
		t.Fatalf("after reset %v", d)
	}
}

func TestBackoffAtMax(t *testing.T) {
	t.Parallel()

	b := Backoff{Min: 5 * time.Millisecond, Max: time.Second}
	if b.AtMax() {
		t.Fatal("backoff is at the cap before Next")
	}
	for step := range 8 {
		b.Next()
		if b.AtMax() {
			t.Fatalf("backoff is at the cap after step %d", step+1)
		}
	}
	if delay := b.Next(); delay < 800*time.Millisecond || delay > time.Second || !b.AtMax() {
		t.Fatalf("capped delay = %v, AtMax = %t", delay, b.AtMax())
	}
	b.Next()
	if !b.AtMax() {
		t.Fatal("backoff did not stay at the cap")
	}
	b.Reset()
	if b.AtMax() {
		t.Fatal("backoff is at the cap after Reset")
	}

	cappedFirst := Backoff{Min: 200 * time.Millisecond, Max: 100 * time.Millisecond}
	cappedFirst.Next()
	if !cappedFirst.AtMax() {
		t.Fatal("backoff did not report a capped first step")
	}

	noPositiveCap := Backoff{Min: time.Second}
	for step := range 10 {
		noPositiveCap.Next()
		if noPositiveCap.AtMax() {
			t.Fatalf("backoff with no positive cap is at the cap after step %d", step+1)
		}
	}
}

func TestBackoffNonpositiveMaxDoublesWithoutCap(t *testing.T) {
	t.Parallel()

	for _, maxDelay := range []time.Duration{0, -time.Second} {
		b := Backoff{Min: time.Second, Max: maxDelay}
		step := time.Second
		for i := range 20 {
			delay := b.Next()
			if delay < step-step/5 || delay > step {
				t.Fatalf("Max %v step %d delay %v outside [%v, %v]", maxDelay, i, delay, step-step/5, step)
			}
			if b.AtMax() {
				t.Fatalf("Max %v is at the cap after step %d", maxDelay, i+1)
			}
			step *= 2
		}
		b.Reset()
		if delay := b.Next(); delay < 800*time.Millisecond || delay > time.Second {
			t.Fatalf("Max %v delay after reset %v outside 800ms-1s", maxDelay, delay)
		}
	}
}

func TestBackoffNonpositiveMaxSaturatesWithoutOverflow(t *testing.T) {
	t.Parallel()

	const largest = time.Duration(math.MaxInt64)
	const first = largest / 4
	for _, maxDelay := range []time.Duration{0, -1} {
		b := Backoff{Min: first, Max: maxDelay}
		// The third step doubles to just below the largest duration; the next
		// one would overflow and saturates instead.
		for i, step := range []time.Duration{first, first * 2, first * 4, largest, largest} {
			delay := b.Next()
			if delay < step-step/5 || delay > step {
				t.Fatalf("Max %v step %d delay %v outside [%v, %v]", maxDelay, i, delay, step-step/5, step)
			}
			if b.AtMax() {
				t.Fatalf("Max %v is at the cap after step %d", maxDelay, i+1)
			}
		}
	}
}
