// SPDX-License-Identifier: Apache-2.0

package gateway

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/delinoio/mono/oss-servers/gateway/identity"
	"github.com/delinoio/mono/oss-servers/gateway/metering"
	"github.com/delinoio/mono/oss-servers/gateway/privacy"
)

func geminiFixture(t *testing.T, contentType, body, policy string) (*gateway, identity.Session, string, *atomic.Int64) {
	t.Helper()
	g, owner, token := operationTestDB(t)
	var calls atomic.Int64
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.Header().Set("Content-Type", contentType)
		io.WriteString(w, body)
	}))
	t.Cleanup(upstream.Close)
	if err := g.db.Update(t.Context(), func(s *state) error {
		now := time.Now()
		inputs := []struct{ action, body string }{
			{"provider.set", fmt.Sprintf(`{"Name":"loop","BaseURL":%q,"Operations":["/v1beta/models/{model}:streamGenerateContent","/v1beta/models/{model}:generateContent"]}`, upstream.URL)},
			{"alias.set", `{"Name":"gemini","Routes":[{"Provider":"loop","Model":"fixture","Context":100000,"Features":["streaming"],"InputUSD":"0.000001","OutputUSD":"0.000002"}]}`},
		}
		if policy != "" {
			inputs = append(inputs, struct{ action, body string }{"policy.set", policy})
		}
		for _, in := range inputs {
			if _, err := g.configure(s, owner.Actor, owner.Workspace, in.action, []byte(in.body), now); err != nil {
				return fmt.Errorf("%s: %w", in.action, err)
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	return g, owner, token, &calls
}

func TestGeminiStreamUsage(t *testing.T) {
	t.Parallel()
	const requestBody = `{"contents":[{"parts":[{"text":"hello"}]}]}`
	const arrayWithUsage = `[{"candidates":[{"content":{"parts":[{"text":"Hel"}]}}],"usageMetadata":{"promptTokenCount":10,"candidatesTokenCount":2,"totalTokenCount":12}},{"candidates":[{"content":{"parts":[{"text":"lo"}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":10,"candidatesTokenCount":20,"totalTokenCount":30}}]`
	const arrayWithNumericUsage = `[{"candidates":[{"content":{"parts":[{"text":"Hel"}]}}],"usageMetadata":{"promptTokenCount":10,"candidatesTokenCount":2,"totalTokenCount":12}},{"candidates":[{"content":{"parts":[{"text":"lo"}]},"finishReason":1}],"usageMetadata":{"promptTokenCount":10,"candidatesTokenCount":20,"totalTokenCount":30}}]`
	const arrayWithToolUseUsage = `[{"candidates":[{"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":10,"candidatesTokenCount":20,"toolUsePromptTokenCount":100,"totalTokenCount":130}}]`
	const sseWithUsage = "data: {\"candidates\":[{\"content\":{\"parts\":[{\"text\":\"Hel\"}]}}],\"usageMetadata\":{\"promptTokenCount\":10,\"candidatesTokenCount\":2}}\n\n" +
		"data: {\"candidates\":[{\"content\":{\"parts\":[{\"text\":\"lo\"}]},\"finishReason\":\"STOP\"}],\"usageMetadata\":{\"promptTokenCount\":10,\"candidatesTokenCount\":20}}\n\n"
	const sseWithNumericUsage = "data: {\"candidates\":[{\"content\":{\"parts\":[{\"text\":\"lo\"}]},\"finishReason\":1}],\"usageMetadata\":{\"promptTokenCount\":10,\"candidatesTokenCount\":20,\"totalTokenCount\":30}}\n\n"
	for _, test := range []struct {
		name        string
		path        string
		contentType string
		body        string
		status      int
		code        string
		calls       int64
		unsettled   bool
		statusLog   string
		usage       metering.Usage
		cost        int64
	}{
		{
			name: "json array usage", path: "/v1beta/models/gemini:streamGenerateContent",
			contentType: "application/json", body: arrayWithUsage, status: http.StatusOK, calls: 1,
			usage: metering.Usage{Input: 10, Output: 20}, cost: 50,
		},
		{
			name: "json array numeric enum", path: "/v1beta/models/gemini:streamGenerateContent",
			contentType: "application/json", body: arrayWithNumericUsage, status: http.StatusOK, calls: 1,
			usage: metering.Usage{Input: 10, Output: 20}, cost: 50,
		},
		{
			name: "json array tool use prompt", path: "/v1beta/models/gemini:streamGenerateContent",
			contentType: "application/json", body: arrayWithToolUseUsage, status: http.StatusOK, calls: 1,
			usage: metering.Usage{Input: 110, Output: 20}, cost: 150,
		},
		{
			name: "json array total mismatch", path: "/v1beta/models/gemini:streamGenerateContent",
			contentType: "application/json",
			body:        `[{"candidates":[{"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":10,"candidatesTokenCount":20,"toolUsePromptTokenCount":100,"totalTokenCount":125}}]`,
			status:      http.StatusOK, calls: 1, unsettled: true,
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
			status: http.StatusOK, calls: 1, unsettled: true, statusLog: "uncertain",
		},
		{
			name: "json array error element", path: "/v1beta/models/gemini:streamGenerateContent",
			contentType: "application/json", body: `[{"error":{"code":500,"message":"fail"}},{"candidates":[{"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":10,"candidatesTokenCount":20}}]`,
			status: http.StatusOK, calls: 1, unsettled: true, statusLog: "uncertain",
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
			name: "sse numeric finish reason", path: "/v1beta/models/gemini:streamGenerateContent?alt=sse",
			contentType: "text/event-stream", body: sseWithNumericUsage, status: http.StatusOK, calls: 1,
			usage: metering.Usage{Input: 10, Output: 20}, cost: 50,
		},
		{
			name: "dollar alt sse", path: "/v1beta/models/gemini:streamGenerateContent?$alt=sse",
			contentType: "text/event-stream", body: sseWithUsage, status: http.StatusOK, calls: 1,
			usage: metering.Usage{Input: 10, Output: 20}, cost: 50,
		},
		{
			name: "alt json enum int numeric", path: "/v1beta/models/gemini:streamGenerateContent?alt=json;enum-encoding=int",
			contentType: "application/json", body: arrayWithNumericUsage, status: http.StatusOK, calls: 1,
			usage: metering.Usage{Input: 10, Output: 20}, cost: 50,
		},
		{
			name: "dollar alt json enum int numeric", path: "/v1beta/models/gemini:streamGenerateContent?$alt=json;enum-encoding=int",
			contentType: "application/json", body: arrayWithNumericUsage, status: http.StatusOK, calls: 1,
			usage: metering.Usage{Input: 10, Output: 20}, cost: 50,
		},
		{
			name: "escaped dollar alt json", path: "/v1beta/models/gemini:streamGenerateContent?$alt=json%3Benum-encoding%3Dint",
			contentType: "application/json", body: arrayWithNumericUsage, status: http.StatusOK, calls: 1,
			usage: metering.Usage{Input: 10, Output: 20}, cost: 50,
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			g, owner, token, calls := geminiFixture(t, test.contentType, test.body, "")
			h := g.handler(http.NotFoundHandler())
			r := httptest.NewRequestWithContext(t.Context(), http.MethodPost, test.path, strings.NewReader(requestBody))
			r.Header.Set("Authorization", "Bearer "+token)
			r.Header.Set("Content-Type", "application/json")
			r.Header.Set("Idempotency-Key", "gemini-stream-key")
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
			wantStatus := test.statusLog
			if wantStatus == "" {
				wantStatus = "completed"
			}
			id := w.Header().Get("X-Request-ID")
			if err := g.db.View(t.Context(), func(s *state) error {
				tr := s.Requests[id]
				if tr == nil || tr.Status != wantStatus || tr.Unsettled != test.unsettled {
					t.Errorf("trace = %+v, want status %s unsettled %t", tr, wantStatus, test.unsettled)
					return nil
				}
				rec, found := s.Usage.Records[owner.Workspace][id]
				account := s.Ledger.Accounts[owner.Workspace+"/workspace/"+owner.Workspace]
				wantClaim := privacy.Unavailable
				if wantStatus == "uncertain" {
					wantClaim = privacy.Uncertain
				}
				claim, foundClaim := s.Privacy.Claims[privacyClaimKey(t, s, id)]
				if !foundClaim || claim.ID != id || claim.Status != wantClaim {
					t.Errorf("claim = %+v found=%t, want id %s status %s", claim, foundClaim, id, wantClaim)
				}
				if test.unsettled {
					hold, active := s.Ledger.Active[id]
					if !found || rec.Basis != metering.Unknown || rec.MicroUSD != 0 || !active || !hold.Uncertain || account.Running != 0 || account.Reserved <= 0 || account.Used != 0 || account.Tokens != 0 {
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

func TestGeminiStreamReconcileUsage(t *testing.T) {
	t.Parallel()
	const requestBody = `{"contents":[{"parts":[{"text":"hello"}]}]}`
	const body = `[{"candidates":[{"content":{"parts":[{"text":"hi"}]}}],"usageMetadata":{"promptTokenCount":10,"candidatesTokenCount":20,"toolUsePromptTokenCount":100,"totalTokenCount":130}}]`
	const initialPolicy = `{"Limits":{"Tokens":500,"Budget":100000,"Windows":[{"Period":"daily","Amount":100000,"Reset":"00:00","TimeZone":"UTC","Action":"block"}]}}`
	g, owner, token, calls := geminiFixture(t, "application/json", body, initialPolicy)
	h := g.handler(http.NotFoundHandler())
	send := func(idempotency string) *httptest.ResponseRecorder {
		r := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1beta/models/gemini:streamGenerateContent", strings.NewReader(requestBody))
		r.Header.Set("Authorization", "Bearer "+token)
		r.Header.Set("Content-Type", "application/json")
		if idempotency != "" {
			r.Header.Set("Idempotency-Key", idempotency)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	w := send("reconcile-key")
	if w.Code != http.StatusOK || w.Body.String() != body || calls.Load() != 1 {
		t.Fatalf("first request: status=%d body=%q calls=%d", w.Code, w.Body.String(), calls.Load())
	}
	id := w.Header().Get("X-Request-ID")
	workspaceAccount := owner.Workspace + "/workspace/" + owner.Workspace
	if err := g.db.View(t.Context(), func(s *state) error {
		tr := s.Requests[id]
		hold, active := s.Ledger.Active[id]
		account := s.Ledger.Accounts[workspaceAccount]
		if tr == nil || tr.Status != "uncertain" || !tr.Unsettled || !active || !hold.Uncertain || account.Running != 0 || account.Reserved == 0 || account.Used != 0 || account.Tokens != 0 {
			t.Fatalf("before reconcile: trace=%+v active=%t hold=%+v account=%+v", tr, active, hold, account)
		}
		claim := s.Privacy.Claims[privacyClaimKey(t, s, id)]
		if claim.ID != id || claim.Status != privacy.Uncertain {
			t.Fatalf("before reconcile claim = %+v", claim)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	reconcile := func(raw string) error {
		return g.db.Update(t.Context(), func(s *state) error {
			_, err := g.reconcile(s, owner.Workspace, json.RawMessage(raw), time.Now().UTC())
			return err
		})
	}
	if err := reconcile(`{"ID":"` + id + `","ChargeUSD":"0.000150","Input":110,"Output":20}`); err != nil {
		t.Fatal(err)
	}
	if err := reconcile(`{"ID":"` + id + `","ChargeUSD":"0.000150","Input":110,"Output":20}`); !errors.Is(err, errDenied) {
		t.Fatalf("second reconcile: %v", err)
	}
	if err := g.db.View(t.Context(), func(s *state) error {
		tr := s.Requests[id]
		rec := s.Usage.Records[owner.Workspace][id]
		account := s.Ledger.Accounts[workspaceAccount]
		if tr == nil || tr.Status != "reconciled" || tr.Unsettled || tr.Tokens != 130 || tr.MicroUSD != 150 {
			t.Errorf("trace = %+v", tr)
		}
		if rec.Basis != metering.Reported || rec.MicroUSD != 150 || rec.Estimated || rec.Usage.Input != 110 || rec.Usage.Output != 20 {
			t.Errorf("record = %+v", rec)
		}
		if account.Used != 150 || account.Tokens != 130 || account.Reserved != 0 || account.PendingTokens != 0 || account.Running != 0 {
			t.Errorf("account = %+v", account)
		}
		if len(account.Windows) != 1 {
			t.Errorf("windows = %+v", account.Windows)
		}
		for key, balance := range account.Windows {
			if balance.Used != 150 || balance.Reserved != 0 || balance.Pending != 0 {
				t.Errorf("window %s = %+v", key, balance)
			}
		}
		if len(s.Ledger.Active) != 0 {
			t.Errorf("active = %d", len(s.Ledger.Active))
		}
		claim := s.Privacy.Claims[privacyClaimKey(t, s, id)]
		if claim.Status != privacy.Unavailable {
			t.Errorf("claim = %+v", claim)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	setPolicy := func(raw string) {
		t.Helper()
		if err := g.db.Update(t.Context(), func(s *state) error {
			_, err := g.configure(s, owner.Actor, owner.Workspace, "policy.set", []byte(raw), time.Now().UTC())
			return err
		}); err != nil {
			t.Fatal(err)
		}
	}
	setPolicy(`{"Limits":{"Tokens":130,"Budget":100000,"Windows":[{"Period":"daily","Amount":100000,"Reset":"00:00","TimeZone":"UTC","Action":"block"}]}}`)
	if w := send(""); w.Code != http.StatusPaymentRequired || w.Header().Get("X-Delino-Gateway-Code") != "budget_exhausted" || calls.Load() != 1 {
		t.Fatalf("token limit: status=%d code=%q calls=%d body=%s", w.Code, w.Header().Get("X-Delino-Gateway-Code"), calls.Load(), w.Body.String())
	}
	setPolicy(`{"Limits":{"Tokens":500,"Budget":150,"Windows":[{"Period":"daily","Amount":100000,"Reset":"00:00","TimeZone":"UTC","Action":"block"}]}}`)
	if w := send(""); w.Code != http.StatusPaymentRequired || w.Header().Get("X-Delino-Gateway-Code") != "budget_exhausted" || calls.Load() != 1 {
		t.Fatalf("budget limit: status=%d code=%q calls=%d body=%s", w.Code, w.Header().Get("X-Delino-Gateway-Code"), calls.Load(), w.Body.String())
	}
}

// privacyClaimKey finds the single claim key of the test idempotency key.
func privacyClaimKey(t *testing.T, s *state, id string) string {
	t.Helper()
	for key, claim := range s.Privacy.Claims {
		if claim.ID == id {
			return key
		}
	}
	t.Fatalf("no idempotency claim for %s", id)
	return ""
}
