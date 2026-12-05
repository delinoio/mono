// SPDX-License-Identifier: Apache-2.0

package ownsand

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"slices"
	"sync"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/protos/delino/ownsand/v1/ownsandv1connect"
)

// lateEndKind selects how the first relay stream of a scenario ends.
type lateEndKind int

const (
	// lateEndCleanAfterStall serves the frames and the end-of-stream
	// envelope, then blocks the trailing read until the idle timer cancels
	// the attempt and ends the body with a clean EOF, as a body read that was
	// already in progress when the cancellation came. connect-go reads
	// after the end-of-stream envelope to check for trailing bytes, so
	// stream.Err() is nil only for such a read.
	lateEndCleanAfterStall lateEndKind = iota
	// lateEndContextErrorAfterStall blocks the trailing read the same way and
	// then fails it with the context error (the control: the stream already
	// counts as stalled).
	lateEndContextErrorAfterStall
	// lateEndRotation ends the body cleanly at once, as the control plane
	// does at its relay stream limit.
	lateEndRotation
)

// lateEndRelay counts the relay calls of one scenario.
type lateEndRelay struct {
	mu         sync.Mutex
	authorizes int
	streams    int
	// offsets is the offset of every ReadFile request.
	offsets []int64
}

func (r *lateEndRelay) readOffsets() []int64 {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.offsets)
}

func (r *lateEndRelay) counts() (authorizes, streams int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.authorizes, r.streams
}

// trailingBlockBody serves data and then blocks the next read until the
// request context ends. It then returns io.EOF, or the context error when
// release is false.
type trailingBlockBody struct {
	req     *http.Request
	data    []byte
	release bool
}

func (b *trailingBlockBody) Read(p []byte) (int, error) {
	if len(b.data) > 0 {
		n := copy(p, b.data)
		b.data = b.data[n:]
		return n, nil
	}
	<-b.req.Context().Done()
	if b.release {
		return 0, io.EOF
	}
	return 0, b.req.Context().Err()
}

func (b *trailingBlockBody) Close() error { return nil }

// lateEndRoundTrip serves the AuthorizeRelay calls and the relay streams of a
// scenario. Stream n (1-based) gets a body of the given kind that carries data
// while n <= stalled, and the bytes that after returns for
// later streams. onStream, when set, runs for every stream.
func lateEndRoundTrip(t *testing.T, relay *lateEndRelay, kind lateEndKind, stalled int, data []byte, after func(n int, req *http.Request) []byte, onStream func(n int, req *http.Request)) relayReadRoundTripFunc {
	t.Helper()
	grant := lateStallGrant(t)
	return func(req *http.Request) (*http.Response, error) {
		resp := &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Request: req}
		if req.URL.Path == ownsandv1connect.DataPathServiceAuthorizeRelayProcedure {
			_ = req.Body.Close()
			relay.mu.Lock()
			relay.authorizes++
			relay.mu.Unlock()
			resp.Header.Set("Content-Type", "application/proto")
			resp.Body = io.NopCloser(bytes.NewReader(grant))
			return resp, nil
		}
		raw, err := io.ReadAll(req.Body)
		if err != nil {
			return nil, err
		}
		var offset int64
		if req.URL.Path == ownsandv1connect.RelayServiceReadFileProcedure && len(raw) >= 5 {
			var rf ownsandv1.ReadFileRequest
			if err := proto.Unmarshal(raw[5:], &rf); err != nil {
				return nil, err
			}
			offset = rf.GetOffset()
		}
		relay.mu.Lock()
		relay.streams++
		n := relay.streams
		if req.URL.Path == ownsandv1connect.RelayServiceReadFileProcedure {
			relay.offsets = append(relay.offsets, offset)
		}
		relay.mu.Unlock()
		if onStream != nil {
			onStream(n, req)
		}
		resp.Header.Set("Content-Type", "application/connect+proto")
		switch {
		case n > stalled:
			resp.Body = io.NopCloser(bytes.NewReader(after(n, req)))
		case kind == lateEndRotation:
			resp.Body = io.NopCloser(bytes.NewReader(data))
		default:
			resp.Body = &trailingBlockBody{req: req, data: slices.Clone(data), release: kind == lateEndCleanAfterStall}
		}
		return resp, nil
	}
}

