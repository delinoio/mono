// SPDX-License-Identifier: Apache-2.0

package gateway

import (
	"net/http"
	"net/http/httptest"
	"testing"

	console "github.com/delinoio/mono/apps/gateway"
)

func TestStandaloneSandbox(t *testing.T) {
	t.Parallel()
	handler := (&gateway{}).handler(console.Handler())
	for _, tc := range []struct {
		path   string
		status int
	}{
		{"/v1/models", http.StatusUnauthorized},
		{"/v1/files/file-example/content", http.StatusUnauthorized},
		{"/v1", http.StatusTemporaryRedirect},
		{"/unrecognized-api", http.StatusNotFound},
	} {
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, httptest.NewRequest(http.MethodGet, tc.path, nil))
		if w.Code != tc.status || w.Header().Get("Content-Security-Policy") != "sandbox" {
			t.Errorf("GET %s returned status %d and CSP %q", tc.path, w.Code, w.Header().Values("Content-Security-Policy"))
		}
	}
}
