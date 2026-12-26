// SPDX-License-Identifier: Apache-2.0

package native

import (
	"net/http"
	"strings"

	"github.com/delinoio/mono/oss-servers/gateway/schema"
)

// AuthScheme selects how the provider key is sent. An empty value uses the
// header of the native protocol: X-Api-Key for Anthropic, X-Goog-Api-Key for
// Gemini and a bearer token for all other operations.
type AuthScheme string

// BearerAuth sends a bearer token for every operation. Some vendors document
// only this header for their Anthropic-compatible endpoint.
const BearerAuth AuthScheme = "bearer"

func (AuthScheme) EnumValues() []string { return schema.Names(BearerAuth) }

func (a AuthScheme) Valid() bool { return a == "" || a == BearerAuth }

// SessionHeader names the header in which a provider expects a stable ID for
// each conversation. Only known names are valid, so that a configuration cannot
// replace an authentication or protocol header.
type SessionHeader string

const OpenCodeSession SessionHeader = "x-opencode-session"

func (SessionHeader) EnumValues() []string { return schema.Names(OpenCodeSession) }

func (h SessionHeader) Valid() bool { return h == "" || h == OpenCodeSession }

// userAgent identifies the gateway when a provider asks for a client identity
// and the client did not send one.
const userAgent = "delino-gateway"

func (t Target) identify(req, client *http.Request) {
	if t.SessionHeader != "" && t.Session != "" {
		req.Header.Set(string(t.SessionHeader), t.Session)
	}
	if t.ForwardUserAgent {
		// A provider that restricts clients requires the real identity. Never
		// invent the name of another tool.
		agent := strings.TrimSpace(client.Header.Get("User-Agent"))
		if agent == "" {
			agent = userAgent
		}
		req.Header.Set("User-Agent", agent)
	}
}
