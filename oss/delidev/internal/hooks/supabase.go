// SPDX-License-Identifier: Apache-2.0

package hooks

import (
	"encoding/json"
	"strings"

	delidevv1 "github.com/delinoio/mono/protos/delino/delidev/v1"
)

// https://supabase.com/docs/guides/platform/webhooks/events
type supabaseBody struct {
	ID      text `json:"id"`
	Type    text `json:"type"`
	Payload *struct {
		OrganizationSlug text `json:"organization_slug"`
		ProjectRef       text `json:"project_ref"`
		IsTest           bool `json:"is_test"`
		CurrentStatus    text `json:"current_status"`
		Branch           *struct {
			Name text `json:"name"`
		} `json:"branch"`
	} `json:"payload"`
}

func parseSupabase(body []byte) (draft, error) {
	var b supabaseBody
	if err := json.Unmarshal(body, &b); err != nil {
		return draft{}, err
	}
	if b.ID == "" || b.Type == "" || b.Payload == nil {
		return draft{}, ErrFormat
	}
	// The type is `v1.project.status.changed`, for example. The prefix is the
	// version of the payload.
	name := string(b.Type)
	if version, rest, ok := strings.Cut(name, "."); ok && strings.HasPrefix(version, "v") {
		name = rest
	}
	kind := delidevv1.EventType_EVENT_TYPE_NOTICE
	switch {
	case b.Payload.IsTest:
		kind = delidevv1.EventType_EVENT_TYPE_TEST
	case strings.HasSuffix(name, ".secrets.leaked"):
		kind = delidevv1.EventType_EVENT_TYPE_SECRET_LEAKED
	case strings.HasPrefix(name, "project."):
		kind = delidevv1.EventType_EVENT_TYPE_PROJECT_CHANGED
	case strings.HasPrefix(name, "organization."):
		kind = delidevv1.EventType_EVENT_TYPE_ORGANIZATION_CHANGED
	}
	resource := first(string(b.Payload.ProjectRef), string(b.Payload.OrganizationSlug))
	title := strings.ReplaceAll(name, ".", " ")
	title = strings.ToUpper(title[:min(1, len(title))]) + title[min(1, len(title)):]
	if status := string(b.Payload.CurrentStatus); status != "" {
		title += " to " + status
	}
	if b.Payload.Branch != nil && b.Payload.Branch.Name != "" {
		title += ": " + string(b.Payload.Branch.Name)
	}
	if resource != "" {
		title += " (" + resource + ")"
	}
	return draft{kind: kind, title: title, resource: resource, id: []string{string(b.ID)}}, nil
}
