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
	for path, contentType := range map[string]string{
		"/": "text/html", "/console/console.js": "javascript", "/console/operations.js": "javascript", "/console/console.css": "text/css",
	} {
		r := httptest.NewRecorder()
		h.ServeHTTP(r, httptest.NewRequest("GET", path, nil))
		if r.Code != 200 || !strings.Contains(r.Header().Get("Content-Type"), contentType) || r.Body.Len() == 0 {
			t.Errorf("GET %s status %d, content type %q", path, r.Code, r.Header().Get("Content-Type"))
		}
		if r.Header().Get("Cache-Control") != "no-store" || !strings.Contains(r.Header().Get("Content-Security-Policy"), "connect-src 'self'") {
			t.Errorf("unprotected asset %s", path)
		}
	}
	for _, path := range []string{"/console/", "/console/console.go", "/console/package.json", "/v1/models", "/delino.gateway.v1.ManagementService/Execute"} {
		r := httptest.NewRecorder()
		h.ServeHTTP(r, httptest.NewRequest(http.MethodGet, path, nil))
		if r.Code != 404 {
			t.Errorf("%s unexpected status %d", path, r.Code)
		}
	}
}
