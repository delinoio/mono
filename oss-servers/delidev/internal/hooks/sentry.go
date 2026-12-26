// SPDX-License-Identifier: Apache-2.0

package hooks

import (
	"encoding/json"

	delidevv1 "github.com/delinoio/mono/protos/delino/delidev/v1"
)

// sentryBody has the fields of the three webhooks that Sentry can send to a URL.
//
//   - A service hook sends `project`, `group` and `event` objects:
//     https://github.com/getsentry/sentry/blob/master/src/sentry/sentry_apps/tasks/service_hooks.py
//   - The webhooks integration of a project sends the group in the top level and
//     the project as text:
//     https://github.com/getsentry/sentry/blob/master/src/sentry/sentry_apps/services/legacy_webhook/service.py
//   - An internal integration sends `action` and `data`:
//     https://docs.sentry.io/organization/integrations/integration-platform/webhooks/
type sentryBody struct {
	Group *struct {
		ID      text `json:"id"`
		Title   text `json:"title"`
		Culprit text `json:"culprit"`
	} `json:"group"`
	Event *sentryEvent `json:"event"`

	ID      text `json:"id"`
	Message text `json:"message"`
	Culprit text `json:"culprit"`

	Action text `json:"action"`
	Data   *struct {
		Event *sentryEvent `json:"event"`
		Issue *struct {
			ID        text `json:"id"`
			Title     text `json:"title"`
			Substatus text `json:"substatus"`
		} `json:"issue"`
		MetricAlert *struct {
			ID text `json:"id"`
		} `json:"metric_alert"`
		DescriptionTitle text `json:"description_title"`
	} `json:"data"`
}

type sentryEvent struct {
	ID      text `json:"id"`
	EventID text `json:"event_id"`
	// The serialized event of a service hook uses `eventID`.
	CamelID text `json:"eventID"`
	IssueID text `json:"issue_id"`
	Title   text `json:"title"`
}

func (e *sentryEvent) id() string {
	if e == nil {
		return ""
	}
	return first(string(e.EventID), string(e.CamelID), string(e.ID))
}

func (e *sentryEvent) title() string {
	if e == nil {
		return ""
	}
	return string(e.Title)
}

func parseSentry(body []byte) (draft, error) {
	var b sentryBody
	if err := json.Unmarshal(body, &b); err != nil {
		return draft{}, err
	}
	if b.Data != nil {
		return parseSentryIntegration(b)
	}
	if b.Group != nil {
		return draft{
			kind:  delidevv1.EventType_EVENT_TYPE_ISSUE_ALERT,
			title: first(string(b.Group.Title), b.Event.title(), string(b.Group.Culprit)), resource: string(b.Group.ID),
			id: identified(b.Event.id()),
		}, nil
	}
	if b.ID == "" || b.Event == nil {
		return draft{}, ErrFormat
	}
	return draft{
		kind:  delidevv1.EventType_EVENT_TYPE_ISSUE_ALERT,
		title: first(b.Event.title(), string(b.Message), string(b.Culprit)), resource: string(b.ID),
		id: identified(b.Event.id()),
	}, nil
}

func parseSentryIntegration(b sentryBody) (draft, error) {
	switch d := b.Data; {
	case d.Event != nil:
		return draft{
			kind:  delidevv1.EventType_EVENT_TYPE_ISSUE_ALERT,
			title: d.Event.title(), resource: string(d.Event.IssueID), id: identified(d.Event.id()),
		}, nil
	case d.Issue != nil:
		kind := delidevv1.EventType_EVENT_TYPE_NOTICE
		switch b.Action {
		case "created":
			kind = delidevv1.EventType_EVENT_TYPE_ISSUE_CREATED
		case "resolved":
			kind = delidevv1.EventType_EVENT_TYPE_ISSUE_RESOLVED
		case "unresolved":
			kind = delidevv1.EventType_EVENT_TYPE_ISSUE_REOPENED
			if d.Issue.Substatus == "escalating" {
				kind = delidevv1.EventType_EVENT_TYPE_ISSUE_SPIKING
			}
		}
		// The body has no identifier of the change itself, so the default key,
		// the hash of the body, detects a repeated delivery.
		return draft{kind: kind, title: string(d.Issue.Title), resource: string(d.Issue.ID)}, nil
	case d.MetricAlert != nil:
		kind := delidevv1.EventType_EVENT_TYPE_ALERT_FIRING
		if b.Action == "resolved" {
			kind = delidevv1.EventType_EVENT_TYPE_ALERT_RESOLVED
		}
		return draft{kind: kind, title: string(d.DescriptionTitle), resource: string(d.MetricAlert.ID)}, nil
	default:
		return draft{}, ErrFormat
	}
}

// identified returns a list with the identifier, or an empty list without one.
func identified(id string) []string {
	if id == "" {
		return nil
	}
	return []string{id}
}
