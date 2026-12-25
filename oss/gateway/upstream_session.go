// SPDX-License-Identifier: Apache-2.0

package gateway

import (
	"cmp"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
)

// upstreamSession returns the conversation ID for a provider that requires one.
// It is stable for a conversation, differs between virtual keys and discloses
// neither the client's own session name nor any content.
func (g *gateway) upstreamSession(d *dispatch, op *call) string {
	conversation := cmp.Or(d.decision.Request.Session, conversationStart(op.original.Body), op.id)
	mac := hmac.New(sha256.New, g.key)
	raw, _ := json.Marshal([]string{"upstream-session", d.access.Workspace, d.access.KeyID, d.candidate.Key, conversation})
	mac.Write(raw)
	return "ses_" + hex.EncodeToString(mac.Sum(nil)[:16])
}

// conversationStart identifies a conversation when the client names none. A
// native client resends the whole conversation, so the first user message stays
// the same on every turn. System text can contain the date or the tool state.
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
