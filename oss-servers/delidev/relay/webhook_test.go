// SPDX-License-Identifier: Apache-2.0

package relay

import (
	"bytes"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	delidevv1 "github.com/delinoio/mono/protos/delino/delidev/v1"
)

// glitchTipIssue is a webhook without an identifier.
func glitchTipIssue(title string) string {
	return fmt.Sprintf(`{"text":"GlitchTip Alert","attachments":[{"title":%q,"title_link":"https://g.example/o/issues/42"}]}`, title)
}

// supabaseEvent is a webhook with an identifier.
func supabaseEvent(id string) string {
	return fmt.Sprintf(`{"id":%q,"type":"v1.project.paused","payload":{"project_ref":"ref-1"}}`, id)
}

func (h *harness) post(secret, body string) (int, string) {
	h.t.Helper()
	req, err := http.NewRequestWithContext(h.t.Context(), http.MethodPost, h.server.URL+"/v1/hooks/"+secret, strings.NewReader(body))
	must(h.t, err)
	req.Header.Set("Content-Type", "application/json")
	res, err := h.server.Client().Do(req)
	must(h.t, err)
	defer func() { _ = res.Body.Close() }()
	text, err := io.ReadAll(res.Body)
	must(h.t, err)
	return res.StatusCode, string(text)
}

func (h *harness) wantStatus(secret, body string, want int) {
	h.t.Helper()
	if status, text := h.post(secret, body); status != want {
		h.t.Fatalf("got %d %q, want %d", status, text, want)
	}
}

func TestWebhookReachesEveryDesktopSubscriber(t *testing.T) {
	t.Parallel()
	h := start(t, nil)
	a, b, other := h.register(linux, ""), h.register(delidevv1.Platform_PLATFORM_MACOS, ""), h.register(linux, "")
	e := a.webhook(delidevv1.Service_SERVICE_SUPABASE)
	must(t, b.subscribe(e.GetSubscriptionSecret()))
	other.webhook(delidevv1.Service_SERVICE_SUPABASE)
	streams := []*watch{a.watch(), b.watch()}
	otherStream := other.watch()

	h.wantStatus(e.GetEndpointSecret(), supabaseEvent("evt-1"), http.StatusOK)
	first, second := streams[0].event(), streams[1].event()
	if first.GetEventId() != second.GetEventId() {
		t.Error("the devices got different event IDs")
	}
	if first.GetTitle() != "Project paused (ref-1)" || first.GetResourceId() != "ref-1" || first.GetEventType() != delidevv1.EventType_EVENT_TYPE_PROJECT_CHANGED ||
		first.GetService() != delidevv1.Service_SERVICE_SUPABASE || first.GetConnectionId() == "" || !first.GetReceivedAt().AsTime().Equal(h.clock.Now()) {
		t.Errorf("got %v", first)
	}
	otherStream.wantNone()
}

func TestWebhookLogHasNoSecrets(t *testing.T) {
	t.Parallel()
	h := start(t, nil)
	d := h.register(linux, "")
	e := d.webhook(delidevv1.Service_SERVICE_GLITCHTIP)
	w := d.watch()
	h.wantStatus(e.GetEndpointSecret(), glitchTipIssue("very private title"), http.StatusOK)
	w.event()
	h.wantStatus(e.GetEndpointSecret(), `{"private": "broken`, http.StatusBadRequest)
	h.wantStatus("private-unknown-secret", "{}", http.StatusNotFound)
	h.wantStatus(e.GetEndpointSecret()+"/", "{}", http.StatusNotFound)
	h.wantLogged(`"route":"/v1/hooks/{endpoint_secret}"`, e.GetEndpointId(), d.id, `"result":"accepted"`, `"result":"invalid_format"`, `"result":"unknown_endpoint"`)
	h.wantNotLogged(e.GetEndpointSecret(), e.GetSubscriptionSecret(), d.credential, "private")
}

func TestUnknownEndpointsAreEqual(t *testing.T) {
	t.Parallel()
	h := start(t, nil)
	d := h.register(linux, "")
	deleted, live := d.webhook(delidevv1.Service_SERVICE_SENTRY), d.webhook(delidevv1.Service_SERVICE_SENTRY)
	must(t, d.deleteEndpoint(deleted.GetEndpointId()))
	check, err := d.createEndpoint(delidevv1.Service_SERVICE_SEARCH_CONSOLE, checkSource)
	must(t, err)
	want := "not found\n"
	for name, secret := range map[string]string{
		"malformed": "x", "unknown": strings.Repeat("A", 43), "deleted": deleted.GetEndpointSecret(),
		"check requests": check.GetEndpointSecret(), "subscription secret": live.GetSubscriptionSecret(),
	} {
		for _, body := range []string{"{}", strings.Repeat("a", maxWebhookBytes+1)} {
			if status, text := h.post(secret, body); status != http.StatusNotFound || text != want {
				t.Errorf("%s: got %d %q", name, status, text)
			}
		}
	}
}

