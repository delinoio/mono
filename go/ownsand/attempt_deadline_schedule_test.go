// SPDX-License-Identifier: Apache-2.0

package ownsand

import (
	"context"
	"sync/atomic"
	"time"
)

// attemptDeadlineSchedule gives the first WriteFile attempt of a client a
// short real-time deadline and every later attempt a generous one. A fixture
// that holds one acknowledgement past its deadline needs the short deadline
// for that attempt only: the retry that must succeed would otherwise share a
// real 300 ms budget with a slow runner, which can classify a correct reply
// as late and add a retry.
type attemptDeadlineSchedule struct {
	first, rest time.Duration
	attempts    atomic.Int32
}

// install makes the first attempt use first and every later attempt use rest.
// newContext builds the attempt context for a deadline: withAttemptTimer ends
// the attempt by the wall-clock timer, withAttemptCancelOnly never fires a
// timer, so that only the monotonic comparison of the acknowledgement with
// the recorded deadline can reject a late reply.
//
// The attemptContext seam runs on the goroutine of the write, after the
// attempt recorded its deadline and before the next attempt reads it. The
// seam switches writeAttemptDeadline to rest at that point. No other
// goroutine reads the field, so the switch needs no lock; run the fixtures
// with -race to confirm it.
func (s *attemptDeadlineSchedule) install(c *Client, newContext func(parent context.Context, deadline time.Duration) (context.Context, context.CancelFunc)) {
	c.timing.writeAttemptDeadline = s.first
	c.timing.attemptContext = func(parent context.Context) (context.Context, context.CancelFunc) {
		deadline := s.first
		if s.attempts.Add(1) == 1 {
			c.timing.writeAttemptDeadline = s.rest
		} else {
			deadline = s.rest
		}
		return newContext(parent, deadline)
	}
}

func withAttemptTimer(parent context.Context, deadline time.Duration) (context.Context, context.CancelFunc) {
	return context.WithTimeoutCause(parent, deadline, errAttemptDeadline)
}

func withAttemptCancelOnly(parent context.Context, _ time.Duration) (context.Context, context.CancelFunc) {
	return context.WithCancel(parent)
}
