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
	"github.com/delinoio/mono/protos/delino/ownsand/v1/ownsandv1connect"
)

type readinessService struct {
	ownsandv1connect.GuestServiceClient
	check func(context.Context) (*connect.Response[ownsandv1.CheckReadyResponse], error)
}

func (s readinessService) CheckReady(ctx context.Context, _ *connect.Request[ownsandv1.CheckReadyRequest]) (*connect.Response[ownsandv1.CheckReadyResponse], error) {
	return s.check(ctx)
}

// unsignaledDeadline models the interval before the parent deadline timer runs.
type unsignaledDeadline struct {
	context.Context
	at time.Time
}

func (c unsignaledDeadline) Deadline() (time.Time, bool) { return c.at, true }

func TestWaitReadyChecksContextBeforeAcceptingReply(t *testing.T) {
	for _, tc := range []struct {
		name string
		want error
	}{
		{name: "active"},
		{name: "canceled", want: context.Canceled},
		{name: "deadline elapsed", want: context.DeadlineExceeded},
		{name: "deadline timer pending", want: context.DeadlineExceeded},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				ctx, cancel := context.WithTimeout(t.Context(), time.Second)
				defer cancel()
				if tc.name == "deadline timer pending" {
					ctx = unsignaledDeadline{Context: t.Context(), at: time.Now().Add(time.Second)}
				}

				client := New(nil)
				defer client.Close()
				const version = "test-version"
				client.svc = readinessService{check: func(context.Context) (*connect.Response[ownsandv1.CheckReadyResponse], error) {
					switch tc.name {
					case "canceled":
						cancel()
					case "deadline elapsed":
						<-ctx.Done()
					case "deadline timer pending":
						time.Sleep(time.Second)
						if ctx.Err() != nil {
							t.Fatal("caller deadline was signaled before the reply")
						}
					}
					return connect.NewResponse(&ownsandv1.CheckReadyResponse{HelperVersion: version}), nil
				}}

				reply, err := client.WaitReady(ctx, time.Millisecond)
				if err != tc.want {
					t.Fatalf("WaitReady error = %v, want %v", err, tc.want)
				}
				if tc.want == nil {
					if reply.GetHelperVersion() != version {
						t.Fatalf("helper version = %q, want %q", reply.GetHelperVersion(), version)
					}
				} else if reply != nil {
					t.Fatal("WaitReady returned a reply after the caller budget ended")
				}
			})
		})
	}
}

func TestWaitReadyRetriesFailedAttempt(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		client := New(nil)
		defer client.Close()
		const interval = 100 * time.Millisecond
		const version = "test-version"
		start := time.Now()
		attempts := 0
		client.svc = readinessService{check: func(ctx context.Context) (*connect.Response[ownsandv1.CheckReadyResponse], error) {
			attempts++
			deadline, ok := ctx.Deadline()
			if !ok || deadline.Sub(time.Now()) != 2*time.Second {
				t.Fatalf("attempt deadline = %v, want 2 seconds from now", deadline)
			}
			if attempts == 1 {
				return nil, connect.NewError(connect.CodeUnavailable, errors.New("guest is starting"))
			}
			if elapsed := time.Since(start); elapsed != interval {
				t.Fatalf("retry started after %v, want %v", elapsed, interval)
			}
			return connect.NewResponse(&ownsandv1.CheckReadyResponse{HelperVersion: version}), nil
		}}

		reply, err := client.WaitReady(t.Context(), interval)
		if err != nil || reply.GetHelperVersion() != version || attempts != 2 {
			t.Fatalf("WaitReady returned version %q and error %v after %d attempts, want version %q after 2 attempts",
				reply.GetHelperVersion(), err, attempts, version)
		}
	})
}

func TestWaitReadyReportsFailedAttemptOnCancellation(t *testing.T) {
	client := New(nil)
	defer client.Close()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	rpcErr := connect.NewError(connect.CodeUnavailable, errors.New("guest is starting"))
	client.svc = readinessService{check: func(context.Context) (*connect.Response[ownsandv1.CheckReadyResponse], error) {
		cancel()
		return nil, rpcErr
	}}

	reply, err := client.WaitReady(ctx, time.Hour)
	if reply != nil || !errors.Is(err, context.Canceled) || !errors.Is(err, rpcErr) {
		t.Fatalf("WaitReady returned reply %v and error %v, want caller cancellation and RPC error", reply, err)
	}
}

