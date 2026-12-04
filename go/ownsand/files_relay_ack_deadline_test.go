// SPDX-License-Identifier: Apache-2.0

package ownsand

import (
	"context"
	"errors"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/durationpb"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/protos/delino/ownsand/v1/ownsandv1connect"
)

// ackAttemptDeadline is the SDK-side WriteFile attempt deadline of the
// acknowledgement deadline tests, on the fake clock of synctest.
const ackAttemptDeadline = 10 * time.Second

// ackRelay is a relay client whose WriteFile answers after a chosen delay
// that the test measures from the start of the call, without a network. It
// ignores the call context, like a transport that already holds the response.
type ackRelay struct {
	ownsandv1connect.RelayServiceClient // other methods stay unused and panic

	mu     sync.Mutex
	delays []time.Duration // delay of call n; the last one repeats
	calls  []*ownsandv1.WriteFileRequest
	// onReply runs after the delay, before the reply is returned.
	onReply func(call int)
}

func (r *ackRelay) WriteFile(_ context.Context, req *connect.Request[ownsandv1.WriteFileRequest]) (*connect.Response[ownsandv1.WriteFileResponse], error) {
	r.mu.Lock()
	n := len(r.calls)
	r.calls = append(r.calls, proto.Clone(req.Msg).(*ownsandv1.WriteFileRequest))
	delay := r.delays[min(n, len(r.delays)-1)]
	onReply := r.onReply
	r.mu.Unlock()
	time.Sleep(delay)
	if onReply != nil {
		onReply(n)
	}
	return connect.NewResponse(&ownsandv1.WriteFileResponse{WriteId: req.Msg.GetWriteId(), SizeBytes: int64(len(req.Msg.GetData()))}), nil
}

func (r *ackRelay) requests() []*ownsandv1.WriteFileRequest {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]*ownsandv1.WriteFileRequest(nil), r.calls...)
}

// ackDataPath answers every AuthorizeRelay with a fresh grant, so a retry
// that discards the grant renews it without a network.
type ackDataPath struct {
	ownsandv1connect.DataPathServiceClient
}

func (ackDataPath) AuthorizeRelay(context.Context, *connect.Request[ownsandv1.AuthorizeRelayRequest]) (*connect.Response[ownsandv1.AuthorizeRelayResponse], error) {
	return connect.NewResponse(&ownsandv1.AuthorizeRelayResponse{GrantId: "grant", ExpiresIn: durationpb.New(time.Hour)}), nil
}

// ackWriteOp builds, inside a synctest bubble, a write operation on a relay handle whose relay and
// authorization calls are served by the fakes above. The attempt context seam
// ends the attempt only by cancellation, so the deadline timer callback never
// runs: the test pins down the case in which the callback is still pending
// when the SDK handles the reply, and only the monotonic comparison can
// reject the late acknowledgement.
func ackWriteOp(t *testing.T, cp *fakeCP, relay *ackRelay) *writeOp {
	t.Helper()
	c := cp.client(t, TransportRelay)
	c.timing.writeAttemptDeadline = ackAttemptDeadline
	c.timing.recoveryWindow = time.Minute
	c.timing.attemptContext = func(parent context.Context) (context.Context, context.CancelFunc) {
		return context.WithCancel(parent)
	}
	c.relay = relay
	c.dataPath = ackDataPath{}
	s := cp.handle(t, c)
	return &writeOp{s: s, id: mustID(t), grant: newRelayGrant(s, ownsandv1.RelayOperationKind_RELAY_OPERATION_KIND_WRITE_FILE, "op", nil)}
}

func ackRequest(t *testing.T) *ownsandv1.WriteFileRequest {
	t.Helper()
	return &ownsandv1.WriteFileRequest{WriteId: mustID(t), Path: "/w", Data: []byte("ab")}
}

// TestWriteFileRelayLateAckAtAttemptDeadline checks that a reply handled at or
// after the monotonic attempt deadline is not accepted, while a reply just
// before it is, even though no timer callback has marked the attempt.
func TestWriteFileRelayLateAckAtAttemptDeadline(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name    string
		delay   time.Duration
		wantErr error
	}{
		{name: "one_ns_before", delay: ackAttemptDeadline - time.Nanosecond},
		{name: "equality", delay: ackAttemptDeadline, wantErr: errAttemptDeadline},
		{name: "one_ns_after", delay: ackAttemptDeadline + time.Nanosecond, wantErr: errAttemptDeadline},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			cp := newFakeCP(t) // outside the bubble: its server I/O never blocks durably
			synctest.Test(t, func(t *testing.T) {
				relay := &ackRelay{delays: []time.Duration{tc.delay}}
				op := ackWriteOp(t, cp, relay)
				req := ackRequest(t)
				res, authErr, err := op.relayAttempt(t.Context(), req, newRecovery(time.Minute))
				if authErr || !errors.Is(err, tc.wantErr) || (tc.wantErr == nil) != (res != nil) {
					t.Fatalf("relayAttempt: got %v, authErr %v, error %v, want error %v", res, authErr, err, tc.wantErr)
				}
			})
		})
	}
}

