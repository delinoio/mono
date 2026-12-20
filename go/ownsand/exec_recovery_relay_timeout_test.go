// SPDX-License-Identifier: Apache-2.0

package ownsand

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"testing"
	"time"

	"connectrpc.com/connect"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/protos/delino/ownsand/v1/ownsandv1connect"
)

// errRelayTimeout is a local transport timeout of a relay call. It wraps
// context.DeadlineExceeded the way a client or proxy timeout of the HTTP
// transport does, although the caller's context is still live.
var errRelayTimeout = fmt.Errorf("relay request timed out: %w", context.DeadlineExceeded)

// TestExecRecoveryRelayTimeoutEndsWithDataPathError checks how an exec ends
// when every relay call fails with a local timeout that wraps
// context.DeadlineExceeded. A live caller gets a DataPathError for the exec
// with the transport cause, because the data path failed and the caller did
// not cancel. A caller whose own deadline or cancellation ends first keeps its
// context error.
func TestExecRecoveryRelayTimeoutEndsWithDataPathError(t *testing.T) {
	t.Parallel()
	const window = 200 * time.Millisecond
	for _, tc := range []struct {
		name         string
		callerCtx    func(context.Context) (context.Context, context.CancelFunc)
		wantCtxErr   error
		wantDataPath bool
	}{
		{
			name:         "live caller",
			callerCtx:    func(ctx context.Context) (context.Context, context.CancelFunc) { return context.WithCancel(ctx) },
			wantDataPath: true,
		},
		{
			name: "caller deadline first",
			callerCtx: func(ctx context.Context) (context.Context, context.CancelFunc) {
				return context.WithTimeout(ctx, window/4)
			},
			wantCtxErr: context.DeadlineExceeded,
		},
		{
			name: "caller cancellation first",
			callerCtx: func(ctx context.Context) (context.Context, context.CancelFunc) {
				ctx, cancel := context.WithCancel(ctx)
				time.AfterFunc(window/4, cancel)
				return ctx, cancel
			},
			wantCtxErr: context.Canceled,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			cp := newFakeCP(t)
			c := recoveryDeadlineClient(t, cp, window)
			transport := c.httpClient.Transport
			c.httpClient.Transport = relayReadRoundTripFunc(func(req *http.Request) (*http.Response, error) {
				switch req.URL.Path {
				case ownsandv1connect.RelayServiceExecProcedure, ownsandv1connect.RelayServiceAttachExecProcedure:
					return nil, errRelayTimeout
				}
				return transport.RoundTrip(req)
			})
			s := cp.handle(t, c)
			ctx, cancel := tc.callerCtx(t.Context())
			defer cancel()
			_, err := s.Exec(ctx, ExecParams{Command: []string{"run"}})
			if !tc.wantDataPath {
				if !errors.Is(err, tc.wantCtxErr) || errors.Is(err, errRecoveryDeadline) {
					t.Fatalf("want the caller's %v, got %v", tc.wantCtxErr, err)
				}
				var dp *DataPathError
				if errors.As(err, &dp) {
					t.Fatalf("a caller's context error must not be a DataPathError, got %v", err)
				}
				return
			}
			var dp *DataPathError
			if !errors.As(err, &dp) {
				t.Fatalf("want a DataPathError for a relay timeout with a live caller, got %T: %v", err, err)
			}
			if dp.Operation != "exec" || dp.OperationID == "" {
				t.Fatalf("DataPathError = %+v, want the exec operation with its ID", dp)
			}
			if !errors.Is(err, errRecoveryDeadline) || !errors.Is(err, errRelayTimeout) || !errors.Is(err, context.DeadlineExceeded) {
				t.Fatalf("want the recovery deadline and the transport cause reachable, got %v", err)
			}
			if ctx.Err() != nil {
				t.Fatalf("the caller's context ended (%v), the test needs a live caller", ctx.Err())
			}
		})
	}
}

// TestAuthorizeAfterRecoveryWindowEndsWithDataPathError checks the grant
// renewal that starts after the recovery window ended. The last failure is a
// local relay timeout that wraps context.DeadlineExceeded. The renewal must
// return it inside the recovery deadline error, so the exec ends with a
// DataPathError and not with a bare error that looks like a cancellation by
// the caller. A run reaches this state when the window ends while the exec
// waits for or renews its grant, which depends on timing.
func TestAuthorizeAfterRecoveryWindowEndsWithDataPathError(t *testing.T) {
	t.Parallel()
	const window = 20 * time.Millisecond
	cp := newFakeCP(t)
	c := recoveryDeadlineClient(t, cp, window)
	s := cp.handle(t, c)
	grant := newRelayGrant(s, ownsandv1.RelayOperationKind_RELAY_OPERATION_KIND_EXEC, mustID(t), nil)
	rec := newRecovery(window)
	rec.fail(connect.NewError(connect.CodeDeadlineExceeded, errRelayTimeout))
	time.Sleep(2 * window)
	err := grant.authorize(t.Context(), rec)
	if !errors.Is(err, errRecoveryDeadline) || !errors.Is(err, errRelayTimeout) {
		t.Fatalf("want the recovery deadline that wraps the relay timeout, got %v", err)
	}
	op := &execOp{s: s, execID: "exec", needExec: true}
	var dp *DataPathError
	if wrapped := op.dpErr(err, false); !errors.As(wrapped, &dp) {
		t.Fatalf("want a DataPathError, got %T: %v", wrapped, wrapped)
	}
	if n := len(cp.authRequests()); n != 0 {
		t.Fatalf("%d AuthorizeRelay calls after the window ended, want 0", n)
	}
}
