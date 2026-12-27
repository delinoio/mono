// SPDX-License-Identifier: Apache-2.0
package console

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestConsoleRoutes(t *testing.T) {
	h := Handler()
	routes := map[string]string{
		"/":                    "text/html",
		"/console/console.js":  "javascript",
		"/console/console.css": "text/css",
		"/console/icon.svg":    "image/svg+xml",
		"/console/notices.txt": "text/plain",
	}
	languages := []string{"ko", "ja", "zh-Hans", "es", "fr", "de", "pt-BR"}
	for _, lang := range languages {
		routes["/console/messages/"+lang+"-json.js"] = "javascript"
	}
	missing := []string{"/console/", "/console/messages", "/console/messages/", "/console/messages/en-json.js", "/console/messages/ko-json.js.map", "/console/index.html", "/console/console.js.map", "/console/console.go", "/console/package.json", "/v1/models", "/delino.gateway.v1.ManagementService/Execute"}
	missing = append(missing, "/console/operations.js", "/console/main.tsx")
	if files == nil {
		r := httptest.NewRecorder()
		h.ServeHTTP(r, httptest.NewRequest("GET", "/", nil))
		if r.Code != http.StatusServiceUnavailable || !strings.Contains(r.Body.String(), "API and CLI only") {
			t.Fatal("expected an explicit console installation notice")
		}
		delete(routes, "/")
		for path := range routes {
			missing = append(missing, path)
		}
		routes = nil
	}
	for path, contentType := range routes {
		r := httptest.NewRecorder()
		h.ServeHTTP(r, httptest.NewRequest("GET", path, nil))
		if r.Code != 200 || !strings.Contains(r.Header().Get("Content-Type"), contentType) || r.Body.Len() == 0 {
			t.Errorf("GET %s status %d, content type %q", path, r.Code, r.Header().Get("Content-Type"))
		}
		if path == "/" {
			for _, url := range []string{"/console/console.js", "/console/console.css"} {
				if strings.Count(r.Body.String(), url) != 1 {
					t.Errorf("expected exactly one reference to %s", url)
				}
			}
		}
		if path == "/console/notices.txt" {
			for _, label := range []string{"react@", "react-dom@", "scheduler@", "MIT License"} {
				if !strings.Contains(r.Body.String(), label) {
					t.Errorf("missing notice for %s", label)
				}
			}
		}
		if path == "/console/console.js" {
			if !strings.Contains(r.Body.String(), "/delino.gateway.v1.ManagementService/Execute") || strings.Contains(r.Body.String(), "./operations.js") {
				t.Error("expected the management client in the console bundle")
			}
		}
		if r.Header().Get("Cache-Control") != "no-store" || !strings.Contains(r.Header().Get("Content-Security-Policy"), "connect-src 'self'") {
			t.Errorf("unprotected asset %s", path)
		}
	}
	for _, path := range missing {
		r := httptest.NewRecorder()
		h.ServeHTTP(r, httptest.NewRequest(http.MethodGet, path, nil))
		if r.Code != 404 {
			t.Errorf("%s unexpected status %d", path, r.Code)
		}
	}
}
