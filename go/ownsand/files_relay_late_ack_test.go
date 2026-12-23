// SPDX-License-Identifier: Apache-2.0

package ownsand

import (
	"context"
	"errors"
	"fmt"
	"sync/atomic"
	"testing"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"

	"github.com/delinoio/mono/protos/delino/ownsand/v1/ownsandv1connect"
)

// lateWriteInterceptor finishes the first relay WriteFile call successfully
// only after the call context ended, like a response that was already in
// flight when the attempt deadline fired. The inner call runs on a detached
// context so that the real response is delivered, and the interceptor sits
// next to the transport so that Connect cannot notice the expired context.
//
// The detached call keeps no caller deadline, so the fixture bounds it with
// its own timeout: a stalled response fails the call after timeout instead
// of blocking the test until the package timeout.
type lateWriteInterceptor struct {
	late atomic.Bool // set to hold the next relay WriteFile past its context
	held atomic.Int32
	// timeout bounds the detached call; zero means agentGateTimeout.
	timeout time.Duration
}

func (l *lateWriteInterceptor) install(c *Client, baseURL string) {
	unary := connect.UnaryInterceptorFunc(func(next connect.UnaryFunc) connect.UnaryFunc {
		return func(ctx context.Context, req connect.AnyRequest) (connect.AnyResponse, error) {
			if req.Spec().Procedure != ownsandv1connect.RelayServiceWriteFileProcedure || !l.late.CompareAndSwap(true, false) {
				return next(ctx, req)
			}
			return l.hold(ctx, req, next)
		}
	})
	c.relay = ownsandv1connect.NewRelayServiceClient(c.httpClient, baseURL, c.interceptors, connect.WithInterceptors(unary))
}

// hold runs next on a context that is detached from the cancellation of ctx
// but bounded by the fixture timeout, then returns its reply only after ctx
// ended. It fails when the detached call does not return in time.
func (l *lateWriteInterceptor) hold(ctx context.Context, req connect.AnyRequest, next connect.UnaryFunc) (connect.AnyResponse, error) {
	timeout := l.timeout
	if timeout <= 0 {
		timeout = agentGateTimeout
	}
	detached, cancel := context.WithTimeout(context.WithoutCancel(ctx), timeout)
	defer cancel()
	resp, err := next(detached, req)
	if err != nil {
		if detached.Err() != nil {
			return nil, fmt.Errorf("late write fixture: the detached call did not finish within %v: %w", timeout, err)
		}
		return nil, err
	}
	<-ctx.Done()
	l.held.Add(1)
	return resp, nil
}

// cancelWhenTaken calls cancel once the interceptor has taken the held call.
// The returned channel closes when the helper returns, which happens after
// the cancel call or when ctx ends first.
func (l *lateWriteInterceptor) cancelWhenTaken(ctx context.Context, cancel context.CancelFunc) <-chan struct{} {
	done := make(chan struct{})
	go func() {
		defer close(done)
		ticker := time.NewTicker(time.Millisecond) // wait for the transport to take the call
		defer ticker.Stop()
		for l.late.Load() {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
			}
		}
		cancel()
	}()
	return done
}

func TestWriteFileRelayLateAckRetriesSameChunk(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name         string
		late         bool
		wantRequests int
	}{
		{name: "late_ack", late: true, wantRequests: 2},
		{name: "timely_ack", late: false, wantRequests: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			cp := newFakeCP(t)
			c := cp.client(t, TransportRelay)
			// Only the intentionally late first attempt runs against a short
			// real deadline. The retry and the timely row get a generous one,
			// so a slow runner cannot turn a correct reply into a late one.
			first := agentGateTimeout
			if tc.late {
				first = 300 * time.Millisecond
			}
			(&attemptDeadlineSchedule{first: first, rest: agentGateTimeout}).install(c, withAttemptTimer)
			lt := &lateWriteInterceptor{}
			lt.late.Store(tc.late)
			lt.install(c, cp.srv.URL)
			s := cp.handle(t, c)
			var progress []int64
			err := s.WriteFileBytes(context.Background(), "/w", []byte("ab"), WriteOptions{
				Mode:       0o644,
				OnProgress: func(n int64) { progress = append(progress, n) },
			})
			if err != nil {
				t.Fatal(err)
			}
			reqs := cp.agent.writeRequests()
			if len(reqs) != tc.wantRequests {
				t.Fatalf("got %d write requests, want %d", len(reqs), tc.wantRequests)
			}
			for _, r := range reqs[1:] {
				if !proto.Equal(r, reqs[0]) {
					t.Fatalf("retry = %v, want identical %v", r, reqs[0])
				}
			}
			if tc.late && lt.held.Load() != 1 {
				t.Fatalf("late response held %d times, want 1", lt.held.Load())
			}
			if len(progress) != 1 || progress[0] != 2 {
				t.Fatalf("progress = %v, want exactly [2]", progress)
			}
			if data, _ := cp.agent.file("/w"); string(data) != "ab" {
				t.Fatalf("written file = %q, want ab", data)
			}
		})
	}
}

