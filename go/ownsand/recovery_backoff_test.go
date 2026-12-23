// SPDX-License-Identifier: Apache-2.0

package ownsand

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"
	"time"

	"connectrpc.com/connect"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

var errBackoffLastFailure = errors.New("last retryable failure")

// cancelAtContext is a caller context that a test cancels at an exact instant
// of the fake clock. Err reports the cancellation from that instant on, even
// before the goroutine that closes Done has run, so a timer that fires at the
// same instant observes a context that has ended. This is the state that the
// race between the timer and the cancellation produces: both are ready, and a
// select may pick the timer.
type cancelAtContext struct {
	context.Context
	at   time.Time
	done chan struct{}
}

// newCancelAtContext cancels the context after d on the fake clock.
func newCancelAtContext(parent context.Context, d time.Duration) *cancelAtContext {
	c := &cancelAtContext{Context: parent, at: time.Now().Add(d), done: make(chan struct{})}
	time.AfterFunc(d, func() { close(c.done) })
	return c
}

func (c *cancelAtContext) Done() <-chan struct{} { return c.done }

func (c *cancelAtContext) Err() error {
	if time.Now().Before(c.at) {
		return nil
	}
	return context.Canceled
}

// expiredRecovery returns a recovery whose window has ended. It must run in a
// synctest bubble, because it moves the fake clock past the window.
func expiredRecovery() *recovery {
	rec := newRecovery(time.Second)
	rec.fail(errBackoffLastFailure)
	time.Sleep(time.Second)
	return rec
}

// TestRecoveryBackoffCallerPrecedenceAtExpiry checks which error backoff
// reports when the recovery window has ended: the caller's context error when
// the caller context has ended, and the last failure of the window when it is
// still live.
func TestRecoveryBackoffCallerPrecedenceAtExpiry(t *testing.T) {
	t.Parallel()
	canceled := func(t *testing.T) (context.Context, error) {
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		return ctx, context.Canceled
	}
	pastDeadline := func(t *testing.T) (context.Context, error) {
		ctx, cancel := context.WithDeadline(t.Context(), time.Now().Add(-time.Second))
		t.Cleanup(cancel)
		return ctx, context.DeadlineExceeded
	}
	live := func(t *testing.T) (context.Context, error) { return t.Context(), errBackoffLastFailure }
	for _, tc := range []struct {
		name string
		ctx  func(*testing.T) (context.Context, error)
	}{
		{"canceled caller", canceled},
		{"caller past its deadline", pastDeadline},
		{"live caller", live},
	} {
		t.Run(tc.name+" with an expired window", func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				rec := expiredRecovery()
				ctx, want := tc.ctx(t)
				err := rec.backoff(ctx, testTiming(), 0)
				if !errors.Is(err, want) {
					t.Fatalf("backoff returned %v, want %v", err, want)
				}
			})
		})
	}
}

// TestRecoveryBackoffLastDelayTimerAndCancellationReady checks that the
// caller's cancellation wins when it becomes ready at the same instant as the
// timer of the last delay, which ends the window. A select picks one of two
// ready cases at random, so the test repeats the race.
func TestRecoveryBackoffLastDelayTimerAndCancellationReady(t *testing.T) {
	t.Parallel()
	for range 64 {
		synctest.Test(t, func(t *testing.T) {
			tm := testTiming()
			// The window is shorter than the minimum delay, so the wait is
			// the last one: it ends together with the window.
			rec := newRecovery(tm.backoffMin / 2)
			rec.fail(errBackoffLastFailure)
			ctx := newCancelAtContext(t.Context(), rec.remaining())
			if err := rec.backoff(ctx, tm, 0); !errors.Is(err, context.Canceled) {
				t.Fatalf("backoff returned %v, want the caller's context.Canceled", err)
			}
		})
	}
}

// TestRecoveryBackoffLastDelayLiveCaller checks that the last delay of a
// window still ends with the recovery deadline error that wraps the last
// failure when the caller stays live.
func TestRecoveryBackoffLastDelayLiveCaller(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		tm := testTiming()
		rec := newRecovery(tm.backoffMin / 2)
		rec.fail(errBackoffLastFailure)
		start := time.Now()
		if err := rec.backoff(t.Context(), tm, 0); !errors.Is(err, errRecoveryDeadline) || !errors.Is(err, errBackoffLastFailure) {
			t.Fatalf("backoff returned %v, want the recovery deadline wrapping the last failure", err)
		}
		if got := time.Since(start); got != tm.backoffMin/2 {
			t.Fatalf("backoff waited %v, want the rest of the window %v", got, tm.backoffMin/2)
		}
	})
}

// TestSleepReportsCancellationReadyWithTimer checks that sleep returns the
// context error when the timer and the cancellation are ready together.
func TestSleepReportsCancellationReadyWithTimer(t *testing.T) {
	t.Parallel()
	for range 64 {
		synctest.Test(t, func(t *testing.T) {
			ctx := newCancelAtContext(t.Context(), time.Second)
			if err := sleep(ctx, time.Second); !errors.Is(err, context.Canceled) {
				t.Fatalf("sleep returned %v, want context.Canceled", err)
			}
		})
	}
}

// TestCreateSandboxRetryWindowEndsWithCallerCancellation checks the
// CreateSandbox retry loop: a caller cancellation that is ready together with
// the timer of the last delay wins over the last failure, and a live caller
// gets the last failure.
func TestCreateSandboxRetryWindowEndsWithCallerCancellation(t *testing.T) {
	t.Parallel()
	for _, cancelCaller := range []bool{true, false} {
		name := "live caller"
		if cancelCaller {
			name = "canceled caller"
		}
		t.Run(name, func(t *testing.T) {
			for range 32 {
				synctest.Test(t, func(t *testing.T) {
					c := newCreateContextClient(t)
					// The window is shorter than the minimum delay.
					c.timing.createRetryWindow = c.timing.backoffMin / 2
					// The fake clock stands still while the RPC fails, so the
					// window starts at the instant of this call. The caller
					// ends at the instant the window ends.
					var ctx context.Context = t.Context()
					if cancelCaller {
						ctx = newCancelAtContext(t.Context(), c.timing.createRetryWindow)
					}
					rpc := &scriptedCreateClient{
						reply: func(_ context.Context, _ int) (*connect.Response[ownsandv1.CreateSandboxResponse], error) {
							return nil, connect.NewError(connect.CodeUnavailable, errors.New("test control plane unavailable"))
						},
					}
					c.sandboxes = rpc
					start := time.Now()
					sb, err := c.CreateSandbox(ctx, validParams())
					if sb != nil {
						t.Fatalf("CreateSandbox returned a sandbox: %v", sb)
					}
					if cancelCaller {
						if !errors.Is(err, context.Canceled) {
							t.Fatalf("CreateSandbox returned %v, want the caller's context.Canceled", err)
						}
						return
					}
					if connect.CodeOf(err) != connect.CodeUnavailable || errors.Is(err, context.Canceled) {
						t.Fatalf("CreateSandbox returned %v, want the last failure (unavailable)", err)
					}
					// An early return with the first failure has the same
					// code, so check that the loop waited out the window.
					if got := time.Since(start); got != c.timing.createRetryWindow {
						t.Fatalf("CreateSandbox returned after %v, want the whole retry window %v", got, c.timing.createRetryWindow)
					}
				})
			}
		})
	}
}
