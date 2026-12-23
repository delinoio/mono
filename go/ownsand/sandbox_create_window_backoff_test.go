// SPDX-License-Identifier: Apache-2.0

package ownsand

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"testing/synctest"
	"time"

	"connectrpc.com/connect"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

// TestCreateSandboxRetryWindowEndingInBackoffReturnsLastFailure checks that a
// retry window that ends during a back-off wait returns the last failure
// itself to a live caller, not the relay recovery deadline error that wraps
// it, and that a caller cancellation during that wait keeps precedence.
func TestCreateSandboxRetryWindowEndingInBackoffReturnsLastFailure(t *testing.T) {
	t.Parallel()
	step := testTiming().backoffMin
	for _, tc := range []struct {
		name     string
		window   time.Duration
		attempts int
		// cancelAfter cancels the caller after this time when it is not zero.
		cancelAfter time.Duration
	}{
		{name: "first back-off", window: step / 2, attempts: 1},
		// The second delay is twice the first, so it passes the window.
		{name: "later back-off", window: 2 * step, attempts: 2},
		{name: "canceled during back-off", window: 2 * step, attempts: 2, cancelAfter: step + step/2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// The fake clock makes the number of attempts exact.
			synctest.Test(t, func(t *testing.T) {
				c := newCreateContextClient(t)
				c.timing.createRetryWindow = tc.window
				ctx := t.Context()
				if tc.cancelAfter != 0 {
					ctx = newCancelAtContext(ctx, tc.cancelAfter)
				}
				var failures []error
				rpc := &scriptedCreateClient{
					reply: func(_ context.Context, attempt int) (*connect.Response[ownsandv1.CreateSandboxResponse], error) {
						failures = append(failures, connect.NewError(connect.CodeUnavailable, fmt.Errorf("failure %d", attempt)))
						return nil, failures[attempt-1]
					},
				}
				c.sandboxes = rpc
				start := time.Now()
				sb, err := c.CreateSandbox(ctx, validParams())
				elapsed := time.Since(start)
				rpc.checkRequests(t, tc.attempts)
				if sb != nil {
					t.Fatalf("CreateSandbox returned a sandbox: %v", sb)
				}
				if tc.cancelAfter != 0 {
					if err != context.Canceled {
						t.Fatalf("CreateSandbox returned %v, want the caller's context.Canceled", err)
					}
					return
				}
				// Identity also fixes the message and the Connect code.
				if last := failures[len(failures)-1]; err != last {
					t.Fatalf("CreateSandbox returned %v, want the last failure %v unchanged", err, last)
				}
				if errors.Is(err, errRecoveryDeadline) {
					t.Fatalf("CreateSandbox returned a relay recovery error: %v", err)
				}
				if code := connect.CodeOf(err); code != connect.CodeUnavailable {
					t.Fatalf("code %v, want unavailable", code)
				}
				if elapsed != tc.window {
					t.Fatalf("CreateSandbox returned after %v, want the whole retry window %v", elapsed, tc.window)
				}
			})
		})
	}
}
