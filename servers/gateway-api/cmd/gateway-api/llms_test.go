// SPDX-License-Identifier: FSL-1.1-ALv2

package main

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/delinoio/mono/oss-servers/gateway"
)

func TestLLMsTextNeedsNoSignIn(t *testing.T) {
	t.Parallel()
	w := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodGet, "/llms.txt", nil)
	// Without a database and a validator, the route must not touch them.
	(&server{}).handler().ServeHTTP(w, r)
	res := w.Result()
	defer res.Body.Close()
	want := httptest.NewRecorder()
	gateway.LLMsText(want, r)
	if res.StatusCode != http.StatusOK || !strings.Contains(w.Body.String(), "delino mcp") || !bytes.Equal(w.Body.Bytes(), want.Body.Bytes()) || res.Header.Get("Content-Type") != "text/plain; charset=utf-8" {
		t.Fatalf("unexpected llms.txt response %d, headers %v, body %q", res.StatusCode, res.Header, w.Body)
	}
	if res.Header.Get("Content-Security-Policy") != "sandbox" || res.Header.Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("llms.txt returned headers %v", res.Header)
	}
}
