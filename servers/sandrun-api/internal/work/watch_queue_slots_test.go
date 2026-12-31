// SPDX-License-Identifier: FSL-1.1-ALv2

package work

import (
	"testing"
	"time"
)

// During a deployment overlap, the outgoing and the replacement instance each
// own one handler. The contract states that the WatchQueue limit applies per
// instance, so the slot counts of two handlers must be independent.
func TestWatchQueueSlotsAreIndependentPerInstance(t *testing.T) {
	t.Parallel()
	const limit = 2
	now := time.Unix(0, 0)
	clock := func() time.Time { return now }
	var outgoing, replacement watchQueueSlots

	for range limit {
		if ok, _ := outgoing.acquire("user", limit, clock); !ok {
			t.Fatal("outgoing instance rejected a stream below the limit")
		}
	}
	if ok, _ := outgoing.acquire("user", limit, clock); ok {
		t.Fatal("outgoing instance admitted a stream above the limit")
	}
	for range limit {
		if ok, _ := replacement.acquire("user", limit, clock); !ok {
			t.Fatal("replacement instance counted streams of the outgoing instance")
		}
	}
	if ok, _ := replacement.acquire("user", limit, clock); ok {
		t.Fatal("replacement instance admitted a stream above the limit")
	}
}
