// SPDX-License-Identifier: Apache-2.0

package hooks

import (
	"encoding/json"

	delidevv1 "github.com/delinoio/mono/protos/delino/delidev/v1"
)

// https://developers.cloudflare.com/notifications/reference/webhook-payload-schema/
type cloudflareBody struct {
	Name          text `json:"name"`
	Text          text `json:"text"`
	Time          text `json:"ts"`
	PolicyID      text `json:"policy_id"`
	AlertType     text `json:"alert_type"`
	CorrelationID text `json:"alert_correlation_id"`
	Event         text `json:"alert_event"`
}

func parseCloudflare(body []byte) (draft, error) {
	var b cloudflareBody
	if err := json.Unmarshal(body, &b); err != nil {
		return draft{}, err
	}
	if b.Text == "" && b.Name == "" {
		return draft{}, ErrFormat
	}
	d := draft{kind: delidevv1.EventType_EVENT_TYPE_NOTICE, title: first(string(b.Text), string(b.Name)), resource: string(b.CorrelationID)}
	if b.CorrelationID != "" {
		d.id = []string{string(b.CorrelationID), string(b.PolicyID), string(b.Event), string(b.Time)}
	}
	switch {
	case b.Event == "ALERT_STATE_EVENT_START":
		d.kind = delidevv1.EventType_EVENT_TYPE_ALERT_FIRING
	case b.Event == "ALERT_STATE_EVENT_END":
		d.kind = delidevv1.EventType_EVENT_TYPE_ALERT_RESOLVED
	case b.Name == "" && b.AlertType == "" && b.PolicyID == "":
		// Cloudflare sends a body with only `text` when the user saves the
		// webhook.
		d.kind = delidevv1.EventType_EVENT_TYPE_TEST
	}
	return d, nil
}
