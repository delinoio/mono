// SPDX-License-Identifier: Apache-2.0

package gateway

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/delinoio/mono/oss-servers/gateway/guard"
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

func TestStoredResponseInputItemsToolPolicy(t *testing.T) {
	t.Parallel()
	g, owner, token := operationTestDB(t)
	var items atomic.Value
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.Method + " " + r.URL.Path {
		case "POST /v1/responses":
			io.WriteString(w, `{"id":"resp_fixture","object":"response","status":"completed","output":[],"usage":{"input_tokens":3,"output_tokens":2}}`)
		case "GET /v1/responses/resp_fixture/input_items":
			io.WriteString(w, `{"object":"list","data":[`+items.Load().(string)+`],"has_more":false}`)
		default:
			t.Errorf("unexpected upstream %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(upstream.Close)

	if err := g.db.Update(t.Context(), func(s *state) error {
		for _, input := range []struct{ action, body string }{
			{"provider.set", fmt.Sprintf(`{"Name":"loop","BaseURL":%q,"Operations":["/v1/responses","/v1/responses/{id}/input_items"]}`, upstream.URL)},
			{"alias.set", `{"Name":"coding","Routes":[{"Provider":"loop","Model":"fixture","Context":2048,"InputUSD":"0.000001","OutputUSD":"0.000001"}]}`},
			{"policy.set", `{"Guard":{"DenyNames":["web_search_preview"],"DenyTypes":["computer_use_preview"]}}`},
		} {
			if _, err := g.configure(s, owner.Actor, owner.Workspace, input.action, []byte(input.body), time.Now()); err != nil {
				return fmt.Errorf("%s: %w", input.action, err)
			}
		}
		s.space(owner.Workspace).Config.DefaultAlias = "coding"
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	handler := g.handler(http.NotFoundHandler())
	send := func(method, path, body string) *httptest.ResponseRecorder {
		r := httptest.NewRequestWithContext(t.Context(), method, path, strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Authorization", "Bearer "+token)
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		return w
	}

	w := send(http.MethodPost, "/v1/responses", `{"model":"coding","input":"hello","store":true}`)
	var stored struct{ ID string }
	if err := json.Unmarshal(w.Body.Bytes(), &stored); err != nil || w.Code != http.StatusOK || stored.ID == "" || stored.ID == "resp_fixture" {
		t.Fatalf("create stored response: status %d, body %s, error %v", w.Code, w.Body, err)
	}
	path := "/v1/responses/" + stored.ID + "/input_items"
	const allowed = `{"type":"function_call","name":"computer_use_preview","arguments":"{}"}`
	items.Store(allowed)
	if w := send(http.MethodGet, path, ""); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"name":"computer_use_preview"`) {
		t.Fatalf("allowed input item: status %d, body %s", w.Code, w.Body)
	}

	for _, tc := range []struct{ kind, rule, tool string }{
		{"web_search_call", "tool.deny_name", "web_search"},
		{"computer_call", "tool.deny_type", "computer"},
	} {
		t.Run(tc.kind, func(t *testing.T) {
			items.Store(allowed + `,{"type":"` + tc.kind + `"}`)
			w := send(http.MethodGet, path, "")
			if w.Code != http.StatusForbidden || w.Header().Get("X-Delino-Gateway-Code") != "policy_denied" || strings.Contains(w.Body.String(), tc.kind) {
				t.Fatalf("denied input item: status %d, body %s", w.Code, w.Body)
			}
			want := guard.Event{Rule: tc.rule, Tool: tc.tool, Outcome: "blocked"}
			if err := g.db.View(t.Context(), func(s *state) error {
				record := s.Requests[w.Header().Get("X-Request-ID")]
				if record == nil || len(record.Events) != 1 || record.Events[0] != want {
					return fmt.Errorf("expected policy event %+v", want)
				}
				return nil
			}); err != nil {
				t.Fatal(err)
			}
		})
	}
}
