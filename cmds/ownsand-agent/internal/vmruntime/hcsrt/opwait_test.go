// SPDX-License-Identifier: FSL-1.1-ALv2

package hcsrt

import (
	"context"
	"errors"
	"testing"
	"time"
)

const (
	testTimeoutHR = 0x80370118
	testFailureHR = 0x80070005
)

// fakeOpClock is a manual clock for the wait loop. Each fake slice advances
// it by the length that the wait asked for, as a real wait that times out.
type fakeOpClock struct {
	start  time.Time
	t      time.Time
	slices []time.Duration
}

// newFakeOpClock starts an hour ahead of the real clock: a context deadline
// that a test derives from it then cannot end by the real clock, which would
// race the fake-clock comparison under test, yet stays a valid future time for
// context.WithDeadline.
func newFakeOpClock() *fakeOpClock {
	now := time.Now().Add(time.Hour)
	return &fakeOpClock{start: now, t: now}
}

func (c *fakeOpClock) now() time.Time { return c.t }

func TestWaitOperationContextReturnsAfterTheCanceledSlice(t *testing.T) {
	t.Parallel()
	clock := newFakeOpClock()
	ctx, cancel := context.WithCancel(t.Context())
	_, err := waitOperationContext(ctx, func(timeout time.Duration) opWaitResult {
		clock.slices = append(clock.slices, timeout)
		clock.t = clock.t.Add(timeout)
		cancel() // canceled during the first slice
		return opWaitResult{hr: testTimeoutHR}
	}, clock.now, time.Second, 2*time.Minute, testTimeoutHR)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("error = %v, want context.Canceled", err)
	}
	if len(clock.slices) != 1 || clock.slices[0] != time.Second {
		t.Fatalf("slices = %v, want one slice of the wait interval", clock.slices)
	}
}

func TestWaitOperationContextStartsNoSliceAfterCancel(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	calls := 0
	_, err := waitOperationContext(ctx, func(time.Duration) opWaitResult {
		calls++
		return opWaitResult{}
	}, newFakeOpClock().now, time.Second, time.Minute, testTimeoutHR)
	if !errors.Is(err, context.Canceled) || calls != 0 {
		t.Fatalf("error = %v after %d waits, want context.Canceled and no wait", err, calls)
	}
}

func TestWaitOperationContextLimitsASliceByTheContextDeadline(t *testing.T) {
	t.Parallel()
	clock := newFakeOpClock()
	ctx, cancel := context.WithDeadline(t.Context(), clock.t.Add(300*time.Millisecond))
	defer cancel()
	var slices []time.Duration
	_, err := waitOperationContext(ctx, func(timeout time.Duration) opWaitResult {
		slices = append(slices, timeout)
		clock.t = clock.t.Add(timeout)
		return opWaitResult{hr: testTimeoutHR}
	}, clock.now, time.Second, 2*time.Minute, testTimeoutHR)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("error = %v, want context.DeadlineExceeded", err)
	}
	if len(slices) != 1 || slices[0] != 300*time.Millisecond {
		t.Fatalf("slices = %v, want one slice of the remaining deadline", slices)
	}
}

func TestWaitOperationContextKeepsTheTotalBudgetAndLastDiagnostic(t *testing.T) {
	t.Parallel()
	clock := newFakeOpClock()
	calls := 0
	res, err := waitOperationContext(t.Context(), func(timeout time.Duration) opWaitResult {
		calls++
		clock.t = clock.t.Add(timeout)
		return opWaitResult{hr: testTimeoutHR, doc: "diagnostic"}
	}, clock.now, time.Second, 2*time.Minute, testTimeoutHR)
	if err != nil {
		t.Fatalf("error = %v, want the timeout as a result", err)
	}
	if calls != 120 || res.hr != testTimeoutHR || res.doc != "diagnostic" {
		t.Fatalf("%d waits, result %+v, want 120 one-second waits and the last timeout result", calls, res)
	}
	if got := clock.t.Sub(clock.start); got != 2*time.Minute {
		t.Fatalf("waited %v in total, want the 2-minute budget", got)
	}
}

func TestWaitOperationContextEndsOnAnyOtherResult(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		res  opWaitResult
	}{
		{"success", opWaitResult{doc: "[]"}},
		{"failure", opWaitResult{hr: testFailureHR, doc: "denied"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			clock := newFakeOpClock()
			calls := 0
			res, err := waitOperationContext(t.Context(), func(timeout time.Duration) opWaitResult {
				calls++
				if calls == 1 {
					clock.t = clock.t.Add(timeout)
					return opWaitResult{hr: testTimeoutHR}
				}
				return tc.res
			}, clock.now, time.Second, time.Minute, testTimeoutHR)
			if err != nil || res != tc.res || calls != 2 {
				t.Fatalf("result %+v, error %v after %d waits, want %+v after one retried timeout", res, err, calls, tc.res)
			}
		})
	}
}
