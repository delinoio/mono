// SPDX-License-Identifier: Apache-2.0

package hooks

import (
	"encoding/json"

	delidevv1 "github.com/delinoio/mono/protos/delino/delidev/v1"
)

// alertmanagerBody is the Alertmanager webhook format. Grafana extends it with a
// title, and the insight alerts of PostHog use it as it is.
type alertmanagerBody struct {
	Status            text                 `json:"status"`
	GroupKey          text                 `json:"groupKey"`
	Title             text                 `json:"title"`
	CommonLabels      map[string]text      `json:"commonLabels"`
	CommonAnnotations map[string]text      `json:"commonAnnotations"`
	Alerts            *[]alertmanagerAlert `json:"alerts"`
}

type alertmanagerAlert struct {
	Status      text            `json:"status"`
	Labels      map[string]text `json:"labels"`
	Annotations map[string]text `json:"annotations"`
	StartsAt    text            `json:"startsAt"`
	Fingerprint text            `json:"fingerprint"`
}

func (b alertmanagerBody) alerts() []alertmanagerAlert {
	if b.Alerts == nil {
		return nil
	}
	return *b.Alerts
}

// valid reports whether the body has the fields that every sender sets.
func (b alertmanagerBody) valid() bool {
	return b.Alerts != nil && (b.Status == "firing" || b.Status == "resolved")
}

// identifiers has the state of every alert of the notification. A repeated
// delivery has the same ones, and a change of any alert makes a new event.
func (b alertmanagerBody) identifiers() []string {
	if b.GroupKey == "" && len(b.alerts()) == 0 {
		return nil
	}
	ids := []string{string(b.GroupKey), string(b.Status)}
	for _, alert := range b.alerts() {
		ids = append(ids, string(alert.Fingerprint), string(alert.Status), string(alert.StartsAt))
	}
	return ids
}

func (b alertmanagerBody) kind() delidevv1.EventType {
	if b.Status == "resolved" {
		return delidevv1.EventType_EVENT_TYPE_ALERT_RESOLVED
	}
	return delidevv1.EventType_EVENT_TYPE_ALERT_FIRING
}

// https://grafana.com/docs/grafana/latest/alerting/configure-notifications/manage-contact-points/integrations/webhook-notifier/
func parseGrafana(body []byte) (draft, error) {
	var b alertmanagerBody
	if err := json.Unmarshal(body, &b); err != nil {
		return draft{}, err
	}
	if !b.valid() {
		return draft{}, ErrFormat
	}
	d := draft{kind: b.kind(), title: string(b.Title), id: b.identifiers()}
	if alerts := b.alerts(); len(alerts) == 1 {
		// The default title has all common labels. The summary that the user
		// wrote and the rule name say more in the few characters of a title.
		d.title = first(string(alerts[0].Annotations["summary"]), string(alerts[0].Labels["alertname"]), d.title)
		d.resource = string(alerts[0].Fingerprint)
		if alerts[0].Labels["alertname"] == "TestAlert" {
			d.kind = delidevv1.EventType_EVENT_TYPE_TEST
		}
	}
	d.title = first(d.title, string(b.CommonAnnotations["summary"]), string(b.CommonLabels["alertname"]), "Grafana alert")
	return d, nil
}