func TestWebhookBodyLimit(t *testing.T) {
	t.Parallel()
	h := start(t, nil)
	e := h.register(linux, "").webhook(delidevv1.Service_SERVICE_GLITCHTIP)
	pad := func(size int) string {
		body := glitchTipIssue("x")
		return body + strings.Repeat(" ", size-len(body))
	}
	h.wantStatus(e.GetEndpointSecret(), pad(maxWebhookBytes), http.StatusOK)
	h.wantStatus(e.GetEndpointSecret(), pad(maxWebhookBytes+1), http.StatusRequestEntityTooLarge)
	// A body of unknown length has the same limit.
	res, err := http.Post(h.server.URL+"/v1/hooks/"+e.GetEndpointSecret(), "application/json", io.MultiReader(bytes.NewReader([]byte(pad(maxWebhookBytes+1)))))
	must(t, err)
	_ = res.Body.Close()
	if res.StatusCode != http.StatusRequestEntityTooLarge {
		t.Errorf("chunked: got %d", res.StatusCode)
	}
}

func TestDuplicatesAreDropped(t *testing.T) {
	t.Parallel()
	h := start(t, nil)
	d := h.register(linux, "")
	e, second := d.webhook(delidevv1.Service_SERVICE_SUPABASE), d.webhook(delidevv1.Service_SERVICE_SUPABASE)
	plain := d.webhook(delidevv1.Service_SERVICE_GLITCHTIP)
	w := d.watch()
	send := func(secret, body string, want bool) {
		t.Helper()
		h.wantStatus(secret, body, http.StatusOK)
		if want {
			w.event()
		} else {
			w.wantNone()
		}
	}
	send(e.GetEndpointSecret(), supabaseEvent("1"), true)
	send(e.GetEndpointSecret(), supabaseEvent("1"), false)
	send(e.GetEndpointSecret(), supabaseEvent("2"), true)
	send(second.GetEndpointSecret(), supabaseEvent("1"), true)
	h.clock.Advance(time.Hour - time.Second)
	send(e.GetEndpointSecret(), supabaseEvent("1"), false)
	h.clock.Advance(time.Second)
	send(e.GetEndpointSecret(), supabaseEvent("1"), true)

	send(plain.GetEndpointSecret(), glitchTipIssue("a"), true)
	send(plain.GetEndpointSecret(), glitchTipIssue("a"), false)
	send(plain.GetEndpointSecret(), glitchTipIssue("b"), true)
	h.clock.Advance(time.Minute)
	send(plain.GetEndpointSecret(), glitchTipIssue("a"), true)

	h.clock.Advance(time.Hour)
	h.relay.expire(t.Context())
	if n := h.count("SELECT count(*) FROM event_keys"); n != 0 {
		t.Errorf("got %d event keys after an hour, want none", n)
	}
}

func TestEventLimitOfADevice(t *testing.T) {
	t.Parallel()
	h := start(t, func(c *Config) {
		limits := DefaultLimits()
		limits.Events = Rate{Burst: 2, Period: time.Hour}
		c.Limits = &limits
	})
	busy, quiet := h.register(linux, ""), h.register(linux, "")
	own := busy.webhook(delidevv1.Service_SERVICE_SUPABASE)
	shared := quiet.webhook(delidevv1.Service_SERVICE_SUPABASE)
	must(t, busy.subscribe(shared.GetSubscriptionSecret()))
	busyStream, quietStream := busy.watch(), quiet.watch()
	h.wantStatus(own.GetEndpointSecret(), supabaseEvent("1"), http.StatusOK)
	h.wantStatus(own.GetEndpointSecret(), supabaseEvent("2"), http.StatusOK)
	h.wantStatus(own.GetEndpointSecret(), supabaseEvent("3"), http.StatusTooManyRequests)
	busyStream.event()
	busyStream.event()
	// The limit of one device does not stop the events of another one.
	h.wantStatus(shared.GetEndpointSecret(), supabaseEvent("1"), http.StatusOK)
	quietStream.event()
	busyStream.wantNone()
	// The service can deliver a rejected event again.
	h.clock.Advance(30 * time.Minute)
	h.wantStatus(own.GetEndpointSecret(), supabaseEvent("3"), http.StatusOK)
	busyStream.event()
}

func TestDatabaseHasNoTitle(t *testing.T) {
	t.Parallel()
	h := start(t, nil)
	e := h.register(linux, "").webhook(delidevv1.Service_SERVICE_GLITCHTIP)
	h.wantStatus(e.GetEndpointSecret(), glitchTipIssue("very private title"), http.StatusOK)
	if h.count("SELECT count(*) FROM event_keys") != 1 {
		t.Fatal("the event key is missing")
	}
	if h.count("SELECT count(*) FROM event_keys k, endpoints e, devices d WHERE convert_from(decode(replace(encode(k.key, 'hex'), '00', '20'), 'hex'), 'LATIN1') || k::text || e::text || d::text LIKE '%private%'") != 0 {
		t.Error("the database contains the title")
	}
}
