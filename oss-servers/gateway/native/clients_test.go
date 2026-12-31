// SPDX-License-Identifier: Apache-2.0

package native

import (
	"net/http/httptest"
	"strings"
	"testing"
)

// The requests repeat the envelopes of Claude Code 2.1.358 and Codex 0.180.0.
func TestCodingAgentRequests(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct{ path, body, query string }{
		{"/v1/messages?beta=true", `{"model":"coding","max_tokens":32000,"stream":true,"thinking":{"type":"adaptive","display":"omitted"},"output_config":{"effort":"high"},"context_management":{"edits":[{"type":"clear_thinking_20251015","keep":"all"}]},"safeguards":{},"metadata":{"user_id":"{}"},"system":[],"messages":[],"tools":[{"name":"Bash","description":"","input_schema":{},"defer_loading":true}]}`, "beta=true"},
		{"/v1/messages/count_tokens?beta=true", `{"model":"coding","context_management":{"edits":[]},"messages":[]}`, "beta=true"},
		{"/v1/responses", `{"model":"coding","stream":true,"store":false,"input":[],"include":["reasoning.encrypted_content"],"reasoning":{"summary":"auto"},"prompt_cache_key":"session","client_metadata":{"session_id":"1"},"tool_choice":"auto","parallel_tool_calls":true,"tools":[{"type":"namespace","name":"a","description":"","tools":[]}]}`, ""},
	} {
		_, q := parsed(t, tt.path, tt.body)
		if q.Model != "coding" || q.Query != tt.query {
			t.Errorf("%s: %+v", tt.path, q)
		}
		resolved, err := q.Resolve("upstream-model")
		if err != nil || !strings.Contains(string(resolved.Body), `"upstream-model"`) {
			t.Errorf("%s: %v", tt.path, err)
		}
		for _, name := range []string{"context_management", "client_metadata", "safeguards"} {
			if strings.Contains(tt.body, name) && !strings.Contains(string(resolved.Body), name) {
				t.Errorf("%s: dropped %s", tt.path, name)
			}
		}
	}
	for path, body := range map[string]string{
		"/v1/responses?beta=true":        `{"model":"coding"}`,
		"/v1/chat/completions?beta=true": `{"model":"coding"}`,
		"/v1/messages?beta=true&beta=1":  `{"model":"coding"}`,
		"/v1/messages":                   `{"model":"coding","client_metadata":{}}`,
		"/v1/messages/count_tokens":      `{"model":"coding","safeguards":{}}`,
		"/v1/chat/completions":           `{"model":"coding","context_management":{}}`,
	} {
		if _, err := Parse(httptest.NewRequest("POST", path, nil), []byte(body)); err == nil {
			t.Errorf("accepted %s %s", path, body)
		}
	}
}

func TestRepeatedCredential(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct{ bearer, key, query, want string }{
		{"client", "client", "", "client"},
		{"client", " client ", "", "client"},
		{"client", "client", "client", "client"},
		{"client", "other", "", ""},
		{"client", "client", "other", ""},
		{"client", "", "client", ""},
		{"", "client", "", ""},
	} {
		r := httptest.NewRequest("POST", "/v1/messages", nil)
		if tt.query != "" {
			r.URL.RawQuery = "key=" + tt.query
		}
		r.Header.Set("Authorization", "Bearer "+tt.bearer)
		r.Header["X-Api-Key"] = []string{tt.key}
		if got := Token(r); got != tt.want {
			t.Errorf("%+v: got %q", tt, got)
		}
	}
}
