// SPDX-License-Identifier: FSL-1.1-ALv2

package ratelimit

import (
	"fmt"
	"testing"
	"time"
)

// TestWarnings covers the warning state of the API key prefix limits: once per
// key every 10 seconds, at most 4096 keys, and no warning for a new key while
// the state is full.
func TestWarnings(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 25, 0, 0, 0, 0, time.UTC)
	clock := func() time.Time { return now }
	var w Warnings

	if !w.Allow("first", clock) {
		t.Fatal("first rejection of a key must warn")
	}
	if w.Allow("first", clock) {
		t.Fatal("second rejection within the interval must not warn")
	}
	now = now.Add(10 * time.Second)
	if !w.Allow("first", clock) {
		t.Fatal("a rejection after the interval must warn again")
	}

	// Fill the state to its capacity of 4096 keys, the first one included.
	for i := 1; len(w.quiet) < 4096; i++ {
		if !w.Allow(fmt.Sprintf("key_%04d", i), clock) {
			t.Fatalf("key %d below capacity must warn", i)
		}
	}
	if w.Allow("full", clock) {
		t.Fatal("a new key must not warn while the state is full")
	}
	if len(w.quiet) != 4096 {
		t.Fatalf("a full state must not grow: %d entries", len(w.quiet))
	}
	if w.Allow("first", clock) {
		t.Fatal("a key in the state stays quiet for its interval")
	}

	// After the interval the sweep drops the expired entries and makes room.
	now = now.Add(10 * time.Second)
	if !w.Allow("full", clock) {
		t.Fatal("a new key must warn after a sweep made room")
	}
}
