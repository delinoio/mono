// SPDX-License-Identifier: FSL-1.1-ALv2

package api

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/protos/delino/ownsand/v1/ownsandv1connect"
	"github.com/delinoio/mono/servers/ownsand-api/internal/auth"
	"github.com/delinoio/mono/servers/ownsand-api/internal/billing"
)

const statusWriteOrg = "0190f3a4-0000-7000-8000-0000000000aa"

// usageEvent is one Add call of the in-memory usage recorder.
type usageEvent struct {
	org      string
	meter    ownsandv1.BillingMeter
	at       time.Time
	quantity int64
}

type memoryUsage struct {
	mu     sync.Mutex
	events []usageEvent
}

func (u *memoryUsage) Add(org string, meter ownsandv1.BillingMeter, at time.Time, quantity int64) {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.events = append(u.events, usageEvent{org, meter, at, quantity})
}

// total returns the summed quantity of the meter and the number of events.
func (u *memoryUsage) total(meter ownsandv1.BillingMeter) (sum int64, events int) {
	u.mu.Lock()
	defer u.mu.Unlock()
	for _, e := range u.events {
		if e.meter == meter {
			sum += e.quantity
			events++
		}
	}
	return sum, events
}

func (u *memoryUsage) callEvents() []usageEvent {
	u.mu.Lock()
	defer u.mu.Unlock()
	var out []usageEvent
	for _, e := range u.events {
		if e.meter == ownsandv1.BillingMeter_BILLING_METER_CLASS_B_RPC || e.meter == ownsandv1.BillingMeter_BILLING_METER_CLASS_A_RPC {
			out = append(out, e)
		}
	}
	return out
}

// statusWriteAuth stands in for the authentication interceptor: it stores an
// API key principal in the RPC fields, as the real one does.
type statusWriteAuth struct{}

func (statusWriteAuth) WrapUnary(next connect.UnaryFunc) connect.UnaryFunc { return next }

func (statusWriteAuth) WrapStreamingClient(next connect.StreamingClientFunc) connect.StreamingClientFunc {
	return next
}

func (statusWriteAuth) WrapStreamingHandler(next connect.StreamingHandlerFunc) connect.StreamingHandlerFunc {
	return func(ctx context.Context, conn connect.StreamingHandlerConn) error {
		if info := rpcInfoFrom(ctx); info != nil {
			info.mu.Lock()
			info.principal = auth.Principal{Kind: ownsandv1.PrincipalKind_PRINCIPAL_KIND_API_KEY, ID: "key-1"}
			info.mu.Unlock()
		}
		return next(ctx, conn)
	}
}

// statusWriteRelay serves ReadFile like the relay handler does after the
// request matched its grant: it starts the egress meter, authorizes the
// organization, sends chunks and returns the configured result.
type statusWriteRelay struct {
	ownsandv1connect.UnimplementedRelayServiceHandler
	chunks int
	result error
}

func (h statusWriteRelay) ReadFile(ctx context.Context, _ *connect.Request[ownsandv1.ReadFileRequest], stream *connect.ServerStream[ownsandv1.ReadFileResponse]) error {
	setRPCOrganization(ctx, statusWriteOrg)
	startRelayEgress(ctx, statusWriteOrg)
	for range h.chunks {
		event := &ownsandv1.FileReadEvent{Event: &ownsandv1.FileReadEvent_Chunk{Chunk: &ownsandv1.FileChunk{Data: []byte("relay bytes")}}}
		if err := stream.Send(&ownsandv1.ReadFileResponse{Event: event}); err != nil {
			return err
		}
	}
	return h.result
}

// statusWriter records every write of the response and can fail the writes of
// the end-of-stream envelope: its five-byte prefix and its message.
type statusWriter struct {
	header http.Header
	// beforeEnd runs before the writer handles the first write of the
	// end-of-stream envelope.
	beforeEnd func()
	// failPrefix fails the prefix write of the end-of-stream envelope.
	failPrefix error
	// failBody fails the message write of the end-of-stream envelope after
	// it wrote partial bytes of it.
	failBody error
	partial  int

	mu       sync.Mutex
	written  int
	inEnd    bool
	endBytes int
}

func (w *statusWriter) Header() http.Header {
	if w.header == nil {
		w.header = http.Header{}
	}
	return w.header
}

