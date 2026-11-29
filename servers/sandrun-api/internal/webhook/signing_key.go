// SPDX-License-Identifier: FSL-1.1-ALv2

package webhook

import (
	"encoding/base64"
	"errors"
	"strings"
)

// StandardWebhookKey returns the HMAC key of a webhook secret, as the Standard
// Webhooks specification and the OpenAI SDKs define it: the base64
// (standard alphabet) decoding of the part after `whsec_`, or, for a
// secret without the prefix, the secret's bytes.
func StandardWebhookKey(secret string) ([]byte, error) {
	rest, ok := strings.CutPrefix(secret, "whsec_")
	if !ok {
		return []byte(secret), nil
	}
	key, err := base64.StdEncoding.Strict().DecodeString(rest)
	if err != nil || len(key) == 0 {
		return nil, errors.New("whsec_ must be followed by a non-empty standard base64 value")
	}
	return key, nil
}
