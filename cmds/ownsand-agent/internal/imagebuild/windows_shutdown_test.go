// SPDX-License-Identifier: FSL-1.1-ALv2

package imagebuild

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"testing"
	"time"
)

func TestWaitForWindowsShutdown(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name    string
		code    int64
		execErr error
		waitErr error
	}{
		{name: "nonzero result", code: 5},
		{name: "zero result and VM exit"},
		{name: "zero result without VM exit", waitErr: context.DeadlineExceeded},
		{name: "disconnect and VM exit", execErr: io.EOF},
		{name: "disconnect without VM exit", execErr: io.EOF, waitErr: context.DeadlineExceeded},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			waited := false
			waitExit := func(gotCtx context.Context, timeout time.Duration) error {
				waited = true
				if gotCtx != ctx || timeout != 10*time.Minute {
					t.Fatalf("waitExit called with context %v and timeout %v", gotCtx, timeout)
				}
				return tc.waitErr
			}
			err := waitForWindowsShutdown(ctx, slog.New(slog.DiscardHandler), tc.code, tc.execErr, waitExit)
			if tc.code != 0 {
				if waited || err == nil || err.Error() != "imagebuild: guest command shutdown.exe exited with 5" {
					t.Fatalf("nonzero shutdown result = %v, waited = %t", err, waited)
				}
				return
			}
			if !waited || !errors.Is(err, tc.waitErr) {
				t.Fatalf("shutdown result = %v, waited = %t, want %v after waiting", err, waited, tc.waitErr)
			}
		})
	}
}