// requireGrantPerStream checks that every relay stream of a scenario that ends
// at the recovery window ran on a renewed grant. The grant is renewed before
// the stream starts, and the window can end between the two: the operation
// then asks for one more grant and starts no stream, so the grant count is
// the stream count or one more.
func requireGrantPerStream(t *testing.T, authorizes, streams int) {
	t.Helper()
	if streams < 2 || authorizes < streams || authorizes > streams+1 {
		t.Errorf("streams = %d, AuthorizeRelay calls = %d, want a renewed grant for every stream and at most one grant after the last stream", streams, authorizes)
	}
}

// TestReadFileRelayCleanEndAfterIdleCancel checks that a relay read whose body
// ends cleanly after the idle timer canceled the attempt counts as a stalled
// stream (the grant is renewed and the recovery window stays), while a timely
// clean end is still a routine rotation.
func TestReadFileRelayCleanEndAfterIdleCancel(t *testing.T) {
	t.Parallel()
	accepted := &ownsandv1.ReadFileResponse{Event: &ownsandv1.FileReadEvent{Event: &ownsandv1.FileReadEvent_Accepted{Accepted: &ownsandv1.RequestAccepted{}}}}
	chunk := func(off int64, data string) *ownsandv1.ReadFileResponse {
		return &ownsandv1.ReadFileResponse{Event: &ownsandv1.FileReadEvent{Event: &ownsandv1.FileReadEvent_Chunk{Chunk: &ownsandv1.FileChunk{Offset: off, Data: []byte(data)}}}}
	}
	end := func(size int64) *ownsandv1.ReadFileResponse {
		return &ownsandv1.ReadFileResponse{Event: &ownsandv1.FileReadEvent{Event: &ownsandv1.FileReadEvent_End{End: &ownsandv1.FileReadEnd{SizeBytes: size}}}}
	}
	params := FileReadParams{ReadID: "0192f4b6-7c3a-7def-8abc-0123456789ad", Path: "/file", Offset: 2}

	for _, tc := range []struct {
		name           string
		kind           lateEndKind
		wantAuthorizes int
	}{
		{name: "late_clean_end_after_idle_cancel", kind: lateEndCleanAfterStall, wantAuthorizes: 2},
		{name: "trailing_context_error_control", kind: lateEndContextErrorAfterStall, wantAuthorizes: 2},
		{name: "ordinary_rotation", kind: lateEndRotation, wantAuthorizes: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			relay := &lateEndRelay{}
			rt := lateEndRoundTrip(t, relay, tc.kind, 1,
				connectEnvelopes(t, accepted, chunk(2, "cd")),
				func(int, *http.Request) []byte {
					return connectEnvelopes(t, accepted, chunk(4, "efgh"), end(8))
				},
				nil)
			sandbox := lateStallClient(t, rt)
			var w prefixWriter
			offset, err := sandbox.ReadFileFrom(t.Context(), params, &w)
			if err != nil || offset != 8 {
				t.Fatalf("ReadFileFrom = (%d, %v), want (8, nil)", offset, err)
			}
			if got := w.buf.String(); got != "cdefgh" {
				t.Errorf("delivered %q, want %q", got, "cdefgh")
			}
			if want, offsets := []int64{2, 4}, relay.readOffsets(); !slices.Equal(offsets, want) {
				t.Errorf("relay read offsets = %v, want %v", offsets, want)
			}
			if got, _ := relay.counts(); got != tc.wantAuthorizes {
				t.Errorf("AuthorizeRelay calls = %d, want %d", got, tc.wantAuthorizes)
			}
		})
	}

	t.Run("repeated_stalls_keep_recovery", func(t *testing.T) {
		t.Parallel()
		// Every stream is accepted, delivers nothing and ends cleanly after
		// the idle cancellation. The recovery window must survive the
		// attempts and end the read; a reset after each one would retry
		// forever on the same grant.
		relay := &lateEndRelay{}
		rt := lateEndRoundTrip(t, relay, lateEndCleanAfterStall, 1<<30,
			connectEnvelopes(t, accepted), nil, nil)
		sandbox := lateStallClient(t, rt)
		sandbox.c.timing.recoveryWindow = 300 * time.Millisecond
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		defer cancel()
		var w prefixWriter
		offset, err := sandbox.ReadFileFrom(ctx, params, &w)
		// The window ends the read with its last failure, the stall.
		if !errors.Is(err, errStall) || ctx.Err() != nil {
			t.Fatalf("ReadFileFrom = (%d, %v), want the stall error when the recovery window ends", offset, err)
		}
		if offset != 2 || w.buf.Len() != 0 {
			t.Errorf("offset = %d, delivered %q, want 2 and nothing", offset, w.buf.String())
		}
		offsets := relay.readOffsets()
		for _, off := range offsets {
			if off != 2 {
				t.Fatalf("relay read offsets = %v, want every attempt to ask for offset 2", offsets)
			}
		}
		authorizes, streams := relay.counts()
		requireGrantPerStream(t, authorizes, streams)
	})

	t.Run("caller_cancellation", func(t *testing.T) {
		t.Parallel()
		relay := &lateEndRelay{}
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		rt := lateEndRoundTrip(t, relay, lateEndCleanAfterStall, 1<<30,
			connectEnvelopes(t, accepted), nil,
			func(int, *http.Request) {
				// Cancel the caller before the idle timer fires.
				time.AfterFunc(20*time.Millisecond, cancel)
			})
		sandbox := lateStallClient(t, rt)
		var w prefixWriter
		_, err := sandbox.ReadFileFrom(ctx, params, &w)
		if !errors.Is(err, context.Canceled) || errors.Is(err, errStall) {
			t.Fatalf("ReadFileFrom error = %v, want the caller's cancellation", err)
		}
		if authorizes, streams := relay.counts(); authorizes != 1 || streams != 1 {
			t.Errorf("AuthorizeRelay calls = %d, streams = %d, want 1 and 1", authorizes, streams)
		}
	})
}

