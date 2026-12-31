// SPDX-License-Identifier: FSL-1.1-ALv2

package control

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"
	v1 "github.com/delinoio/mono/protos/delino/lino/v1"
	"github.com/delinoio/mono/protos/delino/lino/v1/linov1connect"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

const rateDetailType = "delino.lino.v1.RateLimitDetail"

func rpcRequest(ctx context.Context, token, procedure, body string) *http.Request {
	r := httptest.NewRequestWithContext(ctx, http.MethodPost, procedure, strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	if token != "" {
		r.Header.Set("Authorization", "Bearer "+token)
	}
	return r
}

func callRPC(h http.Handler, r *http.Request) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

func wantStatus(t *testing.T, w *httptest.ResponseRecorder, status int) {
	t.Helper()
	if w.Code != status {
		t.Fatalf("status = %d, want %d", w.Code, status)
	}
}

func wantRateLimit(t *testing.T, w *httptest.ResponseRecorder) {
	t.Helper()
	wantStatus(t, w, http.StatusTooManyRequests)
	var wire struct {
		Code    string
		Details []struct{ Type string }
	}
	if err := json.Unmarshal(w.Body.Bytes(), &wire); err != nil {
		t.Fatal(err)
	}
	if wire.Code != "resource_exhausted" || len(wire.Details) != 1 || wire.Details[0].Type != rateDetailType {
		t.Fatalf("rate-limit error = %+v", wire)
	}
}

type unreadBody struct{ t *testing.T }

func (b unreadBody) Read([]byte) (int, error) {
	b.t.Error("rejected request read its body")
	return 0, io.EOF
}

func (unreadBody) Close() error { return nil }

func TestRequestRateLimit(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	now := time.Unix(0, 0)
	h := handler(nil, fakeIssuer{}, "share-client", func() time.Time { return now })
	home := linov1connect.LinoServiceGetHomeProcedure
	save := linov1connect.LinoServiceSaveMemoryProcedure

	for range 61 {
		r := rpcRequest(ctx, "", home, "{}")
		r.Body, r.ContentLength = unreadBody{t}, -1
		wantStatus(t, callRPC(h, r), http.StatusUnauthorized)
		r = rpcRequest(ctx, "capture", linov1connect.LinoServiceGetMemoryProcedure, "{}")
		wantStatus(t, callRPC(h, r), http.StatusForbidden)
	}
	for range 60 {
		wantStatus(t, callRPC(h, rpcRequest(ctx, "capture", home, "{}")), http.StatusOK)
	}
	r := rpcRequest(ctx, "alice", save, "{}")
	r.Body = unreadBody{t}
	wantRateLimit(t, callRPC(h, r))
	wantStatus(t, callRPC(h, rpcRequest(ctx, "bob", save, "{}")), http.StatusBadRequest)
	now = now.Add(500 * time.Millisecond)
	wantStatus(t, callRPC(h, rpcRequest(ctx, "capture", home, "{}")), http.StatusOK)
	wantRateLimit(t, callRPC(h, rpcRequest(ctx, "capture", home, "{}")))
}

type heldRPC struct {
	ctx     context.Context
	cancel  context.CancelFunc
	entered chan struct{}
	resume  chan struct{}
	done    chan struct{}
}

func holdRPC(t *testing.T) *heldRPC {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	held := &heldRPC{ctx, cancel, make(chan struct{}), make(chan struct{}), make(chan struct{})}
	t.Cleanup(func() {
		cancel()
		<-held.done
	})
	return held
}

func (h *heldRPC) wait(t *testing.T) {
	t.Helper()
	select {
	case <-h.entered:
	case <-h.done:
		t.Fatal("handler returned before reaching transfer")
	case <-time.After(5 * time.Second):
		t.Fatal("handler did not reach transfer")
	}
}

func (h *heldRPC) hold() error {
	close(h.entered)
	select {
	case <-h.ctx.Done():
		return h.ctx.Err()
	case <-h.resume:
		return nil
	}
}

type heldUpload struct{ *heldRPC }

func (u heldUpload) Read([]byte) (int, error) {
	if err := u.hold(); err != nil {
		return 0, err
	}
	return 0, io.EOF
}

func (heldUpload) Close() error { return nil }

func startUpload(t *testing.T, h http.Handler, token string) *heldRPC {
	t.Helper()
	held := holdRPC(t)
	r := rpcRequest(held.ctx, token, linov1connect.LinoServiceSaveMemoryProcedure, "")
	r.Body, r.ContentLength = heldUpload{held}, -1
	go func() {
		defer close(held.done)
		callRPC(h, r)
	}()
	held.wait(t)
	return held
}

func TestUploadSlots(t *testing.T) {
	t.Parallel()
	h := Handler(nil, fakeIssuer{}, "share-client")
	first := startUpload(t, h, "capture")
	second := startUpload(t, h, "alice")
	home := linov1connect.LinoServiceGetHomeProcedure
	save := linov1connect.LinoServiceSaveMemoryProcedure
	for _, tc := range []struct {
		name, encodingHeader string
		size                 int64
	}{
		{name: "above cutoff", size: largeTransferBytes + 1},
		{name: "unknown length", size: -1},
		{name: "HTTP compression", encodingHeader: "Content-Encoding", size: 8},
		{name: "gRPC compression", encodingHeader: "Grpc-Encoding", size: 8},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := rpcRequest(t.Context(), "alice", save, "{}")
			r.Body, r.ContentLength = unreadBody{t}, tc.size
			if tc.encodingHeader != "" {
				r.Header.Set(tc.encodingHeader, "gzip")
			}
			wantRateLimit(t, callRPC(h, r))
		})
	}
	r := rpcRequest(t.Context(), "capture", home, "{}")
	r.ContentLength = largeTransferBytes
	r.Header.Set("Content-Encoding", "identity")
	wantStatus(t, callRPC(h, r), http.StatusOK)
	startUpload(t, h, "bob")

	for _, subject := range []string{"bob", "carol", "carol", "drew", "drew"} {
		startUpload(t, h, subject)
	}
	r = rpcRequest(t.Context(), "eve", save, "{}")
	r.Body, r.ContentLength = unreadBody{t}, -1
	wantRateLimit(t, callRPC(h, r))
	first.cancel()
	<-first.done
	startUpload(t, h, "alice")
	close(second.resume)
	<-second.done
	startUpload(t, h, "eve")
}

