// SPDX-License-Identifier: Apache-2.0

package gateway

import (
	"cmp"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/url"
	"strings"

	"github.com/delinoio/mono/oss-servers/gateway/native"
)

const openCodeHost = "opencode.ai"

// sessionHeader returns the header in which a provider expects a conversation
// ID. The provider setting selects it. OpenCode rejects inference without the
// header, so its host needs no setting:
// https://opencode.ai/docs/console/gateways/. No other provider receives an
// identifier.
func sessionHeader(p provider) native.SessionHeader {
	if p.Mock || p.SessionHeader != "" {
		return p.SessionHeader
	}
	if u, err := url.Parse(p.BaseURL); err == nil && strings.EqualFold(u.Hostname(), openCodeHost) {
		return native.OpenCodeSession
	}
	return ""
}

// upstreamSession returns the conversation ID for a provider that requires one.
// It is a keyed pseudonym, so the provider learns neither the identifier of the
// client nor any content, nor that two accounts serve one conversation.
func (g *gateway) upstreamSession(d *dispatch, op *call) string {
	req := d.decision.Request
	conversation := cmp.Or(req.Session, conversationStart(op.original.Body), op.id)
	mac := hmac.New(sha256.New, g.key)
	raw, _ := json.Marshal([]string{string(d.target.SessionHeader), req.Workspace, req.Key, d.candidate.Account, conversation})
	mac.Write(raw)
	return "ses_" + hex.EncodeToString(mac.Sum(nil))
}

// conversationStart identifies a conversation when the client names none. A
// native client resends the whole conversation, so the first user message stays
// the same on every turn. System text can contain the date or the tool state.
// Use it only for the header, because unrelated work can share a first message.
func conversationStart(body []byte) string {
	var in struct {
		Messages []json.RawMessage `json:"messages"`
		Input    json.RawMessage   `json:"input"`
	}
	if json.Unmarshal(body, &in) != nil {
		return ""
	}
	items := in.Messages
	if len(items) == 0 && json.Unmarshal(in.Input, &items) != nil {
		return string(in.Input)
	}
	for _, item := range items {
		var message struct {
			Role string `json:"role"`
		}
		if json.Unmarshal(item, &message) == nil && message.Role == "user" {
			return string(item)
		}
	}
	return ""
}
