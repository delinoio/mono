// SPDX-License-Identifier: Apache-2.0

package hooks

import (
	"embed"
	"encoding/json"
	"strings"
	"testing"
	"unicode/utf8"

	delidevv1 "github.com/delinoio/mono/protos/delino/delidev/v1"
)

// The files follow the documentation or the source that each parser names.
//
//go:embed testdata/*.json
var testdata embed.FS

func body(t *testing.T, name string) []byte {
	t.Helper()
	data, err := testdata.ReadFile("testdata/" + name + ".json")
	if err != nil {
		t.Fatal(err)
	}
	return data
}

const (
	sentry     = delidevv1.Service_SERVICE_SENTRY
	glitchtip  = delidevv1.Service_SERVICE_GLITCHTIP
	grafana    = delidevv1.Service_SERVICE_GRAFANA
	cloudflare = delidevv1.Service_SERVICE_CLOUDFLARE
	posthog    = delidevv1.Service_SERVICE_POSTHOG
	supabase   = delidevv1.Service_SERVICE_SUPABASE
	firebase   = delidevv1.Service_SERVICE_FIREBASE
)

func TestParse(t *testing.T) {
	t.Parallel()
	for _, test := range []struct {
		service    delidevv1.Service
		file       string
		kind       delidevv1.EventType
		title      string
		resource   string
		identified bool
	}{
		{sentry, "sentry_service_hook", delidevv1.EventType_EVENT_TYPE_ISSUE_ALERT, "ReferenceError: heck is not defined", "1117540176", true},
		{sentry, "sentry_legacy_webhook", delidevv1.EventType_EVENT_TYPE_ISSUE_ALERT, "ReferenceError: heck is not defined", "1117540176", true},
		{sentry, "sentry_issue_alert", delidevv1.EventType_EVENT_TYPE_ISSUE_ALERT, "ReferenceError: heck is not defined", "1117540176", true},
		{sentry, "sentry_issue_created", delidevv1.EventType_EVENT_TYPE_ISSUE_CREATED, "Error generated with event_id", "1234567890", false},
		{sentry, "sentry_metric_alert", delidevv1.EventType_EVENT_TYPE_ALERT_RESOLVED, "Resolved: Too many errors", "4", false},
		{glitchtip, "glitchtip_issue", delidevv1.EventType_EVENT_TYPE_ISSUE_ALERT, "TypeError: x is undefined", "42", false},
		{glitchtip, "glitchtip_issues", delidevv1.EventType_EVENT_TYPE_ISSUE_ALERT, "TypeError: x is undefined (3 issues)", "", false},
		{glitchtip, "glitchtip_uptime", delidevv1.EventType_EVENT_TYPE_MONITOR_CHANGED, "Homepage: The monitored site has gone down.", "7", false},
		{glitchtip, "glitchtip_test", delidevv1.EventType_EVENT_TYPE_TEST, "GlitchTip Test Notification", "", false},
		{grafana, "grafana_two_alerts", delidevv1.EventType_EVENT_TYPE_ALERT_FIRING, "[FIRING:2] (blue)", "", true},
		{grafana, "grafana_resolved", delidevv1.EventType_EVENT_TYPE_ALERT_RESOLVED, "This alert was triggered for zone us-1", "c6eadffa33fcdf37", true},
		{cloudflare, "cloudflare_start", delidevv1.EventType_EVENT_TYPE_ALERT_FIRING, "The description of my Cloudflare notification.", "000eaa907ed24e78946d3a93adb2ae57", true},
		{cloudflare, "cloudflare_test", delidevv1.EventType_EVENT_TYPE_TEST, "Hello World! This is a test message sent from https://cloudflare.com. If you can see this, your webhook is configured p…", "", false},
		{posthog, "posthog_insight", delidevv1.EventType_EVENT_TYPE_ALERT_FIRING, "Insight alert 'Daily signups' is firing", "0192f3a4-0000-7000-8000-000000000001", true},
		{posthog, "posthog_insight_errored", delidevv1.EventType_EVENT_TYPE_ALERT_ERRORED, "Insight alert 'Daily signups' could not run", "0192f3a4-0000-7000-8000-000000000001", true},
		{posthog, "posthog_issue_created", delidevv1.EventType_EVENT_TYPE_ISSUE_CREATED, "TypeError", "0192f3a4-0000-7000-8000-000000000002", true},
		{supabase, "supabase_paused", delidevv1.EventType_EVENT_TYPE_PROJECT_CHANGED, "Project paused (abcdefghijklmnoprstu)", "abcdefghijklmnoprstu", true},
		{supabase, "supabase_status", delidevv1.EventType_EVENT_TYPE_PROJECT_CHANGED, "Project status changed to ACTIVE_UNHEALTHY (abcdefghijklmnoprstu)", "abcdefghijklmnoprstu", true},
		{supabase, "supabase_leaked", delidevv1.EventType_EVENT_TYPE_SECRET_LEAKED, "Organization secrets leaked (my-org)", "my-org", true},
		{supabase, "supabase_test", delidevv1.EventType_EVENT_TYPE_TEST, "Project paused (abcdefghijklmnoprstu)", "abcdefghijklmnoprstu", true},
		{firebase, "firebase_fatal", delidevv1.EventType_EVENT_TYPE_ISSUE_CREATED, "NullPointerException: MainActivity.onCreate", "5f3c", true},
		{firebase, "firebase_unknown", delidevv1.EventType_EVENT_TYPE_NOTICE, "crashlytics.future", "1:1234567890:android:321abc456def7890", true},
	} {
		t.Run(test.file, func(t *testing.T) {
			got, err := Parse(test.service, body(t, test.file))
			if err != nil {
				t.Fatal(err)
			}
			if got.Type != test.kind || got.Title != test.title || got.ResourceID != test.resource || got.Identified != test.identified {
				t.Errorf("got %v %q %q identified=%v, want %v %q %q identified=%v", got.Type, got.Title, got.ResourceID, got.Identified, test.kind, test.title, test.resource, test.identified)
			}
			// A service can add fields at any time.
			var fields map[string]any
			if err := json.Unmarshal(body(t, test.file), &fields); err != nil {
				t.Fatal(err)
			}
			fields["a_new_field"] = map[string]any{"nested": []int{1}}
			extended, err := json.Marshal(fields)
			if err != nil {
				t.Fatal(err)
			}
			more, err := Parse(test.service, extended)
			if err != nil || more.Title != got.Title || (got.Identified && more.Key != got.Key) {
				t.Errorf("a new field changed the event: %+v, %v", more, err)
			}
		})
	}
}

