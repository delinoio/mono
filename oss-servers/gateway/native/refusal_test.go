// SPDX-License-Identifier: Apache-2.0

package native

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestRefusalClassification(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name                       string
		status                     int
		body                       string
		cause                      Cause
		retryable, otherCredential bool
	}{
		{"unauthorized", 401, `{"error":{"type":"authentication_error"}}`, CauseUnknown, false, true},
		{"payment required", 402, ``, CauseExhausted, false, true},
		{"request denial", 403, `{"type":"error","error":{"type":"permission_error","message":"insufficient_quota"}}`, CauseUnknown, false, true},
		{"moderation", 403, `{"error":{"code":403,"message":"flagged","metadata":{"error_type":"content_policy_violation","reasons":["x"]}}}`, CauseUnknown, false, true},
		{"entitlement", 403, `{"type":"error","error":{"type":"EntitlementError","message":"OpenCode Go subscription required."}}`, CauseExhausted, false, true},
		{"key limit", 403, `{"error":{"code":403,"metadata":{"limit_source":"openrouter_key_limit"}}}`, CauseExhausted, false, true},
		{"rate limit", 429, `{"error":{"type":"rate_limit_error","message":"slow down"}}`, CauseUnknown, true, false},
		{"quota type", 429, `{"error":{"type":"insufficient_quota","code":null,"param":null}}`, CauseExhausted, true, true},
		{"quota code", 429, `{"error":{"type":"billing","code":"credit_balance_exhausted"}}`, CauseExhausted, true, true},
		{"spend cap", 429, `{"type":"error","error":{"type":"rate_limit_error","details":{"error_code":"enforced_spend_limit_reached"}}}`, CauseExhausted, true, true},
		{"unexpected details", 429, `{"error":{"code":"insufficient_quota","details":[1],"metadata":"x"}}`, CauseExhausted, true, true},
		{"expired plan", 429, `{"error":{"code":"1309","message":"expired"}}`, CauseExhausted, true, true},
		{"numeric plan code", 429, `{"error":{"code":1310}}`, CauseExhausted, true, true},
		{"model outside plan", 429, `{"error":{"code":"1311"}}`, CauseModelDenied, true, true},
		{"undocumented status", 403, `{"error":{"code":"1309"}}`, CauseUnknown, false, true},
		{"truncated evidence", 429, `{"error":{"type":"insufficient_quota"`, CauseUnknown, true, false},
		{"oversized evidence", 429, `{"error":{"type":"insufficient_quota","message":"` + strings.Repeat("x", refusalBytes) + `"}}`, CauseUnknown, true, false},
		{"not JSON", 429, `insufficient_quota`, CauseUnknown, true, false},
		{"bad request", 400, `{"error":{"type":"insufficient_quota"}}`, CauseUnknown, false, false},
		{"missing model", 404, `{}`, CauseUnknown, false, false},
		{"invalid parameters", 422, `{}`, CauseUnknown, false, false},
		{"server error", 500, `{}`, CauseUnknown, true, false},
		{"redirect", 302, ``, CauseUnknown, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, q := parsed(t, "/v1/chat/completions", `{"model":"code"}`)
			w := httptest.NewRecorder()
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Set-Cookie", "leak=true")
				w.WriteHeader(tc.status)
				_, _ = io.WriteString(w, tc.body)
			}))
			defer srv.Close()
			res := Dispatch(t.Context(), w, r, q, Target{BaseURL: srv.URL})
			if res.Cause != tc.cause || res.Retryable != tc.retryable || res.OtherCredential != tc.otherCredential || res.Uncertain || res.Committed {
				t.Fatalf("%+v", res)
			}
			if len(res.Body) != 0 || len(res.Header.Values("Set-Cookie")) != 0 || w.Body.Len() != 0 {
				t.Fatal("provider diagnostics left the package")
			}
		})
	}
}

// A provider that never ends the error body must not hold the request.
func TestRefusalBodyIsTimeBounded(t *testing.T) {
	t.Parallel()
	released := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(429)
		_, _ = io.WriteString(w, `{"error":{`)
		w.(http.Flusher).Flush()
		<-released
	}))
	defer srv.Close()
	defer close(released)
	r, q := parsed(t, "/v1/chat/completions", `{"model":"code"}`)
	begin := time.Now()
	res := Dispatch(t.Context(), httptest.NewRecorder(), r, q, Target{BaseURL: srv.URL})
	if !res.Retryable || res.Uncertain || res.Cause != CauseUnknown || time.Since(begin) > 4*refusalWait {
		t.Fatalf("%+v after %v", res, time.Since(begin))
	}
}

func TestRealtimeRefusalKeepsRecovery(t *testing.T) {
	t.Parallel()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Retry-After", "9")
		w.WriteHeader(429)
		_, _ = io.WriteString(w, `{"error":{"code":"insufficient_quota"}}`)
	}))
	defer srv.Close()
	r := httptest.NewRequest("GET", "/v1/realtime?model=code", nil)
	r.Header.Set("Upgrade", "websocket")
	q, err := Parse(r, nil)
	if err != nil {
		t.Fatal(err)
	}
	res := Dispatch(t.Context(), httptest.NewRecorder(), r, q, Target{BaseURL: srv.URL})
	if res.Status != 429 || res.Cause != CauseExhausted || !res.OtherCredential || res.Header.Get("Retry-After") != "9" || res.Uncertain {
		t.Fatalf("%+v", res)
	}
}
