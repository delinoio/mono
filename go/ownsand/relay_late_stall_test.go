// SPDX-License-Identifier: Apache-2.0

package ownsand

import (
	"bytes"
	"encoding/binary"
	"io"
	"net/http"
	"slices"
	"sync"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/durationpb"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/protos/delino/ownsand/v1/ownsandv1connect"
)

// lateStallBody serves the frames of one relay stream. After head it blocks
// like a stalled connection until the request context ends. When release is
// true it then returns tail successfully, as a body read that was already in
// progress when the idle timer cancelled the attempt. head must end with the
// 5-byte envelope header of the first frame in tail, so that the blocked read
// is the read of that frame's payload.
type lateStallBody struct {
	req     *http.Request
	head    []byte
	tail    []byte
	release bool
	blocked bool
	mu      sync.Mutex
}

func (b *lateStallBody) Read(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if len(b.head) > 0 {
		n := copy(p, b.head)
		b.head = b.head[n:]
		return n, nil
	}
	if !b.blocked {
		b.blocked = true
		<-b.req.Context().Done()
		if !b.release {
			return 0, b.req.Context().Err()
		}
	}
	if len(b.tail) == 0 {
		return 0, io.EOF
	}
	n := copy(p, b.tail)
	b.tail = b.tail[n:]
	return n, nil
}

// newLateStallBody builds a body from the frames before the stall and the
// wire bytes of the late frames.
func newLateStallBody(req *http.Request, head, tail []byte, release bool) *lateStallBody {
	return &lateStallBody{req: req, head: append(slices.Clone(head), tail[:5]...), tail: tail[5:], release: release}
}

func (b *lateStallBody) Close() error { return nil }

// connectEnvelopes encodes msgs as Connect streaming envelopes followed by the
// empty end-of-stream envelope.
func connectEnvelopes(t *testing.T, msgs ...proto.Message) []byte {
	t.Helper()
	var wire []byte
	for _, m := range msgs {
		payload, err := proto.Marshal(m)
		if err != nil {
			t.Fatal(err)
		}
		wire = binary.BigEndian.AppendUint32(append(wire, 0), uint32(len(payload)))
		wire = append(wire, payload...)
	}
	return append(wire, 0x02, 0, 0, 0, 2, '{', '}')
}

// connectEnvelopesOpen is connectEnvelopes without the end-of-stream envelope.
func connectEnvelopesOpen(t *testing.T, msgs ...proto.Message) []byte {
	t.Helper()
	wire := connectEnvelopes(t, msgs...)
	return wire[:len(wire)-7]
}

func lateStallClient(t *testing.T, rt http.RoundTripper) *Sandbox {
	t.Helper()
	client, err := New(Options{
		BaseURL:        "http://ownsand.test",
		APIKey:         "test-key",
		OrganizationID: "0192f4b6-7c3a-7def-8abc-0123456789ab",
		HTTPClient:     &http.Client{Transport: rt},
		Transport:      TransportRelay,
	})
	if err != nil {
		t.Fatal(err)
	}
	client.timing = testTiming()
	client.timing.streamStall = 100 * time.Millisecond
	sandbox, err := client.Sandbox("", "0192f4b6-7c3a-7def-8abc-0123456789ac")
	if err != nil {
		t.Fatal(err)
	}
	return sandbox
}

func lateStallGrant(t *testing.T) []byte {
	t.Helper()
	grant, err := proto.Marshal(&ownsandv1.AuthorizeRelayResponse{GrantId: "test-grant", ExpiresIn: durationpb.New(15 * time.Minute)})
	if err != nil {
		t.Fatal(err)
	}
	return grant
}

// TestReadFileRelayLateFrameAfterStall checks that a frame returned by a read
// that was already in progress when the idle timer cancelled the attempt is
// not delivered: the read resumes from the last delivered offset instead.
func TestReadFileRelayLateFrameAfterStall(t *testing.T) {
	t.Parallel()
	accepted := &ownsandv1.ReadFileResponse{Event: &ownsandv1.FileReadEvent{Event: &ownsandv1.FileReadEvent_Accepted{Accepted: &ownsandv1.RequestAccepted{}}}}
	chunk := func(off int64, data string) *ownsandv1.ReadFileResponse {
		return &ownsandv1.ReadFileResponse{Event: &ownsandv1.FileReadEvent{Event: &ownsandv1.FileReadEvent_Chunk{Chunk: &ownsandv1.FileChunk{Offset: off, Data: []byte(data)}}}}
	}
	end := func(size int64) *ownsandv1.ReadFileResponse {
		return &ownsandv1.ReadFileResponse{Event: &ownsandv1.FileReadEvent{Event: &ownsandv1.FileReadEvent_End{End: &ownsandv1.FileReadEnd{SizeBytes: size}}}}
	}
	for _, tc := range []struct {
		name string
		// lateRelease controls whether the stalled read still succeeds after
		// the attempt context ended.
		lateRelease bool
	}{
		{name: "late_frame_after_idle_cancel", lateRelease: true},
		{name: "stalled_read_fails_control", lateRelease: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			grant := lateStallGrant(t)
			var mu sync.Mutex
			var reads int
			var offsets []int64
			rt := relayReadRoundTripFunc(func(req *http.Request) (*http.Response, error) {
				resp := &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Request: req}
				if req.URL.Path == ownsandv1connect.DataPathServiceAuthorizeRelayProcedure {
					_ = req.Body.Close()
					resp.Header.Set("Content-Type", "application/proto")
					resp.Body = io.NopCloser(bytes.NewReader(grant))
					return resp, nil
				}
				raw, err := io.ReadAll(req.Body)
				if err != nil {
					return nil, err
				}
				var rf ownsandv1.ReadFileRequest
				if len(raw) >= 5 {
					if err := proto.Unmarshal(raw[5:], &rf); err != nil {
						return nil, err
					}
				}
				mu.Lock()
				reads++
				n := reads
				offsets = append(offsets, rf.GetOffset())
				mu.Unlock()
				resp.Header.Set("Content-Type", "application/connect+proto")
				if n == 1 {
					resp.Body = newLateStallBody(req,
						connectEnvelopesOpen(t, accepted, chunk(2, "cd")),
						connectEnvelopes(t, chunk(4, "LATE"), end(8)),
						tc.lateRelease)
				} else {
					resp.Body = io.NopCloser(bytes.NewReader(connectEnvelopes(t, accepted, chunk(4, "efgh"), end(8))))
				}
				return resp, nil
			})
			sandbox := lateStallClient(t, rt)
			var w prefixWriter
			offset, err := sandbox.ReadFileFrom(t.Context(), FileReadParams{
				ReadID: "0192f4b6-7c3a-7def-8abc-0123456789ad",
				Path:   "/file",
				Offset: 2,
			}, &w)
			if err != nil || offset != 8 {
				t.Fatalf("ReadFileFrom = (%d, %v), want (8, nil)", offset, err)
			}
			if got := w.buf.String(); got != "cdefgh" {
				t.Errorf("delivered %q, want %q (late frame must be discarded)", got, "cdefgh")
			}
			mu.Lock()
			defer mu.Unlock()
			if want := []int64{2, 4}; !slices.Equal(offsets, want) {
				t.Errorf("relay read offsets = %v, want %v (resume from the last delivered offset)", offsets, want)
			}
		})
	}
}