// TestWriteFileRelayExpiredAckRetriesIdenticalRequest checks that send does
// not accept an acknowledgement at the deadline, resends the identical
// request with a full attempt deadline of its own and accepts a timely reply.
func TestWriteFileRelayExpiredAckRetriesIdenticalRequest(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name   string
		delays []time.Duration
	}{
		{name: "equality", delays: []time.Duration{ackAttemptDeadline, ackAttemptDeadline - time.Nanosecond}},
		{name: "one_ns_after", delays: []time.Duration{ackAttemptDeadline + time.Nanosecond, time.Second}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			cp := newFakeCP(t) // outside the bubble: its server I/O never blocks durably
			synctest.Test(t, func(t *testing.T) {
				relay := &ackRelay{delays: tc.delays}
				op := ackWriteOp(t, cp, relay)
				req := ackRequest(t)
				res, err := op.send(t.Context(), req)
				if err != nil || res.GetWriteId() != req.GetWriteId() {
					t.Fatalf("send: got %v, %v", res, err)
				}
				reqs := relay.requests()
				if len(reqs) != 2 {
					t.Fatalf("got %d relay calls, want 2", len(reqs))
				}
				for _, r := range reqs {
					if !proto.Equal(r, req) {
						t.Fatalf("relay request = %v, want identical %v", r, req)
					}
				}
			})
		})
	}
}

// TestWriteFileRelayTimelyAckIsSentOnce checks that a reply before the
// deadline confirms the chunk with a single call.
func TestWriteFileRelayTimelyAckIsSentOnce(t *testing.T) {
	t.Parallel()
	cp := newFakeCP(t) // outside the bubble: its server I/O never blocks durably
	synctest.Test(t, func(t *testing.T) {
		relay := &ackRelay{delays: []time.Duration{ackAttemptDeadline - time.Nanosecond}}
		op := ackWriteOp(t, cp, relay)
		req := ackRequest(t)
		if _, err := op.send(t.Context(), req); err != nil {
			t.Fatal(err)
		}
		if n := len(relay.requests()); n != 1 {
			t.Fatalf("got %d relay calls, want 1", n)
		}
	})
}

// TestWriteFileRelayExpiredAckYieldsToCaller checks that the caller's error
// wins over the attempt deadline: a caller that canceled before the late reply
// gets its own error without a retry, and an earlier caller deadline is not
// reported as the attempt deadline.
func TestWriteFileRelayExpiredAckYieldsToCaller(t *testing.T) {
	t.Parallel()
	t.Run("cancellation", func(t *testing.T) {
		t.Parallel()
		cp := newFakeCP(t) // outside the bubble: its server I/O never blocks durably
		synctest.Test(t, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			relay := &ackRelay{delays: []time.Duration{ackAttemptDeadline + time.Second}}
			relay.onReply = func(int) { cancel() }
			op := ackWriteOp(t, cp, relay)
			_, err := op.send(ctx, ackRequest(t))
			if !errors.Is(err, context.Canceled) || errors.Is(err, errAttemptDeadline) {
				t.Fatalf("send: got %v, want the caller's cancellation", err)
			}
			if n := len(relay.requests()); n != 1 {
				t.Fatalf("got %d relay calls, want 1 (no retry after the caller canceled)", n)
			}
		})
	})
	t.Run("earlier_caller_deadline", func(t *testing.T) {
		t.Parallel()
		cp := newFakeCP(t) // outside the bubble: its server I/O never blocks durably
		synctest.Test(t, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), ackAttemptDeadline/2)
			defer cancel()
			relay := &ackRelay{delays: []time.Duration{ackAttemptDeadline/2 + time.Nanosecond}}
			op := ackWriteOp(t, cp, relay)
			_, err := op.send(ctx, ackRequest(t))
			if !errors.Is(err, context.DeadlineExceeded) || errors.Is(err, errAttemptDeadline) {
				t.Fatalf("send: got %v, want the caller's deadline", err)
			}
			if n := len(relay.requests()); n != 1 {
				t.Fatalf("got %d relay calls, want 1", n)
			}
		})
	})
}
