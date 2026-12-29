// SPDX-License-Identifier: Apache-2.0

package gateway

import (
	"context"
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

type geminiDisconnectedWriter struct {
	*httptest.ResponseRecorder
	cancel context.CancelFunc
}

func (w geminiDisconnectedWriter) Write([]byte) (int, error) {
	w.cancel()
	return 0, io.ErrClosedPipe
}

func TestGeminiStreamMetering(t *testing.T) {
	t.Parallel()
	g, owner, token := operationTestDB(t)
	const path = "/v1beta/models/code:streamGenerateContent"
	const cumulative = `[
  {"candidates":[{"content":{"parts":[{"text":"part"}]}}],"usageMetadata":{"promptTokenCount":3,"candidatesTokenCount":2}},
  {"candidates":[{"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":3,"candidatesTokenCount":50000}}
]`
	type fixture struct {
		name, query, contentType, body string
		input, output                  int64
		disconnect                     bool
	}
	tests := []fixture{
		{name: "default JSON", body: cumulative, output: 50000},
		{name: "explicit JSON", query: "?alt=json", body: cumulative, output: 50000},
		{name: "downstream disconnect", body: cumulative, output: 50000, disconnect: true},
		{name: "numeric enum", query: "?$alt=json%3Benum-encoding%3Dint", body: `[{"candidates":[{"finishReason":1}],"usageMetadata":{"promptTokenCount":3,"candidatesTokenCount":8}}]`, output: 8},
		{name: "usage after block", body: `[{"promptFeedback":{"blockReason":"SAFETY"}},{"usageMetadata":{"promptTokenCount":3,"candidatesTokenCount":0}}]`, output: 0},
		{name: "SSE", query: "?alt=sse", contentType: "text/event-stream", body: "data: {\"candidates\":[{\"finishReason\":\"STOP\"}],\"usageMetadata\":{\"promptTokenCount\":3,\"candidatesTokenCount\":5}}\n\n", output: 5},
		{name: "no usage", body: `[{"candidates":[{"finishReason":"STOP"}]}]`, output: -1},
		{name: "usage before final output", body: `[{"candidates":[{"content":{"parts":[{"text":"part"}]}}],"usageMetadata":{"promptTokenCount":3,"candidatesTokenCount":2}},{"candidates":[{"content":{"parts":[{"text":"more"}]},"finishReason":"STOP"}]}]`, output: -1},
		{name: "usage after final output", body: `[{"candidates":[{"finishReason":"STOP"}]},{"usageMetadata":{"promptTokenCount":3,"candidatesTokenCount":8}}]`, output: 8},
		{name: "tool usage", body: `[{"candidates":[{"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":3,"toolUsePromptTokenCount":1000,"candidatesTokenCount":5,"totalTokenCount":1008}}]`, input: 1003, output: 5},
		{name: "cached input and thoughts", body: `[{"candidates":[{"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":3,"cachedContentTokenCount":2,"candidatesTokenCount":5,"thoughtsTokenCount":4,"totalTokenCount":12}}]`, output: 9},
		{name: "inconsistent usage total", body: `[{"candidates":[{"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":3,"candidatesTokenCount":2,"totalTokenCount":50003}}]`, output: -1},
		{name: "overflowing tool usage", body: `[{"candidates":[{"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":3,"toolUsePromptTokenCount":9223372036854775807,"candidatesTokenCount":2}}]`, output: -1},
		{name: "no finish reason", body: `[{"usageMetadata":{"promptTokenCount":3,"candidatesTokenCount":5}}]`, output: -1},
		{name: "unspecified finish", body: `[{"candidates":[{"finishReason":0}],"usageMetadata":{"promptTokenCount":3,"candidatesTokenCount":5}}]`, output: -1},
		{name: "error element", body: `[{"error":{"code":500}},{"candidates":[{"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":3,"candidatesTokenCount":5}}]`, output: -1},
		{name: "invalid final usage", body: `[{"usageMetadata":{"promptTokenCount":3,"candidatesTokenCount":1}},{"candidates":[{"finishReason":"STOP"}],"usageMetadata":{"candidatesTokenCount":-1}}]`, output: -1},
		{name: "truncated JSON", body: strings.TrimSuffix(cumulative, "]"), output: -1},
		{name: "unexpected object", body: `{"candidates":[{"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":3,"candidatesTokenCount":5}}`, output: -1},
	}
	var upstreamCalls atomic.Int64
	var response atomic.Pointer[fixture]
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		upstreamCalls.Add(1)
		tc := response.Load()
		if tc == nil {
			t.Errorf("unexpected upstream call %s", r.URL)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		wantQuery := httptest.NewRequest(http.MethodPost, path+tc.query, nil).URL.Query().Encode()
		if r.URL.Path != "/v1beta/models/fixture:streamGenerateContent" || r.URL.Query().Encode() != wantQuery {
			t.Errorf("upstream URL = %s, want resolved model and query %q", r.URL, wantQuery)
		}
		ct := tc.contentType
		if ct == "" {
			ct = "application/json"
		}
		w.Header().Set("Content-Type", ct)
		io.WriteString(w, tc.body)
	}))
	t.Cleanup(upstream.Close)
	if err := g.db.Update(t.Context(), func(s *state) error {
		for _, in := range []struct{ action, body string }{
			{"provider.set", fmt.Sprintf(`{"Name":"loop","BaseURL":%q,"Operations":["/v1beta/models/{model}:streamGenerateContent","/v1beta/models/{model}:generateContent"]}`, upstream.URL)},
			{"alias.set", `{"Name":"code","Routes":[{"Provider":"loop","Model":"fixture","Context":100000,"Features":["streaming"],"InputUSD":"0.000001","OutputUSD":"0.000002"}]}`},
		} {
			if _, err := g.configure(s, owner.Actor, owner.Workspace, in.action, []byte(in.body), time.Now()); err != nil {
				return fmt.Errorf("%s: %w", in.action, err)
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	h := g.handler(http.NotFoundHandler())
	send := func(target string, disconnect bool) *httptest.ResponseRecorder {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		r := httptest.NewRequestWithContext(ctx, http.MethodPost, target, strings.NewReader(`{"contents":[{"parts":[{"text":"hello"}]}],"generationConfig":{"maxOutputTokens":10}}`))
		r.Header.Set("X-Goog-Api-Key", token)
		w := httptest.NewRecorder()
		var writer http.ResponseWriter = w
		if disconnect {
			writer = geminiDisconnectedWriter{w, cancel}
		}
		h.ServeHTTP(writer, r)
		return w
	}
	var total, tokens, reserved, pendingTokens int64
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			response.Store(&tc)
			t.Cleanup(func() { response.Store(nil) })
			before := upstreamCalls.Load()
			w := send(path+tc.query, tc.disconnect)
			wantBody := tc.body
			if tc.disconnect {
				wantBody = ""
			}
			if w.Code != http.StatusOK || w.Body.String() != wantBody {
				t.Fatalf("response = %d %q, want 200 %q", w.Code, w.Body.String(), wantBody)
			}
			if got := upstreamCalls.Load() - before; got != 1 {
				t.Fatalf("upstream calls = %d, want 1", got)
			}
			id := w.Header().Get("X-Request-ID")
			unknown := tc.output < 0
			if err := g.db.View(t.Context(), func(s *state) error {
				tr := s.Requests[id]
				usage, recorded := s.Usage.Records[owner.Workspace][id]
				hold, active := s.Ledger.Active[id]
				total += usage.MicroUSD
				if tr == nil || !recorded || tr.Unsettled != unknown || active != unknown {
					t.Fatalf("trace = %+v, usage = %+v, hold = %+v, want unsettled %v", tr, usage, hold, unknown)
				}
				if tc.disconnect && (tr.Status != "completed" || len(tr.Attempts) != 1 || tr.Attempts[0].Code != "cancelled") {
					t.Fatalf("request = %+v, want completed provider work and one cancelled delivery", tr)
				}
				if unknown {
					if !hold.Uncertain || hold.Candidate.Cost <= 0 || hold.Candidate.Tokens <= 0 || usage.Basis != metering.Unknown || usage.MicroUSD != 0 {
						t.Fatalf("hold = %+v, usage = %+v", hold, usage)
					}
					reserved += hold.Candidate.Cost
					pendingTokens += hold.Candidate.Tokens
				} else {
					input := tc.input
					if input == 0 {
						input = 3
					}
					if usage.Basis != metering.RateCard || usage.Usage.Input != input || usage.Usage.Output != tc.output || usage.MicroUSD != input+2*tc.output {
						t.Fatalf("usage = %+v, want %d input and %d output tokens", usage, input, tc.output)
					}
					tokens += usage.Usage.Tokens()
				}
				account := s.Ledger.Accounts[owner.Workspace+"/workspace/"+owner.Workspace]
				if account == nil || account.Running != 0 || account.Used != total || account.Tokens != tokens || account.Reserved != reserved || account.PendingTokens != pendingTokens {
					t.Fatalf("workspace account = %+v, want charge %d, tokens %d, reserved %d, pending tokens %d and no running requests",
						account, total, tokens, reserved, pendingTokens)
				}
				return nil
			}); err != nil {
				t.Fatal(err)
			}
		})
	}
	t.Run("reject unsupported formats", func(t *testing.T) {
		before := upstreamCalls.Load()
		for _, target := range []string{path + "?alt=proto", path + "?$alt=proto", path + "?alt=media", "/v1beta/models/code:generateContent?alt=proto"} {
			w := send(target, false)
			if w.Code != http.StatusBadRequest || w.Header().Get("X-Delino-Gateway-Code") != "invalid_request" {
				t.Errorf("%s: got %d %s, want invalid_request", target, w.Code, w.Body.String())
			}
		}
		if got := upstreamCalls.Load() - before; got != 0 {
			t.Errorf("upstream calls = %d, want 0", got)
		}
	})
}
