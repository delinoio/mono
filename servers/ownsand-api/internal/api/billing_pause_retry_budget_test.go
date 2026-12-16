// SPDX-License-Identifier: FSL-1.1-ALv2

package api_test

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"connectrpc.com/connect"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

// The tests in this file cover retryPauseWithinBudget, the retry loop of
// pauseRPCRetryingCommandWait, with a stub in place of the PauseSandbox RPC.
// They need no database, no fake agent and no control plane.

func unconfirmedCommandError() error {
	return connect.NewError(connect.CodeUnavailable, errors.New("the agent did not confirm the sandbox command; retry"))
}

func TestRetryPauseWithinBudgetStopsABlockedRPCAtTheBudget(t *testing.T) {
	t.Parallel()
	const budget = 200 * time.Millisecond
	var calls atomic.Int32
	start := time.Now()
	_, err := retryPauseWithinBudget(t, budget, time.Millisecond, func(ctx context.Context) (*ownsandv1.Sandbox, error) {
		calls.Add(1)
		// A delayed RPC that would outlast the budget by far.
		select {
		case <-time.After(time.Minute):
			return &ownsandv1.Sandbox{}, nil
		case <-ctx.Done():
			return nil, connect.NewError(connect.CodeDeadlineExceeded, ctx.Err())
		}
	})
	elapsed := time.Since(start)
	if err == nil {
		t.Fatal("retryPauseWithinBudget succeeded, want the deadline error of the blocked RPC")
	}
	if elapsed < budget || elapsed > 10*budget {
		t.Fatalf("elapsed = %v, want about the budget %v", elapsed, budget)
	}
	if n := calls.Load(); n != 1 {
		t.Fatalf("attempts = %d, want 1: a deadline error is not retried", n)
	}
}

func TestRetryPauseWithinBudgetStartsNoAttemptAfterExpiry(t *testing.T) {
	t.Parallel()
	const budget = 150 * time.Millisecond
	var calls, late atomic.Int32
	start := time.Now()
	_, err := retryPauseWithinBudget(t, budget, 10*time.Millisecond, func(ctx context.Context) (*ownsandv1.Sandbox, error) {
		calls.Add(1)
		if ctx.Err() != nil {
			late.Add(1)
		}
		return nil, unconfirmedCommandError()
	})
	elapsed := time.Since(start)
	if err == nil || connect.CodeOf(err) != connect.CodeUnavailable {
		t.Fatalf("error = %v, want the unavailable error of the last attempt", err)
	}
	if n := late.Load(); n != 0 {
		t.Fatalf("%d attempts started after the budget expired", n)
	}
	if n := calls.Load(); n < 2 {
		t.Fatalf("attempts = %d, want the retryable answer to be retried", n)
	}
	if elapsed < budget || elapsed > 10*budget {
		t.Fatalf("elapsed = %v, want about the budget %v", elapsed, budget)
	}
}

func TestRetryPauseWithinBudgetCapsTheDelayToTheRemainingBudget(t *testing.T) {
	t.Parallel()
	// A virtual clock: the wait is observed exactly, without a real budget
	// and without an upper bound on a slow machine.
	synctest.Test(t, func(t *testing.T) {
		const budget = 150 * time.Millisecond
		var calls int
		attemptErr := unconfirmedCommandError()
		start := time.Now()
		_, err := retryPauseWithinBudget(t, budget, time.Hour, func(context.Context) (*ownsandv1.Sandbox, error) {
			calls++
			return nil, attemptErr
		})
		if waited := time.Since(start); waited != budget {
			t.Fatalf("waited %v, want the whole remaining budget %v: the one-hour delay is capped to it", waited, budget)
		}
		if err != attemptErr {
			t.Fatalf("error = %v, want the exact error returned by the attempt, %v", err, attemptErr)
		}
		if calls != 1 {
			t.Fatalf("attempts = %d, want 1: the capped delay ends with the budget", calls)
		}
	})
}

func TestRetryPauseWithinBudgetRetriesBothUnavailableAnswers(t *testing.T) {
	t.Parallel()
	var calls atomic.Int32
	sb, err := retryPauseWithinBudget(t, 10*time.Second, time.Millisecond, func(context.Context) (*ownsandv1.Sandbox, error) {
		switch calls.Add(1) {
		case 1:
			return nil, unconfirmedCommandError()
		case 2:
			return nil, connect.NewError(connect.CodeUnavailable, errors.New("a caller pause is still unresolved; retry"))
		default:
			return &ownsandv1.Sandbox{SandboxId: "sb"}, nil
		}
	})
	if err != nil || sb.GetSandboxId() != "sb" {
		t.Fatalf("retryPauseWithinBudget = %v, %v, want the sandbox of the third attempt", sb, err)
	}
	if n := calls.Load(); n != 3 {
		t.Fatalf("attempts = %d, want 3", n)
	}
}

func TestRetryPauseWithinBudgetReturnsOtherErrorsImmediately(t *testing.T) {
	t.Parallel()
	for name, failure := range map[string]error{
		"other code":        connect.NewError(connect.CodeFailedPrecondition, errors.New("the agent did not confirm the sandbox command")),
		"other unavailable": connect.NewError(connect.CodeUnavailable, errors.New("the control plane is shutting down")),
		"plain error":       errors.New("a caller pause is still unresolved"),
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			var calls atomic.Int32
			// A short delay, so a loop that retried this error would run
			// again within the budget and the attempt count would show it.
			_, err := retryPauseWithinBudget(t, 200*time.Millisecond, time.Millisecond, func(context.Context) (*ownsandv1.Sandbox, error) {
				calls.Add(1)
				return nil, failure
			})
			if !errors.Is(err, failure) {
				t.Fatalf("error = %v, want %v", err, failure)
			}
			if n := calls.Load(); n != 1 {
				t.Fatalf("attempts = %d, want 1", n)
			}
		})
	}
}
