// SPDX-License-Identifier: FSL-1.1-ALv2

package main

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/delinoio/mono/protos/delino/gateway/v1/gatewayv1connect"
)

func TestCORS(t *testing.T) {
	t.Parallel()
	const console = "https://console.delino.io"
	const execute = gatewayv1connect.ManagementServiceExecuteProcedure
	handler := cors([]string{console}, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusTeapot)
	}))
	for _, tc := range []struct {
		name, method, path, origin string
		preflight                  bool
		status                     int
		allowed, vary              string
	}{
		{"console preflight", "OPTIONS", execute, console, true, 204, console, "Origin"},
		{"console request", "POST", execute, console, false, 418, console, "Origin"},
		{"installation service", "POST", gatewayv1connect.CloudServiceListInstallationsProcedure, console, false, 418, console, "Origin"},
		{"retired origin", "OPTIONS", execute, "https://gateway.delino.io", true, 403, "", "Origin"},
		{"other preflight", "OPTIONS", execute, "https://example.org", true, 403, "", "Origin"},
		{"other request", "POST", execute, "https://example.org", false, 418, "", "Origin"},
		{"no origin", "POST", execute, "", false, 418, "", "Origin"},
		{"inference", "POST", "/v1/chat/completions", console, false, 418, "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := httptest.NewRequest(tc.method, tc.path, nil)
			if tc.origin != "" {
				r.Header.Set("Origin", tc.origin)
			}
			if tc.preflight {
				r.Header.Set("Access-Control-Request-Method", "POST")
			}
			w := httptest.NewRecorder()
			handler.ServeHTTP(w, r)
			h := w.Header()
			if w.Code != tc.status || h.Get("Access-Control-Allow-Origin") != tc.allowed || h.Get("Vary") != tc.vary {
				t.Fatalf("got %d, headers %v", w.Code, h)
			}
			if got := h.Get("Access-Control-Expose-Headers"); (got == "X-Request-ID") != (tc.allowed != "") {
				t.Errorf("exposed headers %q", got)
			}
			if got := h.Get("Access-Control-Allow-Headers"); (got != "") != (tc.status == 204) {
				t.Errorf("allowed headers %q", got)
			}
			if h.Get("Access-Control-Allow-Credentials") != "" {
				t.Error("cookies must stay unavailable to the console")
			}
		})
	}
}

func TestHostedCORSPreflightSandbox(t *testing.T) {
	t.Parallel()
	const console = "https://console.example"
	handler := (&server{corsOrigins: []string{console}}).handler()
	for _, tc := range []struct {
		origin, allowOrigin string
		status              int
	}{
		{console, console, http.StatusNoContent},
		{"https://other.example", "", http.StatusForbidden},
	} {
		t.Run(tc.origin, func(t *testing.T) {
			r := httptest.NewRequest(http.MethodOptions, gatewayv1connect.ManagementServiceExecuteProcedure, nil)
			r.Header.Set("Origin", tc.origin)
			r.Header.Set("Access-Control-Request-Method", http.MethodPost)
			w := httptest.NewRecorder()
			handler.ServeHTTP(w, r)
			res := w.Result()
			defer res.Body.Close()
			if res.StatusCode != tc.status || res.Header.Get("Access-Control-Allow-Origin") != tc.allowOrigin || res.Header.Get("Vary") != "Origin" || w.Body.Len() != 0 {
				t.Fatalf("preflight returned %d, headers %v, body %q", res.StatusCode, res.Header, w.Body)
			}
			if got := res.Header.Get("Content-Security-Policy"); got != "sandbox" {
				t.Errorf("Content-Security-Policy = %q, want sandbox", got)
			}
		})
	}
}

func TestCORSOrigins(t *testing.T) {
	t.Parallel()
	env := testEnvironment()
	get := func(key string) string { return env[key] }
	c, err := load(get, false)
	if err != nil || len(c.corsOrigins) != 1 || c.corsOrigins[0] != "https://console.delino.io" {
		t.Fatalf("production default %v, %v", c.corsOrigins, err)
	}
	c, err = load(get, true)
	if err != nil || len(c.corsOrigins) != 3 || c.corsOrigins[1] != "https://console.delino.localhost" {
		t.Fatalf("development default %v, %v", c.corsOrigins, err)
	}
	env["CORS_ORIGINS"] = "https://console.example, http://127.0.0.1:3000"
	c, err = load(get, true)
	if err != nil || len(c.corsOrigins) != 2 || c.corsOrigins[1] != "http://127.0.0.1:3000" {
		t.Fatalf("configured origins %v, %v", c.corsOrigins, err)
	}
	for _, value := range []string{"*", "console.example", "https://console.example/", "https://Console.example", "https://console.example,", "https://bücher.example", "ftp://console.example"} {
		env["CORS_ORIGINS"] = value
		if _, err := load(get, false); err == nil {
			t.Errorf("accepted %q", value)
		}
	}
}
