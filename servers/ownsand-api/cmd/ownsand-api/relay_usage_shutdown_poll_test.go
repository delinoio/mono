// SPDX-License-Identifier: FSL-1.1-ALv2

package main

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"
	"time"
)

// advertisedDeadlineContext reports an earlier deadline without a timer that
// cancels it. It models a parent whose deadline has elapsed while its Err() is
// still nil, as happens when the context timer has not run yet. A context
// derived with context.WithTimeout inherits this deadline through
// context.WithCancel, because the standard library keeps the earlier one.
type advertisedDeadlineContext struct {
	context.Context
	deadline time.Time
}

func (c advertisedDeadlineContext) Deadline() (time.Time, bool) {
	return c.deadline, true
}

// longReadinessTimeout is longer than every advertised deadline in these tests,
// so the deadline of the fixture parent is the effective one.
const longReadinessTimeout = time.Hour

func TestPollUntilDeadlineRejectsSuccessAtTheAdvertisedCutoff(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name  string
		extra time.Duration
	}{
		{name: "exactly at the cutoff"},
		{name: "past the cutoff", extra: time.Millisecond},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				deadline := time.Now().Add(100 * time.Millisecond)
				parent := advertisedDeadlineContext{t.Context(), deadline}
				calls := 0
				err := pollUntilDeadline(parent, longReadinessTimeout, time.Second, func(ctx context.Context) bool {
					calls++
					if got, ok := ctx.Deadline(); !ok || !got.Equal(deadline) {
						t.Errorf("callback deadline = %v (%t), want the inherited %v", got, ok, deadline)
					}
					time.Sleep(time.Until(deadline) + tc.extra)
					// The timer-less deadline has elapsed, yet neither error is set.
					if ctx.Err() != nil || parent.Err() != nil {
						t.Errorf("context errors at the cutoff = %v, %v, want nil, nil", ctx.Err(), parent.Err())
					}
					return true
				})
				if !errors.Is(err, errReadinessTimeout) || calls != 1 {
					t.Fatalf("poll = %v after %d calls, want errReadinessTimeout after 1", err, calls)
				}
			})
		})
	}
}

func TestPollUntilDeadlineStartsNoRetryAtTheCutoff(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		deadline := time.Now().Add(100 * time.Millisecond)
		parent := advertisedDeadlineContext{t.Context(), deadline}
		calls := 0
		// The first retry timer fires exactly at the cutoff while the context is
		// still live, so only the check before dispatch can stop a second call.
		err := pollUntilDeadline(parent, longReadinessTimeout, time.Until(deadline), func(context.Context) bool {
			calls++
			return calls > 1
		})
		if !errors.Is(err, errReadinessTimeout) || calls != 1 {
			t.Fatalf("poll = %v after %d calls, want errReadinessTimeout after 1", err, calls)
		}
	})
}

func TestPollUntilDeadlineStartsNoCallWhenAlreadyExpired(t *testing.T) {
	t.Parallel()
	t.Run("elapsed advertised deadline", func(t *testing.T) {
		t.Parallel()
		synctest.Test(t, func(t *testing.T) {
			// A deadline equal to the current time has already elapsed: the
			// cutoff is exclusive.
			parent := advertisedDeadlineContext{t.Context(), time.Now()}
			calls := 0
			err := pollUntilDeadline(parent, longReadinessTimeout, time.Millisecond, func(context.Context) bool {
				calls++
				return true
			})
			if !errors.Is(err, errReadinessTimeout) || calls != 0 {
				t.Fatalf("poll = %v after %d calls, want errReadinessTimeout after 0", err, calls)
			}
		})
	})
	t.Run("canceled parent", func(t *testing.T) {
		t.Parallel()
		synctest.Test(t, func(t *testing.T) {
			parent, cancel := context.WithCancel(t.Context())
			cancel()
			calls := 0
			err := pollUntilDeadline(parent, longReadinessTimeout, time.Millisecond, func(context.Context) bool {
				calls++
				return true
			})
			if !errors.Is(err, context.Canceled) || calls != 0 {
				t.Fatalf("poll = %v after %d calls, want context.Canceled after 0", err, calls)
			}
		})
	})
}

func TestPollUntilDeadlinePrefersAnObservedParentError(t *testing.T) {
	t.Parallel()
	t.Run("explicit cancellation at the cutoff", func(t *testing.T) {
		t.Parallel()
		synctest.Test(t, func(t *testing.T) {
			base, cancel := context.WithCancel(t.Context())
			defer cancel()
			deadline := time.Now().Add(100 * time.Millisecond)
			parent := advertisedDeadlineContext{base, deadline}
			calls := 0
			err := pollUntilDeadline(parent, longReadinessTimeout, time.Second, func(context.Context) bool {
				calls++
				time.Sleep(time.Until(deadline))
				cancel()
				return true
			})
			if !errors.Is(err, context.Canceled) || errors.Is(err, errReadinessTimeout) || calls != 1 {
				t.Fatalf("poll = %v after %d calls, want context.Canceled after 1", err, calls)
			}
		})
	})
	t.Run("earlier parent timeout", func(t *testing.T) {
		t.Parallel()
		synctest.Test(t, func(t *testing.T) {
			parent, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
			defer cancel()
			calls := 0
			err := pollUntilDeadline(parent, longReadinessTimeout, time.Second, func(context.Context) bool {
				calls++
				time.Sleep(100 * time.Millisecond)
				// Let the parent timer run so its error is observable.
				synctest.Wait()
				if parent.Err() == nil {
					t.Error("parent error is not observable after its timeout")
				}
				return true
			})
			if !errors.Is(err, context.DeadlineExceeded) || errors.Is(err, errReadinessTimeout) || calls != 1 {
				t.Fatalf("poll = %v after %d calls, want context.DeadlineExceeded after 1", err, calls)
			}
		})
	})
}

func TestPollUntilDeadlineRetriesBeforeTheCutoff(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		deadline := time.Now().Add(100 * time.Millisecond)
		parent := advertisedDeadlineContext{t.Context(), deadline}
		var deadlines []time.Time
		err := pollUntilDeadline(parent, longReadinessTimeout, 10*time.Millisecond, func(ctx context.Context) bool {
			got, _ := ctx.Deadline()
			deadlines = append(deadlines, got)
			return len(deadlines) == 2
		})
		if err != nil || len(deadlines) != 2 {
			t.Fatalf("poll = %v after %d calls, want nil after 2", err, len(deadlines))
		}
		for i, got := range deadlines {
			if !got.Equal(deadline) {
				t.Errorf("call %d deadline = %v, want the same effective %v", i+1, got, deadline)
			}
		}
	})
}

func TestPollUntilDeadlineCancelsAStalledCallAtItsOwnTimeout(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		start := time.Now()
		calls := 0
		err := pollUntilDeadline(t.Context(), 50*time.Millisecond, time.Millisecond, func(ctx context.Context) bool {
			calls++
			<-ctx.Done() // A stalled call returns only when its context expires.
			return true
		})
		if !errors.Is(err, errReadinessTimeout) || calls != 1 {
			t.Fatalf("poll = %v after %d calls, want errReadinessTimeout after 1", err, calls)
		}
		if elapsed := time.Since(start); elapsed != 50*time.Millisecond {
			t.Fatalf("stalled call ended after %v, want its 50ms timeout", elapsed)
		}
	})
}