func TestWriteFileRelayLateAckAfterCallerCancel(t *testing.T) {
	t.Parallel()
	cp := newFakeCP(t)
	c := cp.client(t, TransportRelay)
	lt := &lateWriteInterceptor{}
	lt.late.Store(true)
	lt.install(c, cp.srv.URL)
	s := cp.handle(t, c)
	ctx, cancel := context.WithCancel(t.Context())
	// ctx derives from t.Context(), which ends before cleanups run, so the
	// helper also stops when the write fails before the interceptor takes the
	// call. The cleanup waits for it so that it never outlives the test.
	helperDone := lt.cancelWhenTaken(ctx, cancel)
	t.Cleanup(func() { <-helperDone })
	var progressCalls atomic.Int32
	err := s.WriteFileBytes(ctx, "/w", []byte("ab"), WriteOptions{
		Mode:       0o644,
		OnProgress: func(int64) { progressCalls.Add(1) },
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("got %v, want the caller's context.Canceled", err)
	}
	// The interceptor counts the held reply right after it sees the
	// cancellation, so it can lag the return of the caller by a moment.
	deadline := time.Now().Add(5 * time.Second)
	for lt.held.Load() == 0 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if got := lt.held.Load(); got != 1 {
		t.Fatalf("held %d successful replies until the caller cancelled, want 1", got)
	}
	if n := progressCalls.Load(); n != 0 {
		t.Fatalf("OnProgress called %d times, want 0 for a cancelled write", n)
	}
	if n := len(cp.agent.writeRequests()); n != 1 {
		t.Fatalf("got %d write requests, want 1 (no retry after the caller cancelled)", n)
	}
}

func TestLateWriteInterceptorCancelHelperStopsWhenWriteEndsEarly(t *testing.T) {
	t.Parallel()
	lt := &lateWriteInterceptor{}
	lt.late.Store(true) // the interceptor never takes the call
	ctx, endWrite := context.WithCancel(t.Context())
	cancelCalls := atomic.Int32{}
	done := lt.cancelWhenTaken(ctx, func() { cancelCalls.Add(1) })
	endWrite() // the write returned early, so the caller context ended
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("cancel helper still running after the write context ended")
	}
	if n := cancelCalls.Load(); n != 0 {
		t.Fatalf("cancel called %d times, want 0 when the interceptor never took the call", n)
	}
}

// TestLateWriteInterceptorStalledCallFailsAtFixtureDeadline checks that a
// detached call that never returns ends at the fixture deadline, although the
// caller context stays open and its cancellation is not forwarded.
func TestLateWriteInterceptorStalledCallFailsAtFixtureDeadline(t *testing.T) {
	t.Parallel()
	lt := &lateWriteInterceptor{timeout: 50 * time.Millisecond}
	callerCtx, cancelCaller := context.WithCancel(t.Context())
	defer cancelCaller()
	var detachedHadDeadline atomic.Bool
	stalled := func(ctx context.Context, _ connect.AnyRequest) (connect.AnyResponse, error) {
		_, ok := ctx.Deadline()
		detachedHadDeadline.Store(ok)
		<-ctx.Done()
		return nil, ctx.Err()
	}
	type result struct {
		resp connect.AnyResponse
		err  error
	}
	out := make(chan result, 1)
	go func() {
		resp, err := lt.hold(callerCtx, nil, stalled)
		out <- result{resp, err}
	}()
	select {
	case r := <-out:
		if r.resp != nil || !errors.Is(r.err, context.DeadlineExceeded) {
			t.Fatalf("hold: got %v, %v, want the fixture deadline error", r.resp, r.err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("a stalled detached call was not bounded by the fixture deadline")
	}
	if !detachedHadDeadline.Load() {
		t.Fatal("the detached call ran without a fixture deadline")
	}
	if n := lt.held.Load(); n != 0 {
		t.Fatalf("held %d replies for a stalled call, want 0", n)
	}
}

// TestLateWriteInterceptorHoldsReplyUntilCallerContextEnds checks that a
// prompt reply of the detached call is delivered only after the caller
// context ended, and that the fixture deadline does not cut it short.
func TestLateWriteInterceptorHoldsReplyUntilCallerContextEnds(t *testing.T) {
	t.Parallel()
	lt := &lateWriteInterceptor{timeout: 5 * time.Second}
	callerCtx, endCaller := context.WithCancel(t.Context())
	defer endCaller()
	want := connect.NewResponse(&struct{}{})
	reply := func(context.Context, connect.AnyRequest) (connect.AnyResponse, error) { return want, nil }
	type result struct {
		resp connect.AnyResponse
		err  error
	}
	out := make(chan result, 1)
	go func() {
		resp, err := lt.hold(callerCtx, nil, reply)
		out <- result{resp, err}
	}()
	select {
	case r := <-out:
		t.Fatalf("hold returned %v, %v before the caller context ended", r.resp, r.err)
	case <-time.After(50 * time.Millisecond):
	}
	endCaller()
	select {
	case r := <-out:
		if r.err != nil || r.resp != connect.AnyResponse(want) {
			t.Fatalf("hold: got %v, %v, want the reply of the detached call", r.resp, r.err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("hold did not return after the caller context ended")
	}
	if n := lt.held.Load(); n != 1 {
		t.Fatalf("held %d replies, want 1", n)
	}
}
