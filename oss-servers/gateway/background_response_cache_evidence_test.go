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
)

func TestBackgroundResponseCacheEvidence(t *testing.T) {
	t.Parallel()
	for _, test := range []struct {
		name, rates, input, partial, complete string
		cost                                  int64
	}{
		{
			name:     "requested short writes priced in actual tier",
			rates:    `"InputUSD":"0.000001","OutputUSD":"0.000002","CacheWriteUSD":"0","Tiers":[{"AboveInput":3,"InputUSD":"0.000002"}]`,
			input:    `[{"role":"user","content":[{"type":"input_text","text":"job","cache_control":{"type":"ephemeral"}}]}]`,
			partial:  `{"input_tokens":7,"output_tokens":14,"total_tokens":21}`,
			complete: `{"input_tokens":1,"output_tokens":14,"cache_read_input_tokens":0,"cache_creation_input_tokens":6,"total_tokens":21}`,
			cost:     45,
		},
		{
			name:     "separate reads can coexist with separate writes",
			rates:    `"InputUSD":"0.000002","OutputUSD":"0.000002","CacheWriteUSD":"0.000004"`,
			input:    `"job"`,
			partial:  `{"input_tokens":0,"output_tokens":14,"cache_read_input_tokens":7}`,
			complete: `{"input_tokens":0,"output_tokens":14,"cache_read_input_tokens":7,"cache_creation_input_tokens":6}`,
			cost:     66,
		},
		{
			name:     "missing separate writes can change tier",
			rates:    `"InputUSD":"0","OutputUSD":"0.000002","CacheWriteUSD":"0","Tiers":[{"AboveInput":8,"InputUSD":"0.000002","CacheWriteUSD":"0.000002"}]`,
			input:    `"job"`,
			partial:  `{"input_tokens":0,"output_tokens":14,"cache_read_input_tokens":7}`,
			complete: `{"input_tokens":0,"output_tokens":14,"cache_read_input_tokens":7,"cache_creation_input_tokens":6}`,
			cost:     54,
		},
		{
			name:     "missing output is billable in a reachable tier",
			rates:    `"InputUSD":"0","OutputUSD":"0","CacheWriteUSD":"0","Tiers":[{"AboveInput":8,"OutputUSD":"0.000003"}]`,
			input:    `"job"`,
			partial:  `{"input_tokens":0,"cache_read_input_tokens":7}`,
			complete: `{"input_tokens":0,"output_tokens":14,"cache_read_input_tokens":7,"cache_creation_input_tokens":6}`,
			cost:     42,
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			g, owner, token := operationTestDB(t)
			var complete atomic.Bool
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				switch r.URL.Path {
				case "/v1/responses":
					io.WriteString(w, `{"id":"resp_job","status":"queued"}`)
				case "/v1/responses/resp_job":
					counts := test.partial
					if complete.Load() {
						counts = test.complete
					}
					fmt.Fprintf(w, `{"id":"resp_job","status":"completed","usage":%s}`, counts)
				default:
					t.Errorf("unexpected upstream path %s", r.URL.Path)
					w.WriteHeader(http.StatusNotFound)
				}
			}))
			t.Cleanup(upstream.Close)
			if err := g.db.Update(t.Context(), func(s *state) error {
				now := time.Now()
				provider := fmt.Sprintf(`{"Name":"loop","BaseURL":%q,"Operations":["/v1/responses","/v1/responses/{id}"]}`, upstream.URL)
				if _, err := g.configure(s, owner.Actor, owner.Workspace, "provider.set", []byte(provider), now); err != nil {
					return err
				}
				alias := `{"Name":"default","Routes":[{"Provider":"loop","Model":"fixture","Context":100000,` + test.rates + `}]}`
				_, err := g.configure(s, owner.Actor, owner.Workspace, "alias.set", []byte(alias), now)
				s.space(owner.Workspace).Config.DefaultAlias = "default"
				return err
			}); err != nil {
				t.Fatal(err)
			}
			h := g.handler(http.NotFoundHandler())
			call := func(method, path, body string) *httptest.ResponseRecorder {
				t.Helper()
				r := httptest.NewRequestWithContext(t.Context(), method, path, strings.NewReader(body))
				r.Header.Set("Authorization", "Bearer "+token)
				r.Header.Set("Content-Type", "application/json")
				w := httptest.NewRecorder()
				h.ServeHTTP(w, r)
				if w.Code != http.StatusOK {
					t.Fatalf("%s %s = %d: %s", method, path, w.Code, w.Body)
				}
				return w
			}
			w := call(http.MethodPost, "/v1/responses", `{"background":true,"input":`+test.input+`}`)
			request := w.Header().Get("X-Request-ID")
			var result struct{ ID string }
			if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil || result.ID == "" {
				t.Fatalf("missing proxy ID: %s", w.Body)
			}
			path := "/v1/responses/" + result.ID
			call(http.MethodGet, path, "")
			if err := g.db.View(t.Context(), func(s *state) error {
				if !s.Requests[request].Unsettled || !s.Ledger.Active[request].Uncertain || len(s.Usage.Records[owner.Workspace]) != 0 {
					t.Errorf("a partial report charged %d micro-USD before the complete report", s.Requests[request].MicroUSD)
				}
				return nil
			}); err != nil {
				t.Fatal(err)
			}
			complete.Store(true)
			call(http.MethodGet, path, "")
			call(http.MethodGet, path, "")
			if err := g.db.View(t.Context(), func(s *state) error {
				records := s.Usage.Records[owner.Workspace]
				if s.Requests[request].Unsettled || len(records) != 1 || records[request].MicroUSD != test.cost {
					t.Errorf("want one settlement for %d micro-USD, got %+v", test.cost, records)
				}
				return nil
			}); err != nil {
				t.Fatal(err)
			}
		})
	}
}
