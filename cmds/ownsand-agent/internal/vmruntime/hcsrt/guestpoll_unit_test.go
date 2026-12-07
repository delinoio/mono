// SPDX-License-Identifier: FSL-1.1-ALv2

package hcsrt_test

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

const pollMinSize = int64(38) << 30

func TestWaitForPartitionSizeAcceptsTimelyGrownPartition(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	t.Cleanup(cancel)
	sizes := []string{"", "not a size\r\n", strconv.FormatInt(pollMinSize-1, 10), strconv.FormatInt(pollMinSize+1, 10) + "\r\n"}
	var probes int
	poll, err := waitForPartitionSize(ctx, pollMinSize, time.Millisecond, time.Now, func(context.Context) (string, error) {
		out := sizes[probes]
		probes++
		if out == "" {
			return "", errors.New("guest not ready")
		}
		return out, nil
	})
	if err != nil {
		t.Fatalf("waitForPartitionSize() = %v", err)
	}
	if poll.Attempts != len(sizes) || poll.Size != pollMinSize+1 {
		t.Fatalf("poll = %v, want %d probes and size %d", poll, len(sizes), pollMinSize+1)
	}
}

func TestWaitForPartitionSizeRejectsAnswerAfterDeadline(t *testing.T) {
	t.Parallel()

	// The bubble clock makes the 50 ms deadline fire only after the probe has
	// started and blocked, so a scheduling delay before the poll starts cannot
	// move the deadline ahead of the first probe.
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
		defer cancel()
		var probes atomic.Int32
		poll, err := waitForPartitionSize(ctx, pollMinSize, time.Millisecond, time.Now, func(probeCtx context.Context) (string, error) {
			probes.Add(1)
			// The answer is large enough but arrives only after the deadline, and
			// ignores the cancellation that a real command would honor.
			<-probeCtx.Done()
			return strconv.FormatInt(pollMinSize+1, 10), nil
		})
		if !errors.Is(err, context.DeadlineExceeded) || !strings.Contains(err.Error(), "after the deadline") {
			t.Fatalf("waitForPartitionSize() = %v, want a deadline error", err)
		}
		if probes.Load() != 1 || poll.Attempts != 1 {
			t.Fatalf("started %d probes (poll %v), want exactly one", probes.Load(), poll)
		}
		if poll.Output != strconv.FormatInt(pollMinSize+1, 10) {
			t.Fatalf("poll %v did not retain the late answer", poll)
		}
	})
}

func TestWaitForPartitionSizeStartsNoProbeAfterDeadline(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	poll, err := waitForPartitionSize(ctx, pollMinSize, time.Millisecond, time.Now, func(context.Context) (string, error) {
		t.Error("a probe started after the deadline")
		return strconv.FormatInt(pollMinSize+1, 10), nil
	})
	if !errors.Is(err, context.Canceled) || poll.Attempts != 0 {
		t.Fatalf("waitForPartitionSize() = %v (poll %v), want a context error without probes", err, poll)
	}
}

func TestWaitForPartitionSizeBoundsTheSleepAndKeepsTheLastResult(t *testing.T) {
	t.Parallel()

	// The bubble clock starts the 50 ms deadline together with the poll, so the
	// first probe always runs before the deadline, and the hour-long sleep
	// costs no real time.
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
		defer cancel()
		start := time.Now()
		// The sleep interval is far longer than the deadline.
		poll, err := waitForPartitionSize(ctx, pollMinSize, time.Hour, time.Now, func(context.Context) (string, error) {
			return "1024\r\n", nil
		})
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("waitForPartitionSize() = %v, want a deadline error", err)
		}
		if elapsed := time.Since(start); elapsed != 50*time.Millisecond {
			t.Fatalf("the poll returned after %v, want the 50 ms deadline", elapsed)
		}
		if poll.Attempts != 1 || poll.Size != 1024 || !strings.Contains(err.Error(), "last size 1024") {
			t.Fatalf("poll %v, error %v: the last result is not retained", poll, err)
		}
	})
}

// pollClock is a synthetic clock for the deadline tests. Its time moves only
// when a test advances it, so a deadline passes while the context that holds it
// has not yet published its error.
type pollClock struct {
	mu  sync.Mutex
	now time.Time
}

func (c *pollClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *pollClock) Advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
}

