// SPDX-License-Identifier: Apache-2.0

package ownsand

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"
	"time"
)

// A relay attempt arms its timer from the absolute cutoff. Time that passes
// between sampling the cutoff and arming the timer shortens the wait.
func TestStallContextTimeBeforeArmingShortensWait(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		const window = time.Second
		rec := newRecovery(window)
		rec.fail(errors.New(firstRelayFailure))
		cutoff, expired := rec.streamCutoff()
		if expired || cutoff.IsZero() {
			t.Fatalf("streamCutoff = %v, %v, want a live cutoff", cutoff, expired)
		}
		start := time.Now()
		// Stands for a grant renewal that returns after the sample.
		time.Sleep(600 * time.Millisecond)

		c := &Client{timing: defaultTiming()}
		actx, _, stop := c.stallContext(t.Context(), rec, cutoff)
		defer stop()

		time.Sleep(400*time.Millisecond - time.Nanosecond)
		synctest.Wait()
		if cause := context.Cause(actx); cause != nil {
			t.Fatalf("attempt canceled before the cutoff: %v", cause)
		}
		time.Sleep(time.Nanosecond)
		synctest.Wait()
		if cause := context.Cause(actx); !errors.Is(cause, errRecoveryDeadline) {
			t.Fatalf("cause at the cutoff = %v, want %v", cause, errRecoveryDeadline)
		}
		if got := time.Since(start); got != window {
			t.Fatalf("attempt ended after %v, want %v from the sample", got, window)
		}
	})
}

// A cutoff that passed before the attempt starts cancels the stream at once
// instead of waiting for a fresh budget.
func TestStallContextExpiredCutoffCancelsImmediately(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		rec := newRecovery(time.Second)
		rec.fail(errors.New(firstRelayFailure))
		cutoff, _ := rec.streamCutoff()
		time.Sleep(2 * time.Second)

		c := &Client{timing: defaultTiming()}
		actx, _, stop := c.stallContext(t.Context(), rec, cutoff)
		defer stop()
		synctest.Wait()
		if cause := context.Cause(actx); !errors.Is(cause, errRecoveryDeadline) {
			t.Fatalf("cause = %v, want %v", cause, errRecoveryDeadline)
		}
	})
}

// After the window ends, no attempt may start; before it, the cutoff is the
// absolute end of the window.
func TestRecoveryStreamCutoff(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		rec := newRecovery(time.Second)
		if c, exp := rec.streamCutoff(); !c.IsZero() || exp {
			t.Fatalf("outside recovery: %v, %v", c, exp)
		}
		rec.fail(errors.New(firstRelayFailure))
		begin := time.Now()
		time.Sleep(300 * time.Millisecond)
		c, exp := rec.streamCutoff()
		if exp || !c.Equal(begin.Add(time.Second)) {
			t.Fatalf("cutoff = %v, %v, want %v", c, exp, begin.Add(time.Second))
		}
		time.Sleep(700 * time.Millisecond)
		if _, exp := rec.streamCutoff(); !exp {
			t.Fatal("window ended but streamCutoff did not report expiry")
		}
	})
}
