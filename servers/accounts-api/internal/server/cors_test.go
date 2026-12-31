// SPDX-License-Identifier: FSL-1.1-ALv2

package server

import (
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
)

func TestCORS(t *testing.T) {
	t.Parallel()
	const requestedHeaders = "authorization,content-type"

	logger := slog.New(slog.NewJSONHandler(io.Discard, nil))
	h := NewHandler(logger,
		WithCORSOrigins([]string{"https://accounts.delino.io"}),
		WithMounts(Mount{Path: "/x/", Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusTeapot)
		})}),
	)
	do := func(method, origin string, preflight bool) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, "/x/y", nil)
		if origin != "" {
			req.Header.Set("Origin", origin)
		}
		if preflight {
			req.Header.Set("Access-Control-Request-Method", "POST")
			req.Header.Set("Access-Control-Request-Headers", requestedHeaders)
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}

	rec := do(http.MethodOptions, "https://accounts.delino.io", true)
	if rec.Code != http.StatusNoContent || rec.Header().Get("Access-Control-Allow-Origin") != "https://accounts.delino.io" {
		t.Fatalf("allowed preflight: %d %v", rec.Code, rec.Header())
	}
	allowList := rec.Header().Get("Access-Control-Allow-Headers")
	allowedHeaders := strings.Split(allowList, ",")
	for requestedHeader := range strings.SplitSeq(requestedHeaders, ",") {
		if !slices.ContainsFunc(allowedHeaders, func(header string) bool {
			return strings.EqualFold(strings.TrimSpace(header), requestedHeader)
		}) {
			t.Errorf("allowed preflight: missing %q in Access-Control-Allow-Headers %q", requestedHeader, allowList)
		}
	}
	rec = do(http.MethodOptions, "https://evil.example", true)
	if rec.Code != http.StatusForbidden || rec.Header().Get("Access-Control-Allow-Origin") != "" {
		t.Fatalf("other preflight: %d %v", rec.Code, rec.Header())
	}
	rec = do(http.MethodPost, "https://accounts.delino.io", false)
	if rec.Code != http.StatusTeapot || rec.Header().Get("Access-Control-Allow-Origin") != "https://accounts.delino.io" {
		t.Fatalf("allowed request: %d %v", rec.Code, rec.Header())
	}
	rec = do(http.MethodPost, "https://evil.example", false)
	if rec.Code != http.StatusTeapot || rec.Header().Get("Access-Control-Allow-Origin") != "" {
		t.Fatalf("other request: %d %v", rec.Code, rec.Header())
	}
	rec = do(http.MethodPost, "", false)
	if rec.Code != http.StatusTeapot || rec.Header().Get("Access-Control-Allow-Origin") != "" {
		t.Fatalf("request without origin: %d %v", rec.Code, rec.Header())
	}
}

// TestCORSMatchesBrowserSerializedOrigin checks that the middleware, which
// compares the Origin header by exact string match, accepts the form that a
// browser sends for an origin that config.Load canonicalized (lower-case host,
// no default port) and keeps other ports distinct.
func TestCORSMatchesBrowserSerializedOrigin(t *testing.T) {
	t.Parallel()
	logger := slog.New(slog.NewJSONHandler(io.Discard, nil))
	h := NewHandler(logger, WithCORSOrigins([]string{"https://accounts.delino.io", "http://accounts.delino.localhost:8080", "http://127.0.0.1:3000", "https://[::1]"}))
	for origin, want := range map[string]int{
		"https://accounts.delino.io":            http.StatusNoContent,
		"http://accounts.delino.localhost:8080": http.StatusNoContent,
		"https://accounts.delino.io:8443":       http.StatusForbidden,
		"http://accounts.delino.localhost":      http.StatusForbidden,
		"http://accounts.delino.io":             http.StatusForbidden,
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
	const allowed = "https://accounts.delino.io"
	h := NewHandler(slog.New(slog.NewJSONHandler(io.Discard, nil)),
		WithCORSOrigins([]string{allowed}),
		WithMounts(Mount{Path: "/x/", Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Add("Vary", "Accept-Encoding")
			w.WriteHeader(http.StatusTeapot)
		})}),
	)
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
