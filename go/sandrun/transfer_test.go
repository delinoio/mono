// SPDX-License-Identifier: Apache-2.0

package sandrun

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"

	"github.com/delinoio/mono/go/uuidv7"
	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/protos/delino/sandrun/v1/sandrunv1connect"
)

type transferHandlers struct {
	write func(context.Context, *connect.Request[sandrunv1.WriteDevSessionFileRequest]) (*connect.Response[sandrunv1.WriteDevSessionFileResponse], error)
	read  func(context.Context, *connect.Request[sandrunv1.ReadDevSessionFileRequest], *connect.ServerStream[sandrunv1.ReadDevSessionFileResponse]) error
}

func transferTestMux(t *testing.T, upstream string, h transferHandlers) *http.ServeMux {
	t.Helper()
	mux := http.NewServeMux()
	if upstream != "" {
		u, err := url.Parse(upstream)
		if err != nil {
			t.Fatal(err)
		}
		mux.Handle("/", httputil.NewSingleHostReverseProxy(u))
	}
	if h.write != nil {
		path := sandrunv1connect.DevSessionServiceWriteDevSessionFileProcedure
		mux.Handle(path, connect.NewUnaryHandler(path, h.write))
	}
	if h.read != nil {
		path := sandrunv1connect.DevSessionServiceReadDevSessionFileProcedure
		mux.Handle(path, connect.NewServerStreamHandler(path, h.read))
	}
	return mux
}

func transferTestClient(t *testing.T, upstream string, h transferHandlers) *Client {
	t.Helper()
	return transferTestClientWithTransport(t, upstream, h, nil)
}

// transferTestClientWithTransport is transferTestClient with a wrapper around
// the HTTP/2 cleartext transport of the client, so a test can observe what
// the SDK does to the response. A nil wrap uses the default transport of the
// SDK.
func transferTestClientWithTransport(t *testing.T, upstream string, h transferHandlers, wrap func(http.RoundTripper) http.RoundTripper) *Client {
	t.Helper()
	srv := httptest.NewUnstartedServer(transferTestMux(t, upstream, h))
	srv.Config.Protocols = new(http.Protocols)
	srv.Config.Protocols.SetUnencryptedHTTP2(true)
	srv.Start()
	t.Cleanup(srv.Close)
	opts := Options{BaseURL: srv.URL, APIKey: "test-access-token"}
	if wrap != nil {
		// Like the default transport of an http:// base URL: HTTP/2 with
		// prior knowledge and no TLS.
		tr := &http.Transport{Protocols: new(http.Protocols)}
		tr.Protocols.SetUnencryptedHTTP2(true)
		t.Cleanup(tr.CloseIdleConnections)
		opts.HTTPClient = &http.Client{Transport: wrap(tr)}
	}
	c, err := New(opts)
	if err != nil {
		t.Fatal(err)
	}
	c.timing.backoffMin = 5 * time.Millisecond
	c.timing.backoffMax = 20 * time.Millisecond
	return c
}

// bodyCloseRecorder wraps a transport and counts the Close calls on the
// response bodies it returns. The SDK closes a body only through an explicit
// stream.Close; cancelling the RPC context does not call Body.Close.
type bodyCloseRecorder struct {
	base   http.RoundTripper
	closes atomic.Int32
}

func (r *bodyCloseRecorder) RoundTrip(req *http.Request) (*http.Response, error) {
	resp, err := r.base.RoundTrip(req)
	if resp != nil && resp.Body != nil {
		resp.Body = &recordedBody{ReadCloser: resp.Body, closes: &r.closes}
	}
	return resp, err
}

type recordedBody struct {
	io.ReadCloser
	closes *atomic.Int32
}

func (b *recordedBody) Close() error {
	b.closes.Add(1)
	return b.ReadCloser.Close()
}

// synctestTransferClient is transferTestClient for a test that runs in a
// synctest bubble. The client and the server use an in-memory network, so
// the fake clock advances only when both of them and every timer wait.
// Connection setup and goroutine scheduling then take no time, and a short
// retry budget covers only the RPC, backoff and handler delays of the test,
// however slow the runner is. Call it inside synctest.Test.
func synctestTransferClient(t *testing.T, h transferHandlers) *Client {
	t.Helper()
	hc := synctestHTTPClient(t, transferTestMux(t, "", h))
	c, err := New(Options{BaseURL: "http://sandrun.test", APIKey: "test-access-token", HTTPClient: hc})
	if err != nil {
		t.Fatal(err)
	}
	c.timing.backoffMin = 5 * time.Millisecond
	c.timing.backoffMax = 20 * time.Millisecond
	return c
}

func transferTestChunk(stream *connect.ServerStream[sandrunv1.ReadDevSessionFileResponse], offset int64, data string) error {
	return stream.Send(&sandrunv1.ReadDevSessionFileResponse{Event: &sandrunv1.ReadDevSessionFileResponse_Chunk{
		Chunk: &sandrunv1.DevSessionFileChunk{Offset: offset, Data: []byte(data)},
	}})
}

func transferTestEnd(stream *connect.ServerStream[sandrunv1.ReadDevSessionFileResponse], size int64) error {
	return stream.Send(&sandrunv1.ReadDevSessionFileResponse{Event: &sandrunv1.ReadDevSessionFileResponse_End{
		End: &sandrunv1.DevSessionFileEnd{SizeBytes: size},
	}})
}

func writeAcknowledgement(req *sandrunv1.WriteDevSessionFileRequest) *sandrunv1.WriteDevSessionFileResponse {
	ack := &sandrunv1.WriteDevSessionFileResponse{
		WriteId:  req.GetWriteId(),
		Offset:   req.GetOffset(),
		Length:   int64(len(req.GetData())),
		Finished: req.GetFinal(),
	}
	if ack.Finished {
		ack.SizeBytes = ack.Offset + ack.Length
	}
	return ack
}

