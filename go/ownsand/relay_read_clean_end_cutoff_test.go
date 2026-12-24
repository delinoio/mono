// SPDX-License-Identifier: Apache-2.0

package ownsand

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect"

	"github.com/delinoio/mono/go/ownsand/relaybinding"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/protos/delino/ownsand/v1/ownsandv1connect"
)

// cleanEndBody serves data, runs onEnd just before it reports the end of the
// body, and then returns io.EOF. connect-go reads past the end-of-stream
// envelope, so onEnd runs after the receive loop saw the last frame and
// before Receive reports the end of the stream.
type cleanEndBody struct {
	data  []byte
	onEnd func()
	ended bool
}

func (b *cleanEndBody) Read(p []byte) (int, error) {
	if len(b.data) > 0 {
		n := copy(p, b.data)
		b.data = b.data[n:]
		return n, nil
	}
	if !b.ended {
		b.ended = true
		if b.onEnd != nil {
			b.onEnd()
		}
	}
	return 0, io.EOF
}

func (b *cleanEndBody) Close() error { return nil }

// cleanEndRelay is the scripted relay of the read scenarios below. Its first
// ReadFile stream fails with the unavailable status of firstRelayFailure; the
// stream n >= 2 is built by stream.
type cleanEndRelay struct {
	mu             sync.Mutex
	streams        int
	authorizations int
	// onReauthorize, when set, runs inside the second AuthorizeRelay call.
	// That is the call that renews the discarded grant after the first
	// stream failed, so it is the last step before the SDK reads the recovery
	// cutoff for the continuation.
	onReauthorize func()
}

// authorized counts one AuthorizeRelay call and runs onReauthorize for the
// call that follows the first failure.
func (r *cleanEndRelay) authorized() {
	r.mu.Lock()
	r.authorizations++
	run := r.authorizations == 2 && r.onReauthorize != nil
	r.mu.Unlock()
	if run {
		r.onReauthorize()
	}
}

// continuationWindow is the length of the window that the timer_cause_recorded
// scenarios restart at the continuation. The timer needs a window that is
// short, because the scenario waits for it to end the continuation. The window
// must also be long enough to outlast the path from the restart to the first
// request of the continuation: the SDK computes the cutoff, arms the timer
// and builds the request on the goroutines of a host that other work can
// load. A window that ends before that request starts makes the SDK open no
// continuation, and the scenario sees one relay stream.
const continuationWindow = 200 * time.Millisecond

// restartWindowAtContinuation makes rec a window of the given length that
// starts when the SDK renews the grant for the first continuation. The
// window of a recovery starts at the first failure, and a loaded host can
// delay the continuation until a short window has ended: the SDK then starts
// no continuation. The scenario needs a continuation that the local timer
// ends, so the window starts at the last step before the continuation, the
// cutoff of the continuation is still the full window away, and the rest of
// the scenario is unchanged.
func (r *cleanEndRelay) restartWindowAtContinuation(rec *recovery, window time.Duration) {
	r.onReauthorize = func() {
		rec.mu.Lock()
		defer rec.mu.Unlock()
		rec.window = window
		rec.used = 0
		rec.running = time.Now()
	}
}

func (r *cleanEndRelay) count() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.streams
}

