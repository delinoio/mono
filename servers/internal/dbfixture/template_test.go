// SPDX-License-Identifier: FSL-1.1-ALv2

package dbfixture

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"
	"time"
)

func TestWaitForTemplateIdle(t *testing.T) {
	t.Parallel()
	queryErr := errors.New("query failed")
	never := time.Duration(1<<63 - 1)
	for _, tc := range []struct {
		name string
		// setup is the time that the whole-setup deadline still allows.
		setup time.Duration
		// leave is when the last session leaves the template.
		leave       time.Duration
		queryErr    error
		wantErr     error
		wantElapsed time.Duration
	}{
		{name: "no session", setup: setupTimeout, wantElapsed: 0},
		{name: "session leaves", setup: setupTimeout, leave: 5 * time.Second, wantElapsed: 5 * time.Second},
		{name: "session stays", setup: setupTimeout, leave: never, wantErr: errTemplateNotIdle, wantElapsed: templateIdleTimeout},
		{name: "earlier setup deadline", setup: 3 * time.Second, leave: never, wantErr: context.DeadlineExceeded, wantElapsed: 3 * time.Second},
		{name: "query error", setup: setupTimeout, queryErr: queryErr, wantErr: queryErr},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				ctx, cancel := context.WithTimeout(context.Background(), tc.setup)
				defer cancel()
				start := time.Now()
				err := waitForTemplateIdle(ctx, func(context.Context) (int, error) {
					if time.Since(start) >= tc.leave {
						return 0, tc.queryErr
					}
					return 1, nil
				})
				if !errors.Is(err, tc.wantErr) {
					t.Fatalf("error = %v, want %v", err, tc.wantErr)
				}
				if elapsed := time.Since(start); elapsed != tc.wantElapsed {
					t.Fatalf("waited %s, want %s", elapsed, tc.wantElapsed)
				}
			})
		})
	}
}