func TestTransferWriteAllocatesIDAfterPreparingFirstChunk(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name     string
		dataSize int
		requests int32
	}{
		{name: "short first read", dataSize: 3, requests: 1},
		{name: "lookahead after full first chunk", dataSize: ChunkSize + 1, requests: 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls atomic.Int32
			firstID := make(chan string, 1)
			c := transferTestClient(t, "", transferHandlers{write: func(_ context.Context, req *connect.Request[sandrunv1.WriteDevSessionFileRequest]) (*connect.Response[sandrunv1.WriteDevSessionFileResponse], error) {
				if calls.Add(1) == 1 {
					firstID <- req.Msg.GetWriteId()
				}
				return connect.NewResponse(writeAcknowledgement(req.Msg)), nil
			}})
			var marker string
			source := strings.NewReader(strings.Repeat("a", tc.dataSize))
			reader := archiveReadFunc(func(p []byte) (int, error) {
				if source.Len() >= len(p) {
					return source.Read(p)
				}
				// The process UUID generator is strictly increasing, even within
				// one millisecond. Mark the read that makes the first request ready.
				var err error
				marker, err = uuidv7.NewString()
				if err != nil {
					return 0, err
				}
				n, _ := source.Read(p)
				return n, io.EOF
			})
			n, err := c.writeGuestFile(t.Context(), &sandrunv1.DevSession{}, "/test", 0o644, reader, nil)
			if err != nil || n != int64(tc.dataSize) || calls.Load() != tc.requests {
				t.Fatalf("upload = %d bytes in %d requests, error %v", n, calls.Load(), err)
			}
			id := <-firstID
			if _, err := uuidv7.Parse(id); err != nil {
				t.Fatalf("first request has invalid UUID v7 %q: %v", id, err)
			}
			if marker == "" || id <= marker {
				t.Fatalf("first request ID %q must come after source marker %q", id, marker)
			}
		})
	}
}

func TestTransferWriteSourceErrorBeforeFirstRequest(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name       string
		prefixSize int
		errorSize  int
		wantErr    error
	}{
		{name: "first read", wantErr: errors.New("upload source failed")},
		{name: "unexpected EOF on first read", wantErr: io.ErrUnexpectedEOF},
		{name: "unexpected EOF on first lookahead", prefixSize: ChunkSize, wantErr: io.ErrUnexpectedEOF},
		{name: "unexpected EOF with a short read", errorSize: 3, wantErr: io.ErrUnexpectedEOF},
		{name: "unexpected EOF with a full read", errorSize: ChunkSize, wantErr: io.ErrUnexpectedEOF},
		{name: "unexpected EOF with a full lookahead", prefixSize: ChunkSize, errorSize: ChunkSize, wantErr: io.ErrUnexpectedEOF},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls atomic.Int32
			c := transferTestClient(t, "", transferHandlers{write: func(_ context.Context, req *connect.Request[sandrunv1.WriteDevSessionFileRequest]) (*connect.Response[sandrunv1.WriteDevSessionFileResponse], error) {
				calls.Add(1)
				return connect.NewResponse(writeAcknowledgement(req.Msg)), nil
			}})
			data := strings.NewReader(strings.Repeat("a", tc.errorSize))
			source := io.MultiReader(strings.NewReader(strings.Repeat("a", tc.prefixSize)), archiveReadFunc(func(p []byte) (int, error) {
				n, _ := data.Read(p)
				return n, tc.wantErr
			}))
			var progress int
			n, err := c.writeGuestFile(t.Context(), &sandrunv1.DevSession{}, "/test", 0o644, source, func(int64) { progress++ })
			if err != tc.wantErr || n != 0 || calls.Load() != 0 || progress != 0 {
				t.Fatalf("upload = %d bytes in %d requests, %d progress callbacks, error %v, want only %v",
					n, calls.Load(), progress, err, tc.wantErr)
			}
		})
	}
}

func TestTransferWriteAcknowledgement(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name        string
		dataSize    int
		progress    []int64
		eofWithData bool
	}{
		{name: "empty", progress: []int64{0}},
		{name: "single chunk", dataSize: 3, progress: []int64{3}},
		{name: "full final chunk", dataSize: ChunkSize, progress: []int64{ChunkSize}},
		{name: "multiple chunks", dataSize: ChunkSize + 1, progress: []int64{ChunkSize, ChunkSize + 1}},
		{name: "EOF with full first chunk", dataSize: ChunkSize, progress: []int64{ChunkSize}, eofWithData: true},
		{name: "EOF with full lookahead", dataSize: 2 * ChunkSize, progress: []int64{ChunkSize, 2 * ChunkSize}, eofWithData: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls atomic.Int32
			c := transferTestClient(t, "", transferHandlers{write: func(_ context.Context, req *connect.Request[sandrunv1.WriteDevSessionFileRequest]) (*connect.Response[sandrunv1.WriteDevSessionFileResponse], error) {
				calls.Add(1)
				return connect.NewResponse(writeAcknowledgement(req.Msg)), nil
			}})
			data := strings.NewReader(strings.Repeat("a", tc.dataSize))
			var source io.Reader = data
			if tc.eofWithData {
				source = archiveReadFunc(func(p []byte) (int, error) {
					if data.Len() == 0 {
						t.Fatal("read after EOF")
					}
					n, err := data.Read(p)
					if data.Len() == 0 {
						return n, io.EOF
					}
					return n, err
				})
			}
			var progress []int64
			n, err := c.writeGuestFile(t.Context(), &sandrunv1.DevSession{}, "/test", 0o644,
				source, func(done int64) { progress = append(progress, done) })
			if err != nil || n != int64(tc.dataSize) || calls.Load() != int32(len(tc.progress)) || !slices.Equal(progress, tc.progress) {
				t.Fatalf("upload = %d bytes, %v, %d requests, progress %v", n, err, calls.Load(), progress)
			}
		})
	}
}

