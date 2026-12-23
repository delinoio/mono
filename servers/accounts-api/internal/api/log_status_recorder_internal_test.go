// SPDX-License-Identifier: FSL-1.1-ALv2

package api

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// TestStatusRecorderErrorCode checks the code that WrapMount reads from the
// response of a request that failed before the interceptors, for every wire
// protocol of the mount. It needs no database.
func TestStatusRecorderErrorCode(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name         string
		status       int
		header       http.Header
		body         string
		wantCode     string
		wantLoggable bool
	}{
		{
			// connect-go stores the status of a native gRPC response under the
			// http.TrailerPrefix key, with an implicit 200 status.
			name:         "native grpc trailer status",
			header:       http.Header{"Content-Type": {"application/grpc"}, http.TrailerPrefix + "Grpc-Status": {"8"}},
			wantCode:     "resource_exhausted",
			wantLoggable: true,
		},
		{
			name:         "native grpc trailer status with the key as canonicalized by net/http",
			header:       http.Header{"Content-Type": {"application/grpc"}, http.CanonicalHeaderKey(http.TrailerPrefix + "grpc-status"): {"3"}},
			wantCode:     "invalid_argument",
			wantLoggable: true,
		},
		{
			name:         "plain grpc status header",
			header:       http.Header{"Content-Type": {"application/grpc"}, "Grpc-Status": {"3"}},
			wantCode:     "invalid_argument",
			wantLoggable: true,
		},
		{
			name:         "grpc-web trailers frame",
			header:       http.Header{"Content-Type": {"application/grpc-web+proto"}},
			body:         "\x80\x00\x00\x00\x12grpc-status: 8\r\n",
			wantCode:     "resource_exhausted",
			wantLoggable: true,
		},
		{
			name:         "connect json error",
			status:       http.StatusTooManyRequests,
			header:       http.Header{"Content-Type": {"application/json"}},
			body:         `{"code":"resource_exhausted","message":"too large"}`,
			wantCode:     "resource_exhausted",
			wantLoggable: true,
		},
		{
			name:         "truncated message after a complete code",
			status:       http.StatusBadRequest,
			header:       http.Header{"Content-Type": {"application/json"}},
			body:         `{"code":"invalid_argument","message":"` + strings.Repeat("x", 4096),
			wantCode:     "invalid_argument",
			wantLoggable: true,
		},
		{
			name:         "truncated code falls back to the http status",
			status:       http.StatusBadRequest,
			header:       http.Header{"Content-Type": {"application/json"}},
			body:         `{"code":"invalid_arg`,
			wantCode:     "internal",
			wantLoggable: true,
		},
		{
			name:         "non string code falls back to the http status",
			status:       http.StatusBadRequest,
			header:       http.Header{"Content-Type": {"application/json"}},
			body:         `{"code":3,"message":"x"}`,
			wantCode:     "internal",
			wantLoggable: true,
		},
		{
			name:         "unknown code falls back to the http status",
			status:       http.StatusBadRequest,
			header:       http.Header{"Content-Type": {"application/json"}},
			body:         `{"code":"bogus","message":"x"}`,
			wantCode:     "internal",
			wantLoggable: true,
		},
		{
			name:         "nested code before the top-level code",
			status:       http.StatusBadRequest,
			header:       http.Header{"Content-Type": {"application/json"}},
			body:         `{"details":[{"code":"not_found"}],"code":"invalid_argument","message":"x"}`,
			wantCode:     "invalid_argument",
			wantLoggable: true,
		},
		{
			name:         "only a nested code falls back to the http status",
			status:       http.StatusBadRequest,
			header:       http.Header{"Content-Type": {"application/json"}},
			body:         `{"details":{"code":"not_found"}}`,
			wantCode:     "internal",
			wantLoggable: true,
		},
		{
			name:         "native grpc without a status falls back to the http status",
			header:       http.Header{"Content-Type": {"application/grpc"}},
			wantCode:     "unknown",
			wantLoggable: true,
		},
		{
			name:   "unknown path is not a procedure",
			status: http.StatusNotFound,
			header: http.Header{"Content-Type": {"text/plain"}},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			rec := httptest.NewRecorder()
			rw := &statusRecorder{ResponseWriter: rec, state: &requestState{}}
			for k, v := range tt.header {
				rw.Header()[k] = v
			}
			if tt.status != 0 {
				rw.WriteHeader(tt.status)
			}
			if tt.body != "" {
				if _, err := rw.Write([]byte(tt.body)); err != nil {
					t.Fatal(err)
				}
			}
			code, ok := rw.errorCode()
			if ok != tt.wantLoggable || code != tt.wantCode {
				t.Errorf("errorCode() = %q, %v; want %q, %v", code, ok, tt.wantCode, tt.wantLoggable)
			}
		})
	}
}