// cleanEndOp builds a readOp on a scripted relay. stream returns the body of
// ReadFile stream n (n >= 2) and may change the state of rec or cancel the
// caller as the SDK reads that stream.
func cleanEndOp(t *testing.T, rec *recovery, relay *cleanEndRelay, w io.Writer, stream func(n int, req *http.Request) io.ReadCloser) *readOp {
	t.Helper()
	grant := lateStallGrant(t)
	failure := connectErrorEnvelope(t, connect.CodeUnavailable, firstRelayFailure)
	rt := relayReadRoundTripFunc(func(req *http.Request) (*http.Response, error) {
		resp := &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Request: req}
		if req.URL.Path == ownsandv1connect.DataPathServiceAuthorizeRelayProcedure {
			_ = req.Body.Close()
			relay.authorized()
			resp.Header.Set("Content-Type", "application/proto")
			resp.Body = io.NopCloser(bytes.NewReader(grant))
			return resp, nil
		}
		_ = req.Body.Close()
		relay.mu.Lock()
		relay.streams++
		n := relay.streams
		relay.mu.Unlock()
		resp.Header.Set("Content-Type", "application/connect+proto")
		if n == 1 {
			resp.Body = io.NopCloser(bytes.NewReader(failure))
			return resp, nil
		}
		resp.Body = stream(n, req)
		return resp, nil
	})
	sandbox := lateStallClient(t, rt)
	// Keep the idle timer out of the scenarios: only the recovery window ends
	// an attempt.
	sandbox.c.timing.streamStall = time.Minute
	id := "0192f4b6-7c3a-7def-8abc-0123456789ad"
	req := &ownsandv1.ReadFileRequest{OrganizationId: sandbox.org, SandboxId: sandbox.id, ReadId: id, Path: "/file", BindingSalt: make([]byte, 32)}
	return &readOp{
		s: sandbox, base: req, w: w, rec: rec,
		grant: newRelayGrant(sandbox, ownsandv1.RelayOperationKind_RELAY_OPERATION_KIND_READ_FILE, id, relaybinding.ReadFileDigest(req)),
	}
}

// connectErrorEnvelope is the end-of-stream envelope of a failed Connect
// server stream.
func connectErrorEnvelope(t *testing.T, code connect.Code, message string) []byte {
	t.Helper()
	body := []byte(`{"error":{"code":"` + code.String() + `","message":"` + message + `"}}`)
	wire := []byte{0x02, byte(len(body) >> 24), byte(len(body) >> 16), byte(len(body) >> 8), byte(len(body))}
	return append(wire, body...)
}

// expireRecovery moves the recovery clock to the end of its window.
func expireRecovery(rec *recovery) {
	rec.mu.Lock()
	defer rec.mu.Unlock()
	rec.used = rec.window
}

// requireFirstFailureAtWindow checks that a read that ended at its recovery
// window reports the failure that started the recovery, not the
// unaccepted end of the last stream.
func requireFirstFailureAtWindow(t *testing.T, err error) {
	t.Helper()
	var dp *DataPathError
	var prior *connect.Error
	if !errors.As(err, &dp) || !errors.Is(err, errRecoveryDeadline) ||
		!errors.As(err, &prior) || prior.Code() != connect.CodeUnavailable || prior.Message() != firstRelayFailure {
		t.Errorf("want the recovery deadline wrapping the first relay failure in a DataPathError, got %v", err)
	}
	if errors.Is(err, errNotAccepted) {
		t.Errorf("the end of the unaccepted stream replaced the first failure: %v", err)
	}
}

