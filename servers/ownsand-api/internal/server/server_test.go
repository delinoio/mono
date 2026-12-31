// SPDX-License-Identifier: FSL-1.1-ALv2

package server

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestHealthz(t *testing.T) {
	t.Parallel()
	h := NewHandler(Options{})
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/healthz", nil))
	if rec.Code != http.StatusOK || strings.TrimSpace(rec.Body.String()) != `{"status":"ok"}` {
		t.Fatalf("healthz = %d %q", rec.Code, rec.Body.String())
	}
}

func TestCORS(t *testing.T) {
	t.Parallel()
	h := NewHandler(Options{CORSOrigins: []string{"https://console.delino.io"}, Mounts: []Mount{{Path: "/x/", Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {})}}})
	pre := httptest.NewRequest(http.MethodOptions, "/x/y", nil)
	pre.Header.Set("Origin", "https://console.delino.io")
	pre.Header.Set("Access-Control-Request-Method", "POST")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, pre)
	if rec.Code != http.StatusNoContent || rec.Header().Get("Access-Control-Allow-Origin") != "https://console.delino.io" ||
		!strings.Contains(rec.Header().Get("Access-Control-Allow-Headers"), "Ownsand-Relay-Grant-Id") ||
		!strings.Contains(rec.Header().Get("Access-Control-Allow-Headers"), "Delino-Key-Scope") {
		t.Fatalf("preflight = %d %v", rec.Code, rec.Header())
	}
	evil := httptest.NewRequest(http.MethodOptions, "/x/y", nil)
	evil.Header.Set("Origin", "https://ownsand.delino.io")
	evil.Header.Set("Access-Control-Request-Method", "POST")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, evil)
	if rec.Code != http.StatusForbidden || rec.Header().Get("Access-Control-Allow-Origin") != "" {
		t.Fatalf("foreign preflight = %d %v", rec.Code, rec.Header())
	}
}

// TestCORSMatchesBrowserSerializedOrigin checks that the middleware, which
// compares the Origin header by exact string match, accepts the form that a
// browser sends for an origin that config.Load canonicalized (lower-case host,
// no default port), keeps other ports distinct and sends Vary: Origin.
func TestCORSMatchesBrowserSerializedOrigin(t *testing.T) {
	t.Parallel()
	h := NewHandler(Options{CORSOrigins: []string{"https://console.delino.io", "http://console.delino.localhost:8080", "http://127.0.0.1:3000", "https://[::1]"}})
	for origin, want := range map[string]int{
		"https://console.delino.io":            http.StatusNoContent,
		"http://console.delino.localhost:8080": http.StatusNoContent,
		"https://console.delino.io:8443":       http.StatusForbidden,
		"http://console.delino.localhost":      http.StatusForbidden,
		"http://console.delino.io":             http.StatusForbidden,
		// config.Load stores http://127.1:3000 as this origin, which a browser sends.
		"http://127.0.0.1:3000": http.StatusNoContent,
		"http://127.0.0.1:3001": http.StatusForbidden,
		"http://127.0.0.2:3000": http.StatusForbidden,
		// config.Load stores https://[0:0:0:0:0:0:0:1]:443 as this origin, which a browser sends.
		"https://[::1]":      http.StatusNoContent,
		"https://[::2]":      http.StatusForbidden,
		"https://[::1]:8443": http.StatusForbidden,
	} {
		req := httptest.NewRequest(http.MethodOptions, "/x/y", nil)
		req.Header.Set("Origin", origin)
		req.Header.Set("Access-Control-Request-Method", "POST")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != want {
			t.Errorf("preflight from %s: status = %d, want %d", origin, rec.Code, want)
		}
		if want == http.StatusNoContent && (rec.Header().Get("Access-Control-Allow-Origin") != origin || rec.Header().Get("Vary") != "Origin") {
			t.Errorf("preflight from %s: headers = %v", origin, rec.Header())
		}
	}
}

// TestCORSVaryOriginOnEveryResponse checks that the middleware sends
// Vary: Origin whatever the request Origin is, so a cache never serves a
// response without CORS headers to a request from an allowed origin, and that
// it keeps a Vary token that a handler sets.
func TestCORSVaryOriginOnEveryResponse(t *testing.T) {
	t.Parallel()
	const allowed = "https://console.delino.io"
	h := NewHandler(Options{CORSOrigins: []string{allowed}, Mounts: []Mount{{Path: "/x/", Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Add("Vary", "Accept-Encoding")
		w.WriteHeader(http.StatusTeapot)
	})}}})
	tests := []struct {
		name      string
		method    string
		origin    string
		preflight bool
		wantCode  int
		wantACAO  string
	}{
		{name: "no origin", method: http.MethodGet, wantCode: http.StatusTeapot},
		{name: "disallowed origin", method: http.MethodGet, origin: "https://evil.example", wantCode: http.StatusTeapot},
		{name: "disallowed preflight", method: http.MethodOptions, origin: "https://evil.example", preflight: true, wantCode: http.StatusForbidden},
		{name: "allowed origin", method: http.MethodGet, origin: allowed, wantCode: http.StatusTeapot, wantACAO: allowed},
		{name: "allowed preflight", method: http.MethodOptions, origin: allowed, preflight: true, wantCode: http.StatusNoContent, wantACAO: allowed},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(tc.method, "/x/y", nil)
			if tc.origin != "" {
				req.Header.Set("Origin", tc.origin)
			}
			if tc.preflight {
				req.Header.Set("Access-Control-Request-Method", "POST")
			}
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)
			if rec.Code != tc.wantCode {
				t.Errorf("status = %d, want %d", rec.Code, tc.wantCode)
			}
			if got := rec.Header().Get("Access-Control-Allow-Origin"); got != tc.wantACAO {
				t.Errorf("Access-Control-Allow-Origin = %q, want %q", got, tc.wantACAO)
			}
			vary := rec.Header().Values("Vary")
			if n := countToken(vary, "Origin"); n != 1 {
				t.Errorf("Vary %q has Origin %d times, want once", vary, n)
			}
			if tc.wantCode == http.StatusTeapot && countToken(vary, "Accept-Encoding") != 1 {
				t.Errorf("Vary %q lost the handler's Accept-Encoding token", vary)
			}
		})
	}
}

func countToken(values []string, token string) int {
	n := 0
	for _, v := range values {
		for part := range strings.SplitSeq(v, ",") {
			if strings.EqualFold(strings.TrimSpace(part), token) {
				n++
			}
		}
	}
	return n
}