// TestExecRelayLateFrameAfterStall is the exec counterpart: a late output
// frame and terminal result of a canceled attempt are discarded, and the
// attach continuation delivers the output and the result.
func TestExecRelayLateFrameAfterStall(t *testing.T) {
	t.Parallel()
	const execID = "0192f4b6-7c3a-7def-8abc-0123456789ad"
	for _, method := range []string{ownsandv1connect.RelayServiceExecProcedure, ownsandv1connect.RelayServiceAttachExecProcedure} {
		t.Run(method, func(t *testing.T) {
			t.Parallel()
			wrap := func(ev *ownsandv1.ExecEvent) proto.Message {
				if method == ownsandv1connect.RelayServiceExecProcedure {
					return &ownsandv1.ExecResponse{Event: ev}
				}
				return &ownsandv1.AttachExecResponse{Event: ev}
			}
			stdout := func(off int64, data string) *ownsandv1.ExecEvent {
				return &ownsandv1.ExecEvent{Event: &ownsandv1.ExecEvent_Stdout{Stdout: &ownsandv1.ExecOutput{Offset: off, Data: []byte(data)}}}
			}
			acc := &ownsandv1.ExecEvent{Event: &ownsandv1.ExecEvent_Accepted{Accepted: &ownsandv1.RequestAccepted{}}}
			grant := lateStallGrant(t)
			var mu sync.Mutex
			var paths []string
			first := true
			rt := relayReadRoundTripFunc(func(req *http.Request) (*http.Response, error) {
				resp := &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Request: req}
				_ = req.Body.Close()
				if req.URL.Path == ownsandv1connect.DataPathServiceAuthorizeRelayProcedure {
					resp.Header.Set("Content-Type", "application/proto")
					resp.Body = io.NopCloser(bytes.NewReader(grant))
					return resp, nil
				}
				mu.Lock()
				paths = append(paths, req.URL.Path)
				isFirst := first
				first = false
				mu.Unlock()
				resp.Header.Set("Content-Type", "application/connect+proto")
				if isFirst {
					resp.Body = newLateStallBody(req,
						connectEnvelopesOpen(t, wrap(acc), wrap(stdout(0, "first"))),
						connectEnvelopes(t, wrap(stdout(5, "LATE")), wrap(exitedEvent(7))),
						true)
				} else {
					resp.Body = io.NopCloser(bytes.NewReader(connectEnvelopes(t, wrap(acc), wrap(stdout(5, "second")), wrap(exitedEvent(0)))))
				}
				return resp, nil
			})
			sandbox := lateStallClient(t, rt)
			var out []string
			onEvent := func(ev ExecEvent) error {
				if ev.Kind == ExecEventStdout {
					out = append(out, string(ev.Data))
				}
				return nil
			}
			var res *ExecResult
			var err error
			if method == ownsandv1connect.RelayServiceExecProcedure {
				res, err = sandbox.Exec(t.Context(), ExecParams{ExecID: execID, Command: []string{"cmd"}, OnEvent: onEvent})
			} else {
				res, err = sandbox.AttachExec(t.Context(), execID, AttachParams{OnEvent: onEvent})
			}
			if err != nil || res == nil || res.ExitCode == nil || *res.ExitCode != 0 {
				t.Fatalf("result = %+v, error = %v, want exit code 0 from the continuation", res, err)
			}
			if want := []string{"first", "second"}; !slices.Equal(out, want) {
				t.Errorf("output = %q, want %q (late frame must be discarded)", out, want)
			}
			mu.Lock()
			defer mu.Unlock()
			if len(paths) != 2 || paths[1] != ownsandv1connect.RelayServiceAttachExecProcedure {
				t.Errorf("relay calls = %v, want one stalled attempt and one attach continuation", paths)
			}
		})
	}
}
