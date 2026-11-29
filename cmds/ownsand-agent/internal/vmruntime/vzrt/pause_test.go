// SPDX-License-Identifier: FSL-1.1-ALv2

package vzrt

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"
	"time"
)

func TestPauseAfterFlush(t *testing.T) {
	t.Parallel()

	t.Run("canceled during flush", func(t *testing.T) {
		t.Parallel()
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		err := pauseAfterFlush(ctx, cancel, func() error {
			t.Error("pause called after the guest flush was canceled")
			return nil
		})
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("pause returned %v, want context.Canceled", err)
		}
	})

	t.Run("deadline expires during flush", func(t *testing.T) {
		t.Parallel()
		synctest.Test(t, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), time.Second)
			defer cancel()
			flush := func() { <-ctx.Done() }
			err := pauseAfterFlush(ctx, flush, func() error {
				t.Error("pause called after the deadline expired")
				return nil
			})
			if !errors.Is(err, context.DeadlineExceeded) {
				t.Fatalf("pause returned %v, want context.DeadlineExceeded", err)
			}
		})
	})

	t.Run("canceled while preparing the native call", func(t *testing.T) {
		t.Parallel()
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		err := pauseAfterFlush(ctx, func() {}, func() error {
			cancel()
			return submitPause(ctx, func() error {
				t.Error("native pause called after cancellation")
				return nil
			})
		})
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("pause returned %v, want context.Canceled", err)
		}
	})

	t.Run("live pause completes after admission", func(t *testing.T) {
		t.Parallel()
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		flushed := false
		pauseCalls := 0
		err := pauseAfterFlush(ctx, func() { flushed = true }, func() error {
			return submitPause(ctx, func() error {
				if !flushed {
					t.Error("pause called before the guest flush")
				}
				pauseCalls++
				cancel()
				return nil
			})
		})
		if err != nil || pauseCalls != 1 {
			t.Fatalf("pause returned %v after %d calls, want nil after one call", err, pauseCalls)
		}
	})
}
