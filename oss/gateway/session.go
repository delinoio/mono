// SPDX-License-Identifier: Apache-2.0

package gateway

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/url"
	"strings"

	"github.com/delinoio/mono/oss/gateway/routing"
)

const openCodeHost = "opencode.ai"

// openCodeSession returns the value of x-opencode-session. OpenCode Go
// requires the header on inference requests:
// https://opencode.ai/docs/console/gateways/. No other provider receives an
// identifier. The value is a keyed pseudonym, so OpenCode learns neither the
// identifier of another client nor that two accounts serve one conversation.
func openCodeSession(key []byte, baseURL string, req routing.Request, c routing.Candidate) string {
	u, err := url.Parse(baseURL)
	if err != nil || !strings.EqualFold(u.Hostname(), openCodeHost) || req.Session == "" || c.Mock {
		return ""
	}
	tuple, _ := json.Marshal([]string{openCodeHost, req.Workspace, req.Key, c.Account, req.Session})
	mac := hmac.New(sha256.New, key)
	mac.Write(tuple)
	return "ses_" + hex.EncodeToString(mac.Sum(nil))
}
