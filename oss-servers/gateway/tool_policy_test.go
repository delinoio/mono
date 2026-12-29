// SPDX-License-Identifier: Apache-2.0

package gateway

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestBuiltinToolPolicyBeforeDispatch(t *testing.T) {
	t.Parallel()
	g, owner, token := operationTestDB(t)
	var calls atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"id":"resp_fixture","status":"completed","output":[],"usage":{"input_tokens":3,"output_tokens":2}}`)
	}))
	t.Cleanup(upstream.Close)

	if err := g.db.Update(t.Context(), func(s *state) error {
		for _, input := range []struct{ action, body string }{
			{"provider.set", fmt.Sprintf(`{"Name":"loop","BaseURL":%q,"Operations":["/v1/responses"]}`, upstream.URL)},
			{"alias.set", `{"Name":"coding","Routes":[{"Provider":"loop","Model":"fixture","Context":2048,"Features":["tools"],"InputUSD":"0.000001","OutputUSD":"0.000001"}]}`},
			{"policy.set", `{"Guard":{"DenyNames":["web_search"]}}`},
		} {
			if _, err := g.configure(s, owner.Actor, owner.Workspace, input.action, []byte(input.body), time.Now()); err != nil {
				return fmt.Errorf("%s: %w", input.action, err)
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	send := func(tool string) *httptest.ResponseRecorder {
		r := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/responses",
			strings.NewReader(`{"model":"coding","input":"hello","tools":[`+tool+`]}`))
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Authorization", "Bearer "+token)
		w := httptest.NewRecorder()
		g.handler(http.NotFoundHandler()).ServeHTTP(w, r)
		return w
	}

	if w := send(`{"type":"web_search_preview"}`); w.Code != http.StatusForbidden || w.Header().Get("X-Delino-Gateway-Code") != "permission_denied" || calls.Load() != 0 {
		t.Fatalf("built-in tool: status %d, %d upstream calls, body %s", w.Code, calls.Load(), w.Body)
	}
	if w := send(`{"type":"function","name":"web_search_preview","parameters":{"type":"object","properties":{}}}`); w.Code != http.StatusOK || calls.Load() != 1 {
		t.Fatalf("custom function: status %d, %d upstream calls, body %s", w.Code, calls.Load(), w.Body)
	}
}
