// SPDX-License-Identifier: Apache-2.0

package ownsand

import (
	"context"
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
type lateWriteInterceptor struct {
	late atomic.Bool // set to hold the next relay WriteFile past its context
	held atomic.Int32
}

func (l *lateWriteInterceptor) install(c *Client, baseURL string) {
	unary := connect.UnaryInterceptorFunc(func(next connect.UnaryFunc) connect.UnaryFunc {
		return func(ctx context.Context, req connect.AnyRequest) (connect.AnyResponse, error) {
			if req.Spec().Procedure != ownsandv1connect.RelayServiceWriteFileProcedure || !l.late.CompareAndSwap(true, false) {
				return next(ctx, req)
			}
			resp, err := next(context.WithoutCancel(ctx), req)
			if err != nil {
				return nil, err
			}
			<-ctx.Done()
			l.held.Add(1)
			return resp, nil
		}
	})
	c.relay = ownsandv1connect.NewRelayServiceClient(c.httpClient, baseURL, c.interceptors, connect.WithInterceptors(unary))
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
			c.timing.writeAttemptDeadline = 300 * time.Millisecond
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
	go func() {
		for lt.late.Load() {
			time.Sleep(time.Millisecond) // wait for the transport to take the call
		}
		cancel()
	}()
	err := s.WriteFileBytes(ctx, "/w", []byte("ab"), WriteOptions{Mode: 0o644})
	if err == nil || ctx.Err() == nil {
		t.Fatalf("got %v with caller error %v, want a caller cancellation error", err, ctx.Err())
	}
	if n := len(cp.agent.writeRequests()); n != 1 {
		t.Fatalf("got %d write requests, want 1 (no retry after the caller cancelled)", n)
	}
}
