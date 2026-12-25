// SPDX-License-Identifier: FSL-1.1-ALv2

package layers_test

import (
	"context"
	"fmt"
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