func TestTypedUploadRejectionOnGRPC(t *testing.T) {
	t.Parallel()
	h := Handler(nil, fakeIssuer{}, "share-client")
	startUpload(t, h, "alice")
	startUpload(t, h, "alice")
	server := httptest.NewUnstartedServer(h)
	server.EnableHTTP2 = true
	server.StartTLS()
	t.Cleanup(server.Close)
	for _, protocol := range []connect.ClientOption{connect.WithGRPC(), connect.WithGRPCWeb()} {
		c := linov1connect.NewLinoServiceClient(server.Client(), server.URL, protocol,
			connect.WithSendGzip(), connect.WithCompressMinBytes(1))
		_, err := c.SaveMemory(t.Context(), auth("alice", &v1.SaveMemoryRequest{Text: "Small request with compression"}))
		var rpcErr *connect.Error
		if !errors.As(err, &rpcErr) || rpcErr.Code() != connect.CodeResourceExhausted || len(rpcErr.Details()) != 1 {
			t.Fatalf("gRPC rate-limit error = %v", err)
		}
		if value, err := rpcErr.Details()[0].Value(); err != nil {
			t.Fatal(err)
		} else if _, ok := value.(*v1.RateLimitDetail); !ok {
			t.Fatalf("gRPC rate-limit detail = %T", value)
		}
	}
}

type heldDownload struct {
	http.ResponseWriter
	*heldRPC
}

func (d heldDownload) Write(b []byte) (int, error) {
	if err := d.hold(); err != nil {
		return 0, err
	}
	return len(b), nil
}

func memoryRequest(ctx context.Context, subject, memoryID string) *http.Request {
	return rpcRequest(ctx, subject, linov1connect.LinoServiceGetMemoryProcedure, fmt.Sprintf(`{"memoryId":%q}`, memoryID))
}

