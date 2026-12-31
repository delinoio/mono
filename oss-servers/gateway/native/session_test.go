// SPDX-License-Identifier: Apache-2.0

package native

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestSession(t *testing.T) {
	t.Parallel()
	const claude = `{"model":"code","metadata":{"user_id":"{\"device_id\":\"d\",\"account_uuid\":\"\",\"session_id\":\"body-session\",\"cc_entrypoint\":\"cli\"}"}}`
	long := strings.Repeat("x", maxSessionBytes+1)
	for _, tc := range []struct {
		name, path, body string
		headers          []string
		want             string
	}{
		{"none", "/v1/messages", `{"model":"code"}`, nil, ""},
		{"explicit wins", "/v1/messages", claude, []string{"X-Delino-Gateway-Session", "explicit", "X-Claude-Code-Session-Id", "header"}, "explicit"},
		{"Claude Code header", "/v1/messages", claude, []string{"x-claude-code-session-id", "header"}, "header"},
		{"Claude Code body", "/v1/messages", claude, nil, "body-session"},
		{"OpenCode header", "/v1/chat/completions", `{"model":"code"}`, []string{"x-opencode-session", "ses_1"}, "ses_1"},
		{"Codex header", "/v1/responses", `{"model":"code","prompt_cache_key":"cache"}`, []string{"session-id", "codex"}, "codex"},
		{"older Codex header", "/v1/responses", `{"model":"code"}`, []string{"session_id", "codex"}, "codex"},
		{"Codex body", "/v1/responses", `{"model":"code","prompt_cache_key":"cache"}`, nil, "cache"},
		{"chat body", "/v1/chat/completions", `{"model":"code","prompt_cache_key":"cache"}`, nil, "cache"},
		{"person", "/v1/messages", `{"model":"code","metadata":{"user_id":"person-1"}}`, nil, ""},
		{"JSON person", "/v1/messages", `{"model":"code","metadata":{"user_id":"\"person-1\""}}`, nil, ""},
		{"unexpected types", "/v1/messages", `{"model":"code","metadata":{"user_id":7}}`, nil, ""},
		{"unexpected cache key", "/v1/responses", `{"model":"code","prompt_cache_key":{"a":1}}`, nil, ""},
		{"oversized header", "/v1/messages", claude, []string{"X-Claude-Code-Session-Id", long}, "body-session"},
		{"oversized explicit", "/v1/messages", claude, []string{"X-Delino-Gateway-Session", long}, "body-session"},
		{"oversized body", "/v1/responses", `{"model":"code","prompt_cache_key":"` + long + `"}`, nil, ""},
		{"conflicting headers", "/v1/messages", `{"model":"code"}`, []string{"X-Claude-Code-Session-Id", "a", "X-Claude-Code-Session-Id", "b"}, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, q := parsed(t, tc.path, tc.body)
			for i := 0; i < len(tc.headers); i += 2 {
				r.Header.Add(tc.headers[i], tc.headers[i+1])
			}
			if got := Session(r.Header, q); got != tc.want {
				t.Fatalf("%q", got)
			}
		})
	}
}

func TestSessionHeadersStayLocal(t *testing.T) {
	t.Parallel()
	var got http.Header
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r.Header
		_, _ = io.WriteString(w, `{}`)
	}))
	defer srv.Close()
	r, q := parsed(t, "/v1/chat/completions", `{"model":"code"}`)
	for _, name := range append([]string{sessionHeader}, clientSessionHeaders...) {
		r.Header.Set(name, "private-session")
	}
	for _, pseudonym := range []string{"", "ses_1"} {
		Dispatch(t.Context(), httptest.NewRecorder(), r, q, Target{BaseURL: srv.URL, SessionHeader: OpenCodeSession, Session: pseudonym})
		for name, values := range got {
			if strings.Contains(strings.Join(values, ","), "private-session") {
				t.Fatal("forwarded", name)
			}
		}
		if got.Get("X-Opencode-Session") != pseudonym {
			t.Fatal(got)
		}
	}
}
