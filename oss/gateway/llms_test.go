// SPDX-License-Identifier: Apache-2.0

package gateway

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestLLMsText(t *testing.T) {
	t.Parallel()
	// The route must work without the state, a login and the console.
	h := (&gateway{}).handler(http.NotFoundHandler())
	res := httptest.NewRecorder()
	h.ServeHTTP(res, httptest.NewRequest("GET", "http://gateway.internal.example/llms.txt", nil))
	body := res.Body.String()
	if res.Code != 200 || !strings.HasPrefix(res.Header().Get("Content-Type"), "text/plain") || res.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Fatal(res.Code, res.Header())
	}
	for _, want := range []string{"# Delino Gateway", "delino-gateway mcp install", "action.describe", "https://docs.delino.io/guide/gateway/cli", "https://docs.delino.io/guide/gateway/account-pools", "https://docs.delino.io/guide/gateway/ai-agents"} {
		if !strings.Contains(body, want) {
			t.Errorf("missing %q", want)
		}
	}
	if strings.Contains(body, "internal.example") {
		t.Error("shows the address of the installation")
	}
	for _, operation := range []string{"/v1/chat/completions", "/v1/responses", "/v1/messages", "/v1/embeddings"} {
		if !strings.Contains(body, operation) {
			t.Error(operation)
		}
	}
	res = httptest.NewRecorder()
	h.ServeHTTP(res, httptest.NewRequest("POST", "/llms.txt", nil))
	if res.Code == 200 {
		t.Error("accepted POST")
	}
}