func TestParseRejectsOtherBodies(t *testing.T) {
	t.Parallel()
	for service := range parsers {
		for _, text := range []string{"", "x", "null", "[]", "{}", `"secret text"`, `{"text":5`, `{"data":{}}`, `{"alerts":[]}`} {
			if e, err := Parse(service, []byte(text)); err != ErrFormat {
				t.Errorf("%v accepted %q: %+v, %v", service, text, e, err)
			}
		}
	}
	for _, service := range []delidevv1.Service{delidevv1.Service_SERVICE_UNSPECIFIED, delidevv1.Service_SERVICE_SEARCH_CONSOLE} {
		if _, err := Parse(service, []byte(`{"text":"x"}`)); err != ErrFormat {
			t.Errorf("%v has no webhook, got %v", service, err)
		}
	}
}

func TestSentryIssueActions(t *testing.T) {
	t.Parallel()
	for name, want := range map[string]delidevv1.EventType{
		`"action":"resolved","data":{"issue":{"id":"1","title":"x"}}`:                            delidevv1.EventType_EVENT_TYPE_ISSUE_RESOLVED,
		`"action":"unresolved","data":{"issue":{"id":"1","title":"x","substatus":"regressed"}}`:  delidevv1.EventType_EVENT_TYPE_ISSUE_REOPENED,
		`"action":"unresolved","data":{"issue":{"id":"1","title":"x","substatus":"escalating"}}`: delidevv1.EventType_EVENT_TYPE_ISSUE_SPIKING,
		`"action":"assigned","data":{"issue":{"id":"1","title":"x"}}`:                            delidevv1.EventType_EVENT_TYPE_NOTICE,
		`"action":"critical","data":{"metric_alert":{"id":"1"},"description_title":"x"}`:         delidevv1.EventType_EVENT_TYPE_ALERT_FIRING,
	} {
		e, err := Parse(sentry, []byte("{"+name+"}"))
		if err != nil || e.Type != want {
			t.Errorf("%s: got %v, %v, want %v", name, e.Type, err, want)
		}
	}
}