func TestTransferWriteRejectsInvalidAcknowledgement(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name   string
		field  string
		final  bool
		change func(*sandrunv1.WriteDevSessionFileResponse)
	}{
		{name: "first offset", field: "offset", change: func(m *sandrunv1.WriteDevSessionFileResponse) { m.Offset++ }},
		{name: "first length", field: "length", change: func(m *sandrunv1.WriteDevSessionFileResponse) { m.Length-- }},
		{name: "premature finish", field: "finished", change: func(m *sandrunv1.WriteDevSessionFileResponse) { m.Finished = true }},
		{name: "empty response", field: "write_id", change: func(m *sandrunv1.WriteDevSessionFileResponse) { m.Reset() }},
		{name: "final write ID", field: "write_id", final: true, change: func(m *sandrunv1.WriteDevSessionFileResponse) { m.WriteId = "private-payload" }},
		{name: "final offset", field: "offset", final: true, change: func(m *sandrunv1.WriteDevSessionFileResponse) { m.Offset-- }},
		{name: "final length", field: "length", final: true, change: func(m *sandrunv1.WriteDevSessionFileResponse) { m.Length++ }},
		{name: "unfinished final chunk", field: "finished", final: true, change: func(m *sandrunv1.WriteDevSessionFileResponse) { m.Finished = false }},
		{name: "final size", field: "size_bytes", final: true, change: func(m *sandrunv1.WriteDevSessionFileResponse) { m.SizeBytes-- }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls atomic.Int32
			c := transferTestClient(t, "", transferHandlers{write: func(_ context.Context, req *connect.Request[sandrunv1.WriteDevSessionFileRequest]) (*connect.Response[sandrunv1.WriteDevSessionFileResponse], error) {
				calls.Add(1)
				ack := writeAcknowledgement(req.Msg)
				if tc.final == req.Msg.GetFinal() {
					tc.change(ack)
				}
				return connect.NewResponse(ack), nil
			}})
			var progress []int64
			const private = "private-payload"
			ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
			defer cancel()
			n, err := c.writeGuestFile(ctx, &sandrunv1.DevSession{}, "/"+private, 0o644,
				strings.NewReader(private+strings.Repeat("a", ChunkSize+1-len(private))),
				func(done int64) { progress = append(progress, done) })
			if connect.CodeOf(err) != connect.CodeDataLoss || connect.IsWireError(err) ||
				!strings.Contains(err.Error(), tc.field) || strings.Contains(err.Error(), private) {
				t.Errorf("upload error = %v, want local data_loss for %s without private data", err, tc.field)
			}
			var wantBytes int64
			var wantProgress []int64
			wantCalls := int32(1)
			if tc.final {
				wantBytes, wantProgress, wantCalls = ChunkSize, []int64{ChunkSize}, 2
			}
			if n != wantBytes || calls.Load() != wantCalls || !slices.Equal(progress, wantProgress) {
				t.Errorf("upload = %d bytes, %d requests, progress %v, want %d bytes, %d requests, progress %v",
					n, calls.Load(), progress, wantBytes, wantCalls, wantProgress)
			}
		})
	}
}

func TestTransferWriteRejectsMissingAcknowledgement(t *testing.T) {
	t.Parallel()
	for _, reply := range []*connect.Response[sandrunv1.WriteDevSessionFileResponse]{nil, {}} {
		err := checkWriteAcknowledgement(&sandrunv1.WriteDevSessionFileRequest{WriteId: "test"}, reply)
		if connect.CodeOf(err) != connect.CodeDataLoss || connect.IsWireError(err) || !strings.Contains(err.Error(), "missing") {
			t.Errorf("upload error = %v, want local data_loss for a missing acknowledgement", err)
		}
	}
}

func requireTransferDeadline(t *testing.T, caller context.Context, err error) {
	t.Helper()
	if caller.Err() != nil || !errors.Is(err, errTransferBudget) || connect.CodeOf(err) != connect.CodeDeadlineExceeded || connect.IsWireError(err) {
		t.Fatalf("transfer error = %v, caller error = %v, want local SDK deadline", err, caller.Err())
	}
}

func TestTransferWriteDeadline(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name    string
		backoff bool
		caller  error
		// extra is added to the caller deadline.
		extra time.Duration
	}{
		{name: "stalled RPC"},
		{name: "oversized backoff", backoff: true},
		{name: "earlier caller deadline", caller: context.DeadlineExceeded},
		// Connect advertises whole milliseconds, rounded down. A server
		// that received the deadline would end the RPC before the caller.
		{name: "earlier caller deadline between milliseconds", caller: context.DeadlineExceeded, extra: 500 * time.Microsecond},
		{name: "caller deadline during backoff", caller: context.DeadlineExceeded, backoff: true},
		{name: "caller cancellation during RPC", caller: context.Canceled},
		{name: "caller cancellation during backoff", caller: context.Canceled, backoff: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// Fake time keeps connection setup and scheduling out of the budgets,
			// so only the handler waits, backoff and caller deadlines count.
			synctest.Test(t, func(t *testing.T) {
				var calls atomic.Int32
				started := make(chan struct{})
				c := synctestTransferClient(t, transferHandlers{write: func(ctx context.Context, _ *connect.Request[sandrunv1.WriteDevSessionFileRequest]) (*connect.Response[sandrunv1.WriteDevSessionFileResponse], error) {
					if calls.Add(1) == 1 {
						close(started)
					}
					if tc.backoff {
						return nil, connect.NewError(connect.CodeUnavailable, errors.New("temporarily unavailable"))
					}
					<-ctx.Done()
					return nil, ctx.Err()
				}})
				c.timing.retryBudget = 200 * time.Millisecond
				if tc.backoff {
					c.timing.backoffMin = 5 * time.Second
					c.timing.backoffMax = 5 * time.Second
				}
				guard, stop := context.WithTimeout(t.Context(), 4*time.Second)
				defer stop()
				ctx := guard
				if tc.caller != nil {
					c.timing.retryBudget = 3 * time.Second
					if tc.caller == context.DeadlineExceeded {
						var cancel context.CancelFunc
						ctx, cancel = context.WithTimeout(ctx, 300*time.Millisecond+tc.extra)
						defer cancel()
					} else {
						var cancel context.CancelFunc
						ctx, cancel = context.WithCancel(ctx)
						defer cancel()
						go func() {
							select {
							case <-started:
								if tc.backoff {
									_ = sleep(guard, 100*time.Millisecond)
								}
								cancel()
							case <-guard.Done():
							}
						}()
					}
				}
				n, err := c.writeGuestFile(ctx, &sandrunv1.DevSession{}, "/test", 0o600, strings.NewReader("content"), nil)
				if tc.caller == nil {
					requireTransferDeadline(t, ctx, err)
				} else if err != tc.caller {
					t.Errorf("error = %v, want caller's %v", err, tc.caller)
				}
				if n != 0 || calls.Load() != 1 {
					t.Errorf("wrote %d bytes in %d requests, want 0 bytes and 1 request", n, calls.Load())
				}
			})
		})
	}
}

