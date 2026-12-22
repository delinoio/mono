// SPDX-License-Identifier: FSL-1.1-ALv2

package api

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/types/known/emptypb"
)

const (
	panicProcedure = "/test.PanicService/Panic"
	panicPayload   = "secret-panic-payload"
)

// TestRPCRecordForPanic checks that a request which unwinds through the log
// interceptor or its mount wrapper writes exactly one `rpc` record without the
// panic value, and that the panic continues to the caller unchanged.
func TestRPCRecordForPanic(t *testing.T) {
	t.Parallel()
	unary := func(l *LogInterceptor) http.Handler {
		return l.WrapMount(connect.NewUnaryHandler(panicProcedure,
			func(context.Context, *connect.Request[emptypb.Empty]) (*connect.Response[emptypb.Empty], error) {
				panic(panicPayload)
			}, connect.WithInterceptors(l)))
	}
	stream := func(l *LogInterceptor) http.Handler {
		return l.WrapMount(connect.NewServerStreamHandler(panicProcedure,
			func(context.Context, *connect.Request[emptypb.Empty], *connect.ServerStream[emptypb.Empty]) error {
				panic(panicPayload)
			}, connect.WithInterceptors(l)))
	}
	beforeInterceptor := func(l *LogInterceptor) http.Handler {
		return l.WrapMount(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
			panic(panicPayload)
		}))
	}
	for _, tt := range []struct {
		name        string
		handler     func(*LogInterceptor) http.Handler
		contentType string
		body        string
	}{
		{name: "unary", handler: unary, contentType: "application/json", body: "{}"},
		// A Connect streaming request is one enveloped message.
		{name: "server stream", handler: stream, contentType: "application/connect+json", body: "\x00\x00\x00\x00\x02{}"},
		{name: "before the interceptor", handler: beforeInterceptor, contentType: "application/json", body: "{}"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			var logs bytes.Buffer
			handler := tt.handler(NewLogInterceptor(slog.New(slog.NewJSONHandler(&logs, nil))))
			req := httptest.NewRequest(http.MethodPost, panicProcedure, strings.NewReader(tt.body))
			req.Header.Set("Content-Type", tt.contentType)

			var recovered any
			func() {
				defer func() { recovered = recover() }()
				handler.ServeHTTP(httptest.NewRecorder(), req)
			}()

			if recovered != panicPayload {
				t.Errorf("recovered %v, want the original panic value", recovered)
			}
			if strings.Contains(logs.String(), panicPayload) {
				t.Errorf("the log holds the panic value:\n%s", logs.String())
			}
			lines := strings.Split(strings.TrimSpace(logs.String()), "\n")
			if len(lines) != 1 {
				t.Fatalf("%d log records, want 1:\n%s", len(lines), logs.String())
			}
			var record struct {
				Msg        string  `json:"msg"`
				Procedure  string  `json:"procedure"`
				Code       string  `json:"code"`
				UserID     *string `json:"user_id"`
				DurationMS *int64  `json:"duration_ms"`
			}
			if err := json.Unmarshal([]byte(lines[0]), &record); err != nil {
				t.Fatalf("log line is not JSON: %q: %v", lines[0], err)
			}
			if record.Msg != "rpc" || record.Procedure != panicProcedure || record.Code != "internal" ||
				record.UserID == nil || *record.UserID != "" || record.DurationMS == nil {
				t.Errorf("record %s, want an rpc record with code internal, an empty user_id and a duration_ms", lines[0])
			}
		})
	}
}
