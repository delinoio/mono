// SPDX-License-Identifier: Apache-2.0

package hooks

import (
	"encoding/json"

	delidevv1 "github.com/delinoio/mono/protos/delino/delidev/v1"
)

// postHogBody has the fields of both PostHog webhooks.
//
//   - Insight alerts use the Alertmanager format:
//     https://posthog.com/docs/alerts#webhook-payloads
//   - Error tracking alerts use the webhook destination, whose default body has
//     `event` and `person`:
//     https://github.com/PostHog/posthog/blob/master/nodejs/src/cdp/templates/_destinations/webhook/webhook.template.ts
type postHogBody struct {
	alertmanagerBody
	Event *struct {
		UUID       text `json:"uuid"`
		Event      text `json:"event"`
		DistinctID text `json:"distinct_id"`
		Properties struct {
			Name        text `json:"name"`
			Description text `json:"description"`
		} `json:"properties"`
	} `json:"event"`
}

// postHogEvents maps the internal events of error tracking.
var postHogEvents = map[text]delidevv1.EventType{
	"$error_tracking_issue_created":  delidevv1.EventType_EVENT_TYPE_ISSUE_CREATED,
	"$error_tracking_issue_reopened": delidevv1.EventType_EVENT_TYPE_ISSUE_REOPENED,
	"$error_tracking_issue_spiking":  delidevv1.EventType_EVENT_TYPE_ISSUE_SPIKING,
	"$error_tracking_issue_resolved": delidevv1.EventType_EVENT_TYPE_ISSUE_RESOLVED,
}

// postHogAlerts maps the `posthog_event_kind` label of insight alerts.
var postHogAlerts = map[text]delidevv1.EventType{
	"firing":          delidevv1.EventType_EVENT_TYPE_ALERT_FIRING,
	"errored":         delidevv1.EventType_EVENT_TYPE_ALERT_ERRORED,
	"verdict_changed": delidevv1.EventType_EVENT_TYPE_ALERT_UPDATED,
}

func parsePostHog(body []byte) (draft, error) {
	var b postHogBody
	if err := json.Unmarshal(body, &b); err != nil {
		return draft{}, err
	}
	if e := b.Event; e != nil {
		kind, ok := postHogEvents[e.Event]
		if !ok {
			// The user can select another event for the destination.
			kind = delidevv1.EventType_EVENT_TYPE_NOTICE
		}
		d := draft{kind: kind, title: first(string(e.Properties.Name), string(e.Properties.Description), string(e.Event)), id: identified(string(e.UUID))}
		if ok {
			// The distinct ID of these events is the issue ID.
			d.resource = string(e.DistinctID)
		}
		return d, nil
	}
	if !b.valid() {
		return draft{}, ErrFormat
	}
	kind, ok := postHogAlerts[b.CommonLabels["posthog_event_kind"]]
	if !ok {
		kind = b.kind()
	}
	return draft{
		kind:     kind,
		title:    first(string(b.CommonAnnotations["summary"]), string(b.CommonLabels["alertname"])),
		resource: string(b.CommonLabels["posthog_configuration_id"]),
		// A firing alert repeats at each check with the same fingerprint and start
		// time, so the device gets it at most one time each hour.
		id: append(b.identifiers(), string(b.CommonLabels["posthog_event_kind"])),
	}, nil
}
