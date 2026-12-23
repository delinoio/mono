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

	"github.com/delinoio/mono/servers/accounts-api/internal/auth"
)

// callerInjector stands in for the authentication interceptor: it stores a
// fixed caller in the context before the CallerObserver runs.
type callerInjector struct{ caller auth.Caller }

func (c callerInjector) WrapUnary(next connect.UnaryFunc) connect.UnaryFunc {
	return func(ctx context.Context, req connect.AnyRequest) (connect.AnyResponse, error) {
		return next(auth.WithCaller(ctx, c.caller), req)
	}
}

func (callerInjector) WrapStreamingClient(next connect.StreamingClientFunc) connect.StreamingClientFunc {
	return next
}

func (callerInjector) WrapStreamingHandler(next connect.StreamingHandlerFunc) connect.StreamingHandlerFunc {
	return next
}

// TestRPCRecordUserIDByCallerKind checks that the `rpc` record holds the
// Logto user ID of a user caller and no application ID of a machine caller.
func TestRPCRecordUserIDByCallerKind(t *testing.T) {
	t.Parallel()
	const procedure = "/test.KindService/Call"
	for _, tt := range []struct {
		name   string
		caller auth.Caller
		want   string
	}{
		{name: "user", caller: auth.Caller{Token: auth.Token{Subject: "logto-user-1"}, Kind: auth.TokenKindUser}, want: "logto-user-1"},
		{name: "machine", caller: auth.Caller{Token: auth.Token{Subject: "application-1"}, Kind: auth.TokenKindMachineToMachine}, want: ""},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			var logs bytes.Buffer
			l := NewLogInterceptor(slog.New(slog.NewJSONHandler(&logs, nil)))
			handler := connect.NewUnaryHandler(procedure,
				func(context.Context, *connect.Request[emptypb.Empty]) (*connect.Response[emptypb.Empty], error) {
					return connect.NewResponse(&emptypb.Empty{}), nil
				}, connect.WithInterceptors(l, callerInjector{caller: tt.caller}, CallerObserver{}))
			req := httptest.NewRequest(http.MethodPost, procedure, strings.NewReader("{}"))
			req.Header.Set("Content-Type", "application/json")
			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, req)
			if rec.Code != http.StatusOK {
				t.Fatalf("status %d, want 200: %s", rec.Code, rec.Body.String())
			}
			var record struct {
				Msg    string  `json:"msg"`
				UserID *string `json:"user_id"`
			}
			if err := json.Unmarshal(bytes.TrimSpace(logs.Bytes()), &record); err != nil {
				t.Fatalf("log is not one JSON record: %q: %v", logs.String(), err)
			}
			if record.Msg != "rpc" || record.UserID == nil || *record.UserID != tt.want {
				t.Errorf("record = %+v, want user_id %q", record, tt.want)
			}
			if strings.Contains(logs.String(), "application-1") {
				t.Errorf("the log holds the application ID:\n%s", logs.String())
			}
		})
	}
}
