// SPDX-License-Identifier: Apache-2.0

package ownsand

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"sync"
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

// relayTimeoutCaller is the caller of one case of
// TestExecRecoveryRelayTimeoutEndsWithDataPathError. It starts its own end
// from the first injected relay timeout and not before the call, so the caller
// cannot end during startup and before the relay call that the case needs.
type relayTimeoutCaller struct {
	ctx context.Context
	// endAfter makes the caller end d after it runs. It is nil for a caller
	// that never ends. Only the first call has an effect.
	endAfter func(d time.Duration)
	// abort ends the caller at once. The fixture watchdog uses it when the
	// relay timeout is never injected, so the call cannot hang.
	abort func()
}

// TestExecRecoveryRelayTimeoutEndsWithDataPathError checks how an exec ends
// when every relay call fails with a local timeout that wraps
// context.DeadlineExceeded. A live caller gets a DataPathError for the exec
// with the transport cause, because the data path failed and the caller did
// not cancel. A caller whose own deadline or cancellation ends first keeps its
// context error.
//
// A case that ends the caller proves the order of the two events: the caller
// ends only after the fake transport returned the first relay timeout, and the
// caller was live at that instant. The fixture bounds the wait for the first
// relay timeout with agentGateTimeout, independent of the caller deadline.
func TestExecRecoveryRelayTimeoutEndsWithDataPathError(t *testing.T) {
	t.Parallel()
	const window = 200 * time.Millisecond
	for _, tc := range []struct {
		name         string
		newCaller    func(*testing.T) relayTimeoutCaller
		wantCtxErr   error
		wantDataPath bool
	}{
		{
			name: "live caller",
			newCaller: func(t *testing.T) relayTimeoutCaller {
				ctx, cancel := context.WithCancel(t.Context())
				t.Cleanup(cancel)
				return relayTimeoutCaller{ctx: ctx, abort: cancel}
			},
			wantDataPath: true,
		},
		{
			name: "caller deadline first",
			newCaller: func(t *testing.T) relayTimeoutCaller {
				ctx := newFirstFailureDeadlineCtx(t)
				return relayTimeoutCaller{ctx: ctx, endAfter: ctx.arm, abort: ctx.expire}
			},
			wantCtxErr: context.DeadlineExceeded,
		},
		{
			name: "caller cancellation first",
			newCaller: func(t *testing.T) relayTimeoutCaller {
				ctx, cancel := context.WithCancel(t.Context())
				t.Cleanup(cancel)
				var once sync.Once
				return relayTimeoutCaller{
					ctx: ctx,
					endAfter: func(d time.Duration) {
						once.Do(func() { time.AfterFunc(d, cancel) })
					},
					abort: cancel,
				}
			},
			wantCtxErr: context.Canceled,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			cp := newFakeCP(t)
			c := recoveryDeadlineClient(t, cp, window)
			if tc.wantDataPath {
				// The window of the live caller must end during the back-off
				// after the first relay timeout, so that the timeout is its
				// last failure. With a shorter back-off the SDK renews the
				// grant and tries again, and a window that ends during a
				// renewal ends the exec with the failure of that
				// AuthorizeRelay call instead. That depends on how long the
				// renewal takes on the host.
				c.timing.backoffMin, c.timing.backoffMax = window, window
			}
			caller := tc.newCaller(t)
			ctx := caller.ctx
			var (
				injected    = make(chan struct{})
				injectOnce  sync.Once
				liveAtFirst bool
			)
			transport := c.httpClient.Transport
			c.httpClient.Transport = relayReadRoundTripFunc(func(req *http.Request) (*http.Response, error) {
				switch req.URL.Path {
				case ownsandv1connect.RelayServiceExecProcedure, ownsandv1connect.RelayServiceAttachExecProcedure:
					injectOnce.Do(func() {
						// The recorded state is read only after injected is
						// closed, which orders the write before the read.
						liveAtFirst = ctx.Err() == nil && req.Context().Err() == nil
						close(injected)
						if caller.endAfter != nil {
							caller.endAfter(window / 4)
						}
					})
					return nil, errRelayTimeout
				}
				return transport.RoundTrip(req)
			})
			s := cp.handle(t, c)
			// The caller ends only after the first relay timeout, so a call
			// that never reaches a relay request would wait for ever. The
			// watchdog ends such a call, and the check after Exec reports it.
			watchdog := time.AfterFunc(agentGateTimeout, func() {
				select {
				case <-injected:
				default:
					caller.abort()
				}
			})
			defer watchdog.Stop()
			_, err := s.Exec(ctx, ExecParams{Command: []string{"run"}})
			select {
			case <-injected:
			default:
				t.Fatalf("the fake transport never injected the relay timeout within %v, Exec returned %v", agentGateTimeout, err)
			}
			if !liveAtFirst {
				t.Fatalf("the caller had ended before the first relay timeout, so the case does not check the order of the two events")
			}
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
