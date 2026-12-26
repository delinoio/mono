// SPDX-License-Identifier: Apache-2.0

package hooks

import (
	"encoding/json"
	"strings"

	delidevv1 "github.com/delinoio/mono/protos/delino/delidev/v1"
)

// GlitchTip sends a Slack-compatible body for issues, uptime monitors and tests:
// https://gitlab.com/glitchtip/glitchtip-backend/-/blob/master/apps/alerts/webhooks.py
// https://gitlab.com/glitchtip/glitchtip-backend/-/blob/master/apps/uptime/webhooks.py
type glitchTipBody struct {
	Text        text `json:"text"`
	Attachments []struct {
		Title     text `json:"title"`
		TitleLink text `json:"title_link"`
		Text      text `json:"text"`
	} `json:"attachments"`
}

func parseGlitchTip(body []byte) (draft, error) {
	var b glitchTipBody
	if err := json.Unmarshal(body, &b); err != nil {
		return draft{}, err
	}
	if b.Text == "" {
		return draft{}, ErrFormat
	}
	if len(b.Attachments) == 0 {
		return draft{kind: delidevv1.EventType_EVENT_TYPE_NOTICE, title: string(b.Text)}, nil
	}
	attachment := b.Attachments[0]
	// The text of an issue notification is "GlitchTip Alert", and "(N issues)"
	// follows when it covers more than one issue.
	if rest, ok := strings.CutPrefix(string(b.Text), "GlitchTip Alert"); ok {
		d := draft{kind: delidevv1.EventType_EVENT_TYPE_ISSUE_ALERT, title: first(string(attachment.Title), string(attachment.Text), string(b.Text)) + rest}
		if rest == "" {
			d.resource = lastPathSegment(string(attachment.TitleLink))
		}
		return d, nil
	}
	if b.Text == "GlitchTip Test Notification" {
		return draft{kind: delidevv1.EventType_EVENT_TYPE_TEST, title: string(b.Text)}, nil
	}
	// The other notification is an uptime alert, whose attachment names the
	// monitor. The body says only in prose if the monitor is up or down.
	title := string(attachment.Title)
	if message := string(attachment.Text); message != "" {
		title = strings.TrimSpace(title + ": " + message)
	}
	return draft{kind: delidevv1.EventType_EVENT_TYPE_MONITOR_CHANGED, title: first(title, string(b.Text)), resource: lastPathSegment(string(attachment.TitleLink))}, nil
}

// lastPathSegment returns the identifier at the end of a link, such as
// https://glitchtip.example/org/issues/42.
func lastPathSegment(link string) string {
	link, _, _ = strings.Cut(link, "#")
	link, _, _ = strings.Cut(link, "?")
	link = strings.TrimRight(link, "/")
	index := strings.LastIndexByte(link, '/')
	if index < 0 || strings.HasSuffix(link[:index], "/") {
		// The link has no path.
		return ""
	}
	return link[index+1:]
}
