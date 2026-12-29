// SPDX-License-Identifier: Apache-2.0

package ownsand

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect"
)

// firstFailureDeadlineCtx is a caller context whose deadline starts at the
// first relay failure of the operation, which is also the instant that starts
// the recovery window. A deadline that a test starts before the call begins
// ticks while the call starts up, so a slow start would move the recovery
// window past it. Deadline reports no deadline until arm runs, and the
// deadline ends the context with context.DeadlineExceeded.
type firstFailureDeadlineCtx struct {
	*manualDeadlineCtx
	mu       sync.Mutex
	deadline time.Time
	timer    *time.Timer
}

func newFirstFailureDeadlineCtx(t *testing.T) *firstFailureDeadlineCtx {
	t.Helper()
	c := &firstFailureDeadlineCtx{manualDeadlineCtx: newManualDeadlineCtx(t.Context())}
	t.Cleanup(func() {
		c.mu.Lock()
		defer c.mu.Unlock()
		if c.timer != nil {
			c.timer.Stop()
		}
	})
	return c
}

// arm starts the deadline d from now. Only the first call has an effect.
func (c *firstFailureDeadlineCtx) arm(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.deadline.IsZero() {
		return
	}
	c.deadline = time.Now().Add(d)
	c.timer = time.AfterFunc(d, c.expire)
}

func (c *firstFailureDeadlineCtx) Deadline() (time.Time, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.deadline, !c.deadline.IsZero()
}

// TestExecRecoveryExpiryBeforeCallerDeadline checks which of two ending
// conditions the operation reports when both fall inside the caller deadline
// skew: the recovery window that ends first keeps its error and its last
// failure, and a caller deadline that ends first keeps its context error.
//
// Both clocks start at the first relay failure: the fake control plane starts
// the caller deadline when it answers the first Exec attempt, and the client
// starts the recovery window when that answer reaches it. The order of the two
// deadlines then depends on their lengths and on the loopback delay of one
// answer, and not on how long the call took to start. The gap between the
// deadlines is wider than that delay by an order of magnitude.
func TestExecRecoveryExpiryBeforeCallerDeadline(t *testing.T) {
	t.Parallel()
	const (
		window = 600 * time.Millisecond
		gap    = 300 * time.Millisecond
		// skew is wider than the gap and narrower than the longer caller
		// timeout (window + gap). The first failure of the "recovery window
		// first" case is then outside the skew, so the caller deadline
		// does not take over at once, and the end of its recovery window is
		// inside the skew. The "caller deadline first" case is inside the
		// skew from its first failure.
		skew = 450 * time.Millisecond
	)
	for _, tc := range []struct {
		name          string
		callerTimeout time.Duration
		wantRecovery  bool
	}{
		// The recovery window ends gap before the caller deadline, which
		// is within the skew tolerance.
		{name: "recovery window first", callerTimeout: window + gap, wantRecovery: true},
		{name: "caller deadline first", callerTimeout: window - gap},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			cp := newFakeCP(t)
			cp.agent.run = lineRun(5, 20*time.Millisecond)
			ctx := newFirstFailureDeadlineCtx(t)
			cp.relayScript = func(method string, n int) relayAction {
				if method == "Exec" {
					if n == 1 {
						// Model a slow initial attempt before the first relay
						// failure. A caller deadline that starts with Exec would
						// lose this time before the recovery window even begins.
						time.Sleep(skew + gap)
						ctx.arm(tc.callerTimeout)
					}
					return relayAction{err: connect.NewError(connect.CodeUnavailable, errors.New("relay unavailable"))}
				}
				// The continuation never gets a terminal reply.
				return relayAction{holdOpen: true}
			}
			c := recoveryDeadlineClient(t, cp, window)
			c.timing.callerDeadlineSkew = skew
			s := cp.handle(t, c)
			_, err := s.Exec(ctx, ExecParams{Command: []string{"run"}})
			if cp.relayCount("Exec") == 0 {
				t.Fatalf("no Exec attempt failed, so no recovery window started: %v", err)
			}
			if tc.wantRecovery {
				// The caller deadline had not ended when the operation
				// returned, so the recovery window ended first.
				if ctx.Err() != nil {
					t.Fatalf("the caller deadline ended before the recovery window: %v, error %v", ctx.Err(), err)
				}
				var dp *DataPathError
				if !errors.As(err, &dp) || !errors.Is(err, errRecoveryDeadline) || !strings.Contains(err.Error(), "relay unavailable") {
					t.Fatalf("want a DataPathError with errRecoveryDeadline and its last failure, got %v", err)
				}
				if errors.Is(err, context.DeadlineExceeded) {
					t.Fatalf("error %v reports the caller deadline before it ended", err)
				}
				return
			}
			// The caller deadline ended the operation while the first
			// failure was the last failure of an active recovery window.
			if ctx.Err() == nil {
				t.Fatalf("the operation ended before the caller deadline: %v", err)
			}
			if !errors.Is(err, context.DeadlineExceeded) || errors.Is(err, errRecoveryDeadline) {
				t.Fatalf("want the caller context error, got %v", err)
			}
		})
	}
}
