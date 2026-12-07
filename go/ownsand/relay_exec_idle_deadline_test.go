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
	"testing/synctest"
	"time"

	"google.golang.org/protobuf/proto"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/protos/delino/ownsand/v1/ownsandv1connect"
)

// idleChunk is a part of a response body that arrives at a virtual time after
// the start of the stream.
type idleChunk struct {
	at   time.Duration
	data []byte
}

// idleBody serves its chunks at their virtual times. When the chunks are used
// up, the body ends cleanly, or blocks until the request context ends when
// silent is true.
type idleBody struct {
	req    *http.Request
	start  time.Time
	chunks []idleChunk
	cur    []byte
	silent bool
}

func (b *idleBody) Read(p []byte) (int, error) {
	ctx := b.req.Context()
	for len(b.cur) == 0 {
		if len(b.chunks) == 0 {
			if !b.silent {
				return 0, io.EOF
			}
			<-ctx.Done()
			return 0, ctx.Err()
		}
		c := b.chunks[0]
		b.chunks = b.chunks[1:]
		if d := time.Until(b.start.Add(c.at)); d > 0 {
			timer := time.NewTimer(d)
			select {
			case <-timer.C:
			case <-ctx.Done():
				timer.Stop()
				return 0, ctx.Err()
			}
		}
		b.cur = c.data
	}
	n := copy(p, b.cur)
	b.cur = b.cur[n:]
	return n, nil
}

func (b *idleBody) Close() error { return nil }

// idleRelay is the scripted relay of the idle deadline scenarios. The first
// relay stream is built by first; every later stream (the continuation after
// an idle interruption) is accepted and ends with exit code 9 at once.
type idleRelay struct {
	mu         sync.Mutex
	authorizes int
	paths      []string
	// attaches is the AttachExec request of every continuation.
	attaches []*ownsandv1.AttachExecRequest
}

func (r *idleRelay) snapshot() (authorizes int, paths []string, attaches []*ownsandv1.AttachExecRequest) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.authorizes, append([]string(nil), r.paths...), append([]*ownsandv1.AttachExecRequest(nil), r.attaches...)
}

func idleWrap(method string, ev *ownsandv1.ExecEvent) proto.Message {
	if method == ownsandv1connect.RelayServiceExecProcedure {
		return &ownsandv1.ExecResponse{Event: ev}
	}
	return &ownsandv1.AttachExecResponse{Event: ev}
}

func idleAccepted() *ownsandv1.ExecEvent {
	return &ownsandv1.ExecEvent{Event: &ownsandv1.ExecEvent_Accepted{Accepted: &ownsandv1.RequestAccepted{}}}
}

func idleOutput(stderr bool, off int64, data string) *ownsandv1.ExecEvent {
	out := &ownsandv1.ExecOutput{Offset: off, Data: []byte(data)}
	if stderr {
		return &ownsandv1.ExecEvent{Event: &ownsandv1.ExecEvent_Stderr{Stderr: out}}
	}
	return &ownsandv1.ExecEvent{Event: &ownsandv1.ExecEvent_Stdout{Stdout: out}}
}

// idleRoundTrip serves AuthorizeRelay and the relay streams. first builds the
// chunks of the first stream from the method that the stream uses.
func idleRoundTrip(t *testing.T, relay *idleRelay, silent bool, first func(method string) []idleChunk) relayReadRoundTripFunc {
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
		relay.mu.Lock()
		relay.paths = append(relay.paths, req.URL.Path)
		n := len(relay.paths)
		if req.URL.Path == ownsandv1connect.RelayServiceAttachExecProcedure && len(raw) >= 5 {
			var at ownsandv1.AttachExecRequest
			if err := proto.Unmarshal(raw[5:], &at); err != nil {
				relay.mu.Unlock()
				return nil, err
			}
			relay.attaches = append(relay.attaches, &at)
		}
		relay.mu.Unlock()
		resp.Header.Set("Content-Type", "application/connect+proto")
		if n == 1 {
			resp.Body = &idleBody{req: req, start: time.Now(), chunks: first(req.URL.Path), silent: silent}
			return resp, nil
		}
		resp.Body = io.NopCloser(bytes.NewReader(connectEnvelopes(t,
			idleWrap(req.URL.Path, idleAccepted()), idleWrap(req.URL.Path, exitedEvent(9)))))
		return resp, nil
	}
}

// frame encodes one relay event of the stream of method without the
// end-of-stream envelope.
func idleFrame(t *testing.T, method string, ev *ownsandv1.ExecEvent) []byte {
	t.Helper()
	return connectEnvelopesOpen(t, idleWrap(method, ev))
}

