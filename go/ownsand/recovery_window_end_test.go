// SPDX-License-Identifier: Apache-2.0

package ownsand

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/types/known/durationpb"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/protos/delino/ownsand/v1/ownsandv1connect"
)

// windowEndRecovery is the recovery window of these tests, on the fake clock
// of synctest.
const windowEndRecovery = time.Minute

// failingRelay is a relay client whose first operation calls all fail with
// err, without a network.
type failingRelay struct {
	ownsandv1connect.RelayServiceClient // other methods stay unused and panic

	err    error
	calls  atomic.Int32
	onCall func()
}

func (r *failingRelay) fail() error {
	r.calls.Add(1)
	if r.onCall != nil {
		r.onCall()
	}
	return r.err
}

func (r *failingRelay) Exec(context.Context, *connect.Request[ownsandv1.ExecRequest]) (*connect.ServerStreamForClient[ownsandv1.ExecResponse], error) {
	return nil, r.fail()
}

func (r *failingRelay) AttachExec(context.Context, *connect.Request[ownsandv1.AttachExecRequest]) (*connect.ServerStreamForClient[ownsandv1.AttachExecResponse], error) {
	return nil, r.fail()
}

func (r *failingRelay) ReadFile(context.Context, *connect.Request[ownsandv1.ReadFileRequest]) (*connect.ServerStreamForClient[ownsandv1.ReadFileResponse], error) {
	return nil, r.fail()
}

func (r *failingRelay) WriteFile(context.Context, *connect.Request[ownsandv1.WriteFileRequest]) (*connect.Response[ownsandv1.WriteFileResponse], error) {
	return nil, r.fail()
}

// renewalDataPath grants every AuthorizeRelay. It answers a renewal only
// after renewalDelay and ignores the call context, like a transport that
// already holds the response.
type renewalDataPath struct {
	ownsandv1connect.DataPathServiceClient

	renewalDelay time.Duration
	calls        atomic.Int32
}

func (d *renewalDataPath) AuthorizeRelay(context.Context, *connect.Request[ownsandv1.AuthorizeRelayRequest]) (*connect.Response[ownsandv1.AuthorizeRelayResponse], error) {
	if d.calls.Add(1) > 1 {
		time.Sleep(d.renewalDelay)
	}
	return connect.NewResponse(&ownsandv1.AuthorizeRelayResponse{GrantId: "grant", ExpiresIn: durationpb.New(time.Hour)}), nil
}

// lateWakeContext runs onWake in the first Err call that is made at least
// backoff after arm. With synctest no time passes between a failed relay call
// and the back-off, so that call is the check of the back-off timer that just
// fired. onWake can move the clock past the recovery window, which is what a
// late timer does, and can end the caller at that moment.
type lateWakeContext struct {
	context.Context
	backoff time.Duration
	onWake  func()

	failedAt time.Time
	once     sync.Once
}

func (c *lateWakeContext) arm() {
	if c.failedAt.IsZero() {
		c.failedAt = time.Now()
	}
}

func (c *lateWakeContext) Err() error {
	if !c.failedAt.IsZero() && time.Since(c.failedAt) >= c.backoff {
		c.once.Do(c.onWake)
	}
	return c.Context.Err()
}

var windowEndOperations = []struct {
	name string
	run  func(context.Context, *Sandbox, string) error
}{
	{name: "Exec", run: func(ctx context.Context, s *Sandbox, _ string) error {
		_, err := s.Exec(ctx, ExecParams{Command: []string{"run"}})
		return err
	}},
	{name: "AttachExec", run: func(ctx context.Context, s *Sandbox, id string) error {
		_, err := s.AttachExec(ctx, id, AttachParams{})
		return err
	}},
	{name: "ReadFileBytes", run: func(ctx context.Context, s *Sandbox, _ string) error {
		_, err := s.ReadFileBytes(ctx, "/file")
		return err
	}},
	{name: "WriteFileBytes", run: func(ctx context.Context, s *Sandbox, _ string) error {
		return s.WriteFileBytes(ctx, "/file", []byte("ab"), WriteOptions{})
	}},
}

// windowEndSandbox builds, inside a synctest bubble, a relay handle whose
// relay and authorization calls are served by the fakes.
func windowEndSandbox(t *testing.T, cp *fakeCP, relay *failingRelay, dataPath *renewalDataPath) *Sandbox {
	t.Helper()
	c := cp.client(t, TransportRelay)
	c.timing.recoveryWindow = windowEndRecovery
	c.relay = relay
	c.dataPath = dataPath
	return cp.handle(t, c)
}

