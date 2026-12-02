// SPDX-License-Identifier: FSL-1.1-ALv2

package hcsrt_test

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

const pollMinSize = int64(38) << 30

func TestWaitForPartitionSizeAcceptsTimelyGrownPartition(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	t.Cleanup(cancel)
	sizes := []string{"", "not a size\r\n", strconv.FormatInt(pollMinSize-1, 10), strconv.FormatInt(pollMinSize+1, 10) + "\r\n"}
	var probes int
	poll, err := waitForPartitionSize(ctx, pollMinSize, time.Millisecond, func(context.Context) (string, error) {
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

	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	t.Cleanup(cancel)
	var probes atomic.Int32
	poll, err := waitForPartitionSize(ctx, pollMinSize, time.Millisecond, func(probeCtx context.Context) (string, error) {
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
}

func TestWaitForPartitionSizeStartsNoProbeAfterDeadline(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	poll, err := waitForPartitionSize(ctx, pollMinSize, time.Millisecond, func(context.Context) (string, error) {
		t.Error("a probe started after the deadline")
		return strconv.FormatInt(pollMinSize+1, 10), nil
	})
	if !errors.Is(err, context.Canceled) || poll.Attempts != 0 {
		t.Fatalf("waitForPartitionSize() = %v (poll %v), want a context error without probes", err, poll)
	}
}

func TestWaitForPartitionSizeBoundsTheSleepAndKeepsTheLastResult(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	t.Cleanup(cancel)
	start := time.Now()
	// The sleep interval is far longer than the deadline.
	poll, err := waitForPartitionSize(ctx, pollMinSize, time.Hour, func(context.Context) (string, error) {
		return "1024\r\n", nil
	})
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("waitForPartitionSize() = %v, want a deadline error", err)
	}
	if elapsed := time.Since(start); elapsed > 30*time.Second {
		t.Fatalf("the poll slept %v past a 50 ms deadline", elapsed)
	}
	if poll.Attempts != 1 || poll.Size != 1024 || !strings.Contains(err.Error(), "last size 1024") {
		t.Fatalf("poll %v, error %v: the last result is not retained", poll, err)
	}
}
