// SPDX-License-Identifier: FSL-1.1-ALv2

package main

import (
	"net/http/httptest"
	"strings"
	"testing"
)

func TestLLMsTextNeedsNoSignIn(t *testing.T) {
	res := httptest.NewRecorder()
	// Without a database and a validator, the route must not touch them.
	(&server{}).handler().ServeHTTP(res, httptest.NewRequest("GET", "https://gateway.api.delino.io/llms.txt", nil))
	if res.Code != 200 || !strings.Contains(res.Body.String(), "delino-gateway mcp") || res.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Fatal(res.Code, res.Body)
	}
}