func checkWindowEndError(t *testing.T, err, failure error) {
	t.Helper()
	var dp *DataPathError
	if !errors.As(err, &dp) || !errors.Is(err, errRecoveryDeadline) || !errors.Is(err, failure) {
		t.Fatalf("want a DataPathError with the recovery deadline and the last failure, got %T: %v", err, err)
	}
	if cause := errors.Unwrap(failure); cause != nil && !errors.Is(err, cause) {
		t.Fatalf("error %v does not wrap the transport cause %v", err, cause)
	}
}

// TestRecoveryWindowEndsAtLateBackoffWake checks every relay operation when the
// back-off timer wakes after the recovery window ended and before the grant is
// renewed. A live caller gets a DataPathError with the recovery deadline and
// the last failure, also when that failure wraps context.DeadlineExceeded. A
// caller that ended by then keeps its own context error. In every case the SDK
// starts no further authorization or relay call.
func TestRecoveryWindowEndsAtLateBackoffWake(t *testing.T) {
	t.Parallel()
	timeout := connect.NewError(connect.CodeDeadlineExceeded, errRelayTimeout)
	unavailable := connect.NewError(connect.CodeUnavailable, errors.New("relay unavailable"))
	for _, op := range windowEndOperations {
		for _, tc := range []struct {
			name     string
			failure  error
			cancel   bool
			deadline bool
			want     error // the caller's context error
		}{
			{name: "relay timeout", failure: timeout},
			{name: "unavailable", failure: unavailable},
			{name: "caller canceled", failure: timeout, cancel: true, want: context.Canceled},
			{name: "caller deadline", failure: timeout, deadline: true, want: context.DeadlineExceeded},
		} {
			t.Run(op.name+"/"+tc.name, func(t *testing.T) {
				t.Parallel()
				cp := newFakeCP(t) // outside the bubble: its server I/O never blocks durably
				synctest.Test(t, func(t *testing.T) {
					relay := &failingRelay{err: tc.failure}
					dataPath := &renewalDataPath{}
					s := windowEndSandbox(t, cp, relay, dataPath)
					base, cancel := context.WithCancel(t.Context())
					defer cancel()
					if tc.deadline {
						// The deadline passes during the late wake, far
						// enough from the failure to lie outside the
						// caller-deadline skew.
						base, cancel = context.WithTimeout(t.Context(), windowEndRecovery/2)
						defer cancel()
					}
					ctx := &lateWakeContext{Context: base, backoff: s.c.timing.backoffMin}
					woke := false
					ctx.onWake = func() {
						woke = true
						time.Sleep(2 * windowEndRecovery)
						if tc.cancel {
							cancel()
						}
					}
					relay.onCall = ctx.arm

					err := op.run(ctx, s, mustID(t))
					if !woke {
						t.Fatalf("the back-off never woke, got %v", err)
					}
					if tc.want != nil {
						if err != tc.want {
							t.Fatalf("got %T: %v, want the caller's %v", err, err, tc.want)
						}
					} else {
						if base.Err() != nil {
							t.Fatalf("the caller ended: %v", base.Err())
						}
						checkWindowEndError(t, err, tc.failure)
					}
					if relayCalls, authCalls := relay.calls.Load(), dataPath.calls.Load(); relayCalls != 1 || authCalls != 1 {
						t.Fatalf("got %d relay and %d authorization calls, want 1 and 1", relayCalls, authCalls)
					}
				})
			})
		}
	}
}

// TestRecoveryWindowEndsDuringGrantRenewal checks every relay operation when
// the grant renewal succeeds only after the recovery window ended. The late
// grant is discarded, no relay call follows and a live caller gets a
// DataPathError with the recovery deadline and the last failure.
func TestRecoveryWindowEndsDuringGrantRenewal(t *testing.T) {
	t.Parallel()
	timeout := connect.NewError(connect.CodeDeadlineExceeded, errRelayTimeout)
	for _, op := range windowEndOperations {
		t.Run(op.name, func(t *testing.T) {
			t.Parallel()
			cp := newFakeCP(t) // outside the bubble: its server I/O never blocks durably
			synctest.Test(t, func(t *testing.T) {
				relay := &failingRelay{err: timeout}
				dataPath := &renewalDataPath{renewalDelay: 2 * windowEndRecovery}
				s := windowEndSandbox(t, cp, relay, dataPath)

				checkWindowEndError(t, op.run(t.Context(), s, mustID(t)), timeout)
				if relayCalls, authCalls := relay.calls.Load(), dataPath.calls.Load(); relayCalls != 1 || authCalls != 2 {
					t.Fatalf("got %d relay and %d authorization calls, want 1 and 2", relayCalls, authCalls)
				}
			})
		})
	}
}
