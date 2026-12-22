// SPDX-License-Identifier: FSL-1.1-ALv2

package imagebuild

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"
	"time"

	"connectrpc.com/connect"
)

// The cases that depend on a deadline run in a synctest bubble. Its fake clock
// advances only while every goroutine of the case is blocked, so a paused test
// runner cannot end a context, and the elapsed time shows exactly whether the
// classifier waited.
func TestEndedBuildContextError(t *testing.T) {
	t.Parallel()
	deadlineErr := connect.NewError(connect.CodeDeadlineExceeded, context.DeadlineExceeded)
	otherErr := connect.NewError(connect.CodeInternal, errors.New("guest rpc failure"))

	t.Run("an ended context wins over any error", func(t *testing.T) {
		t.Parallel()
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		if got := endedBuildContextError(ctx, ctx, otherErr); !errors.Is(got, context.Canceled) {
			t.Fatalf("error = %v, want context.Canceled", got)
		}
	})

	t.Run("a guest deadline error just before the build deadline waits for the build deadline", func(t *testing.T) {
		t.Parallel()
		synctest.Test(t, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
			defer cancel()
			if ctx.Err() != nil {
				t.Fatal("the build context ended before the call returned")
			}
			started := time.Now()
			got := endedBuildContextError(ctx, ctx, deadlineErr)
			if waited := time.Since(started); waited != 100*time.Millisecond {
				t.Fatalf("classification waited %v, want the 100ms until the build deadline", waited)
			}
			if !errors.Is(got, context.DeadlineExceeded) {
				t.Fatalf("error = %v, want context.DeadlineExceeded", got)
			}
			if ctx.Err() == nil {
				t.Fatal("returned before the build context ended")
			}
		})
	})

	t.Run("a guest deadline error far from the build deadline is a command failure", func(t *testing.T) {
		t.Parallel()
		synctest.Test(t, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), time.Hour)
			defer cancel()
			if got := endedBuildContextError(ctx, ctx, deadlineErr); got != nil {
				t.Fatalf("error = %v, want nil", got)
			}
			if ctx.Err() != nil {
				t.Fatal("the build context ended while the classifier returned")
			}
		})
	})

	t.Run("a guest deadline error without a build deadline is a command failure", func(t *testing.T) {
		t.Parallel()
		synctest.Test(t, func(t *testing.T) {
			if got := endedBuildContextError(t.Context(), t.Context(), deadlineErr); got != nil {
				t.Fatalf("error = %v, want nil", got)
			}
		})
	})

	t.Run("another error near the build deadline is a command failure", func(t *testing.T) {
		t.Parallel()
		synctest.Test(t, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
			defer cancel()
			if got := endedBuildContextError(ctx, ctx, otherErr); got != nil {
				t.Fatalf("error = %v, want nil", got)
			}
			if ctx.Err() != nil {
				t.Fatal("the build context ended while the classifier returned")
			}
		})
	})

	t.Run("no error is not an ended build", func(t *testing.T) {
		t.Parallel()
		synctest.Test(t, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
			defer cancel()
			if got := endedBuildContextError(ctx, ctx, nil); got != nil {
				t.Fatalf("error = %v, want nil", got)
			}
			if ctx.Err() != nil {
				t.Fatal("the build context ended while the classifier returned")
			}
		})
	})

	t.Run("a command deadline before the build deadline is a command failure without a wait", func(t *testing.T) {
		t.Parallel()
		synctest.Test(t, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 500*time.Millisecond)
			defer cancel()
			callCtx, callCancel := context.WithTimeout(ctx, 50*time.Millisecond)
			defer callCancel()
			<-callCtx.Done()
			if ctx.Err() != nil {
				t.Fatal("the build context ended before the command context")
			}
			// The command returns when its own deadline passes and the guest
			// reports deadline_exceeded for it, as the provisioning loop calls
			// the classifier after cancelling the command context.
			callCancel()
			started := time.Now()
			if got := endedBuildContextError(ctx, callCtx, deadlineErr); got != nil {
				t.Fatalf("error = %v, want nil", got)
			}
			if waited := time.Since(started); waited != 0 {
				t.Fatalf("classification waited %v for the build context", waited)
			}
			if ctx.Err() != nil {
				t.Fatal("the build context ended while the classifier returned")
			}
		})
	})

	t.Run("a command that inherited the build deadline waits for the build deadline", func(t *testing.T) {
		t.Parallel()
		synctest.Test(t, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
			defer cancel()
			// The longer command timeout leaves the inherited build deadline as
			// the effective command deadline.
			callCtx, callCancel := context.WithTimeout(ctx, 5*time.Minute)
			defer callCancel()
			buildDeadline, _ := ctx.Deadline()
			if callDeadline, _ := callCtx.Deadline(); !callDeadline.Equal(buildDeadline) {
				t.Fatalf("command deadline %v differs from the build deadline %v", callDeadline, buildDeadline)
			}
			if ctx.Err() != nil {
				t.Fatal("the build context ended before the call returned")
			}
			started := time.Now()
			got := endedBuildContextError(ctx, callCtx, deadlineErr)
			if waited := time.Since(started); waited != 100*time.Millisecond {
				t.Fatalf("classification waited %v, want the 100ms until the build deadline", waited)
			}
			if !errors.Is(got, context.DeadlineExceeded) {
				t.Fatalf("error = %v, want context.DeadlineExceeded", got)
			}
			if ctx.Err() == nil {
				t.Fatal("returned before the build context ended")
			}
		})
	})

	t.Run("an ended build wins over an earlier command deadline", func(t *testing.T) {
		t.Parallel()
		synctest.Test(t, func(t *testing.T) {
			ctx, cancel := context.WithCancelCause(t.Context())
			callCtx, callCancel := context.WithTimeout(ctx, 50*time.Millisecond)
			defer callCancel()
			cause := errors.New("build stopped")
			cancel(cause)
			got := endedBuildContextError(ctx, callCtx, deadlineErr)
			if !errors.Is(got, context.Canceled) {
				t.Fatalf("error = %v, want context.Canceled", got)
			}
			if context.Cause(ctx) != cause {
				t.Fatalf("cause = %v, want %v", context.Cause(ctx), cause)
			}
		})
	})

	t.Run("a non-deadline error with an earlier command deadline is a command failure", func(t *testing.T) {
		t.Parallel()
		synctest.Test(t, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 500*time.Millisecond)
			defer cancel()
			callCtx, callCancel := context.WithTimeout(ctx, 50*time.Millisecond)
			defer callCancel()
			if got := endedBuildContextError(ctx, callCtx, otherErr); got != nil {
				t.Fatalf("error = %v, want nil", got)
			}
			if ctx.Err() != nil {
				t.Fatal("the build context ended while the classifier returned")
			}
		})
	})
}