func TestTransferWriteResumeAndNextChunkBudget(t *testing.T) {
	t.Parallel()
	// Each chunk uses most of the budget, and both chunks together use more
	// than it. Fake time keeps connection setup and scheduling out of the
	// chunk windows, so only the handler delays and the backoff count.
	synctest.Test(t, func(t *testing.T) {
		const budget = 650 * time.Millisecond
		var calls atomic.Int32
		requests := make(chan *sandrunv1.WriteDevSessionFileRequest, 3)
		c := synctestTransferClient(t, transferHandlers{write: func(ctx context.Context, req *connect.Request[sandrunv1.WriteDevSessionFileRequest]) (*connect.Response[sandrunv1.WriteDevSessionFileResponse], error) {
			attempt := calls.Add(1)
			if attempt > 3 {
				return nil, connect.NewError(connect.CodeInternal, errors.New("unexpected call"))
			}
			requests <- req.Msg
			if attempt == 1 {
				return nil, connect.NewError(connect.CodeUnavailable, errors.New("temporarily unavailable"))
			}
			if err := sleep(ctx, 375*time.Millisecond); err != nil {
				return nil, err
			}
			return connect.NewResponse(writeAcknowledgement(req.Msg)), nil
		}})
		c.timing.retryBudget = budget
		ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
		defer cancel()
		start := time.Now()
		data := strings.Repeat("a", ChunkSize) + "z"
		var progress []int64
		n, err := c.writeGuestFile(ctx, &sandrunv1.DevSession{}, "/test", 0o640, strings.NewReader(data),
			func(done int64) { progress = append(progress, done) })
		if err != nil || n != int64(len(data)) || calls.Load() != 3 || time.Since(start) <= budget ||
			!slices.Equal(progress, []int64{ChunkSize, ChunkSize + 1}) {
			t.Fatalf("wrote %d bytes in %d requests with progress %v: %v", n, calls.Load(), progress, err)
		}
		first, retry, last := <-requests, <-requests, <-requests
		if first.GetWriteId() == "" || !proto.Equal(first, retry) || first.GetOffset() != 0 || first.GetFinal() || string(first.GetData()) != data[:ChunkSize] {
			t.Fatal("first write and retry differ from the expected first chunk")
		}
		if last.GetWriteId() != first.GetWriteId() || last.GetOffset() != ChunkSize || !last.GetFinal() || last.GetMode() != 0o640 || string(last.GetData()) != "z" {
			t.Fatal("last write did not finalize the same upload at the next offset")
		}
	})
}

func TestTransferReadDeadline(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name    string
		partial bool
		empty   bool
		backoff bool
	}{
		{name: "before first message"},
		{name: "stalled after progress", partial: true},
		{name: "empty chunks after progress", partial: true, empty: true},
		{name: "oversized backoff", backoff: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// The budget must cover only the stall or backoff of the handler.
			// Fake time keeps connection setup and scheduling out of it.
			synctest.Test(t, func(t *testing.T) {
				var calls, emptyChunks atomic.Int32
				c := synctestTransferClient(t, transferHandlers{read: func(ctx context.Context, _ *connect.Request[sandrunv1.ReadDevSessionFileRequest], stream *connect.ServerStream[sandrunv1.ReadDevSessionFileResponse]) error {
					calls.Add(1)
					if tc.backoff {
						return connect.NewError(connect.CodeUnavailable, errors.New("temporarily unavailable"))
					}
					if tc.partial {
						if err := transferTestChunk(stream, 0, "a"); err != nil {
							return err
						}
					}
					if tc.empty {
						for sleep(ctx, 40*time.Millisecond) == nil {
							if err := transferTestChunk(stream, 1, ""); err != nil {
								return err
							}
							emptyChunks.Add(1)
						}
					}
					<-ctx.Done()
					return ctx.Err()
				}})
				c.timing.retryBudget = 250 * time.Millisecond
				if tc.backoff {
					c.timing.backoffMin = 5 * time.Second
					c.timing.backoffMax = 5 * time.Second
				}
				ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
				defer cancel()
				var out bytes.Buffer
				n, err := c.readGuestFile(ctx, &sandrunv1.DevSession{}, "/test", 9, &out, nil)
				requireTransferDeadline(t, ctx, err)
				want := ""
				if tc.partial {
					want = "a"
				}
				if n != int64(len(want)) || out.String() != want || calls.Load() != 1 || tc.empty && emptyChunks.Load() == 0 {
					t.Errorf("read %q (%d bytes), calls = %d, empty chunks sent = %d", out.String(), n, calls.Load(), emptyChunks.Load())
				}
			})
		})
	}
}