func startDownload(t *testing.T, h http.Handler, subject, memoryID string) *heldRPC {
	t.Helper()
	held := holdRPC(t)
	go func() {
		defer close(held.done)
		h.ServeHTTP(heldDownload{httptest.NewRecorder(), held}, memoryRequest(held.ctx, subject, memoryID))
	}()
	held.wait(t)
	return held
}

type queryLogKey struct{}
type queryLog struct{}

func (queryLog) TraceQueryStart(ctx context.Context, _ *pgx.Conn, data pgx.TraceQueryStartData) context.Context {
	if queries, ok := ctx.Value(queryLogKey{}).(*[]string); ok {
		*queries = append(*queries, data.SQL)
	}
	return ctx
}

func (queryLog) TraceQueryEnd(context.Context, *pgx.Conn, pgx.TraceQueryEndData) {}

func TestDownloadSlots(t *testing.T) {
	t.Parallel()
	conf := database(t).Config()
	conf.ConnConfig.Tracer = queryLog{}
	pool, err := pgxpool.NewWithConfig(t.Context(), conf)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	ctx := t.Context()
	h := Handler(pool, fakeIssuer{}, "share-client")
	c := client(t, pool)
	save := func(subject string, content []byte) string {
		res, err := c.SaveMemory(ctx, auth(subject, &v1.SaveMemoryRequest{RequestId: id(t), Name: "fixture.bin", Content: content}))
		if err != nil {
			t.Fatal(err)
		}
		return res.Msg.Memory.MemoryId
	}
	content := bytes.Repeat([]byte{42}, largeTransferBytes+1)
	large := make(map[string]string)
	for _, subject := range []string{"alice", "bob", "carol", "drew", "eve"} {
		large[subject] = save(subject, content)
	}
	small := save("alice", content[:largeTransferBytes])

	upload := startUpload(t, h, "alice")
	first := startDownload(t, h, "alice", large["alice"])
	second := startDownload(t, h, "alice", large["alice"])
	var queries []string
	traced := context.WithValue(ctx, queryLogKey{}, &queries)
	wantRateLimit(t, callRPC(h, memoryRequest(traced, "alice", large["alice"])))
	if len(queries) != 1 || !strings.HasPrefix(queries[0], "SELECT octet_length(content)") {
		t.Fatalf("rejected download queries = %q", queries)
	}
	wantStatus(t, callRPC(h, memoryRequest(ctx, "alice", large["bob"])), http.StatusNotFound)
	wantStatus(t, callRPC(h, memoryRequest(ctx, "alice", small)), http.StatusOK)
	startUpload(t, h, "alice")
	close(upload.resume)
	<-upload.done

	for _, subject := range []string{"bob", "bob", "carol", "carol", "drew", "drew"} {
		startDownload(t, h, subject, large[subject])
	}
	wantRateLimit(t, callRPC(h, memoryRequest(ctx, "eve", large["eve"])))
	first.cancel()
	<-first.done
	startDownload(t, h, "alice", large["alice"])
	close(second.resume)
	<-second.done
	startDownload(t, h, "eve", large["eve"])
}

func TestSerialSharingAndPolling(t *testing.T) {
	t.Parallel()
	c := client(t, database(t))
	ctx := t.Context()
	content := bytes.Repeat([]byte{42}, largeTransferBytes+1)
	for i := range 24 {
		if _, err := c.GetHome(ctx, auth("alice", &v1.GetHomeRequest{})); err != nil {
			t.Fatal(err)
		}
		attachment := content[:8]
		if i%4 == 0 {
			attachment = content
		}
		saved, err := c.SaveMemory(ctx, auth("capture", &v1.SaveMemoryRequest{
			RequestId: id(t), Name: "fixture.bin", Content: attachment,
		}))
		if err != nil {
			t.Fatal(err)
		}
		memoryID := saved.Msg.Memory.MemoryId
		if memoryID == "" {
			t.Fatal("missing saved item ID")
		}
		if i%4 == 0 {
			res, err := c.GetMemory(ctx, auth("alice", &v1.GetMemoryRequest{MemoryId: memoryID}))
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(res.Msg.Content, attachment) {
				t.Fatal("download differs from the saved attachment")
			}
		}
	}
}
