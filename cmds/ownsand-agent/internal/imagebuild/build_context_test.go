// SPDX-License-Identifier: FSL-1.1-ALv2

package imagebuild

import (
	"context"
	"errors"
	"testing"
	"time"

	"connectrpc.com/connect"
)

func TestEndedBuildContextError(t *testing.T) {
	t.Parallel()
	deadlineErr := connect.NewError(connect.CodeDeadlineExceeded, context.DeadlineExceeded)
	otherErr := connect.NewError(connect.CodeInternal, errors.New("guest rpc failure"))

	t.Run("an ended context wins over any error", func(t *testing.T) {
		t.Parallel()
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		if got := endedBuildContextError(ctx, otherErr); !errors.Is(got, context.Canceled) {
			t.Fatalf("error = %v, want context.Canceled", got)
		}
	})

	t.Run("a guest deadline error just before the build deadline waits for the build deadline", func(t *testing.T) {
		t.Parallel()
		ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
		defer cancel()
		if ctx.Err() != nil {
			t.Fatal("the build context ended before the call returned")
		}
		got := endedBuildContextError(ctx, deadlineErr)
		if !errors.Is(got, context.DeadlineExceeded) {
			t.Fatalf("error = %v, want context.DeadlineExceeded", got)
		}
		if ctx.Err() == nil {
			t.Fatal("returned before the build context ended")
		}
	})

	t.Run("a guest deadline error far from the build deadline is a command failure", func(t *testing.T) {
		t.Parallel()
		ctx, cancel := context.WithTimeout(t.Context(), time.Hour)
		defer cancel()
		if got := endedBuildContextError(ctx, deadlineErr); got != nil {
			t.Fatalf("error = %v, want nil", got)
		}
	})

	t.Run("a guest deadline error without a build deadline is a command failure", func(t *testing.T) {
		t.Parallel()
		if got := endedBuildContextError(t.Context(), deadlineErr); got != nil {
			t.Fatalf("error = %v, want nil", got)
		}
	})

	t.Run("another error near the build deadline is a command failure", func(t *testing.T) {
		t.Parallel()
		ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
		defer cancel()
		if got := endedBuildContextError(ctx, otherErr); got != nil {
			t.Fatalf("error = %v, want nil", got)
		}
	})

	t.Run("no error is not an ended build", func(t *testing.T) {
		t.Parallel()
		ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
		defer cancel()
		if got := endedBuildContextError(ctx, nil); got != nil {
			t.Fatalf("error = %v, want nil", got)
		}
	})
}
