// SPDX-License-Identifier: Apache-2.0

// Package hooks reads the webhook of a service and makes the event that the
// relay sends to the devices.
//
// The sending service defines each format, and it can add fields at any time. The
// parsers read only the fields that an event needs and ignore the rest. The app
// reads the details from the service.
package hooks

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"strings"
	"unicode"
	"unicode/utf8"

	delidevv1 "github.com/delinoio/mono/protos/delino/delidev/v1"
)

const (
	// MaxTitle is the maximum number of characters of a title.
	MaxTitle = 120
	// maxResourceID bounds an identifier so that an event fits in a push message.
	maxResourceID = 200
)

// ErrFormat reports a body that is not in the format of the service. It contains
// no part of the body.
var ErrFormat = errors.New("the body is not in the format of the service")

// Event is what the relay keeps of a webhook.
type Event struct {
	Type delidevv1.EventType
	// Title has at most MaxTitle characters and is never empty.
	Title string
	// ResourceID is empty when the webhook names no single resource.
	ResourceID string
	// Key detects a repeated delivery.
	Key Key
	// Identified reports that the key comes from identifiers of the service. If
	// not, it is the hash of the body, and an equal body can also be a new event.
	Identified bool
}

// Key is a SHA-256 hash, so it contains no text of the webhook.
type Key [sha256.Size]byte

// draft is an event before the common rules.
type draft struct {
	kind     delidevv1.EventType
	title    string
	resource string
	// id lists the identifiers that a repeated delivery has in common. It is
	// empty when the service sends none.
	id []string
}

type parser func(body []byte) (draft, error)

var parsers = map[delidevv1.Service]parser{
	delidevv1.Service_SERVICE_SENTRY:     parseSentry,
	delidevv1.Service_SERVICE_GLITCHTIP:  parseGlitchTip,
	delidevv1.Service_SERVICE_GRAFANA:    parseGrafana,
	delidevv1.Service_SERVICE_CLOUDFLARE: parseCloudflare,
	delidevv1.Service_SERVICE_POSTHOG:    parsePostHog,
	delidevv1.Service_SERVICE_SUPABASE:   parseSupabase,
	delidevv1.Service_SERVICE_FIREBASE:   parseFirebase,
}

// Parse reads the webhook of a service.
func Parse(service delidevv1.Service, body []byte) (Event, error) {
	parse, ok := parsers[service]
	if !ok {
		return Event{}, ErrFormat
	}
	d, err := parse(body)
	if err != nil {
		return Event{}, ErrFormat
	}
	e := Event{Type: d.kind, Title: Clean(d.title, MaxTitle), ResourceID: Clean(d.resource, maxResourceID)}
	if e.Title == "" || e.Type == delidevv1.EventType_EVENT_TYPE_UNSPECIFIED {
		return Event{}, ErrFormat
	}
	if len(d.id) > 0 && strings.Join(d.id, "") != "" {
		// JSON separates the parts without ambiguity. Encoding text cannot fail.
		encoded, _ := json.Marshal(d.id)
		e.Key, e.Identified = sha256.Sum256(encoded), true
	} else {
		e.Key = sha256.Sum256(body)
	}
	return e, nil
}

// reordering reports the characters that can change the order of the text around
// them, so a title could look like another one.
func reordering(r rune) bool {
	return r == '\u200e' || r == '\u200f' || r == '\u061c' || (r >= '\u202a' && r <= '\u202e') || (r >= '\u2066' && r <= '\u2069')
}

// Clean returns text on one line, without control characters and with at most
// limit characters. A shortened text ends with an ellipsis.
func Clean(text string, limit int) string {
	var b strings.Builder
	space := false
	count := 0
	for _, r := range text {
		if unicode.IsSpace(r) || unicode.IsControl(r) {
			space = b.Len() > 0
			continue
		}
		if r == utf8.RuneError || reordering(r) {
			continue
		}
		if space {
			b.WriteByte(' ')
			count++
			space = false
		}
		b.WriteRune(r)
		// Text far above the limit needs no further work.
		if count++; count > limit {
			break
		}
	}
	runes := []rune(b.String())
	if len(runes) <= limit {
		return string(runes)
	}
	return strings.TrimRight(string(runes[:limit-1]), " ") + "…"
}

// first returns the first text that is not blank.
func first(texts ...string) string {
	for _, text := range texts {
		if strings.TrimSpace(text) != "" {
			return text
		}
	}
	return ""
}

// text accepts a JSON string or number and keeps null and other values empty, so
// that an unexpected type in one field does not reject the webhook.
type text string

func (t *text) UnmarshalJSON(data []byte) error {
	var s string
	if json.Unmarshal(data, &s) == nil {
		*t = text(s)
		return nil
	}
	var n json.Number
	if json.Unmarshal(data, &n) == nil {
		*t = text(n.String())
	}
	return nil
}