func TestWaitReadyReportsFailedAttemptWhenCancellationAndRetryTimerAreReady(t *testing.T) {
	// Zero interval: the retry timer is ready as soon as the probe fails, and
	// the probe cancels the context, so both select cases can be ready. Repeat
	// to cover the random select choice.
	for i := 0; i < 50; i++ {
		synctest.Test(t, func(t *testing.T) {
			client := New(nil)
			defer client.Close()
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			rpcErr := connect.NewError(connect.CodeUnavailable, errors.New("guest is starting"))
			calls := 0
			client.svc = readinessService{check: func(context.Context) (*connect.Response[ownsandv1.CheckReadyResponse], error) {
				calls++
				cancel()
				return nil, rpcErr
			}}

			reply, err := client.WaitReady(ctx, 0)
			if reply != nil || !errors.Is(err, context.Canceled) || !errors.Is(err, rpcErr) || calls != 1 {
				t.Fatalf("WaitReady returned reply %v and error %v after %d calls, want caller cancellation and RPC error after 1 call",
					reply, err, calls)
			}
		})
	}
}

func TestWaitReadyRejectsReplyCompletedAtAttemptDeadline(t *testing.T) {
	for _, tc := range []struct {
		name  string
		extra time.Duration
	}{
		{name: "exactly at the attempt deadline"},
		{name: "after the attempt deadline", extra: time.Millisecond},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				client := New(nil)
				defer client.Close()
				const interval = 100 * time.Millisecond
				const version = "test-version"
				start := time.Now()
				attempts := 0
				client.svc = readinessService{check: func(context.Context) (*connect.Response[ownsandv1.CheckReadyResponse], error) {
					attempts++
					if attempts == 1 {
						// A complete reply that ignores the attempt deadline.
						time.Sleep(readyAttemptTimeout + tc.extra)
						return connect.NewResponse(&ownsandv1.CheckReadyResponse{HelperVersion: "stale"}), nil
					}
					return connect.NewResponse(&ownsandv1.CheckReadyResponse{HelperVersion: version}), nil
				}}

				ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
				defer cancel()
				reply, err := client.WaitReady(ctx, interval)
				if err != nil || reply.GetHelperVersion() != version || attempts != 2 {
					t.Fatalf("WaitReady returned version %q and error %v after %d attempts, want version %q after 2 attempts",
						reply.GetHelperVersion(), err, attempts, version)
				}
				if want := readyAttemptTimeout + tc.extra + interval; time.Since(start) != want {
					t.Fatalf("WaitReady took %v, want %v", time.Since(start), want)
				}
			})
		})
	}
}

func TestWaitReadyReportsEarlierFailureWhenLateReplyIsRejected(t *testing.T) {
	for _, tc := range []struct {
		name         string
		priorFailure bool
		late         func(ctx context.Context, cancel context.CancelFunc)
		want         error
	}{
		{
			name:         "canceled after failed probe",
			priorFailure: true,
			late:         func(_ context.Context, cancel context.CancelFunc) { cancel() },
			want:         context.Canceled,
		},
		{
			name:         "deadline elapsed after failed probe",
			priorFailure: true,
			late:         func(ctx context.Context, _ context.CancelFunc) { <-ctx.Done() },
			want:         context.DeadlineExceeded,
		},
		{
			name: "canceled on first probe",
			late: func(_ context.Context, cancel context.CancelFunc) { cancel() },
			want: context.Canceled,
		},
		{
			name: "deadline elapsed on first probe",
			late: func(ctx context.Context, _ context.CancelFunc) { <-ctx.Done() },
			want: context.DeadlineExceeded,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				ctx, cancel := context.WithTimeout(t.Context(), time.Second)
				defer cancel()
				client := New(nil)
				defer client.Close()
				rpcErr := connect.NewError(connect.CodeUnavailable, errors.New("guest is starting"))
				calls := 0
				client.svc = readinessService{check: func(context.Context) (*connect.Response[ownsandv1.CheckReadyResponse], error) {
					calls++
					if tc.priorFailure && calls == 1 {
						return nil, rpcErr
					}
					tc.late(ctx, cancel)
					return connect.NewResponse(&ownsandv1.CheckReadyResponse{HelperVersion: "late"}), nil
				}}

				reply, err := client.WaitReady(ctx, time.Millisecond)
				if reply != nil || !errors.Is(err, tc.want) {
					t.Fatalf("WaitReady returned reply %v and error %v, want no reply and %v", reply, err, tc.want)
				}
				if got := errors.Is(err, rpcErr); got != tc.priorFailure {
					t.Fatalf("errors.Is(err, earlier probe error) = %v, want %v (error %v)", got, tc.priorFailure, err)
				}
				wantCalls := 1
				if tc.priorFailure {
					wantCalls = 2
				}
				if calls != wantCalls {
					t.Fatalf("probe calls = %d, want %d", calls, wantCalls)
				}
			})
		})
	}
}
