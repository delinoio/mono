// SPDX-License-Identifier: Apache-2.0

package gateway

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/delinoio/mono/oss-servers/gateway/metering"
)

func TestGeminiStreamUsage(t *testing.T) {
	t.Parallel()
	const (
		path  = "/v1beta/models/{model}:streamGenerateContent"
		early = `{"usageMetadata":{"promptTokenCount":7,"candidatesTokenCount":1}}`
		final = `"usageMetadata":{"promptTokenCount":7,"candidatesTokenCount":50000,"thoughtsTokenCount":4}`
		stop  = `"candidates":[{"finishReason":"STOP"}]`
		array = "[\n  " + early + ",\n  {" + stop + "," + final + "}\n]\n"
		sse   = "data: " + early + "\n\ndata: {" + stop + "," + final + "}\n\n"
	)
	for _, test := range []struct {
		name, query, body, contentType string
		usage                          metering.Usage
		held, invalid, free, mock      bool
	}{
		{name: "default JSON", body: array, usage: metering.Usage{Input: 7, Output: 50004, Reasoning: 4}},
		{name: "explicit JSON", query: "?alt=json", body: array, usage: metering.Usage{Input: 7, Output: 50004, Reasoning: 4}},
		{name: "JSON with integer enums", query: "?$alt=json%3Benum-encoding%3Dint", body: `[{"candidates":[{"finishReason":1}],` + final + `}]`, usage: metering.Usage{Input: 7, Output: 50004, Reasoning: 4}},
		{name: "prompt blocked", body: `[{"promptFeedback":{"blockReason":"SAFETY"},"usageMetadata":{"promptTokenCount":7}}]`, usage: metering.Usage{Input: 7}},
		{name: "usage before terminal element", body: `[{` + final + `},{` + stop + `}]`, usage: metering.Usage{Input: 7, Output: 50004, Reasoning: 4}},
		{name: "SSE", query: "?alt=sse", contentType: "text/event-stream", body: sse, usage: metering.Usage{Input: 7, Output: 50004, Reasoning: 4}},
		{name: "no usage", body: `[{` + stop + `}]`, held: true},
		{name: "no finish reason", body: `[{` + final + `}]`, held: true},
		{name: "unfinished final element", body: `[{` + stop + `,` + final + `},{}]`, held: true},
		{name: "unspecified reason", body: `[{"candidates":[{"finishReason":0}],` + final + `}]`, held: true},
		{name: "incomplete candidates", body: `[{"candidates":[{"finishReason":"STOP"},{}],` + final + `}]`, held: true},
		{name: "upstream error element", body: `[` + early + `,{"error":{"code":500}},{` + stop + `,` + final + `}]`, held: true},
		{name: "invalid final usage", body: `[` + early + `,{` + stop + `,"usageMetadata":{"promptTokenCount":"invalid"}}]`, held: true},
		{name: "null final usage", body: `[` + early + `,{` + stop + `,"usageMetadata":null}]`, held: true},
		{name: "truncated array", body: `[{` + stop + `,` + final + `}`, held: true},
		{name: "trailing data", body: array + `{}`, held: true},
		{name: "unary body", body: `{` + stop + `,` + final + `}`, held: true},
		{name: "free without usage", body: `[{` + stop + `}]`, free: true},
		{name: "mock without usage", body: `[{` + stop + `}]`, mock: true},
		{name: "alt proto", query: "?alt=proto", invalid: true},
		{name: "dollar alt proto", query: "?$alt=proto", invalid: true},
		{name: "alt media", query: "?alt=media", invalid: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			g, owner, token := operationTestDB(t)
			query, err := url.ParseQuery(strings.TrimPrefix(test.query, "?"))
			if err != nil {
				t.Fatal(err)
			}
			var calls atomic.Int32
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				if r.URL.Path != "/v1beta/models/fixture:streamGenerateContent" {
					t.Errorf("upstream path = %q", r.URL.Path)
				}
				if got := r.URL.Query().Encode(); got != query.Encode() {
					t.Errorf("upstream query = %q, want %q", got, query.Encode())
				}
				contentType := test.contentType
				if contentType == "" {
					contentType = "application/json"
				}
				w.Header().Set("Content-Type", contentType)
				io.WriteString(w, test.body)
			}))
			t.Cleanup(upstream.Close)
			if err := g.db.Update(t.Context(), func(s *state) error {
				now := time.Now()
				provider := fmt.Sprintf(`{"Name":"loop","BaseURL":%q,"Operations":[%q]}`, upstream.URL, path)
				if test.mock {
					provider = fmt.Sprintf(`{"Name":"loop","Mock":true,"Steps":[{"Status":200,"Body":%q}]}`, test.body)
				}
				if _, err := g.configure(s, owner.Actor, owner.Workspace, "provider.set", []byte(provider), now); err != nil {
					return err
				}
				rates := `"InputUSD":"0.000001","OutputUSD":"0.000002"`
				if test.free {
					rates = `"Free":true`
				}
				alias := `{"Name":"code","Routes":[{"Provider":"loop","Model":"fixture","Context":100000,"Features":["streaming"],` + rates + `}]}`
				_, err := g.configure(s, owner.Actor, owner.Workspace, "alias.set", []byte(alias), now)
				return err
			}); err != nil {
				t.Fatal(err)
			}
			request := httptest.NewRequestWithContext(t.Context(), http.MethodPost, strings.ReplaceAll(path, "{model}", "code")+test.query,
				strings.NewReader(`{"contents":[{"role":"user","parts":[{"text":"ping"}]}]}`))
			request.Header.Set("Authorization", "Bearer "+token)
			request.Header.Set("Content-Type", "application/json")
			w := httptest.NewRecorder()
			g.handler(http.NotFoundHandler()).ServeHTTP(w, request)
			if test.invalid {
				if w.Code != http.StatusBadRequest || w.Header().Get("X-Delino-Gateway-Code") != "invalid_request" || calls.Load() != 0 {
					t.Fatalf("expected rejection before dispatch, got %d, %s, %d provider calls", w.Code, w.Body, calls.Load())
				}
				return
			}
			var wantCalls int32 = 1
			if test.mock {
				wantCalls = 0
			}
			if w.Code != http.StatusOK || w.Body.String() != test.body || calls.Load() != wantCalls {
				t.Fatalf("expected %d provider calls and an unchanged response, got %d, %q, %d provider calls", wantCalls, w.Code, w.Body, calls.Load())
			}
			if err := g.db.View(t.Context(), func(s *state) error {
				id := w.Header().Get("X-Request-ID")
				trace := s.Requests[id]
				hold, active := s.Ledger.Active[id]
				records := s.Usage.Records[owner.Workspace]
				rec := records[id]
				budget := s.Ledger.Accounts[owner.Workspace+"/workspace/"+owner.Workspace]
				if trace == nil || trace.Mock != test.mock || trace.Unsettled != test.held || active != test.held || budget.Running != 0 {
					t.Fatalf("unexpected request or hold: %+v, %+v, %+v, %d records", trace, hold, budget, len(records))
				}
				if test.mock {
					if len(records) != 0 || budget.Used != 0 || budget.Reserved != 0 {
						t.Fatalf("expected no usage or reservation for Mock, got %+v, %d records", budget, len(records))
					}
					return nil
				}
				if len(records) != 1 {
					t.Fatalf("expected one usage record, got %d", len(records))
				}
				if test.held {
					if !hold.Uncertain || budget.Reserved <= 0 || budget.PendingTokens <= 0 || budget.Used != 0 || rec.Basis != metering.Unknown {
						t.Fatalf("expected a reservation and unknown usage, got %+v, %+v, %+v", hold, budget, rec)
					}
				} else if test.free {
					if budget.Reserved != 0 || budget.Used != 0 || rec.MicroUSD != 0 {
						t.Fatalf("expected no hold or charge, got %+v, %+v", budget, rec)
					}
				} else {
					cost := test.usage.Input + 2*test.usage.Output
					if rec.Estimated || rec.Usage != test.usage || rec.MicroUSD != cost || budget.Used != cost ||
						budget.Tokens != test.usage.Tokens() || budget.Reserved != 0 {
						t.Fatalf("expected one debit for %+v at %d micro-USD, got %+v, %+v", test.usage, cost, rec, budget)
					}
				}
				return nil
			}); err != nil {
				t.Fatal(err)
			}
		})
	}
}
