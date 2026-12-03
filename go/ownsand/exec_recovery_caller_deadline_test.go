package ownsand

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"
)

// TestExecRecoveryExpiryBeforeCallerDeadline checks which of two ending
// conditions the operation reports when both fall inside the caller deadline
// skew: the recovery window that ends first keeps its error and its last
// failure, and a caller deadline that ends first keeps its context error.
func TestExecRecoveryExpiryBeforeCallerDeadline(t *testing.T) {
	t.Parallel()
	const window = 300 * time.Millisecond
	for _, tc := range []struct {
		name          string
		callerTimeout time.Duration
		wantRecovery  bool
	}{
		// The recovery window ends about 150ms before the caller deadline,
		// which is within the default 250ms skew tolerance.
		{name: "recovery window first", callerTimeout: window + 150*time.Millisecond, wantRecovery: true},
		{name: "caller deadline first", callerTimeout: window - 150*time.Millisecond},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			cp := newFakeCP(t)
			cp.agent.run = lineRun(5, 20*time.Millisecond)
			cp.relayScript = func(method string, n int) relayAction {
				if method == "Exec" {
					return relayAction{err: connect.NewError(connect.CodeUnavailable, errors.New("relay unavailable"))}
				}
				// The continuation never gets a terminal reply.
				return relayAction{holdOpen: true}
			}
			c := recoveryDeadlineClient(t, cp, window)
			s := cp.handle(t, c)
			ctx, cancel := context.WithTimeout(t.Context(), tc.callerTimeout)
			defer cancel()
			_, err := s.Exec(ctx, ExecParams{Command: []string{"run"}})
			if tc.wantRecovery {
				var dp *DataPathError
				if !errors.As(err, &dp) || !errors.Is(err, errRecoveryDeadline) || !strings.Contains(err.Error(), "last failure") {
					t.Fatalf("want a DataPathError with errRecoveryDeadline and its last failure, got %v", err)
				}
				if errors.Is(err, context.DeadlineExceeded) && ctx.Err() == nil {
					t.Fatalf("error %v reports the caller deadline before it ended", err)
				}
				return
			}
			if !errors.Is(err, context.DeadlineExceeded) || errors.Is(err, errRecoveryDeadline) {
				t.Fatalf("want the caller context error, got %v", err)
			}
		})
	}
}
