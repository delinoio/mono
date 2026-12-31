// SPDX-License-Identifier: FSL-1.1-ALv2

package vzrt

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"connectrpc.com/connect"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/guestclient"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/protos/delino/ownsand/v1/ownsandv1connect"
)

// restoreClockBudget is the guest clock RPC budget that the memory-restore
// contract promises. It is deliberately independent of the production
// constant so a change to that constant fails TestRestoreClock.
const restoreClockBudget = 10 * time.Second

func TestRestoreClock(t *testing.T) {
	t.Parallel()
	clockFailure := errors.New("clock RPC failed")
	for _, tc := range []struct {
		name     string
		cancel   bool
		rpcError error
		wait     bool
		// lateSuccess makes the callback wait for its context to end and
		// then report success.
		lateSuccess bool
		parentLimit time.Duration
		want        error
		wantWarning bool
		// wantClockLimit, when positive, is the exact time the clock RPC
		// context must be allowed to run from the start of the call, and
		// the exact fake time that must elapse before the call returns.
		wantClockLimit time.Duration
	}{
		{name: "parent canceled", cancel: true, rpcError: context.Canceled, want: context.Canceled},
		{name: "parent canceled as clock succeeds", cancel: true, want: context.Canceled},
		{name: "parent deadline", wait: true, parentLimit: time.Second, want: context.DeadlineExceeded, wantClockLimit: time.Second},
		{name: "clock deadline only", wait: true, wantWarning: true, wantClockLimit: restoreClockBudget},
		{name: "clock succeeds after its deadline", lateSuccess: true, wantWarning: true, wantClockLimit: restoreClockBudget},
		{name: "clock error only", rpcError: clockFailure, wantWarning: true},
		{name: "clock succeeds"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				if tc.parentLimit > 0 {
					var stopTimer context.CancelFunc
					ctx, stopTimer = context.WithTimeout(ctx, tc.parentLimit)
					defer stopTimer()
				}
				var logs bytes.Buffer
				logger := slog.New(slog.NewTextHandler(&logs, nil))
				// The fake clock inside the synctest bubble does not advance
				// between this read and the production time.Now call.
				start := time.Now()
				err := syncRestoreClock(ctx, logger, "sandbox", func(clockCtx context.Context, now time.Time) error {
					if ctx.Err() != nil {
						t.Fatal("create context ended before the RPC")
					}
					if !now.Equal(start) {
						t.Fatalf("guest clock timestamp = %v, want the host time %v", now, start)
					}
					if tc.wantClockLimit > 0 {
						deadline, ok := clockCtx.Deadline()
						if !ok {
							t.Fatal("clock RPC context has no deadline")
						}
						if want := start.Add(tc.wantClockLimit); !deadline.Equal(want) {
							t.Fatalf("clock RPC deadline = %v, want %v", deadline, want)
						}
					}
					if tc.cancel {
						cancel()
						if !errors.Is(clockCtx.Err(), context.Canceled) {
							t.Fatalf("clock RPC context error after parent cancellation = %v, want %v", clockCtx.Err(), context.Canceled)
						}
					}
					if tc.lateSuccess {
						<-clockCtx.Done()
						return nil
					}
					if tc.wait {
						<-clockCtx.Done()
						return clockCtx.Err()
					}
					return tc.rpcError
				})
				if tc.wantClockLimit > 0 {
					if elapsed := time.Since(start); elapsed != tc.wantClockLimit {
						t.Fatalf("clock RPC ran for %v, want %v", elapsed, tc.wantClockLimit)
					}
				}
				if !errors.Is(err, tc.want) || !errors.Is(ctx.Err(), tc.want) {
					t.Fatalf("clock and parent errors = %v and %v, want %v", err, ctx.Err(), tc.want)
				}
				if warned := strings.Contains(logs.String(), "level=WARN msg=\"set guest clock after memory restore failed\""); warned != tc.wantWarning {
					t.Fatalf("clock logs = %q, want warning = %t", &logs, tc.wantWarning)
				}
			})
		})
	}
}

type gatedClockRPC struct {
	ownsandv1connect.UnimplementedGuestServiceHandler
	entered chan struct{}
}

func (g gatedClockRPC) SetClock(ctx context.Context, _ *connect.Request[ownsandv1.SetClockRequest]) (*connect.Response[ownsandv1.SetClockResponse], error) {
	close(g.entered)
	<-ctx.Done()
	return nil, ctx.Err()
}

func TestRestoreClockLiveRPC(t *testing.T) {
	t.Parallel()
	// Use the production guest client against a local Connect HTTP/2 server.
	gate := gatedClockRPC{entered: make(chan struct{})}
	_, handler := ownsandv1connect.NewGuestServiceHandler(gate)
	var protocols http.Protocols
	protocols.SetUnencryptedHTTP2(true)
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	server := &http.Server{Handler: handler, Protocols: &protocols}
	t.Cleanup(func() { _ = server.Close() })
	go func() { _ = server.Serve(listener) }()

	dialer := &net.Dialer{}
	dial := func(ctx context.Context) (net.Conn, error) {
		return dialer.DialContext(ctx, "tcp", listener.Addr().String())
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	var logs bytes.Buffer
	result := make(chan error, 1)
	go func() {
		result <- syncRestoreClock(ctx, slog.New(slog.NewTextHandler(&logs, nil)), "sandbox", func(ctx context.Context, now time.Time) error {
			return guestclient.SetClockOnce(ctx, dial, now)
		})
	}()
	select {
	case <-gate.entered:
		cancel()
	case err := <-result:
		t.Fatalf("clock exited before the server received the RPC: %v", err)
	}
	if err := <-result; !errors.Is(err, context.Canceled) || logs.Len() != 0 {
		t.Fatalf("clock result = %v, logs = %q, want parent cancellation with no warning", err, &logs)
	}
}