// TestRelayExecIdleDeadlineDiscardsLateBytes checks that response bytes that
// arrive at or after the byte-idle deadline cannot refresh the stream or
// reach the caller, also when they arrive before the next check of the idle
// watcher: the exec resumes with AttachExec from the delivered offsets on a
// renewed grant. The idle limit is one second, so the watcher checks every
// 50 ms, and the byte at 25 ms puts the deadline at 1025 ms.
func TestRelayExecIdleDeadlineDiscardsLateBytes(t *testing.T) {
	t.Parallel()
	const stall = time.Second
	const execID = "0192f4b6-7c3a-7def-8abc-0123456789ad"
	for _, method := range []string{ownsandv1connect.RelayServiceExecProcedure, ownsandv1connect.RelayServiceAttachExecProcedure} {
		for _, tc := range []struct {
			name string
			// lateAt is the arrival of the terminal frame after the output.
			lateAt time.Duration
			// partial delivers the output before the terminal frame.
			partial bool
			// live is true when the byte arrives before the deadline.
			live bool
		}{
			{name: "before_deadline_extends", lateAt: 1024 * time.Millisecond, live: true},
			{name: "at_deadline", lateAt: 1025 * time.Millisecond},
			{name: "after_deadline_before_check", lateAt: 1040 * time.Millisecond},
			{name: "after_deadline_with_output", lateAt: 1040 * time.Millisecond, partial: true},
			{name: "before_deadline_with_output", lateAt: 1024 * time.Millisecond, partial: true, live: true},
		} {
			t.Run(method+"/"+tc.name, func(t *testing.T) {
				t.Parallel()
				synctest.Test(t, func(t *testing.T) {
					relay := &idleRelay{}
					rt := idleRoundTrip(t, relay, false, func(m string) []idleChunk {
						chunks := []idleChunk{{at: 0, data: idleFrame(t, m, idleAccepted())}}
						if tc.partial {
							chunks = append(chunks,
								idleChunk{at: 0, data: idleFrame(t, m, idleOutput(false, 0, "abc"))},
								idleChunk{at: 0, data: idleFrame(t, m, idleOutput(true, 0, "de"))})
						}
						// The first byte after the headers arrives at 25 ms.
						chunks[0].at = 25 * time.Millisecond
						return append(chunks, idleChunk{at: tc.lateAt, data: idleFrame(t, m, exitedEvent(7))})
					})
					sandbox := lateStallClient(t, rt)
					sandbox.c.timing.streamStall = stall
					var stdout, stderr []string
					onEvent := func(ev ExecEvent) error {
						switch ev.Kind {
						case ExecEventStdout:
							stdout = append(stdout, string(ev.Data))
						case ExecEventStderr:
							stderr = append(stderr, string(ev.Data))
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
					if err != nil || res == nil || res.ExitCode == nil {
						t.Fatalf("result = %+v, error = %v, want an exit code", res, err)
					}
					authorizes, paths, attaches := relay.snapshot()
					wantCode, wantStreams, wantAuthorizes := int64(9), 2, 2
					if tc.live {
						wantCode, wantStreams, wantAuthorizes = 7, 1, 1
					}
					if *res.ExitCode != wantCode {
						t.Errorf("exit code = %d, want %d (the late terminal event must never reach the caller)", *res.ExitCode, wantCode)
					}
					if len(paths) != wantStreams || authorizes != wantAuthorizes {
						t.Errorf("relay streams = %v, AuthorizeRelay calls = %d, want %d streams and %d calls", paths, authorizes, wantStreams, wantAuthorizes)
					}
					wantStdout, wantStderr := []string(nil), []string(nil)
					var outOff, errOff int64
					if tc.partial {
						wantStdout, wantStderr = []string{"abc"}, []string{"de"}
						outOff, errOff = 3, 2
					}
					if !equalStrings(stdout, wantStdout) || !equalStrings(stderr, wantStderr) {
						t.Errorf("stdout = %q, stderr = %q, want %q and %q delivered once", stdout, stderr, wantStdout, wantStderr)
					}
					if tc.live {
						return
					}
					if method == ownsandv1connect.RelayServiceExecProcedure && paths[0] != ownsandv1connect.RelayServiceExecProcedure {
						t.Errorf("first stream = %s, want Exec", paths[0])
					}
					// An AttachExec call also sends its first stream as an attach.
					wantAttaches := 1
					if method == ownsandv1connect.RelayServiceAttachExecProcedure {
						wantAttaches = 2
					}
					if len(attaches) != wantAttaches {
						t.Fatalf("AttachExec requests = %v, want %d", attaches, wantAttaches)
					}
					if last := attaches[len(attaches)-1]; last.GetExecId() != execID || last.GetStdoutOffset() != outOff || last.GetStderrOffset() != errOff {
						t.Errorf("continuation request = %v, want exec %s from offsets %d and %d", last, execID, outOff, errOff)
					}
				})
			})
		}
	}
}

func equalStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// TestRelayExecIdleDeadlineKeepsByteLevelActivity checks that every timely
// byte extends the deadline, also the bytes of one frame that takes longer
// than the whole idle limit to arrive, and that a silent body and a caller
// cancellation keep their behavior.
func TestRelayExecIdleDeadlineKeepsByteLevelActivity(t *testing.T) {
	t.Parallel()
	const stall = time.Second
	const execID = "0192f4b6-7c3a-7def-8abc-0123456789ad"

	t.Run("split_frame_with_gaps_below_the_limit", func(t *testing.T) {
		t.Parallel()
		synctest.Test(t, func(t *testing.T) {
			relay := &idleRelay{}
			rt := idleRoundTrip(t, relay, false, func(m string) []idleChunk {
				frame := idleFrame(t, m, idleOutput(false, 0, "split"))
				// Each gap is 600 ms and the frame takes 1.8 s in total.
				third := len(frame) / 3
				return []idleChunk{
					{at: 25 * time.Millisecond, data: idleFrame(t, m, idleAccepted())},
					{at: 600 * time.Millisecond, data: frame[:third]},
					{at: 1200 * time.Millisecond, data: frame[third : 2*third]},
					{at: 1800 * time.Millisecond, data: frame[2*third:]},
					{at: 1850 * time.Millisecond, data: idleFrame(t, m, exitedEvent(7))},
				}
			})
			sandbox := lateStallClient(t, rt)
			sandbox.c.timing.streamStall = stall
			var out []string
			res, err := sandbox.Exec(t.Context(), ExecParams{ExecID: execID, Command: []string{"cmd"}, OnEvent: func(ev ExecEvent) error {
				if ev.Kind == ExecEventStdout {
					out = append(out, string(ev.Data))
				}
				return nil
			}})
			if err != nil || res == nil || res.ExitCode == nil || *res.ExitCode != 7 {
				t.Fatalf("result = %+v, error = %v, want exit code 7 from the first stream", res, err)
			}
			if !equalStrings(out, []string{"split"}) {
				t.Errorf("output = %q, want the split frame once", out)
			}
			if authorizes, paths, _ := relay.snapshot(); len(paths) != 1 || authorizes != 1 {
				t.Errorf("relay streams = %v, AuthorizeRelay calls = %d, want 1 and 1", paths, authorizes)
			}
		})
	})

	t.Run("silent_body_is_cancelled", func(t *testing.T) {
		t.Parallel()
		synctest.Test(t, func(t *testing.T) {
			relay := &idleRelay{}
			rt := idleRoundTrip(t, relay, true, func(m string) []idleChunk {
				return []idleChunk{{at: 25 * time.Millisecond, data: idleFrame(t, m, idleAccepted())}}
			})
			sandbox := lateStallClient(t, rt)
			sandbox.c.timing.streamStall = stall
			begin := time.Now()
			res, err := sandbox.Exec(t.Context(), ExecParams{ExecID: execID, Command: []string{"cmd"}})
			if err != nil || res == nil || res.ExitCode == nil || *res.ExitCode != 9 {
				t.Fatalf("result = %+v, error = %v, want exit code 9 from the continuation", res, err)
			}
			if elapsed := time.Since(begin); elapsed < stall {
				t.Errorf("the silent stream ended after %v, before the idle limit %v", elapsed, stall)
			}
			if _, paths, attaches := relay.snapshot(); len(paths) != 2 || len(attaches) != 1 {
				t.Errorf("relay streams = %v, want the exec and one AttachExec", paths)
			}
		})
	})

	t.Run("caller_cancellation_near_the_deadline", func(t *testing.T) {
		t.Parallel()
		synctest.Test(t, func(t *testing.T) {
			relay := &idleRelay{}
			rt := idleRoundTrip(t, relay, false, func(m string) []idleChunk {
				return []idleChunk{
					{at: 25 * time.Millisecond, data: idleFrame(t, m, idleAccepted())},
					{at: 1040 * time.Millisecond, data: idleFrame(t, m, exitedEvent(7))},
				}
			})
			sandbox := lateStallClient(t, rt)
			sandbox.c.timing.streamStall = stall
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			time.AfterFunc(1030*time.Millisecond, cancel)
			res, err := sandbox.Exec(ctx, ExecParams{ExecID: execID, Command: []string{"cmd"}})
			if !errors.Is(err, context.Canceled) || errors.Is(err, errStall) || res != nil {
				t.Fatalf("result = %+v, error = %v, want the caller's cancellation", res, err)
			}
			if authorizes, paths, _ := relay.snapshot(); len(paths) != 1 || authorizes != 1 {
				t.Errorf("relay streams = %v, AuthorizeRelay calls = %d, want 1 and 1", paths, authorizes)
			}
		})
	})
}