// TestExecRelayCleanEndAfterIdleCancel is the Exec and AttachExec counterpart:
// the two calls share execOp.relayAttempt.
func TestExecRelayCleanEndAfterIdleCancel(t *testing.T) {
	t.Parallel()
	const execID = "0192f4b6-7c3a-7def-8abc-0123456789ad"
	acc := &ownsandv1.ExecEvent{Event: &ownsandv1.ExecEvent_Accepted{Accepted: &ownsandv1.RequestAccepted{}}}
	stdout := func(off int64, data string) *ownsandv1.ExecEvent {
		return &ownsandv1.ExecEvent{Event: &ownsandv1.ExecEvent_Stdout{Stdout: &ownsandv1.ExecOutput{Offset: off, Data: []byte(data)}}}
	}
	for _, method := range []string{ownsandv1connect.RelayServiceExecProcedure, ownsandv1connect.RelayServiceAttachExecProcedure} {
		wrap := func(ev *ownsandv1.ExecEvent) proto.Message {
			if method == ownsandv1connect.RelayServiceExecProcedure {
				return &ownsandv1.ExecResponse{Event: ev}
			}
			return &ownsandv1.AttachExecResponse{Event: ev}
		}
		run := func(ctx context.Context, sandbox *Sandbox, out *[]string) (*ExecResult, error) {
			onEvent := func(ev ExecEvent) error {
				if ev.Kind == ExecEventStdout {
					*out = append(*out, string(ev.Data))
				}
				return nil
			}
			if method == ownsandv1connect.RelayServiceExecProcedure {
				return sandbox.Exec(ctx, ExecParams{ExecID: execID, Command: []string{"cmd"}, OnEvent: onEvent})
			}
			return sandbox.AttachExec(ctx, execID, AttachParams{OnEvent: onEvent})
		}
		t.Run(method, func(t *testing.T) {
			t.Parallel()
			for _, tc := range []struct {
				name           string
				kind           lateEndKind
				wantAuthorizes int
			}{
				{name: "late_clean_end_after_idle_cancel", kind: lateEndCleanAfterStall, wantAuthorizes: 2},
				{name: "trailing_context_error_control", kind: lateEndContextErrorAfterStall, wantAuthorizes: 2},
				{name: "ordinary_rotation", kind: lateEndRotation, wantAuthorizes: 1},
			} {
				t.Run(tc.name, func(t *testing.T) {
					t.Parallel()
					relay := &lateEndRelay{}
					rt := lateEndRoundTrip(t, relay, tc.kind, 1,
						connectEnvelopes(t, wrap(acc), wrap(stdout(0, "first"))),
						func(int, *http.Request) []byte {
							return connectEnvelopes(t, wrap(acc), wrap(stdout(5, "second")), wrap(exitedEvent(0)))
						},
						nil)
					sandbox := lateStallClient(t, rt)
					var out []string
					res, err := run(t.Context(), sandbox, &out)
					if err != nil || res == nil || res.ExitCode == nil || *res.ExitCode != 0 {
						t.Fatalf("result = %+v, error = %v, want exit code 0 from the continuation", res, err)
					}
					if want := []string{"first", "second"}; !slices.Equal(out, want) {
						t.Errorf("output = %q, want %q", out, want)
					}
					if got, _ := relay.counts(); got != tc.wantAuthorizes {
						t.Errorf("AuthorizeRelay calls = %d, want %d", got, tc.wantAuthorizes)
					}
				})
			}

			t.Run("repeated_stalls_keep_recovery", func(t *testing.T) {
				t.Parallel()
				relay := &lateEndRelay{}
				rt := lateEndRoundTrip(t, relay, lateEndCleanAfterStall, 1<<30,
					connectEnvelopes(t, wrap(acc)), nil, nil)
				sandbox := lateStallClient(t, rt)
				sandbox.c.timing.recoveryWindow = 300 * time.Millisecond
				ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
				defer cancel()
				var out []string
				res, err := run(ctx, sandbox, &out)
				// The window ends the operation with its last failure, the stall.
				if !errors.Is(err, errStall) || ctx.Err() != nil {
					t.Fatalf("result = %+v, error = %v, want the stall error when the recovery window ends", res, err)
				}
				authorizes, streams := relay.counts()
				requireGrantPerStream(t, authorizes, streams)
			})

			t.Run("caller_cancellation", func(t *testing.T) {
				t.Parallel()
				relay := &lateEndRelay{}
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				rt := lateEndRoundTrip(t, relay, lateEndCleanAfterStall, 1<<30,
					connectEnvelopes(t, wrap(acc)), nil,
					func(int, *http.Request) {
						time.AfterFunc(20*time.Millisecond, cancel)
					})
				sandbox := lateStallClient(t, rt)
				var out []string
				_, err := run(ctx, sandbox, &out)
				if !errors.Is(err, context.Canceled) || errors.Is(err, errStall) {
					t.Fatalf("error = %v, want the caller's cancellation", err)
				}
				if authorizes, streams := relay.counts(); authorizes != 1 || streams != 1 {
					t.Errorf("AuthorizeRelay calls = %d, streams = %d, want 1 and 1", authorizes, streams)
				}
			})
		})
	}
}
