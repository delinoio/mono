// SPDX-License-Identifier: FSL-1.1-ALv2

package api

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/types/known/emptypb"
	"google.golang.org/protobuf/types/known/structpb"
	"google.golang.org/protobuf/types/known/timestamppb"
)

const responseProcedure = "/test.ResponseService/Respond"

// validSeconds and invalidSeconds are Timestamp seconds that the protobuf JSON
// encoding accepts and rejects. Binary protobuf accepts both, so only the JSON
// protocols can fail to serialize the synthetic response.
const (
	validSeconds   = 1_700_000_000
	invalidSeconds = 1 << 60
)

// TestRPCRecordForResponseSerialization checks that the single `rpc` record of
// a unary call holds the code that the client receives, also when connect-go
// fails to serialize the response after the handler and the interceptors
// returned successfully.
func TestRPCRecordForResponseSerialization(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name        string
		contentType string
		protoMajor  int
		// frame wraps the JSON request message for the protocol.
		frame func(string) string
	}{
		{name: "connect json", contentType: "application/json", protoMajor: 1, frame: func(m string) string { return m }},
		{name: "grpc json", contentType: "application/grpc+json", protoMajor: 2, frame: envelope},
		{name: "grpc-web json", contentType: "application/grpc-web+json", protoMajor: 1, frame: envelope},
	} {
		for _, rc := range []struct {
			name     string
			seconds  int64
			wantCode string
		}{
			{name: "valid response", seconds: validSeconds, wantCode: "ok"},
			{name: "unserializable response", seconds: invalidSeconds, wantCode: "internal"},
		} {
			t.Run(tt.name+"/"+rc.name, func(t *testing.T) {
				t.Parallel()
				var logs bytes.Buffer
				l := NewLogInterceptor(slog.New(slog.NewJSONHandler(&logs, nil)))
				handler := l.WrapMount(connect.NewUnaryHandler(responseProcedure,
					func(ctx context.Context, _ *connect.Request[emptypb.Empty]) (*connect.Response[timestamppb.Timestamp], error) {
						// The caller observer would report the authenticated user.
						if slot, _ := ctx.Value(callerSlotKey{}).(*callerSlot); slot != nil {
							slot.userID = "user-1"
						}
						return connect.NewResponse(&timestamppb.Timestamp{Seconds: rc.seconds}), nil
					}, connect.WithInterceptors(l)))
				req := httptest.NewRequest(http.MethodPost, responseProcedure, strings.NewReader(tt.frame("{}")))
				req.Header.Set("Content-Type", tt.contentType)
				req.ProtoMajor = tt.protoMajor
				rec := httptest.NewRecorder()
				handler.ServeHTTP(rec, req)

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
				if record.Msg != "rpc" || record.Procedure != responseProcedure || record.Code != rc.wantCode ||
					record.UserID == nil || *record.UserID != "user-1" || record.DurationMS == nil {
					t.Errorf("record %s, want an rpc record with code %q, user_id user-1 and a duration_ms (response: status %d, body %q)",
						lines[0], rc.wantCode, rec.Code, rec.Body.String())
				}
			})
		}
	}
}

// envelope wraps a message in a gRPC message frame.
func envelope(message string) string {
	header := make([]byte, 5)
	binary.BigEndian.PutUint32(header[1:], uint32(len(message)))
	return string(header) + message
}

// TestRPCRecordForSuccessBodyWithCodeField checks that the code of a success
// response is never read from its body: a Connect success body is the message,
// and a message can hold a field named `code`.
func TestRPCRecordForSuccessBodyWithCodeField(t *testing.T) {
	t.Parallel()
	var logs bytes.Buffer
	l := NewLogInterceptor(slog.New(slog.NewJSONHandler(&logs, nil)))
	handler := l.WrapMount(connect.NewUnaryHandler(responseProcedure,
		func(context.Context, *connect.Request[emptypb.Empty]) (*connect.Response[structpb.Struct], error) {
			body, err := structpb.NewStruct(map[string]any{"code": "internal"})
			if err != nil {
				return nil, err
			}
			return connect.NewResponse(body), nil
		}, connect.WithInterceptors(l)))
	req := httptest.NewRequest(http.MethodPost, responseProcedure, strings.NewReader("{}"))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"code"`) {
		t.Fatalf("response status %d body %q, want a 200 success body with a code field", rec.Code, rec.Body.String())
	}
	lines := strings.Split(strings.TrimSpace(logs.String()), "\n")
	if len(lines) != 1 || !strings.Contains(lines[0], `"code":"ok"`) {
		t.Errorf("log records %q, want exactly one with code ok", logs.String())
	}
}
