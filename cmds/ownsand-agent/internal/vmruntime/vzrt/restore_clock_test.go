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

func TestRestoreClock(t *testing.T) {
	clockFailure := errors.New("clock RPC failed")
	for _, tc := range []struct {
		name        string
		cancel      bool
		exit        bool
		rpcError    error
		wait        bool
		parentLimit time.Duration
		want        error
		wantWarning bool
	}{
		{name: "parent canceled", cancel: true, rpcError: context.Canceled, want: context.Canceled},
		{name: "parent canceled as clock succeeds", cancel: true, want: context.Canceled},
		{name: "parent deadline", wait: true, parentLimit: time.Second, want: context.DeadlineExceeded},
		{name: "clock deadline only", wait: true, wantWarning: true},
		{name: "clock error only", rpcError: clockFailure, wantWarning: true},
		{name: "clock succeeds"},
		{name: "VM exits as clock succeeds", exit: true},
		{name: "VM exits with clock error", exit: true, rpcError: clockFailure},
		{name: "parent canceled after exit", cancel: true, exit: true, want: context.Canceled},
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
				exited := make(chan struct{})
				err := syncRestoreClock(ctx, logger, "sandbox", exited, func(clockCtx context.Context, _ time.Time) error {
					if ctx.Err() != nil {
						t.Fatal("create context ended before the RPC")
					}
					if tc.exit {
						close(exited)
					}
					if tc.cancel {
						cancel()
					}
					if tc.wait {
						<-clockCtx.Done()
						return clockCtx.Err()
					}
					return tc.rpcError
				})
				if tc.exit && tc.want == nil {
					if err == nil || err.Error() != "vzrt: the VM stopped during restore clock sync" {
						t.Fatalf("clock result = %v, want VM exit", err)
					}
				} else if !errors.Is(err, tc.want) || !errors.Is(ctx.Err(), tc.want) {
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
	release chan struct{}
}

func (g gatedClockRPC) SetClock(ctx context.Context, _ *connect.Request[ownsandv1.SetClockRequest]) (*connect.Response[ownsandv1.SetClockResponse], error) {
	close(g.entered)
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-g.release:
		return nil, connect.NewError(connect.CodeUnavailable, errors.New("guest stopped"))
	}
}

func TestRestoreClockLiveRPC(t *testing.T) {
	for _, test := range []struct {
		name string
		exit bool
	}{
		{name: "parent cancellation"},
		{name: "confirmed exit during RPC", exit: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			// Use the production guest client against a local Connect HTTP/2 server.
			gate := gatedClockRPC{entered: make(chan struct{}), release: make(chan struct{})}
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
			exited := make(chan struct{})
			result := make(chan error, 1)
			go func() {
				result <- syncRestoreClock(ctx, slog.New(slog.NewTextHandler(&logs, nil)), "sandbox", exited, func(ctx context.Context, now time.Time) error {
					return guestclient.SetClockOnce(ctx, dial, now)
				})
			}()
			select {
			case <-gate.entered:
				if test.exit {
					close(exited)
					close(gate.release)
				} else {
					cancel()
				}
			case err := <-result:
				t.Fatalf("clock ended before the server received the RPC: %v", err)
			}
			err = <-result
			if test.exit {
				if err == nil || err.Error() != "vzrt: the VM stopped during restore clock sync" || ctx.Err() != nil {
					t.Fatalf("clock result = %v, parent error = %v, want VM exit with active create", err, ctx.Err())
				}
			} else if !errors.Is(err, context.Canceled) {
				t.Fatalf("clock result = %v, want parent cancellation", err)
			}
			if logs.Len() != 0 {
				t.Fatalf("clock logs = %q, want no warning", &logs)
			}
		})
	}
}
