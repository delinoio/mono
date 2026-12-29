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

	"github.com/delinoio/mono/oss-servers/gateway/metering"
)

func TestBackgroundResponseUsageEvidence(t *testing.T) {
	t.Parallel()
	const reasoningRates = `"InputUSD":"0.000001","OutputUSD":"0.000002","ReasoningUSD":"0.000003"`
	const inclusiveReasoning = `{"input_tokens":7,"output_tokens":11,"output_tokens_details":{"reasoning_tokens":4}}`
	const audioRates = `"InputUSD":"0.000001","OutputUSD":"0.000002","AudioSecondUSD":"0.01"`
	const audioInput = `[{"role":"user","content":[` + unmeasurableWAVInput + `]}]`
	for _, test := range []struct {
		name, rates, input, first, complete string
		cost, output, reasoning             int64
		waitsForComplete, incomplete        bool
		allowUnknownPrice                   bool
		legacyIncomplete                    bool
	}{
		{
			name: "new opaque input keeps existing settlement", rates: audioRates,
			input:    `[{"role":"user","content":[{"type":"input_audio","input_audio":{"format":"mp3","data":"AA=="}}]}]`,
			first:    `{"input_tokens":1,"output_tokens":2}`,
			complete: `{"input_tokens":1,"output_tokens":2}`,
			cost:     5, output: 2, allowUnknownPrice: true,
		},
		{
			name: "older incomplete estimate waits for audio evidence", rates: audioRates, input: audioInput,
			first:    `{"input_tokens":1,"output_tokens":2}`,
			complete: `{"input_tokens":1,"output_tokens":2,"audio_ms":0}`,
			cost:     5, output: 2, waitsForComplete: true, allowUnknownPrice: true, legacyIncomplete: true,
		},
		{
			name: "unmeasurable WAV waits for audio usage", rates: audioRates, input: audioInput,
			first:    `{"input_tokens":1,"output_tokens":2}`,
			complete: `{"input_tokens":1,"output_tokens":2,"audio_ms":2}`,
			cost:     25, output: 2, waitsForComplete: true, allowUnknownPrice: true,
		},
		{
			name: "unmeasurable WAV accepts explicit zero", rates: audioRates, input: audioInput,
			first:    `{"input_tokens":1,"output_tokens":2,"audio_ms":0}`,
			complete: `{"input_tokens":1,"output_tokens":2,"audio_ms":0}`,
			cost:     5, output: 2, allowUnknownPrice: true,
		},
		{
			name: "unmeasurable WAV accepts provider cost", rates: audioRates, input: audioInput,
			first: `{"cost":0.000004}`, complete: `{"cost":0.000004}`,
			cost: 4, allowUnknownPrice: true,
		},
		{
			name:     "requested short writes priced in actual tier",
			rates:    `"InputUSD":"0.000001","OutputUSD":"0.000002","CacheWriteUSD":"0","Tiers":[{"AboveInput":3,"InputUSD":"0.000002"}]`,
			input:    `[{"role":"user","content":[{"type":"input_text","text":"job","cache_control":{"type":"ephemeral"}}]}]`,
			first:    `{"input_tokens":7,"output_tokens":14,"total_tokens":21}`,
			complete: `{"input_tokens":1,"output_tokens":14,"cache_read_input_tokens":0,"cache_creation_input_tokens":6,"total_tokens":21}`,
			cost:     45, output: 14, waitsForComplete: true,
		},
		{
			name:     "separate reads can coexist with separate writes",
			rates:    `"InputUSD":"0.000002","OutputUSD":"0.000002","CacheWriteUSD":"0.000004"`,
			first:    `{"input_tokens":0,"output_tokens":14,"cache_read_input_tokens":7}`,
			complete: `{"input_tokens":0,"output_tokens":14,"cache_read_input_tokens":7,"cache_creation_input_tokens":6}`,
			cost:     66, output: 14, waitsForComplete: true,
		},
		{
			name:     "missing separate writes can change tier",
			rates:    `"InputUSD":"0","OutputUSD":"0.000002","CacheWriteUSD":"0","Tiers":[{"AboveInput":8,"InputUSD":"0.000002","CacheWriteUSD":"0.000002"}]`,
			first:    `{"input_tokens":0,"output_tokens":14,"cache_read_input_tokens":7}`,
			complete: `{"input_tokens":0,"output_tokens":14,"cache_read_input_tokens":7,"cache_creation_input_tokens":6}`,
			cost:     54, output: 14, waitsForComplete: true,
		},
		{
			name:     "missing output is billable in a reachable tier",
			rates:    `"InputUSD":"0","OutputUSD":"0","CacheWriteUSD":"0","Tiers":[{"AboveInput":8,"OutputUSD":"0.000003"}]`,
			first:    `{"input_tokens":0,"cache_read_input_tokens":7}`,
			complete: `{"input_tokens":0,"output_tokens":14,"cache_read_input_tokens":7,"cache_creation_input_tokens":6}`,
			cost:     42, output: 14, waitsForComplete: true,
		},
		{
			name: "reasoning inclusive control", rates: reasoningRates, first: inclusiveReasoning, complete: inclusiveReasoning,
			cost: 33, output: 11, reasoning: 4,
		},
		{
			name: "reasoning equal aliases", rates: reasoningRates,
			first:    `{"input_tokens":7,"output_tokens":11,"output_tokens_details":{"reasoning_tokens":4},"thoughtsTokenCount":4}`,
			complete: inclusiveReasoning, cost: 33, output: 11, reasoning: 4,
		},
		{
			name: "reasoning separate candidates and thoughts", rates: reasoningRates,
			first:    `{"promptTokenCount":7,"candidatesTokenCount":7,"thoughtsTokenCount":4,"totalTokenCount":18}`,
			complete: inclusiveReasoning, cost: 33, output: 11, reasoning: 4,
		},
		{
			name: "reasoning distinct aliases and inclusive total", rates: reasoningRates,
			first:    `{"input_tokens":7,"completion_tokens":11,"completion_tokens_details":{"reasoning_tokens":4},"candidatesTokenCount":7,"thoughtsTokenCount":4}`,
			complete: inclusiveReasoning, cost: 33, output: 11, reasoning: 4,
		},
		{
			name: "reasoning conflicting aliases", rates: reasoningRates,
			first:    `{"input_tokens":7,"output_tokens":11,"output_tokens_details":{"reasoning_tokens":4},"thoughtsTokenCount":5}`,
			complete: inclusiveReasoning, cost: 33, output: 11, reasoning: 4, waitsForComplete: true,
		},
		{
			name: "reasoning conflicting aliases with reported spend", rates: reasoningRates,
			first:    `{"input_tokens":7,"output_tokens":11,"output_tokens_details":{"reasoning_tokens":4},"thoughtsTokenCount":5,"cost":"0.000037"}`,
			complete: inclusiveReasoning, cost: 37, incomplete: true,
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
					counts := test.first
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
				s.space(owner.Workspace).Config.AllowUnknownPrice = test.allowUnknownPrice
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
			input := test.input
			if input == "" {
				input = `"job"`
			}
			w := call(http.MethodPost, "/v1/responses", `{"background":true,"input":`+input+`}`)
			request := w.Header().Get("X-Request-ID")
			if test.legacyIncomplete {
				if err := g.db.Update(t.Context(), func(s *state) error {
					id, rec, ok := s.pendingResponse(request)
					if !ok {
						return fmt.Errorf("original estimate missing")
					}
					s.Responses[id] = metering.Record{
						ID: rec.ID, Workspace: rec.Workspace, Key: rec.Key, At: rec.At, Price: rec.Price,
						Usage: metering.Usage{Incomplete: true}, Estimated: true,
					}
					return nil
				}); err != nil {
					t.Fatal(err)
				}
			}
			var result struct{ ID string }
			if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil || result.ID == "" {
				t.Fatalf("missing proxy ID: %s", w.Body)
			}
			path := "/v1/responses/" + result.ID
			checkSettlement := func(waiting bool) {
				t.Helper()
				if err := g.db.View(t.Context(), func(s *state) error {
					records := s.Usage.Records[owner.Workspace]
					rec := records[request]
					if waiting {
						if !s.Requests[request].Unsettled || !s.Ledger.Active[request].Uncertain || len(records) != 0 {
							t.Errorf("want the original hold and no debit, got %d micro-USD and %d records", rec.MicroUSD, len(records))
						}
					} else if s.Requests[request].Unsettled || len(records) != 1 || rec.MicroUSD != test.cost ||
						rec.Usage.Output != test.output || rec.Usage.Reasoning != test.reasoning || rec.Usage.Incomplete != test.incomplete {
						t.Errorf("want one settlement for %d micro-USD with %d output and %d reasoning tokens (incomplete=%t), got %d micro-USD and %d records with %+v", test.cost, test.output, test.reasoning, test.incomplete, rec.MicroUSD, len(records), rec.Usage)
					}
					return nil
				}); err != nil {
					t.Fatal(err)
				}
			}
			call(http.MethodGet, path, "")
			checkSettlement(test.waitsForComplete)
			complete.Store(true)
			call(http.MethodGet, path, "")
			call(http.MethodGet, path, "")
			checkSettlement(false)
		})
	}
}