func TestTransferReadProgressRenewsIdleBudget(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		// Each 350 ms gap fits in the idle budget, and the two gaps exceed it.
		const budget = 600 * time.Millisecond
		c := synctestTransferClient(t, transferHandlers{read: func(ctx context.Context, _ *connect.Request[sandrunv1.ReadDevSessionFileRequest], stream *connect.ServerStream[sandrunv1.ReadDevSessionFileResponse]) error {
			if err := transferTestChunk(stream, 0, "a"); err != nil {
				return err
			}
			for i, data := range []string{"b", "c"} {
				if err := sleep(ctx, 350*time.Millisecond); err != nil {
					return err
				}
				if err := transferTestChunk(stream, int64(i+1), data); err != nil {
					return err
				}
			}
			return transferTestEnd(stream, 3)
		}})
		c.timing.retryBudget = budget
		ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
		defer cancel()
		var out bytes.Buffer
		start := time.Now()
		n, err := c.readGuestFile(ctx, &sandrunv1.DevSession{}, "/test", 9, &out, nil)
		elapsed := time.Since(start)
		if err != nil || n != 3 || out.String() != "abc" || elapsed <= budget {
			t.Fatalf("read %q (%d bytes) after %v: %v", out.String(), n, elapsed, err)
		}
	})
}

func TestTransferReadReconnectKeepsIdleBudget(t *testing.T) {
	t.Parallel()
	// Fake time keeps connection setup and scheduling out of the idle budget.
	synctest.Test(t, func(t *testing.T) {
		var calls atomic.Int32
		var readID atomic.Pointer[string]
		c := synctestTransferClient(t, transferHandlers{read: func(ctx context.Context, req *connect.Request[sandrunv1.ReadDevSessionFileRequest], stream *connect.ServerStream[sandrunv1.ReadDevSessionFileResponse]) error {
			if calls.Add(1) == 1 {
				id := req.Msg.GetReadId()
				readID.Store(&id)
				if err := transferTestChunk(stream, 0, "a"); err != nil {
					return err
				}
				if err := sleep(ctx, 350*time.Millisecond); err != nil {
					return err
				}
				return connect.NewError(connect.CodeUnavailable, errors.New("temporarily unavailable"))
			}
			if req.Msg.GetReadId() != *readID.Load() || req.Msg.GetOffset() != 1 {
				return connect.NewError(connect.CodeInternal, errors.New("unexpected read continuation"))
			}
			if err := sleep(ctx, 350*time.Millisecond); err != nil {
				return err
			}
			return transferTestEnd(stream, 1)
		}})
		c.timing.retryBudget = 600 * time.Millisecond
		ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
		defer cancel()
		var out bytes.Buffer
		n, err := c.readGuestFile(ctx, &sandrunv1.DevSession{}, "/test", 9, &out, nil)
		requireTransferDeadline(t, ctx, err)
		if n != 1 || out.String() != "a" || calls.Load() != 2 {
			t.Fatalf("read %q (%d bytes) in %d requests", out.String(), n, calls.Load())
		}
	})
}

func TestReadGuestFileClosesStreamAtLimit(t *testing.T) {
	t.Parallel()
	var calls atomic.Int32
	// The deferred clean-up of readGuestFile cancels the RPC context too, so
	// the handler seeing a cancellation cannot show that the SDK closed the
	// stream itself. The transport records Body.Close, which only the
	// explicit stream.Close at the limit calls, so the test fails when the
	// SDK omits it.
	rec := &bodyCloseRecorder{}
	c := transferTestClientWithTransport(t, "", transferHandlers{read: func(ctx context.Context, _ *connect.Request[sandrunv1.ReadDevSessionFileRequest], stream *connect.ServerStream[sandrunv1.ReadDevSessionFileResponse]) error {
		if calls.Add(1) != 1 {
			return connect.NewError(connect.CodeInternal, errors.New("retried an oversized read"))
		}
		if err := transferTestChunk(stream, 0, "first"); err != nil {
			return err
		}
		if err := transferTestChunk(stream, 5, "extra"); err != nil {
			return err
		}
		<-ctx.Done()
		return ctx.Err()
	}}, func(base http.RoundTripper) http.RoundTripper {
		rec.base = base
		return rec
	})
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	var out bytes.Buffer
	n, err := c.readGuestFile(ctx, &sandrunv1.DevSession{}, "/test", 9, &out, nil)
	var limitErr *readLimitError
	if !errors.As(err, &limitErr) || limitErr.observed != 10 || n != 5 || out.String() != "first" || calls.Load() != 1 {
		t.Fatalf("read %q (%d bytes) in %d requests: %v", out.String(), n, calls.Load(), err)
	}
	// readGuestFile has returned, so its deferred clean-up has run. The
	// explicit close must have happened before that, and the caller context
	// must still be live.
	if got := rec.closes.Load(); got != 1 {
		t.Fatalf("the SDK closed the response body %d times, want 1 explicit stream close at the limit", got)
	}
	if err := ctx.Err(); err != nil {
		t.Fatalf("the caller context ended (%v) before the SDK closed the stream", err)
	}
}

