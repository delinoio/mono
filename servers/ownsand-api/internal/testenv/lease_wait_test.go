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

// leaseWaitStallLimit is how long these tests let one call run before they
// report it as stalled. It is far above the timeouts that the tests pass, so
// only a regressed helper that ignores its bound reaches it.
const leaseWaitStallLimit = 5 * time.Second

// callBounded runs fn on its own goroutine and fails t, naming the call, when
// fn does not return within leaseWaitStallLimit. The test goroutine never
// blocks on fn, so a helper that ignores its bound fails the test in seconds
// instead of at the package timeout. A stalled fn keeps its goroutine until
// the condition that blocks it ends, which a failing test cannot undo.
func callBounded(t *testing.T, call string, fn func()) {
	t.Helper()
	done := make(chan struct{})
	go func() {
		defer close(done)
		fn()
	}()
	select {
	case <-done:
	case <-time.After(leaseWaitStallLimit):
		t.Fatalf("%s did not return within %s", call, leaseWaitStallLimit)
	}
}

// waitBounded waits for ch to be closed and fails t, naming what it waits
// for, when that does not happen within limit.
func waitBounded(t *testing.T, ch <-chan struct{}, what string, limit time.Duration) {
	t.Helper()
	select {
	case <-ch:
	case <-time.After(limit):
		t.Fatalf("%s did not happen within %s", what, limit)
	}
}

// TestWaitForLeaseBoundsAFailedAcquisition proves that a lease that is never
// acquired fails the wait with the lease error instead of blocking.
func TestWaitForLeaseBoundsAFailedAcquisition(t *testing.T) {
	// A lease that never runs is never held, like one whose acquisition
	// keeps failing.
	l := &lease.Lease{InstanceID: "never-acquired"}
	start := time.Now()
	var err error
	callBounded(t, "waitForLease", func() {
		err = waitForLease(l, 50*time.Millisecond)
	})
	if err == nil {
		t.Fatal("waitForLease returned nil for a lease that is not held")
	}
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("error = %v, want it to wrap context.DeadlineExceeded", err)
	}
	if !strings.Contains(err.Error(), "instance lease") {
		t.Fatalf("error = %q, want it to name the instance lease", err)
	}
	if elapsed := time.Since(start); elapsed > leaseWaitStallLimit {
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
	// Release the gate on every exit after Arm, including a failed
	// assertion, so no goroutine stays blocked behind the lease ownership
	// lock. Release is safe to call more than once.
	defer gate.Release()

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
	case <-time.After(leaseWaitStallLimit):
		t.Fatal("the admission did not reach the gate")
	}

	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	start := time.Now()
	var (
		join func()
		err  error
	)
	callBounded(t, "WaitLease while the gate is held", func() {
		join, err = WaitLease(ctx, env.App.Lease)
	})
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("WaitLease returned %v while the gate was held, want deadline exceeded", err)
	}
	if elapsed := time.Since(start); elapsed > leaseWaitStallLimit {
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
	waitBounded(t, joined, "the end of the wait goroutine after Release", leaseWaitStallLimit)
	waitBounded(t, admitted, "the end of the paused admission after Release", leaseWaitStallLimit)
}
