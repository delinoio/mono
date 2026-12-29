// SPDX-License-Identifier: Apache-2.0

package gateway

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestInferenceServiceTier(t *testing.T) {
	t.Parallel()
	g, person, token := operationTestDB(t)
	var received struct {
		sync.Mutex
		calls int
		path  string
		body  string
	}
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Error(err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		received.Lock()
		received.calls++
		requestNumber := received.calls
		received.path, received.body = r.URL.Path, string(body)
		received.Unlock()
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(w, `{"id":"resp_upstream_%d","object":"response","choices":[],"usage":{"prompt_tokens":3,"completion_tokens":2,"input_tokens":3,"output_tokens":2}}`, requestNumber)
	}))
	t.Cleanup(upstream.Close)
	const operations = `["/v1/chat/completions","/v1/responses","/v1/messages"]`
	if err := g.db.Update(t.Context(), func(s *state) error {
		for _, input := range []struct{ action, raw string }{
			{"provider.set", `{"Name":"loop","BaseURL":"` + upstream.URL + `","Operations":` + operations + `}`},
			{"alias.set", `{"Name":"coding","Routes":[{"Provider":"loop","Model":"coding","Context":2048,"InputUSD":"0.000001","OutputUSD":"0.000001"}]}`},
		} {
			if _, err := g.configure(s, person.Actor, person.Workspace, input.action, []byte(input.raw), time.Now()); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	sendRequest := func(t *testing.T, path, body string) *httptest.ResponseRecorder {
		t.Helper()
		r := httptest.NewRequestWithContext(t.Context(), http.MethodPost, path, strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Authorization", "Bearer "+token)
		w := httptest.NewRecorder()
		g.handler(http.NotFoundHandler()).ServeHTTP(w, r)
		return w
	}
	for _, endpoint := range []struct {
		path, fields string
		allowed      []string
		otherAPI     []string
	}{
		{"/v1/chat/completions", `"messages":[{"role":"user","content":"hi"}]`, []string{`"default"`, `"flex"`, `"on_demand"`}, []string{`"standard_only"`}},
		{"/v1/responses", `"input":"hi"`, []string{`"default"`, `"flex"`, `"on_demand"`}, []string{`"standard_only"`}},
		{"/v1/messages", `"max_tokens":8,"messages":[{"role":"user","content":"hi"}]`, []string{`"standard_only"`}, []string{`"default"`, `"flex"`, `"on_demand"`}},
	} {
		t.Run(strings.TrimPrefix(endpoint.path, "/v1/"), func(t *testing.T) {
			send := func(t *testing.T, tier string, allowed bool) {
				t.Helper()
				body := `{"model":"coding",` + endpoint.fields
				if tier != "" {
					body += `,"service_tier":` + tier
				}
				body += "}"
				received.Lock()
				before := received.calls
				received.Unlock()

				w := sendRequest(t, endpoint.path, body)

				received.Lock()
				defer received.Unlock()
				if allowed {
					if w.Code != http.StatusOK || received.calls != before+1 || received.path != endpoint.path || received.body != body {
						t.Errorf("tier %q: status %d (%s), upstream got %d calls and last request %s %s", tier, w.Code, w.Body, received.calls-before, received.path, received.body)
					}
					return
				}
				code := w.Header().Get("X-Delino-Gateway-Code")
				if w.Code != http.StatusBadRequest || code != "invalid_request" || received.calls != before {
					t.Errorf("tier %q: status %d, code %q, upstream got %d calls", tier, w.Code, code, received.calls-before)
				}
			}
			for _, tier := range append([]string{`"priority"`, `"fast"`, `"ultrafast"`, `"scale"`, `"performance"`, `"unknown"`, `"AUTO"`, `""`, `true`, `1`, `[]`, `{}`}, endpoint.otherAPI...) {
				send(t, tier, false)
			}
			for _, tier := range append([]string{"", `null`, `"auto"`}, endpoint.allowed...) {
				send(t, tier, true)
			}
		})
	}
	t.Run("guard mask", func(t *testing.T) {
		if err := g.db.Update(t.Context(), func(s *state) error {
			_, err := g.configure(s, person.Actor, person.Workspace, "policy.set", []byte(`{"Guard":{"Rules":[{"ID":"tier","Pattern":"^flex$","Action":"mask"}]}}`), time.Now())
			return err
		}); err != nil {
			t.Fatal(err)
		}
		received.Lock()
		before := received.calls
		received.Unlock()
		w := sendRequest(t, "/v1/responses", `{"model":"coding","input":"hi","service_tier":"flex"}`)
		received.Lock()
		defer received.Unlock()
		if w.Code != http.StatusForbidden || w.Header().Get("X-Delino-Gateway-Code") != "permission_denied" || received.calls != before {
			t.Errorf("masking a tier: status %d (%s), upstream got %d calls", w.Code, w.Body, received.calls-before)
		}
	})
}