func TestTransferReadEndAndTerminalError(t *testing.T) {
	t.Parallel()
	for _, code := range []connect.Code{0, connect.CodePermissionDenied} {
		t.Run(code.String(), func(t *testing.T) {
			var calls atomic.Int32
			c := transferTestClient(t, "", transferHandlers{read: func(_ context.Context, _ *connect.Request[sandrunv1.ReadDevSessionFileRequest], stream *connect.ServerStream[sandrunv1.ReadDevSessionFileResponse]) error {
				calls.Add(1)
				if code != 0 {
					return connect.NewError(code, errors.New("fixture denied"))
				}
				if err := transferTestChunk(stream, 0, ""); err != nil {
					return err
				}
				return transferTestEnd(stream, 0)
			}})
			n, err := c.readGuestFile(t.Context(), &sandrunv1.DevSession{}, "/test", 9, &bytes.Buffer{}, nil)
			if n != 0 || calls.Load() != 1 {
				t.Fatalf("read %d bytes in %d requests: %v", n, calls.Load(), err)
			}
			if code == 0 {
				if err != nil {
					t.Fatalf("empty file: %v", err)
				}
			} else if connect.CodeOf(err) != code || !connect.IsWireError(err) {
				t.Fatalf("error = %v, want wire %v", err, code)
			}
		})
	}
}

func TestSyncUploadDeadlineReleasesLock(t *testing.T) {
	t.Parallel()
	needPOSIX(t)
	setup, srv, org := newTestClient(t, "")
	ds := newSession(t, setup, srv, org, sandrunv1.GuestOs_GUEST_OS_LINUX)
	local := newRepo(t, map[string]string{"fixture.txt": "new content"}, nil, "")
	lock := ds.GetWorkspacePath() + lockSuffix
	var calls atomic.Int32
	c := transferTestClient(t, srv.URL, transferHandlers{write: func(ctx context.Context, req *connect.Request[sandrunv1.WriteDevSessionFileRequest]) (*connect.Response[sandrunv1.WriteDevSessionFileResponse], error) {
		calls.Add(1)
		if !strings.HasSuffix(req.Msg.GetPath(), ".tar") {
			return nil, fmt.Errorf("unexpected upload path %q", req.Msg.GetPath())
		}
		if _, err := os.Stat(lock); err != nil {
			return nil, fmt.Errorf("upload began without a guest lock: %w", err)
		}
		<-ctx.Done()
		return nil, ctx.Err()
	}})
	c.timing.retryBudget = 400 * time.Millisecond
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	_, err := c.Sync(ctx, SyncParams{OrganizationID: org, DevSessionID: ds.GetDevSessionId(), LocalDir: local})
	requireTransferDeadline(t, ctx, err)
	if _, err := os.Stat(lock); !errors.Is(err, os.ErrNotExist) || calls.Load() != 1 {
		t.Errorf("stat of lock after stalled upload = %v, upload attempts = %d", err, calls.Load())
	}
}

func TestSyncRejectsInvalidWriteAcknowledgement(t *testing.T) {
	t.Parallel()
	needPOSIX(t)
	for _, target := range []string{"archive", "manifest"} {
		t.Run(target, func(t *testing.T) {
			upstream, srv, org := newTestClient(t, "")
			ds := newSession(t, upstream, srv, org, sandrunv1.GuestOs_GUEST_OS_LINUX)
			const content = "local sync input"
			local := newRepo(t, map[string]string{"fixture.txt": content}, nil, "")
			var mismatches atomic.Int32
			c := transferTestClient(t, srv.URL, transferHandlers{write: func(ctx context.Context, req *connect.Request[sandrunv1.WriteDevSessionFileRequest]) (*connect.Response[sandrunv1.WriteDevSessionFileResponse], error) {
				if strings.HasSuffix(req.Msg.GetPath(), manifestSuffix) && target == "manifest" {
					ack := writeAcknowledgement(req.Msg)
					ack.Finished = false
					mismatches.Add(1)
					return connect.NewResponse(ack), nil
				}
				reply, err := upstream.DevSessions().WriteDevSessionFile(ctx, connect.NewRequest(req.Msg))
				if err == nil && target == "archive" && strings.HasSuffix(req.Msg.GetPath(), ".tar") {
					reply.Msg.Length++
					mismatches.Add(1)
				}
				return reply, err
			}})
			var phases []TransferPhase
			res, err := c.Sync(t.Context(), SyncParams{
				OrganizationID: org, DevSessionID: ds.GetDevSessionId(), LocalDir: local,
				Progress: func(p TransferProgress) { phases = append(phases, p.Phase) },
			})
			field := "length"
			if target == "manifest" {
				field = "finished"
			}
			if res != nil || connect.CodeOf(err) != connect.CodeDataLoss || !strings.Contains(err.Error(), field) || mismatches.Load() != 1 {
				t.Fatalf("sync = %+v, %v, %d malformed replies, want one local data_loss for %s", res, err, mismatches.Load(), field)
			}
			if slices.Contains(phases, TransferDone) {
				t.Errorf("sync reported completion: %v", phases)
			}
			applies := 0
			for _, req := range srv.ExecRequests() {
				if env := req.GetEnv(); env[guestEnvWorkspace] != "" && env[guestEnvArchive] != "" {
					applies++
				}
			}
			ws := ds.GetWorkspacePath()
			if target == "archive" {
				if applies != 0 || slices.Contains(phases, TransferUploading) || slices.Contains(phases, TransferApplying) {
					t.Errorf("sync applied or counted the unacknowledged archive: %d apply calls, phases %v", applies, phases)
				}
				if _, err := os.Stat(filepath.Join(ws, "fixture.txt")); !errors.Is(err, os.ErrNotExist) {
					t.Errorf("archive input was applied: %v", err)
				}
			} else {
				if applies != 1 || !slices.Contains(phases, TransferApplying) || readGuest(t, ds, "fixture.txt") != content {
					t.Errorf("sync did not apply before the manifest write: %d apply calls, phases %v", applies, phases)
				}
			}
			if _, err := os.Stat(ws + manifestSuffix); !errors.Is(err, os.ErrNotExist) {
				t.Errorf("unexpected guest manifest: %v", err)
			}
			// An archive acknowledgement fails before apply, so sync releases the
			// lock. An unconfirmed manifest write keeps it, because the guest may
			// still apply that write.
			_, err = os.Stat(ws + lockSuffix)
			if target == "archive" && !errors.Is(err, os.ErrNotExist) || target == "manifest" && err != nil {
				t.Errorf("stat of lock after the %s acknowledgement mismatch = %v", target, err)
			}
		})
	}
}

