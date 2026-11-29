// SPDX-License-Identifier: Apache-2.0

package backoff

import (
	"testing"
	"time"
)

func TestBackoffBounds(t *testing.T) {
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