func TestEveryFirebaseAlertType(t *testing.T) {
	t.Parallel()
	for alert, want := range firebaseAlerts {
		e, err := Parse(firebase, []byte(`{"version":1,"id":"e","alertType":"`+string(alert)+`","title":"x"}`))
		if err != nil || e.Type != want {
			t.Errorf("%s: got %v, %v, want %v", alert, e.Type, err, want)
		}
	}
	if _, err := Parse(firebase, []byte(`{"version":2,"id":"e","alertType":"crashlytics.velocity","title":"x"}`)); err != ErrFormat {
		t.Errorf("accepted an unknown version: %v", err)
	}
}

func TestKeyChangesWithTheState(t *testing.T) {
	t.Parallel()
	key := func(service delidevv1.Service, text string) Key {
		t.Helper()
		e, err := Parse(service, []byte(text))
		if err != nil {
			t.Fatal(err)
		}
		return e.Key
	}
	alert := func(status, fingerprint, start string) string {
		return `{"status":"` + status + `","groupKey":"g","alerts":[{"status":"` + status + `","fingerprint":"` + fingerprint + `","startsAt":"` + start + `","labels":{"alertname":"a"}}]}`
	}
	first := key(grafana, alert("firing", "f", "1"))
	for _, other := range []string{alert("resolved", "f", "1"), alert("firing", "g", "1"), alert("firing", "f", "2")} {
		if key(grafana, other) == first {
			t.Errorf("%s has the key of another event", other)
		}
	}
	// The parts must not run into each other.
	if key(grafana, alert("firing", "ab", "c")) == key(grafana, alert("firing", "a", "bc")) {
		t.Error("different identifiers have one key")
	}
}

func TestClean(t *testing.T) {
	t.Parallel()
	for in, want := range map[string]string{
		"  a \n\t b\x00c  ":                "a b c",
		"\u202egnp.exe":                    "gnp.exe",
		strings.Repeat("가", 120):           strings.Repeat("가", 120),
		strings.Repeat("가", 121):           strings.Repeat("가", 119) + "…",
		strings.Repeat("a", 118) + "  bcd": strings.Repeat("a", 118) + "…",
		"\xff\xfe":                         "",
		"👩‍💻 crash":                        "👩‍💻 crash",
	} {
		got := Clean(in, MaxTitle)
		if got != want {
			t.Errorf("Clean(%q) = %q, want %q", in, got, want)
		}
		if utf8.RuneCountInString(got) > MaxTitle || !utf8.ValidString(got) {
			t.Errorf("Clean(%q) has %d characters", in, utf8.RuneCountInString(got))
		}
	}
}

func FuzzParse(f *testing.F) {
	entries, err := testdata.ReadDir("testdata")
	if err != nil {
		f.Fatal(err)
	}
	for _, entry := range entries {
		data, err := testdata.ReadFile("testdata/" + entry.Name())
		if err != nil {
			f.Fatal(err)
		}
		f.Add(data)
	}
	f.Fuzz(func(t *testing.T, data []byte) {
		for service := range parsers {
			e, err := Parse(service, data)
			if err == nil && (e.Title == "" || utf8.RuneCountInString(e.Title) > MaxTitle || utf8.RuneCountInString(e.ResourceID) > maxResourceID || !utf8.ValidString(e.Title+e.ResourceID)) {
				t.Errorf("%v: invalid event %+v", service, e)
			}
		}
	})
}