func TestSyncRetainsPendingUpdatesWhenManifestAcknowledgementIsInvalid(t *testing.T) {
	t.Parallel()
	needPOSIX(t)
	upstream, srv, org := newTestClient(t, "")
	ds := newSession(t, upstream, srv, org, sandrunv1.GuestOs_GUEST_OS_LINUX)
	ws := ds.GetWorkspacePath()
	dir := newRepo(t, map[string]string{"a.txt": "alpha"}, nil, "")
	params := SyncParams{OrganizationID: org, DevSessionID: ds.GetDevSessionId(), LocalDir: dir}
	if _, err := upstream.Sync(t.Context(), params); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "a.txt"), []byte("bravo"), 0o644); err != nil {
		t.Fatal(err)
	}
	c := transferTestClient(t, srv.URL, transferHandlers{write: func(ctx context.Context, req *connect.Request[sandrunv1.WriteDevSessionFileRequest]) (*connect.Response[sandrunv1.WriteDevSessionFileResponse], error) {
		reply, err := upstream.DevSessions().WriteDevSessionFile(ctx, connect.NewRequest(req.Msg))
		if err == nil && req.Msg.GetPath() == ws+manifestSuffix {
			reply.Msg.Finished = false
		}
		return reply, err
	}})
	if res, err := c.Sync(t.Context(), params); res != nil || connect.CodeOf(err) != connect.CodeDataLoss {
		t.Fatalf("sync with invalid manifest acknowledgement = %+v, %v", res, err)
	}
	checkPendingUpdates(t, ws, "a.txt")
	sum := sha256.Sum256([]byte("bravo"))
	if got := guestManifest(t, ds).Files["a.txt"].SHA256; got != hex.EncodeToString(sum[:]) {
		t.Fatalf("manifest was not published before the invalid acknowledgement: digest %q", got)
	}
	// The unconfirmed manifest write keeps the sync lock until a forced sync.
	if res, err := upstream.Sync(t.Context(), params); res != nil || !errors.Is(err, ErrSyncLocked) {
		t.Fatalf("retry without force after invalid manifest acknowledgement = %+v, %v, want ErrSyncLocked", res, err)
	}
	checkPendingUpdates(t, ws, "a.txt")
	params.Force = true
	res, err := upstream.Sync(t.Context(), params)
	if err != nil || res.Uploaded != 1 || readGuest(t, ds, "a.txt") != "bravo" {
		t.Fatalf("forced retry after invalid manifest acknowledgement = %+v, %v", res, err)
	}
	checkPendingUpdates(t, ws)
}

func TestDownloadReadDeadlineKeepsDestination(t *testing.T) {
	t.Parallel()
	needPOSIX(t)
	setup, srv, org := newTestClient(t, "")
	ds := newSession(t, setup, srv, org, sandrunv1.GuestOs_GUEST_OS_LINUX)
	if err := os.WriteFile(filepath.Join(ds.GetWorkspacePath(), "fixture.txt"), []byte("new content"), 0o600); err != nil {
		t.Fatal(err)
	}
	dest := filepath.Join(t.TempDir(), "fixture.txt")
	if err := os.WriteFile(dest, []byte("previous content"), 0o600); err != nil {
		t.Fatal(err)
	}
	// firstChunk closes after the handler sent the first chunk, so the test
	// can prove that the stream started before the deadline expired. The
	// client may retry the read, so close it only once.
	firstChunk := make(chan struct{})
	var firstChunkOnce sync.Once
	c := transferTestClient(t, srv.URL, transferHandlers{read: func(ctx context.Context, _ *connect.Request[sandrunv1.ReadDevSessionFileRequest], stream *connect.ServerStream[sandrunv1.ReadDevSessionFileResponse]) error {
		if err := transferTestChunk(stream, 0, "new"); err != nil {
			return err
		}
		firstChunkOnce.Do(func() { close(firstChunk) })
		<-ctx.Done()
		return ctx.Err()
	}})
	c.timing.retryBudget = 300 * time.Millisecond
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	_, err := c.Download(ctx, DownloadParams{OrganizationID: org, DevSessionID: ds.GetDevSessionId(), GuestPath: "fixture.txt", LocalPath: dest})
	requireTransferDeadline(t, ctx, err)
	// A connection failure before the handler ran also ends in a deadline
	// error and leaves the destination untouched, so require the milestone.
	select {
	case <-firstChunk:
	default:
		t.Fatal("the read handler did not send the first chunk before the deadline expired")
	}
	if got, err := os.ReadFile(dest); err != nil || string(got) != "previous content" {
		t.Fatalf("destination after stalled read = %q, %v", got, err)
	}
}

// blockingWriter blocks its first Write until release is closed, then fails
// with err.
type blockingWriter struct {
	entered chan struct{}
	release chan struct{}
	err     error
	n       int
}

func (w *blockingWriter) Write(p []byte) (int, error) {
	close(w.entered)
	<-w.release
	return w.n, w.err
}

