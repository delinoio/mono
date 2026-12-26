// SPDX-License-Identifier: Apache-2.0

package native

import (
	"encoding/json"
	"net/http"
)

// maxSessionBytes bounds a client identifier. Documented clients send a UUID
// or a short opaque string.
const maxSessionBytes = 512

const sessionHeader = "X-Delino-Gateway-Session"

// clientSessionHeaders identify one conversation of a coding agent:
//
//   - Claude Code: https://code.claude.com/docs/en/llm-gateway-protocol
//   - OpenCode: https://opencode.ai/docs/console/gateways/
//   - Codex: build_session_headers in codex-rs/codex-api of openai/codex.
//     Releases before the hyphenated name send session_id.
var clientSessionHeaders = []string{"X-Claude-Code-Session-Id", "X-Opencode-Session", "Session-Id", "Session_id"}

// Session returns the conversation that a request belongs to, or an empty
// string. The explicit gateway header wins over client identifiers. Every
// value is untrusted: use it only as input of a keyed or scoped hash, and
// never log, store or forward it.
func Session(h http.Header, q Request) string {
	if id := boundedSession(h.Get(sessionHeader)); id != "" {
		return id
	}
	for _, name := range clientSessionHeaders {
		// Conflicting values do not identify one conversation.
		if values := h.Values(name); len(values) == 1 {
			if id := boundedSession(values[0]); id != "" {
				return id
			}
		}
	}
	return q.session
}

func boundedSession(id string) string {
	if len(id) > maxSessionBytes {
		return ""
	}
	return id
}

// bodySession reads the identifiers that agents put into the native body.
// Codex and other OpenAI clients send prompt_cache_key for requests that share
// a prefix. Claude Code sends metadata.user_id as a JSON string with the
// session. Any other user_id names a person, not a conversation, so it must
// not pin all work of that person to one account.
func bodySession(path string, fields map[string]json.RawMessage) string {
	var id string
	switch path {
	case "/v1/responses", "/v1/chat/completions":
		_ = json.Unmarshal(fields["prompt_cache_key"], &id)
	case "/v1/messages":
		var metadata struct {
			User string `json:"user_id"`
		}
		var user struct {
			Session string `json:"session_id"`
		}
		if json.Unmarshal(fields["metadata"], &metadata) == nil && json.Unmarshal([]byte(metadata.User), &user) == nil {
			id = user.Session
		}
	}
	return boundedSession(id)
}
