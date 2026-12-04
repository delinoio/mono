// SPDX-License-Identifier: FSL-1.1-ALv2

package main

import (
	"context"
	"errors"
	"fmt"
	"testing"
)

// multiError mimics go.uber.org/multierr, which goose uses to append cleanup
// errors to the migration error.
type multiError []error

func (m multiError) Error() string   { return "multiple errors" }
func (m multiError) Unwrap() []error { return m }

func canceledContext(cause error) context.Context {
	ctx, cancel := context.WithCancelCause(context.Background())
	cancel(cause)
	return ctx
}

func TestMigrationStoppedByShutdown(t *testing.T) {
	t.Parallel()

	signalCause := errors.New("signal: terminated")
	unlockErr := errors.New("unlock failed")
	live, stop := context.WithCancel(context.Background())
	t.Cleanup(stop)
	deadline, stopDeadline := context.WithTimeout(context.Background(), 0)
	t.Cleanup(stopDeadline)

	tests := []struct {
		name string
		ctx  context.Context
		err  error
		want bool
	}{
		{"nil error", canceledContext(nil), nil, false},
		{"context not canceled", live, context.Canceled, false},
		{"deadline context", deadline, context.DeadlineExceeded, false},
		{"plain cancellation", canceledContext(nil), context.Canceled, true},
		{"wrapped cancellation", canceledContext(nil), fmt.Errorf("apply migrations: %w", context.Canceled), true},
		{"cause only", canceledContext(signalCause), fmt.Errorf("apply migrations: %w", signalCause), true},
		{"cancellation and cause", canceledContext(signalCause), errors.Join(context.Canceled, signalCause), true},
		{"join with cleanup error", canceledContext(nil), errors.Join(context.Canceled, unlockErr), false},
		{"multierr with cleanup error", canceledContext(nil), fmt.Errorf("apply migrations: %w", multiError{context.Canceled, unlockErr}), false},
		{"nested cleanup error", canceledContext(signalCause), multiError{signalCause, fmt.Errorf("close: %w", multiError{context.Canceled, unlockErr})}, false},
		{"cleanup deadline", canceledContext(nil), multiError{context.Canceled, context.DeadlineExceeded}, false},
		{"unrelated error", canceledContext(nil), unlockErr, false},
		{"empty multi error", canceledContext(nil), multiError{}, false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := migrationStoppedByShutdown(tc.ctx, tc.err); got != tc.want {
				t.Fatalf("migrationStoppedByShutdown() = %v, want %v for %v", got, tc.want, tc.err)
			}
		})
	}
}

func TestMigrationStoppedByShutdownKeepsCleanupError(t *testing.T) {
	t.Parallel()

	unlockErr := errors.New("unlock failed")
	err := fmt.Errorf("apply migrations: %w", errors.Join(context.Canceled, unlockErr))
	if migrationStoppedByShutdown(canceledContext(nil), err) {
		t.Fatal("cleanup error was treated as a clean shutdown")
	}
	if !errors.Is(err, unlockErr) {
		t.Fatal("cleanup error is not reachable from the returned error")
	}
}
