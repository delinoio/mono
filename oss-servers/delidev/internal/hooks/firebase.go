// SPDX-License-Identifier: Apache-2.0

package hooks

import (
	"encoding/json"

	delidevv1 "github.com/delinoio/mono/protos/delino/delidev/v1"
)

// firebaseVersion is the version of the body that this relay reads.
const firebaseVersion = 1

// firebaseBody is the body that the DeliDev function sends. Firebase has no
// webhook of its own, so the relay contract defines this format. AlertType is
// the alert type of Firebase:
// https://firebase.google.com/docs/functions/alert-events
type firebaseBody struct {
	Version int `json:"version"`
	// ID is the ID of the CloudEvent, which stays the same when Cloud Functions
	// tries again.
	ID         text `json:"id"`
	AlertType  text `json:"alertType"`
	AppID      text `json:"appId"`
	Title      text `json:"title"`
	ResourceID text `json:"resourceId"`
}

var firebaseAlerts = map[text]delidevv1.EventType{
	"crashlytics.newFatalIssue":          delidevv1.EventType_EVENT_TYPE_ISSUE_CREATED,
	"crashlytics.newNonfatalIssue":       delidevv1.EventType_EVENT_TYPE_ISSUE_CREATED,
	"crashlytics.newAnrIssue":            delidevv1.EventType_EVENT_TYPE_ISSUE_CREATED,
	"crashlytics.regression":             delidevv1.EventType_EVENT_TYPE_ISSUE_REOPENED,
	"crashlytics.velocity":               delidevv1.EventType_EVENT_TYPE_ISSUE_SPIKING,
	"crashlytics.stabilityDigest":        delidevv1.EventType_EVENT_TYPE_DIGEST,
	"performance.threshold":              delidevv1.EventType_EVENT_TYPE_ALERT_FIRING,
	"appDistribution.newTesterIosDevice": delidevv1.EventType_EVENT_TYPE_TESTER_DEVICE_ADDED,
	"appDistribution.inAppFeedback":      delidevv1.EventType_EVENT_TYPE_TESTER_FEEDBACK,
}

func parseFirebase(body []byte) (draft, error) {
	var b firebaseBody
	if err := json.Unmarshal(body, &b); err != nil {
		return draft{}, err
	}
	if b.Version != firebaseVersion || b.ID == "" || b.AlertType == "" {
		return draft{}, ErrFormat
	}
	kind, ok := firebaseAlerts[b.AlertType]
	if !ok {
		kind = delidevv1.EventType_EVENT_TYPE_NOTICE
	}
	return draft{
		kind: kind, title: first(string(b.Title), string(b.AlertType)),
		resource: first(string(b.ResourceID), string(b.AppID)), id: []string{string(b.ID)},
	}, nil
}
