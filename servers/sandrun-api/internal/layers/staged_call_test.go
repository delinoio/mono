// SPDX-License-Identifier: FSL-1.1-ALv2

package layers_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"
)

// A staged call is an RPC that a fixture starts on its own goroutine and holds
// behind a database lock until the fixture releases the lock. The call runs on
// a test-owned context with a deadline, so a call that never returns reports a
// local timeout and does not wait for the package timeout. The worker is joined
// before the server and the database shut down.
const (
	stagedCallTimeout = 2 * lockWaitTimeout
	stagedJoinTimeout = lockWaitTimeout
)

type stagedResult[T any] struct {
	value T
	err   error
}

type stagedCall[T any] struct {
	ctx     context.Context
	cancel  context.CancelFunc
	result  chan stagedResult[T]
	exited  chan struct{}
	release func()
}

// newStagedCall runs call on a goroutine with a context that ends after
// timeout. release (nil for none) frees the lock that blocks the call. The
// caller owns join.
func newStagedCall[T any](parent context.Context, timeout time.Duration, release func(), call func(ctx context.Context) (T, error)) *stagedCall[T] {
	ctx, cancel := context.WithTimeout(parent, timeout)
	s := &stagedCall[T]{ctx: ctx, cancel: cancel, result: make(chan stagedResult[T], 1), exited: make(chan struct{}), release: release}
	go func() {
		defer close(s.exited)
		value, err := call(ctx)
		s.result <- stagedResult[T]{value: value, err: err}
	}()
	return s
}

// startStagedCall starts a staged call and registers its join as a cleanup. Call
// it after the fixture creates the server, the database and the lock holder:
// the cleanup then runs before them, so the worker has returned before the
// server waits for its handlers and before the database closes.
func startStagedCall[T any](t *testing.T, release func(), call func(ctx context.Context) (T, error)) *stagedCall[T] {
	t.Helper()
	s := newStagedCall(t.Context(), stagedCallTimeout, release, call)
	t.Cleanup(func() {
		if err := s.join(stagedJoinTimeout); err != nil {
			t.Error(err)
		}
	})
	return s
}

// await returns the result of the call. The phase names the step that the
// fixture waits for. A call that does not return before its context ends fails
// with that phase.
func (s *stagedCall[T]) await(phase string) (T, error) {
	select {
	case r := <-s.result:
		if r.err != nil && s.ctx.Err() != nil {
			// The call returned because its context ended.
			return r.value, fmt.Errorf("%s: the staged call did not return before its context ended: %w", phase, r.err)
		}
		return r.value, r.err
	case <-s.ctx.Done():
		var zero T
		return zero, fmt.Errorf("%s: the staged call did not return: %w", phase, s.ctx.Err())
	}
}

// join frees the lock, cancels the call and waits up to limit for the worker to
// return.
func (s *stagedCall[T]) join(limit time.Duration) error {
	if s.release != nil {
		s.release()
	}
	s.cancel()
	timer := time.NewTimer(limit)
	defer timer.Stop()
	select {
	case <-s.exited:
		return nil
	case <-timer.C:
		return fmt.Errorf("the staged call worker did not return within %v after its context ended", limit)
	}
}

// TestStagedCallReportsPhaseOfStall injects a call that ignores its context. The
// wait reports the phase when the call context ends, and the join reports the
// worker that does not return, both without the package timeout.
func TestStagedCallReportsPhaseOfStall(t *testing.T) {
	t.Parallel()
	hold := make(chan struct{})
	t.Cleanup(func() { close(hold) })
	released := false
	staged := newStagedCall(t.Context(), 50*time.Millisecond, func() { released = true }, func(context.Context) (int, error) {
		<-hold
		return 0, nil
	})
	_, err := staged.await("update after the lock release")
	if err == nil || !strings.Contains(err.Error(), "update after the lock release") || !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("await of a stalled call: got %v, want the phase and the deadline", err)
	}
	err = staged.join(50 * time.Millisecond)
	if err == nil || !strings.Contains(err.Error(), "did not return") {
		t.Fatalf("join of a stalled worker: got %v, want a report that it did not return", err)
	}
	if !released {
		t.Fatal("join must free the lock before it waits")
	}
}

// TestStagedCallJoinsReturningWorker checks that a call that honors its context
// returns its result, and that join reports no error for it.
func TestStagedCallJoinsReturningWorker(t *testing.T) {
	t.Parallel()
	staged := newStagedCall(t.Context(), time.Minute, nil, func(ctx context.Context) (string, error) {
		return "done", nil
	})
	if got, err := staged.await("result"); err != nil || got != "done" {
		t.Fatalf("await: got %q, %v", got, err)
	}
	if err := staged.join(time.Second); err != nil {
		t.Fatal(err)
	}
	blocked := newStagedCall(t.Context(), time.Minute, nil, func(ctx context.Context) (string, error) {
		<-ctx.Done()
		return "", ctx.Err()
	})
	if err := blocked.join(time.Second); err != nil {
		t.Fatalf("join must cancel a call that honors its context: %v", err)
	}
}

// TestStagedCallReportsPhaseOfContextEnd checks that a call that returns
// because its context ended still reports the phase.
func TestStagedCallReportsPhaseOfContextEnd(t *testing.T) {
	t.Parallel()
	staged := newStagedCall(t.Context(), 20*time.Millisecond, nil, func(ctx context.Context) (int, error) {
		<-ctx.Done()
		return 0, ctx.Err()
	})
	// Wait until the context ended, so that the result and the context are both ready.
	<-staged.ctx.Done()
	<-staged.exited
	_, err := staged.await("update after the lock release")
	if err == nil || !strings.Contains(err.Error(), "update after the lock release") || !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("await of a call that the context ended: got %v, want the phase and the deadline", err)
	}
	if err := staged.join(time.Second); err != nil {
		t.Fatal(err)
	}
}