func (w *statusWriter) WriteHeader(int) {}

func (w *statusWriter) Flush() {}

func (w *statusWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.inEnd {
		w.inEnd = false
		if w.failBody != nil {
			n := min(w.partial, len(p))
			w.written += n
			w.endBytes += n
			return n, w.failBody
		}
	} else if len(p) == 5 && p[0]&connectEndStreamFlag != 0 {
		if w.beforeEnd != nil {
			w.beforeEnd()
		}
		if w.failPrefix != nil {
			return 0, w.failPrefix
		}
		w.inEnd = true
		w.endBytes += len(p)
	}
	w.written += len(p)
	return len(p), nil
}

func (w *statusWriter) bytesWritten() int {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.written
}

type statusWriteFixture struct {
	usage *memoryUsage
	logs  *bytes.Buffer
	clock *fixtureClock
	svc   *Service
}

type fixtureClock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *fixtureClock) now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *fixtureClock) set(t time.Time) {
	c.mu.Lock()
	c.t = t
	c.mu.Unlock()
}

func newStatusWriteFixture() *statusWriteFixture {
	f := &statusWriteFixture{usage: &memoryUsage{}, logs: &bytes.Buffer{}, clock: &fixtureClock{t: time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)}}
	f.svc = &Service{Logger: slog.New(slog.NewJSONHandler(&lockedWriter{w: f.logs}, nil)), Now: f.clock.now, Usage: f.usage}
	return f
}

type lockedWriter struct {
	mu sync.Mutex
	w  io.Writer
}

func (l *lockedWriter) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.w.Write(p)
}

// serve sends one ReadFile request through the production interceptor order
// (logging, metering, authentication) and the egress meter, and returns after
// the handler ended.
func (f *statusWriteFixture) serve(t *testing.T, ctx context.Context, relay statusWriteRelay, w http.ResponseWriter, contentType string) {
	t.Helper()
	interceptors := []connect.Interceptor{
		&logInterceptor{logger: f.svc.Logger, now: f.svc.Now},
		&meterInterceptor{s: f.svc},
		statusWriteAuth{},
	}
	_, handler := ownsandv1connect.NewRelayServiceHandler(relay, connect.WithInterceptors(interceptors...))
	plane := &DataPlane{S: f.svc}

	msg, err := proto.Marshal(&ownsandv1.ReadFileRequest{})
	if err != nil {
		t.Fatal(err)
	}
	body := make([]byte, 5, 5+len(msg))
	binary.BigEndian.PutUint32(body[1:], uint32(len(msg)))
	body = append(body, msg...)
	req := httptest.NewRequest(http.MethodPost, ownsandv1connect.RelayServiceReadFileProcedure, bytes.NewReader(body)).WithContext(ctx)
	req.Header.Set("Content-Type", contentType)
	plane.MeterRelayEgress(handler).ServeHTTP(w, req)
}

func (f *statusWriteFixture) classA(t *testing.T) []usageEvent {
	t.Helper()
	if _, n := f.usage.total(ownsandv1.BillingMeter_BILLING_METER_CLASS_B_RPC); n != 0 {
		t.Fatalf("the relay call counted in Class B %d times", n)
	}
	return f.usage.callEvents()
}

func (f *statusWriteFixture) egress() int64 {
	sum, _ := f.usage.total(ownsandv1.BillingMeter_BILLING_METER_RELAY_EGRESS)
	return sum
}