func TestReadGuestFileWriteErrorKeepsContext(t *testing.T) {
	t.Parallel()
	writeErr := errors.New("disk failure")
	for _, tc := range []struct {
		name  string
		short bool
		// end ends the caller context while the writer is blocked.
		end  func(cancel context.CancelFunc, ctx context.Context)
		want error
	}{
		{"canceled", false, func(cancel context.CancelFunc, _ context.Context) { cancel() }, context.Canceled},
		{"canceled short write", true, func(cancel context.CancelFunc, _ context.Context) { cancel() }, context.Canceled},
		{"deadline", false, func(_ context.CancelFunc, ctx context.Context) { <-ctx.Done() }, context.DeadlineExceeded},
		{"live context", false, nil, writeErr},
		{"live context short write", true, nil, io.ErrShortWrite},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// Fake time keeps the 200 ms deadline from expiring before the
			// transfer reaches Write, however slow the runner is: the clock
			// advances only when every goroutine of the bubble waits.
			synctest.Test(t, func(t *testing.T) {
				c := synctestTransferClient(t, transferHandlers{read: func(ctx context.Context, _ *connect.Request[sandrunv1.ReadDevSessionFileRequest], stream *connect.ServerStream[sandrunv1.ReadDevSessionFileResponse]) error {
					if err := transferTestChunk(stream, 0, "data"); err != nil {
						return err
					}
					<-ctx.Done()
					return ctx.Err()
				}})
				// The idle budget outlasts the test, so only the caller context can end the window.
				c.timing.retryBudget = time.Minute
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				if tc.name == "deadline" {
					ctx, cancel = context.WithTimeout(ctx, 200*time.Millisecond)
					defer cancel()
				}
				w := &blockingWriter{entered: make(chan struct{}), release: make(chan struct{}), err: writeErr}
				if tc.short {
					w.err, w.n = nil, 1
				}
				done := make(chan error, 1)
				go func() {
					_, err := c.readGuestFile(ctx, &sandrunv1.DevSession{}, "/test", 9, w, nil)
					done <- err
				}()
				// Wait for the writer, and fail at once when the transfer ends
				// first (for example when the context ends before the first
				// chunk reaches Write), because nothing else signals entry.
				select {
				case <-w.entered:
				case err := <-done:
					t.Fatalf("readGuestFile returned before the writer was entered: %v", err)
				case <-time.After(10 * time.Second):
					t.Fatal("the writer was not entered within 10 s of fake time")
				}
				if tc.end != nil {
					tc.end(cancel, ctx)
				}
				close(w.release)
				if err := <-done; !errors.Is(err, tc.want) {
					t.Fatalf("readGuestFile error = %v, want %v", err, tc.want)
				}
			})
		})
	}
}

// failingWriter writes the first n bytes of a call and then fails with err;
// a nil err with n below the call length is a short write.
type failingWriter struct {
	n   int
	err error
}

func (w *failingWriter) Write(p []byte) (int, error) { return min(w.n, len(p)), w.err }

// failAfterWriter accepts the first good calls and then fails: with err, or,
// when short is set, with a short write.
type failAfterWriter struct {
	good  int
	short bool
	err   error
	calls int
}

func (w *failAfterWriter) Write(p []byte) (int, error) {
	w.calls++
	if w.calls <= w.good {
		return len(p), nil
	}
	if w.short {
		return len(p) - 1, nil
	}
	return 0, w.err
}

// TestReadGuestFileCountsChunkWhenWriteFails checks that a chunk that passed
// validation and the read limit counts as received in the progress, even
// when its local write fails while the transfer is live. The file and the
// archive download share readGuestFile, so one table covers both. The case
// "chunk over the limit" is the control: the read limit rejects that chunk
// before the write, so it stays out of the progress.
func TestReadGuestFileCountsChunkWhenWriteFails(t *testing.T) {
	t.Parallel()
	writeErr := errors.New("disk failure")
	for _, tc := range []struct {
		name         string
		w            io.Writer
		chunks       []string
		limit        int64
		wantErr      func(error) bool
		wantProgress []int64
		wantOffset   int64
	}{
		{name: "write error on the first chunk", w: &failingWriter{err: writeErr}, chunks: []string{"abc"}, limit: 9,
			wantErr: func(err error) bool { return errors.Is(err, writeErr) }, wantProgress: []int64{3}},
		{name: "short write on the first chunk", w: &failingWriter{n: 1}, chunks: []string{"abc"}, limit: 9,
			wantErr: func(err error) bool { return errors.Is(err, io.ErrShortWrite) }, wantProgress: []int64{3}},
		{name: "write error after a good chunk", w: &failAfterWriter{good: 1, err: writeErr}, chunks: []string{"abc", "de"}, limit: 9,
			wantErr: func(err error) bool { return errors.Is(err, writeErr) }, wantProgress: []int64{3, 5}, wantOffset: 3},
		{name: "short write after a good chunk", w: &failAfterWriter{good: 1, short: true}, chunks: []string{"abc", "de"}, limit: 9,
			wantErr: func(err error) bool { return errors.Is(err, io.ErrShortWrite) }, wantProgress: []int64{3, 5}, wantOffset: 3},
		{name: "chunk over the limit", w: &failAfterWriter{good: 1, err: writeErr}, chunks: []string{"abc", "defg"}, limit: 5,
			wantErr: func(err error) bool { var l *readLimitError; return errors.As(err, &l) && l.observed == 7 }, wantProgress: []int64{3}, wantOffset: 3},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := transferTestClient(t, "", transferHandlers{read: func(ctx context.Context, _ *connect.Request[sandrunv1.ReadDevSessionFileRequest], stream *connect.ServerStream[sandrunv1.ReadDevSessionFileResponse]) error {
				var off int64
				for _, chunk := range tc.chunks {
					if err := transferTestChunk(stream, off, chunk); err != nil {
						return err
					}
					off += int64(len(chunk))
				}
				<-ctx.Done()
				return ctx.Err()
			}})
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			var progress []int64
			n, err := c.readGuestFile(ctx, &sandrunv1.DevSession{}, "/test", tc.limit, tc.w, func(done int64) { progress = append(progress, done) })
			if err == nil || !tc.wantErr(err) {
				t.Fatalf("readGuestFile error = %v", err)
			}
			if n != tc.wantOffset {
				t.Errorf("returned offset = %d, want %d", n, tc.wantOffset)
			}
			if !slices.Equal(progress, tc.wantProgress) {
				t.Errorf("progress = %v, want %v", progress, tc.wantProgress)
			}
		})
	}
}
