// SPDX-License-Identifier: FSL-1.1-ALv2

package agent

import (
	"context"
	"testing"
	"time"
)

// roundTimeout bounds every wait of the poller round fixtures.
const roundTimeout = 10 * time.Second

// heldRecovery stages one durable pending marker without a local entry, so
// that recovery observes it at the vendor, and holds that observation.
func heldRecovery(t *testing.T) (*admissionFixture, vendorRequestKey) {
	t.Helper()
	f := newAdmissionFixture(t)
	f.vendor.owner = AdmissionNotOurs
	f.vendor.holdObserve = make(chan struct{})
	f.vendor.observing = make(chan struct{}, 8)
	key := f.pending(t, "", false)
	return f, key
}

func awaitObservation(t *testing.T, f *admissionFixture) {
	t.Helper()
	select {
	case <-f.vendor.observing:
	case <-time.After(roundTimeout):
		t.Fatal("recovery did not reach the held vendor observation")
	}
}

func waitRounds(t *testing.T, r pollRounds, what string) {
	t.Helper()
	done := make(chan struct{})
	go func() {
		r.wait()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(roundTimeout):
		t.Fatalf("%s did not end", what)
	}
}

// TestPollKeepsStartupChecksIndependentOfHeldRecovery checks that a held
// vendor observation of a pending marker neither delays the poll, nor
// starts a second recovery round, nor lets another recovery of the same
// vendor request run, and that the round settles the marker once the
// observation returns.
func TestPollKeepsStartupChecksIndependentOfHeldRecovery(t *testing.T) {
	t.Parallel()
	f, key := heldRecovery(t)

	first := make(chan pollRounds, 1)
	go func() { first <- f.h.poll(t.Context()) }()
	var rounds pollRounds
	select {
	case rounds = <-first:
	case <-time.After(roundTimeout):
		t.Fatal("the poll waited for the held recovery before it returned")
	}
	awaitObservation(t, f)
	if unlock, ok := f.h.tryLockVendorRequest(key); ok {
		unlock()
		t.Fatal("the vendor request is not locked while recovery observes it")
	}

	// A later poll joins the round in flight.
	again := f.h.poll(t.Context())
	if again[0] != rounds[0] {
		t.Fatal("a poll during the held recovery started a second admission round")
	}
	if _, observed := f.vendor.calls(); observed != 1 {
		t.Fatalf("observations during the held recovery = %d, want 1", observed)
	}
	if !f.hasPendingRow(t, key) {
		t.Fatal("the pending row disappeared before the observation returned")
	}

	close(f.vendor.holdObserve)
	waitRounds(t, rounds, "the admission round after the observation returned")
	if f.hasPendingRow(t, key) {
		t.Fatal("recovery kept the pending row of a claim that is not ours")
	}
	if unlock, ok := f.h.tryLockVendorRequest(key); !ok {
		t.Fatal("the vendor request is still locked after the round ended")
	} else {
		unlock()
	}
	// With the round ended, the next poll starts a new one.
	if next := f.h.poll(t.Context()); next[0] == rounds[0] {
		t.Fatal("a poll after the round ended returned the finished round")
	}
}

// TestPollWaitsForAllRoundWork checks that the test entry returns only after
// the admission recovery has finished.
func TestPollWaitsForAllRoundWork(t *testing.T) {
	t.Parallel()
	f, key := heldRecovery(t)
	done := make(chan struct{})
	go func() {
		f.h.Poll(t.Context())
		close(done)
	}()
	awaitObservation(t, f)
	select {
	case <-done:
		t.Fatal("Poll returned while the recovery was held")
	case <-time.After(100 * time.Millisecond):
	}
	close(f.vendor.holdObserve)
	select {
	case <-done:
	case <-time.After(roundTimeout):
		t.Fatal("Poll did not return after the recovery finished")
	}
	if f.hasPendingRow(t, key) {
		t.Fatal("Poll returned before recovery settled the pending row")
	}
}

// TestRunPollerJoinsHeldRecoveryOnCancel checks that the end of the lease
// cancels the recovery round and that runPoller returns only after the round
// has stopped.
func TestRunPollerJoinsHeldRecoveryOnCancel(t *testing.T) {
	t.Parallel()
	f, key := heldRecovery(t)
	f.vendor.cancelDelay = 100 * time.Millisecond
	f.h.timing = Timing{PollInterval: time.Hour}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- f.h.runPoller(ctx) }()
	awaitObservation(t, f)
	cancel()
	select {
	case err := <-done:
		if err != context.Canceled {
			t.Fatalf("runPoller = %v, want %v", err, context.Canceled)
		}
	case <-time.After(roundTimeout):
		t.Fatal("runPoller did not return after cancellation")
	}
	if !f.vendor.observeStopped.Load() {
		t.Fatal("runPoller returned before the recovery round stopped")
	}
	if !f.hasPendingRow(t, key) {
		t.Fatal("a canceled recovery removed the pending row")
	}
	if unlock, ok := f.h.tryLockVendorRequest(key); !ok {
		t.Fatal("the vendor request is still locked after the round stopped")
	} else {
		unlock()
	}
}