func TestRelayStatusWriteMetering(t *testing.T) {
	t.Parallel()
	const connectProto = "application/connect+proto"
	// The class of a relay server stream follows the billing classification.
	if m, billed := billing.ClassifyRPC(ownsandv1connect.RelayServiceReadFileProcedure).Meter(); !billed || m != ownsandv1.BillingMeter_BILLING_METER_CLASS_A_RPC {
		t.Fatalf("ReadFile class = %v, billed %v, want Class A", m, billed)
	}

	t.Run("complete OK status counts once at the completion time", func(t *testing.T) {
		t.Parallel()
		f := newStatusWriteFixture()
		completion := f.clock.now().Add(3 * time.Minute)
		w := &statusWriter{beforeEnd: func() { f.clock.set(completion) }}
		f.serve(t, t.Context(), statusWriteRelay{chunks: 2}, w, connectProto)
		calls := f.classA(t)
		if len(calls) != 1 || calls[0].org != statusWriteOrg || calls[0].quantity != 1 {
			t.Fatalf("calls = %+v, want one Class A call for %s", calls, statusWriteOrg)
		}
		if !calls[0].at.Equal(completion) {
			t.Fatalf("call time = %v, want the completion time %v", calls[0].at, completion)
		}
		if got := f.egress(); got != int64(w.bytesWritten()) {
			t.Fatalf("egress = %d, want every written byte %d", got, w.bytesWritten())
		}
		if strings.Contains(f.logs.String(), "billing_rpc_not_counted_status_write_incomplete") {
			t.Fatalf("a counted call logged an uncounted record: %s", f.logs.String())
		}
	})

	t.Run("failed end-of-stream prefix write counts no call", func(t *testing.T) {
		t.Parallel()
		f := newStatusWriteFixture()
		w := &statusWriter{failPrefix: errors.New("broken pipe")}
		f.serve(t, t.Context(), statusWriteRelay{chunks: 2}, w, connectProto)
		if calls := f.classA(t); len(calls) != 0 {
			t.Fatalf("calls = %+v, want none", calls)
		}
		if f.egress() == 0 || f.egress() != int64(w.bytesWritten()) {
			t.Fatalf("egress = %d, want the %d bytes written before the failure", f.egress(), w.bytesWritten())
		}
		if !strings.Contains(f.logs.String(), "billing_rpc_not_counted_status_write_incomplete") {
			t.Fatalf("no uncounted record in the logs: %s", f.logs.String())
		}
	})

	for _, partial := range []int{0, 1} {
		name := "failed end-of-stream message write counts no call"
		if partial > 0 {
			name += " and keeps the positive partial bytes"
		}
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newStatusWriteFixture()
			w := &statusWriter{failBody: errors.New("broken pipe"), partial: partial}
			f.serve(t, t.Context(), statusWriteRelay{chunks: 2}, w, connectProto)
			if calls := f.classA(t); len(calls) != 0 {
				t.Fatalf("calls = %+v, want none", calls)
			}
			// The prefix of the end-of-stream envelope and the partial bytes
			// of its message count as egress.
			if want := int64(w.bytesWritten()); f.egress() != want || w.endBytes != 5+partial {
				t.Fatalf("egress = %d (end-of-stream bytes %d), want %d (end-of-stream bytes %d)", f.egress(), w.endBytes, want, 5+partial)
			}
		})
	}

	t.Run("caller cancellation at the terminal write counts no call", func(t *testing.T) {
		t.Parallel()
		f := newStatusWriteFixture()
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		w := &statusWriter{beforeEnd: cancel, failPrefix: context.Canceled}
		f.serve(t, ctx, statusWriteRelay{chunks: 1}, w, connectProto)
		if calls := f.classA(t); len(calls) != 0 {
			t.Fatalf("calls = %+v, want none", calls)
		}
	})

	t.Run("non-OK terminal status counts no call", func(t *testing.T) {
		t.Parallel()
		f := newStatusWriteFixture()
		w := &statusWriter{}
		f.serve(t, t.Context(), statusWriteRelay{chunks: 1, result: connect.NewError(connect.CodeInternal, errors.New("agent failed"))}, w, connectProto)
		if calls := f.classA(t); len(calls) != 0 {
			t.Fatalf("calls = %+v, want none", calls)
		}
		if f.egress() != int64(w.bytesWritten()) {
			t.Fatalf("egress = %d, want every written byte %d, including the error status", f.egress(), w.bytesWritten())
		}
		// No call was held, so no uncounted record either.
		if strings.Contains(f.logs.String(), "billing_rpc_not_counted_status_write_incomplete") {
			t.Fatalf("a non-OK call logged an uncounted record: %s", f.logs.String())
		}
	})

	t.Run("canceled terminal status counts no call", func(t *testing.T) {
		t.Parallel()
		f := newStatusWriteFixture()
		w := &statusWriter{}
		f.serve(t, t.Context(), statusWriteRelay{chunks: 1, result: connect.NewError(connect.CodeCanceled, context.Canceled)}, w, connectProto)
		if calls := f.classA(t); len(calls) != 0 {
			t.Fatalf("calls = %+v, want none", calls)
		}
	})
}

