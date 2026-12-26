// SPDX-License-Identifier: FSL-1.1-ALv2

package polar

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// Headers of a signed webhook delivery
// (https://github.com/standard-webhooks/standard-webhooks).
const (
	HeaderWebhookID        = "webhook-id"
	HeaderWebhookTimestamp = "webhook-timestamp"
	HeaderWebhookSignature = "webhook-signature"
)

// SignatureTolerance is the largest accepted difference between the
// signature timestamp and the server time
// (docs/servers-accounts-api-foundation.md, Polar webhook).
const SignatureTolerance = 5 * time.Minute

// Signature verification errors. They name no secret and no signature.
var (
	ErrSignatureMissing   = errors.New("polar signature missing")
	ErrSignatureMalformed = errors.New("polar signature malformed")
	ErrSignatureStale     = errors.New("polar signature timestamp outside the tolerance")
	ErrSignatureMismatch  = errors.New("polar signature mismatch")
)

// secretPrefix starts every webhook secret of Polar.
const secretPrefix = "whsec_"

// minSecretBytes is the smallest key that Standard Webhooks permits.
const minSecretBytes = 24

// WebhookSecret is the decoded signing key of a webhook endpoint. Secret:
// never log it.
type WebhookSecret []byte

// ParseWebhookSecret decodes a secret as the Polar dashboard shows it: `whsec_`
// followed by the base64 of the key. The error does not contain the value.
func ParseWebhookSecret(value string) (WebhookSecret, error) {
	encoded, ok := strings.CutPrefix(value, secretPrefix)
	if !ok {
		return nil, errors.New("polar webhook secret must start with " + secretPrefix)
	}
	key, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		return nil, errors.New("polar webhook secret is not valid base64")
	}
	if len(key) < minSecretBytes {
		return nil, errors.New("polar webhook secret is too short")
	}
	return key, nil
}

// VerifySignature checks the Standard Webhooks headers of a delivery
// (https://polar.sh/docs/integrate/webhooks/delivery): the signed payload is
// `<webhook-id>.<webhook-timestamp>.<raw body>`, and `webhook-signature` holds
// one or more space-separated `v1,<base64 HMAC-SHA256>` values, of which one
// match is enough. The comparison runs in constant time, and a timestamp more
// than tolerance away from now is rejected.
func VerifySignature(header http.Header, body []byte, secret WebhookSecret, now time.Time, tolerance time.Duration) error {
	id, ts, value := header.Get(HeaderWebhookID), header.Get(HeaderWebhookTimestamp), header.Get(HeaderWebhookSignature)
	if id == "" && ts == "" && value == "" {
		return ErrSignatureMissing
	}
	unix, err := strconv.ParseInt(ts, 10, 64)
	if err != nil || id == "" {
		return ErrSignatureMalformed
	}
	var signatures [][]byte
	for _, part := range strings.Fields(value) {
		version, encoded, ok := strings.Cut(part, ",")
		if !ok {
			return ErrSignatureMalformed
		}
		if version != "v1" {
			// Another version can appear next to v1.
			continue
		}
		sig, err := base64.StdEncoding.DecodeString(encoded)
		if err != nil || len(sig) != sha256.Size {
			return ErrSignatureMalformed
		}
		signatures = append(signatures, sig)
	}
	if len(signatures) == 0 {
		return ErrSignatureMalformed
	}
	diff := now.Sub(time.Unix(unix, 0))
	if diff > tolerance || diff < -tolerance {
		return ErrSignatureStale
	}
	want := Sign(secret, id, ts, body)
	for _, sig := range signatures {
		if hmac.Equal(sig, want) {
			return nil
		}
	}
	return ErrSignatureMismatch
}

// Sign returns the HMAC-SHA256 of `<id>.<ts>.<body>` with secret.
func Sign(secret WebhookSecret, id, ts string, body []byte) []byte {
	mac := hmac.New(sha256.New, secret)
	mac.Write([]byte(id + "." + ts + "."))
	mac.Write(body)
	return mac.Sum(nil)
}

// Event is a webhook delivery (https://polar.sh/docs/integrate/webhooks/events).
type Event struct {
	// ID is the `webhook-id` header. A redelivery keeps the ID.
	ID   string
	Type string
	// Timestamp is when Polar created the event.
	Timestamp time.Time
	Data      json.RawMessage
}

// Event types that accounts-api applies.
const (
	// EventOrderPaid: an order is paid.
	EventOrderPaid     = "order.paid"
	EventRefundCreated = "refund.created"
	EventRefundUpdated = "refund.updated"
	// EventDisputeCreated and EventDisputeUpdated: a dispute opened, or its
	// status changed.
	EventDisputeCreated = "dispute.created"
	EventDisputeUpdated = "dispute.updated"
)

// IsSubscriptionEvent reports whether eventType carries a subscription entity.
func IsSubscriptionEvent(eventType string) bool {
	return strings.HasPrefix(eventType, "subscription.")
}

// ParseEvent decodes the body of a verified delivery with the given ID.
func ParseEvent(id string, body []byte) (Event, error) {
	var envelope struct {
		Type      string          `json:"type"`
		Timestamp time.Time       `json:"timestamp"`
		Data      json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(body, &envelope); err != nil {
		return Event{}, errors.New("polar event is not valid JSON")
	}
	if id == "" || envelope.Type == "" || len(envelope.Data) == 0 {
		return Event{}, errors.New("polar event lacks an ID, type or data")
	}
	return Event{ID: id, Type: envelope.Type, Timestamp: envelope.Timestamp, Data: envelope.Data}, nil
}
