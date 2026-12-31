// SPDX-License-Identifier: FSL-1.1-ALv2

package cors

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestHandler(t *testing.T) {
	t.Parallel()
	const console = "https://console.example.org"
	const allowed = "Authorization, Content-Type, Connect-Protocol-Version, Connect-Timeout-Ms, " +
		"Connect-Content-Encoding, Connect-Accept-Encoding, Grpc-Timeout, X-Grpc-Web, X-User-Agent"
	next := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Add("Vary", "Accept-Encoding")
		w.WriteHeader(http.StatusTeapot)
	})
	for name, tc := range map[string]struct {
		method, origin, requestMethod string
		extra                         []string
		status                        int
		allowOrigin, allowHeaders     string
		passed                        bool
	}{
		"no origin":            {method: http.MethodPost, status: http.StatusTeapot, passed: true},
		"other origin":         {method: http.MethodPost, origin: "https://other.example.org", status: http.StatusTeapot, passed: true},
		"other preflight":      {method: http.MethodOptions, origin: "https://other.example.org", requestMethod: "POST", status: http.StatusForbidden},
		"other options":        {method: http.MethodOptions, origin: "https://other.example.org", status: http.StatusForbidden},
		"options without cors": {method: http.MethodOptions, status: http.StatusTeapot, passed: true},
		"allowed request":      {method: http.MethodPost, origin: console, status: http.StatusTeapot, allowOrigin: console, passed: true},
		"allowed options":      {method: http.MethodOptions, origin: console, status: http.StatusTeapot, allowOrigin: console, passed: true},
		"allowed preflight": {
			method: http.MethodOptions, origin: console, requestMethod: "POST",
			status: http.StatusNoContent, allowOrigin: console, allowHeaders: allowed,
		},
		"extra header": {
			method: http.MethodOptions, origin: console, requestMethod: "POST", extra: []string{"Example-Grant-Id"},
			status: http.StatusNoContent, allowOrigin: console, allowHeaders: allowed + ", Example-Grant-Id",
		},
	} {
		t.Run(name, func(t *testing.T) {
			r := httptest.NewRequest(tc.method, "/", nil)
			if tc.origin != "" {
				r.Header.Set("Origin", tc.origin)
			}
			if tc.requestMethod != "" {
				r.Header.Set("Access-Control-Request-Method", tc.requestMethod)
			}
			w := httptest.NewRecorder()
			Handler([]string{console}, next, tc.extra...).ServeHTTP(w, r)
			if w.Code != tc.status {
				t.Errorf("status = %d, want %d", w.Code, tc.status)
			}
			h := w.Header()
			vary := h.Values("Vary")
			want := 1
			if tc.passed {
				want = 2
			}
			if len(vary) != want || vary[0] != "Origin" {
				t.Errorf("Vary = %q, want Origin first of %d values", vary, want)
			}
			if got := h.Get("Access-Control-Allow-Origin"); got != tc.allowOrigin {
				t.Errorf("Access-Control-Allow-Origin = %q, want %q", got, tc.allowOrigin)
			}
			if got := h.Get("Access-Control-Allow-Headers"); got != tc.allowHeaders {
				t.Errorf("Access-Control-Allow-Headers = %q, want %q", got, tc.allowHeaders)
			}
			maxAge, methods := "", ""
			if tc.allowHeaders != "" {
				maxAge, methods = "7200", "GET, POST"
			}
			if got := h.Get("Access-Control-Max-Age"); got != maxAge {
				t.Errorf("Access-Control-Max-Age = %q, want %q", got, maxAge)
			}
			if got := h.Get("Access-Control-Allow-Methods"); got != methods {
				t.Errorf("Access-Control-Allow-Methods = %q, want %q", got, methods)
			}
		})
	}
}