// TestRelayStatusWriteMeteringKeepsOtherProtocols checks that only a
// server-streaming relay call over the Connect protocol waits for the status
// write: the gRPC protocols still count when the handler returns OK.
func TestRelayStatusWriteMeteringKeepsOtherProtocols(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name        string
		contentType string
		streamType  connect.StreamType
		egress      bool
		wantNow     int
	}{
		{"connect server stream", "application/connect+proto", connect.StreamTypeServer, true, 0},
		{"connect json server stream", "application/connect+json", connect.StreamTypeServer, true, 0},
		{"grpc server stream", "application/grpc", connect.StreamTypeServer, true, 1},
		{"grpc-web server stream", "application/grpc-web+proto", connect.StreamTypeServer, true, 1},
		{"connect server stream without the egress meter", "application/connect+proto", connect.StreamTypeServer, false, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newStatusWriteFixture()
			ctx := context.WithValue(t.Context(), rpcInfoKey{}, &rpcInfo{
				principal:      auth.Principal{Kind: ownsandv1.PrincipalKind_PRINCIPAL_KIND_API_KEY, ID: "key-1"},
				organizationID: statusWriteOrg,
			})
			egress := &relayEgress{s: f.svc}
			if tc.egress {
				ctx = context.WithValue(ctx, relayEgressKey{}, egress)
			}
			conn := headerStreamConn{
				header: http.Header{"Content-Type": {tc.contentType}},
				spec:   connect.Spec{StreamType: tc.streamType, Procedure: ownsandv1connect.RelayServiceReadFileProcedure},
			}
			handler := (&meterInterceptor{s: f.svc}).WrapStreamingHandler(func(context.Context, connect.StreamingHandlerConn) error { return nil })
			if err := handler(ctx, conn); err != nil {
				t.Fatal(err)
			}
			if got := len(f.classA(t)); got != tc.wantNow {
				t.Fatalf("calls counted at the handler result = %d, want %d", got, tc.wantNow)
			}
			// A held call counts only at the end of the stream.
			if held := egress.unresolved(); (held != nil) != (tc.wantNow == 0) {
				t.Fatalf("held call = %+v, want held %v", held, tc.wantNow == 0)
			}
		})
	}
}

type headerStreamConn struct {
	connect.StreamingHandlerConn
	header http.Header
	spec   connect.Spec
}

func (c headerStreamConn) Spec() connect.Spec         { return c.spec }
func (c headerStreamConn) RequestHeader() http.Header { return c.header }

// TestConnectEnvelopeScanner checks the envelope boundaries for every split of
// the written bytes.
func TestConnectEnvelopeScanner(t *testing.T) {
	t.Parallel()
	envelope := func(flags byte, n int) []byte {
		b := make([]byte, 5+n)
		b[0] = flags
		binary.BigEndian.PutUint32(b[1:], uint32(n))
		return b
	}
	stream := slicesConcat(envelope(0, 7), envelope(0, 0), envelope(connectEndStreamFlag, 2))
	// Cut the stream into every pair of chunks and into single bytes.
	for cut := 0; cut <= len(stream); cut++ {
		var s connectEnvelopeScanner
		first := s.scan(stream[:cut])
		second := s.scan(stream[cut:])
		if first && second {
			t.Fatalf("cut %d: two end-of-stream envelopes", cut)
		}
		if got, want := first || second, true; got != want {
			t.Fatalf("cut %d: no end-of-stream envelope", cut)
		}
		// The end-of-stream envelope completes only with its last byte.
		if cut < len(stream) && first {
			t.Fatalf("cut %d: completed before the last byte", cut)
		}
	}
	var s connectEnvelopeScanner
	for i, b := range stream {
		if done := s.scan([]byte{b}); done != (i == len(stream)-1) {
			t.Fatalf("byte %d: done = %v", i, done)
		}
	}
	// Data envelopes never complete the end of stream, even one with the
	// compressed flag.
	var data connectEnvelopeScanner
	if data.scan(slicesConcat(envelope(0, 3), envelope(1, 4))) {
		t.Fatal("data envelopes completed an end of stream")
	}
}

func slicesConcat(parts ...[]byte) []byte {
	var out []byte
	for _, p := range parts {
		out = append(out, p...)
	}
	return out
}
