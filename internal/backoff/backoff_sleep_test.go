// SPDX-License-Identifier: Apache-2.0

package backoff

import (
	"context"
	"errors"
	"testing"
	"time"
)

// sleepIterations repeats each already-ended case enough times that a
// random select between a ready context and a ready timer would be caught
// with overwhelming probability.
const sleepIterations = 1000

func TestSleepReturnsErrorForCanceledContext(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	for _, d := range []time.Duration{-time.Second, 0, time.Nanosecond, 10 * time.Millisecond} {
		for range sleepIterations {
			if err := Sleep(ctx, d); !errors.Is(err, context.Canceled) {
				t.Fatalf("Sleep(canceled, %v) = %v, want %v", d, err, context.Canceled)
			}
		}
	}
}

func TestSleepReturnsErrorForExpiredDeadline(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
	defer cancel()
	for _, d := range []time.Duration{0, time.Nanosecond, 10 * time.Millisecond} {
		for range sleepIterations {
			if err := Sleep(ctx, d); !errors.Is(err, context.DeadlineExceeded) {
				t.Fatalf("Sleep(expired, %v) = %v, want %v", d, err, context.DeadlineExceeded)
			}
		}
	}
}

func TestSleepWithLiveContext(t *testing.T) {
	t.Parallel()

	for _, d := range []time.Duration{0, -time.Second, time.Millisecond} {
		if err := Sleep(context.Background(), d); err != nil {
			t.Fatalf("Sleep(live, %v) = %v, want nil", d, err)
		}
	}
}

func TestSleepStopsWhenContextEndsDuringWait(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(10*time.Millisecond, cancel)
	if err := Sleep(ctx, time.Minute); !errors.Is(err, context.Canceled) {
		t.Fatalf("Sleep canceled during wait = %v, want %v", err, context.Canceled)
	}
}
