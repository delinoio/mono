// SPDX-License-Identifier: FSL-1.1-ALv2

package guestclient

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"
	"time"

	"connectrpc.com/connect"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

func TestWaitReadyChecksDeadlineAfterRetryWait(t *testing.T) {
	t.Parallel()
	const interval = 100 * time.Millisecond
	for _, tc := range []struct {
		name      string
		budget    time.Duration
		wantCalls int
	}{
		{name: "deadline after the retry wait", budget: interval + time.Millisecond, wantCalls: 2},
		{name: "deadline at the end of the retry wait", budget: interval, wantCalls: 1},
		{name: "deadline during the retry wait", budget: interval - time.Millisecond, wantCalls: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				// The deadline passes, but the context never signals it.
				ctx := unsignaledDeadline{Context: t.Context(), at: time.Now().Add(tc.budget)}
				client := New(nil)
				defer client.Close()
				const version = "test-version"
				rpcErr := connect.NewError(connect.CodeUnavailable, errors.New("guest is starting"))
				calls := 0
				client.svc = readinessService{check: func(context.Context) (*connect.Response[ownsandv1.CheckReadyResponse], error) {
					calls++
					if calls == 1 {
						return nil, rpcErr
					}
					// Succeed on a later call, so that an unwanted retry
					// fails the call count instead of looping forever.
					return connect.NewResponse(&ownsandv1.CheckReadyResponse{HelperVersion: version}), nil
				}}

				reply, err := client.WaitReady(ctx, interval)
				if calls != tc.wantCalls {
					t.Fatalf("probe calls = %d, want %d", calls, tc.wantCalls)
				}
				if tc.wantCalls > 1 {
					if err != nil || reply.GetHelperVersion() != version {
						t.Fatalf("WaitReady returned version %q and error %v, want version %q",
							reply.GetHelperVersion(), err, version)
					}
					return
				}
				if reply != nil || !errors.Is(err, context.DeadlineExceeded) || !errors.Is(err, rpcErr) {
					t.Fatalf("WaitReady returned reply %v and error %v, want caller deadline and RPC error", reply, err)
				}
			})
		})
	}
}
