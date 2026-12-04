// SPDX-License-Identifier: FSL-1.1-ALv2

package testenv

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/delinoio/mono/servers/ownsand-api/internal/lease"
)

// TestWaitForLeaseBoundsAFailedAcquisition proves that a lease that is never
// acquired fails the wait with the lease error instead of blocking.
func TestWaitForLeaseBoundsAFailedAcquisition(t *testing.T) {
	// A lease that never runs is never held, like one whose acquisition
	// keeps failing.
	l := &lease.Lease{InstanceID: "never-acquired"}
	start := time.Now()
	err := waitForLease(l, 50*time.Millisecond)
	if err == nil {
		t.Fatal("waitForLease returned nil for a lease that is not held")
	}
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("error = %v, want it to wrap context.DeadlineExceeded", err)
	}
	if !strings.Contains(err.Error(), "instance lease") {
		t.Fatalf("error = %q, want it to name the instance lease", err)
	}
	if elapsed := time.Since(start); elapsed > 5*time.Second {
		t.Fatalf("waitForLease took %s, want it bounded by its timeout", elapsed)
	}
}

// TestWaitLeaseReturnsOnDeadlineWhileAdmissionIsPaused proves that a bounded
// lease wait reports its deadline while a paused channel admission holds the
// lease ownership lock, and that the wait goroutine ends after Release.
func TestWaitLeaseReturnsOnDeadlineWhileAdmissionIsPaused(t *testing.T) {
	t.Parallel()
	env := New(t)
	env.WaitForLease()
	gate := env.GateChannelAdmission()
	gate.Arm()

	// Admit a channel in the background. The admission pauses at the gate
	// with the lease ownership lock held.
	admitted := make(chan struct{})
	go func() {
		defer close(admitted)
		env.App.Lease.WhileHeld(func(*lease.Period) {
			env.App.Service.BaselineReady()
		})
	}()
	select {
	case <-gate.Entered():
	case <-time.After(LeaseWaitTimeout):
		t.Fatal("the admission did not reach the gate")
	}

	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	start := time.Now()
	join, err := WaitLease(ctx, env.App.Lease)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("WaitLease returned %v while the gate was held, want deadline exceeded", err)
	}
	if elapsed := time.Since(start); elapsed > 5*time.Second {
		t.Fatalf("WaitLease took %s, want it bounded by its context", elapsed)
	}

	// The wait goroutine stays blocked behind the lock until Release.
	joined := make(chan struct{})
	go func() {
		defer close(joined)
		join()
	}()
	select {
	case <-joined:
		t.Fatal("the wait goroutine ended before the gate was released")
	case <-time.After(50 * time.Millisecond):
	}
	gate.Release()
	select {
	case <-joined:
	case <-time.After(LeaseWaitTimeout):
		t.Fatal("the wait goroutine did not end after Release")
	}
	<-admitted
}