// newPollDeadline returns a context whose real deadline is an hour away, so its
// Err stays nil for the whole test, and a clock that starts one second before
// that deadline.
func newPollDeadline(t *testing.T) (context.Context, *pollClock) {
	t.Helper()
	deadline := time.Now().Add(time.Hour)
	ctx, cancel := context.WithDeadline(t.Context(), deadline)
	t.Cleanup(cancel)
	return ctx, &pollClock{now: deadline.Add(-time.Second)}
}

func TestWaitForPartitionSizeStartsNoProbeAtAnExpiredDeadlineBeforeTheContextPublishesIt(t *testing.T) {
	t.Parallel()

	ctx, clock := newPollDeadline(t)
	clock.Advance(time.Second)
	poll, err := waitForPartitionSize(ctx, pollMinSize, time.Millisecond, clock.Now, func(context.Context) (string, error) {
		t.Error("a probe started at the deadline")
		return strconv.FormatInt(pollMinSize+1, 10), nil
	})
	if ctx.Err() != nil {
		t.Fatalf("test setup: ctx.Err() = %v, want nil", ctx.Err())
	}
	if !errors.Is(err, context.DeadlineExceeded) || poll.Attempts != 0 {
		t.Fatalf("waitForPartitionSize() = %v (poll %v), want a deadline error without probes", err, poll)
	}
}

func TestWaitForPartitionSizeRejectsALateOversizedAnswerBeforeTheContextPublishesTheDeadline(t *testing.T) {
	t.Parallel()

	ctx, clock := newPollDeadline(t)
	late := strconv.FormatInt(pollMinSize+1, 10) + "\r\n"
	poll, err := waitForPartitionSize(ctx, pollMinSize, time.Millisecond, clock.Now, func(context.Context) (string, error) {
		// The command takes two seconds, so it ends one second after the
		// deadline, while the context still reports no error.
		clock.Advance(2 * time.Second)
		return late, nil
	})
	if ctx.Err() != nil {
		t.Fatalf("test setup: ctx.Err() = %v, want nil", ctx.Err())
	}
	if !errors.Is(err, context.DeadlineExceeded) || !strings.Contains(err.Error(), "after the deadline") {
		t.Fatalf("waitForPartitionSize() = %v, want a deadline error", err)
	}
	if poll.Attempts != 1 || poll.Output != late || !strings.Contains(err.Error(), strconv.Quote(late)) {
		t.Fatalf("poll %v, error %v: the late answer is not kept in the diagnostics", poll, err)
	}
}

func TestWaitForPartitionSizeStopsAnExpiredRetryAfterATimelyUndersizedAnswer(t *testing.T) {
	t.Parallel()

	ctx, clock := newPollDeadline(t)
	// The clock is timely for the check before the first probe and the check
	// after its answer, and past the deadline from the next check on, which is
	// the one before the retry.
	var checks int
	now := func() time.Time {
		checks++
		if checks > 2 {
			clock.Advance(2 * time.Second)
		}
		return clock.Now()
	}
	var probes int
	poll, err := waitForPartitionSize(ctx, pollMinSize, time.Millisecond, now, func(context.Context) (string, error) {
		probes++
		return strconv.FormatInt(pollMinSize-1, 10), nil
	})
	if ctx.Err() != nil {
		t.Fatalf("test setup: ctx.Err() = %v, want nil", ctx.Err())
	}
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("waitForPartitionSize() = %v, want a deadline error", err)
	}
	if probes != 1 || poll.Attempts != 1 || poll.Size != pollMinSize-1 {
		t.Fatalf("started %d probes (poll %v), want one probe that kept the undersized answer", probes, poll)
	}
}

func TestWaitForPartitionSizeAcceptsATimelyOversizedAnswerWithAFutureDeadline(t *testing.T) {
	t.Parallel()

	ctx, clock := newPollDeadline(t)
	poll, err := waitForPartitionSize(ctx, pollMinSize, time.Millisecond, clock.Now, func(context.Context) (string, error) {
		// The command ends half a second before the deadline.
		clock.Advance(500 * time.Millisecond)
		return strconv.FormatInt(pollMinSize+1, 10), nil
	})
	if err != nil {
		t.Fatalf("waitForPartitionSize() = %v", err)
	}
	if poll.Attempts != 1 || poll.Size != pollMinSize+1 {
		t.Fatalf("poll = %v, want one probe and size %d", poll, pollMinSize+1)
	}
}
