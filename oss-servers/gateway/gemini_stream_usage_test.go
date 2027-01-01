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

	"github.com/delinoio/mono/oss-servers/gateway/metering"
)

func TestGeminiStreamUsage(t *testing.T) {
	t.Parallel()
	const requestBody = `{"contents":[{"parts":[{"text":"hello"}]}]}`
	const arrayWithUsage = `[{"candidates":[{"content":{"parts":[{"text":"Hel"}]}}],"usageMetadata":{"promptTokenCount":10,"candidatesTokenCount":2,"totalTokenCount":12}},{"candidates":[{"content":{"parts":[{"text":"lo"}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":10,"candidatesTokenCount":20,"totalTokenCount":30}}]`
	const sseWithUsage = "data: {\"candidates\":[{\"content\":{\"parts\":[{\"text\":\"Hel\"}]}}],\"usageMetadata\":{\"promptTokenCount\":10,\"candidatesTokenCount\":2}}\n\n" +
		"data: {\"candidates\":[{\"content\":{\"parts\":[{\"text\":\"lo\"}]},\"finishReason\":\"STOP\"}],\"usageMetadata\":{\"promptTokenCount\":10,\"candidatesTokenCount\":20}}\n\n"
	for _, test := range []struct {
		name        string
		path        string
		contentType string
		body        string
		status      int
		code        string
		calls       int64
		unsettled   bool
		usage       metering.Usage
		cost        int64
	}{
		{
			name: "json array usage", path: "/v1beta/models/gemini:streamGenerateContent",
			contentType: "application/json", body: arrayWithUsage, status: http.StatusOK, calls: 1,
			usage: metering.Usage{Input: 10, Output: 20}, cost: 50,
		},
		{
			name: "json array block reason", path: "/v1beta/models/gemini:streamGenerateContent",
			contentType: "application/json",
			body:        `[{"promptFeedback":{"blockReason":"SAFETY"},"usageMetadata":{"promptTokenCount":10,"candidatesTokenCount":0}}]`,
			status:      http.StatusOK, calls: 1,
			usage: metering.Usage{Input: 10}, cost: 10,
		},
		{
			name: "json array missing usage", path: "/v1beta/models/gemini:streamGenerateContent",
			contentType: "application/json", body: `[{"candidates":[{"finishReason":"STOP"}]}]`,
			status: http.StatusOK, calls: 1, unsettled: true,
		},
		{
			name: "json array missing finish reason", path: "/v1beta/models/gemini:streamGenerateContent",
			contentType: "application/json", body: `[{"candidates":[{"content":{"parts":[{"text":"hi"}]}}],"usageMetadata":{"promptTokenCount":10,"candidatesTokenCount":20}}]`,
			status: http.StatusOK, calls: 1, unsettled: true,
		},
		{
			name: "json array error element", path: "/v1beta/models/gemini:streamGenerateContent",
			contentType: "application/json", body: `[{"error":{"code":500,"message":"fail"}},{"candidates":[{"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":10,"candidatesTokenCount":20}}]`,
			status: http.StatusOK, calls: 1, unsettled: true,
		},
		{
			name: "alt proto refused", path: "/v1beta/models/gemini:streamGenerateContent?alt=proto",
			contentType: "application/json", body: `{}`, status: http.StatusBadRequest, code: "invalid_request",
		},
		{
			name: "dollar alt proto refused", path: "/v1beta/models/gemini:streamGenerateContent?$alt=proto",
			contentType: "application/json", body: `{}`, status: http.StatusBadRequest, code: "invalid_request",
		},
		{
			name: "alt media refused", path: "/v1beta/models/gemini:generateContent?alt=media",
			contentType: "application/json", body: `{}`, status: http.StatusBadRequest, code: "invalid_request",
		},
		{
			name: "sse preserved", path: "/v1beta/models/gemini:streamGenerateContent?alt=sse",
			contentType: "text/event-stream", body: sseWithUsage, status: http.StatusOK, calls: 1,
			usage: metering.Usage{Input: 10, Output: 20}, cost: 50,
		},
		{
			name: "dollar alt json", path: "/v1beta/models/gemini:streamGenerateContent?$alt=json;enum-encoding=int",
			contentType: "application/json", body: arrayWithUsage, status: http.StatusOK, calls: 1,
			usage: metering.Usage{Input: 10, Output: 20}, cost: 50,
		},
		{
			name: "escaped dollar alt json", path: "/v1beta/models/gemini:streamGenerateContent?$alt=json%3Benum-encoding%3Dint",
			contentType: "application/json", body: arrayWithUsage, status: http.StatusOK, calls: 1,
			usage: metering.Usage{Input: 10, Output: 20}, cost: 50,
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			g, owner, token := operationTestDB(t)
			var calls atomic.Int64
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				w.Header().Set("Content-Type", test.contentType)
				io.WriteString(w, test.body)
			}))
			t.Cleanup(upstream.Close)
			if err := g.db.Update(t.Context(), func(s *state) error {
				now := time.Now()
				for _, in := range []struct{ action, body string }{
					{"provider.set", fmt.Sprintf(`{"Name":"loop","BaseURL":%q,"Operations":["/v1beta/models/{model}:streamGenerateContent","/v1beta/models/{model}:generateContent"]}`, upstream.URL)},
					{"alias.set", `{"Name":"gemini","Routes":[{"Provider":"loop","Model":"fixture","Context":100000,"Features":["streaming"],"InputUSD":"0.000001","OutputUSD":"0.000002"}]}`},
				} {
					if _, err := g.configure(s, owner.Actor, owner.Workspace, in.action, []byte(in.body), now); err != nil {
						return fmt.Errorf("%s: %w", in.action, err)
					}
				}
				return nil
			}); err != nil {
				t.Fatal(err)
			}
			h := g.handler(http.NotFoundHandler())
			r := httptest.NewRequestWithContext(t.Context(), http.MethodPost, test.path, strings.NewReader(requestBody))
			r.Header.Set("Authorization", "Bearer "+token)
			r.Header.Set("Content-Type", "application/json")
			w := httptest.NewRecorder()
			h.ServeHTTP(w, r)
			if w.Code != test.status {
				t.Fatalf("status = %d %s, want %d", w.Code, w.Body.String(), test.status)
			}
			if calls.Load() != test.calls {
				t.Fatalf("upstream calls = %d, want %d", calls.Load(), test.calls)
			}
			if test.status != http.StatusOK {
				if got := w.Header().Get("X-Delino-Gateway-Code"); got != test.code {
					t.Fatalf("code = %q, want %q", got, test.code)
				}
				return
			}
			if got := w.Body.String(); got != test.body {
				t.Fatalf("response body = %q, want %q", got, test.body)
			}
			id := w.Header().Get("X-Request-ID")
			if err := g.db.View(t.Context(), func(s *state) error {
				tr := s.Requests[id]
				if tr == nil || tr.Status != "completed" || tr.Unsettled != test.unsettled {
					t.Errorf("trace = %+v, want unsettled %t", tr, test.unsettled)
					return nil
				}
				rec, found := s.Usage.Records[owner.Workspace][id]
				account := s.Ledger.Accounts[owner.Workspace+"/workspace/"+owner.Workspace]
				if test.unsettled {
					hold, active := s.Ledger.Active[id]
					if !found || rec.Basis != metering.Unknown || rec.MicroUSD != 0 || !active || !hold.Uncertain || account.Running != 0 || account.Reserved <= 0 || account.Used != 0 {
						t.Errorf("unsettled request: record=%+v found=%t hold=%+v active=%t account=%+v", rec, found, hold, active, account)
					}
					return nil
				}
				if !found || rec.Basis != metering.RateCard || rec.Estimated || rec.Usage.Input != test.usage.Input || rec.Usage.Output != test.usage.Output || rec.MicroUSD != test.cost || tr.Tokens != test.usage.Input+test.usage.Output || tr.MicroUSD != test.cost {
					t.Errorf("record=%+v, trace=%+v, want usage %+v cost %d", rec, tr, test.usage, test.cost)
				}
				if account.Running != 0 || account.Reserved != 0 || account.Used != test.cost || len(s.Ledger.Active) != 0 {
					t.Errorf("account = %+v, active = %d", account, len(s.Ledger.Active))
				}
				return nil
			}); err != nil {
				t.Fatal(err)
			}
		})
	}
}
