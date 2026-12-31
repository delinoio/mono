// SPDX-License-Identifier: FSL-1.1-ALv2

package server

import (
	"encoding/base64"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/delinoio/mono/servers/sandrun-api/internal/config"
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
		!strings.Contains(rec.Header().Get("Access-Control-Allow-Headers"), "Connect-Protocol-Version") {
		t.Fatalf("preflight = %d %v", rec.Code, rec.Header())
	}
	evil := httptest.NewRequest(http.MethodOptions, "/x/y", nil)
	evil.Header.Set("Origin", "https://sandrun.delino.io")
	evil.Header.Set("Access-Control-Request-Method", "POST")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, evil)
	if rec.Code != http.StatusForbidden || rec.Header().Get("Access-Control-Allow-Origin") != "" {
		t.Fatalf("foreign preflight = %d %v", rec.Code, rec.Header())
	}
}

func TestCORSMatchesBrowserSerializedOrigin(t *testing.T) {
	t.Parallel()
	env := map[string]string{
		config.EnvDatabaseURL:  "postgres://sandrun@127.0.0.1/sandrun",
		"LOGTO_TOKEN_ENDPOINT": "https://issuer.example/oidc/token", "ACCOUNTS_API_URL": "https://accounts.example", "LOGTO_M2M_CLIENT_ID": "sandrun", "LOGTO_M2M_CLIENT_SECRET": "fixture", "SANDCREW_CLIENT_ID": "sandcrew",
		config.EnvLogtoIssuer: "https://tenant.logto.app/oidc",
		config.EnvSecretKeys:  "k1:" + base64.StdEncoding.EncodeToString(make([]byte, 32)),
		config.EnvCORSOrigins: "HTTPS://Console.Delino.io:443",
	}
	cfg, err := config.Load(func(name string) (string, bool) {
		value, ok := env[name]
		return value, ok
	})
	if err != nil {
		t.Fatal(err)
	}
	h := NewHandler(Options{CORSOrigins: cfg.CORSOrigins})
	for _, tc := range []struct {
		origin string
		status int
		allow  string
		vary   string
	}{
		{"https://console.delino.io", http.StatusNoContent, "https://console.delino.io", "Origin"},
		{"https://console.delino.io:8443", http.StatusForbidden, "", "Origin"},
		{"http://console.delino.io", http.StatusForbidden, "", "Origin"},
	} {
		req := httptest.NewRequest(http.MethodOptions, "/healthz", nil)
		req.Header.Set("Origin", tc.origin)
		req.Header.Set("Access-Control-Request-Method", "POST")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != tc.status || rec.Header().Get("Access-Control-Allow-Origin") != tc.allow || rec.Header().Get("Vary") != tc.vary {
			t.Errorf("preflight from %s = %d %v, want %d with allow origin %q and Vary %q", tc.origin, rec.Code, rec.Header(), tc.status, tc.allow, tc.vary)
		}
	}
}

func TestHandleReportsConflictsAsErrors(t *testing.T) {
	t.Parallel()
	noop := http.HandlerFunc(func(http.ResponseWriter, *http.Request) {})
	mux := NewMux()
	if err := Handle(mux, "GET /healthz", noop); err == nil {
		t.Fatal("reserved route accepted")
	}
	if err := Handle(mux, "POST /x", noop); err != nil {
		t.Fatal(err)
	}
	if err := Handle(mux, "POST /x", noop); err == nil {
		t.Fatal("repeated route accepted")
	}
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/healthz", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("healthz after failed Handle = %d", rec.Code)
	}
}

// TestHandleRejectsHostQualifiedRoutesThatDisplaceHealthz checks that a
// host-qualified pattern that takes precedence over the built-in readiness
// route for its host is an error, and that an unrelated host-qualified
// pattern still registers.
func TestHandleRejectsHostQualifiedRoutesThatDisplaceHealthz(t *testing.T) {
	t.Parallel()
	noop := http.HandlerFunc(func(http.ResponseWriter, *http.Request) {})
	rejected := []string{
		"GET example.com/healthz",
		"HEAD example.com/healthz",
		"example.com/healthz",
		"example.com/",
		"GET example.com/",
		"example.com/{rest...}",
		"GET example.com/{name}",
	}
	for _, pattern := range rejected {
		mux := NewMux()
		err := Handle(mux, pattern, noop)
		if err == nil {
			t.Fatalf("Handle(%q) accepted a pattern that displaces /healthz", pattern)
		}
		if !strings.Contains(err.Error(), pattern) {
			t.Fatalf("Handle(%q) error %q does not name the pattern", pattern, err)
		}
		for _, host := range []string{"example.com", "other.example.org"} {
			req := httptest.NewRequest(http.MethodGet, "/healthz", nil)
			req.Host = host
			rec := httptest.NewRecorder()
			mux.ServeHTTP(rec, req)
			if rec.Code != http.StatusOK || strings.TrimSpace(rec.Body.String()) != `{"status":"ok"}` {
				t.Fatalf("healthz for %q after rejected %q = %d %q", host, pattern, rec.Code, rec.Body.String())
			}
		}
	}
	accepted := []string{
		"GET api.example.com/hooks/a",
		"POST example.com/healthz",
		"example.com/healthz/{rest...}",
		"/hooks/b",
	}
	for _, pattern := range accepted {
		if err := Handle(NewMux(), pattern, noop); err != nil {
			t.Fatalf("Handle(%q) = %v; want nil", pattern, err)
		}
	}
}

// TestHandleRejectsHostlessHeadHealthz checks that a host-less HEAD pattern
// for the readiness path, which http.ServeMux accepts without a conflict next
// to the built-in GET route, is an error that leaves the mux unchanged.
func TestHandleRejectsHostlessHeadHealthz(t *testing.T) {
	t.Parallel()
	extension := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("X-Extension", "true")
		w.WriteHeader(http.StatusTeapot)
	})
	for _, pattern := range []string{"HEAD /healthz", "HEAD /%68ealthz"} {
		mux := NewMux()
		err := Handle(mux, pattern, extension)
		if err == nil {
			t.Fatalf("Handle(%q) accepted a pattern that displaces /healthz", pattern)
		}
		if !strings.Contains(err.Error(), pattern) {
			t.Fatalf("Handle(%q) error %q does not name the pattern", pattern, err)
		}
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, httptest.NewRequest(http.MethodHead, "/healthz", nil))
		if rec.Code != http.StatusOK || rec.Header().Get("X-Extension") != "" || rec.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("HEAD healthz after rejected %q = %d %v", pattern, rec.Code, rec.Header())
		}
	}
	for _, pattern := range []string{"GET /other", "HEAD /other"} {
		mux := NewMux()
		if err := Handle(mux, pattern, extension); err != nil {
			t.Fatalf("Handle(%q) = %v; want nil", pattern, err)
		}
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, httptest.NewRequest(http.MethodHead, "/other", nil))
		if rec.Code != http.StatusTeapot {
			t.Fatalf("HEAD /other with %q = %d", pattern, rec.Code)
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