// TestReadFileRelayCleanEndAtCutoffKeepsFirstFailure checks that a clean end of
// a relay continuation that the agent never accepted keeps the failure that
// started the recovery when the end comes at the recovery cutoff. The end used
// to become errNotAccepted and replace that failure.
func TestReadFileRelayCleanEndAtCutoffKeepsFirstFailure(t *testing.T) {
	t.Parallel()
	// A stream without frames: only the end-of-stream envelope.
	end := connectEnvelopes(t)

	t.Run("local_timer_pending", func(t *testing.T) {
		t.Parallel()
		// The window is long, so the local timer is still pending when the
		// clock reaches the cutoff during the stream.
		rec := newRecovery(time.Minute)
		relay := &cleanEndRelay{}
		var w prefixWriter
		op := cleanEndOp(t, rec, relay, &w, func(int, *http.Request) io.ReadCloser {
			return &cleanEndBody{data: end, onEnd: func() { expireRecovery(rec) }}
		})
		ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
		defer cancel()
		offset, err := op.run(ctx)
		requireFirstFailureAtWindow(t, err)
		if offset != 0 || w.calls != 0 {
			t.Errorf("offset = %d, writer calls = %d, want none", offset, w.calls)
		}
		if streams := relay.count(); streams != 2 {
			t.Errorf("relay streams = %d, want the failed stream and one continuation", streams)
		}
	})

	t.Run("timer_cause_recorded", func(t *testing.T) {
		t.Parallel()
		// The window is short at the continuation. The local timer ends the
		// attempt context with the recovery deadline cause, and the body
		// still ends cleanly, as a read that was already in progress.
		rec := newRecovery(time.Minute)
		relay := &cleanEndRelay{}
		relay.restartWindowAtContinuation(rec, continuationWindow)
		var w prefixWriter
		op := cleanEndOp(t, rec, relay, &w, func(_ int, req *http.Request) io.ReadCloser {
			return &cleanEndBody{data: end, onEnd: func() {
				<-req.Context().Done()
				if cause := context.Cause(req.Context()); !errors.Is(cause, errRecoveryDeadline) {
					t.Errorf("attempt cancellation cause = %v, want the recovery deadline", cause)
				}
			}}
		})
		ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
		defer cancel()
		offset, err := op.run(ctx)
		requireFirstFailureAtWindow(t, err)
		if offset != 0 || w.calls != 0 {
			t.Errorf("offset = %d, writer calls = %d, want none", offset, w.calls)
		}
		if streams := relay.count(); streams != 2 {
			t.Errorf("relay streams = %d, want the failed stream and one continuation", streams)
		}
	})

	t.Run("caller_cancellation_at_cutoff", func(t *testing.T) {
		t.Parallel()
		// The caller's cancellation has precedence over the window end.
		rec := newRecovery(time.Minute)
		relay := &cleanEndRelay{}
		ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
		defer cancel()
		var w prefixWriter
		op := cleanEndOp(t, rec, relay, &w, func(int, *http.Request) io.ReadCloser {
			return &cleanEndBody{data: end, onEnd: func() {
				expireRecovery(rec)
				cancel()
			}}
		})
		_, err := op.run(ctx)
		if !errors.Is(err, context.Canceled) || errors.Is(err, errRecoveryDeadline) || errors.Is(err, errNotAccepted) {
			t.Errorf("error = %v, want the caller's cancellation", err)
		}
		if streams := relay.count(); streams != 2 {
			t.Errorf("relay streams = %d, want the failed stream and one continuation", streams)
		}
	})

	t.Run("live_time_control", func(t *testing.T) {
		t.Parallel()
		// With time left in the window, the clean end of an unaccepted
		// continuation stays a retry: the next continuation completes the read.
		rec := newRecovery(time.Minute)
		relay := &cleanEndRelay{}
		accepted := &ownsandv1.ReadFileResponse{Event: &ownsandv1.FileReadEvent{Event: &ownsandv1.FileReadEvent_Accepted{Accepted: &ownsandv1.RequestAccepted{}}}}
		chunk := &ownsandv1.ReadFileResponse{Event: &ownsandv1.FileReadEvent{Event: &ownsandv1.FileReadEvent_Chunk{Chunk: &ownsandv1.FileChunk{Data: []byte("abcd")}}}}
		fin := &ownsandv1.ReadFileResponse{Event: &ownsandv1.FileReadEvent{Event: &ownsandv1.FileReadEvent_End{End: &ownsandv1.FileReadEnd{SizeBytes: 4}}}}
		var w prefixWriter
		op := cleanEndOp(t, rec, relay, &w, func(n int, _ *http.Request) io.ReadCloser {
			if n == 2 {
				return &cleanEndBody{data: end}
			}
			return &cleanEndBody{data: connectEnvelopes(t, accepted, chunk, fin)}
		})
		ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
		defer cancel()
		offset, err := op.run(ctx)
		if err != nil || offset != 4 || w.buf.String() != "abcd" {
			t.Fatalf("read = (%d, %q, %v), want (4, \"abcd\", nil)", offset, w.buf.String(), err)
		}
		if streams := relay.count(); streams != 3 {
			t.Errorf("relay streams = %d, want 3", streams)
		}
	})
}
