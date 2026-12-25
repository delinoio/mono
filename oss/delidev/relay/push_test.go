// SPDX-License-Identifier: Apache-2.0

package relay

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"

	"github.com/delinoio/mono/oss/delidev/internal/pushfixture"
	delidevv1 "github.com/delinoio/mono/oss/delidev/proto/v1"
)

// pushHarness is a relay with both push fixtures.
type pushHarness struct {
	*harness
	apns, fcm *pushfixture.Server
}

func startPush(t testing.TB) *pushHarness {
	t.Helper()
	p := &pushHarness{apns: pushfixture.NewAPNs(t), fcm: pushfixture.NewFCM(t)}
	p.harness = start(t, p.configure)
	return p
}

func (p *pushHarness) configure(c *Config) {
	c.APNs = &APNsConfig{Key: p.apns.Key, KeyID: pushfixture.KeyID, TeamID: pushfixture.TeamID, Topic: pushfixture.Topic, url: p.apns.URL, transport: p.apns.Transport}
	c.FCM = &FCMConfig{ServiceAccount: p.fcm.Key, url: p.fcm.URL}
}

// pushMessage has the parts of a push of either platform.
type pushMessage struct {
	Token string
	Title string
	Data  map[string]string
}

func received(t testing.TB, s *pushfixture.Server) pushMessage {
	t.Helper()
	select {
	case r := <-s.Requests:
		var body struct {
			APS struct {
				Alert struct{ Title string }
			}
			Delidev map[string]string
			Message struct {
				Data    map[string]string
				Android struct{ Notification struct{ Title string } }
			}
		}
		must(t, json.Unmarshal(r.Body, &body))
		if body.Delidev != nil {
			return pushMessage{r.Token, body.APS.Alert.Title, body.Delidev}
		}
		return pushMessage{r.Token, body.Message.Android.Notification.Title, body.Message.Data}
	case <-time.After(arrival):
		t.Fatal("no push arrived")
		return pushMessage{}
	}
}

func wantNoPush(t testing.TB, servers ...*pushfixture.Server) {
	t.Helper()
	time.Sleep(silence)
	for _, s := range servers {
		if len(s.Requests) > 0 {
			t.Errorf("got an unexpected push: %s", (<-s.Requests).Body)
		}
	}
}

func TestEventReachesPhonesAndDesktops(t *testing.T) {
	t.Parallel()
	p := startPush(t)
	phone, tablet, laptop, silentPhone := p.register(ios, "aabbccdd"), p.register(android, "fcm-token-1"), p.register(linux, ""), p.register(ios, "")
	e := phone.webhook(delidevv1.Service_SERVICE_GLITCHTIP)
	for _, d := range []device{tablet, laptop, silentPhone} {
		must(t, d.subscribe(e.GetSubscriptionSecret()))
	}
	w := laptop.watch()
	p.wantStatus(e.GetEndpointSecret(), glitchTipIssue("very private title"), http.StatusOK)
	event := w.event()
	want := map[string]string{
		"kind": "event", "event_id": event.GetEventId(), "service_id": "glitchtip", "connection_id": event.GetConnectionId(),
		"event_type": "EVENT_TYPE_ISSUE_ALERT", "title": "very private title", "resource_id": "42", "received_at": "2027-01-02T03:04:05Z",
	}
	for server, token := range map[*pushfixture.Server]string{p.apns: "aabbccdd", p.fcm: "fcm-token-1"} {
		got := received(t, server)
		if got.Token != token || got.Title != "very private title" {
			t.Errorf("got token %q and title %q", got.Token, got.Title)
		}
		for name, value := range want {
			if got.Data[name] != value {
				t.Errorf("%s = %q, want %q", name, got.Data[name], value)
			}
		}
		if len(got.Data) != len(want) {
			t.Errorf("got data %v", got.Data)
		}
	}
	wantNoPush(t, p.apns, p.fcm)
	eventually(t, func() bool { return strings.Count(p.log.String(), `"msg":"relay_push"`) == 2 })
	p.wantLogged(phone.id, tablet.id, event.GetEventId(), `"result":"sent"`)
	p.wantNotLogged("private", "aabbccdd", "fcm-token-1", e.GetEndpointSecret())
}

func TestInvalidTokenDeletesTheDevice(t *testing.T) {
	t.Parallel()
	p := startPush(t)
	phone, tablet, laptop := p.register(ios, "aa"), p.register(android, "token-1"), p.register(linux, "")
	shared, own := phone.webhook(delidevv1.Service_SERVICE_SUPABASE), tablet.webhook(delidevv1.Service_SERVICE_SUPABASE)
	must(t, laptop.subscribe(shared.GetSubscriptionSecret()))
	p.apns.Respond(pushfixture.Response{Status: 410, Body: `{"reason":"Unregistered"}`})
	p.fcm.Respond(pushfixture.Response{Status: 404, Body: `{"error":{"status":"NOT_FOUND","details":[{"errorCode":"UNREGISTERED"}]}}`})
	p.wantStatus(shared.GetEndpointSecret(), supabaseEvent("1"), http.StatusOK)
	p.wantStatus(own.GetEndpointSecret(), supabaseEvent("1"), http.StatusOK)
	eventually(t, func() bool { return p.count("SELECT count(*) FROM devices") == 1 })
	wantCode(t, phone.delete(), connect.CodeUnauthenticated)
	p.wantStatus(shared.GetEndpointSecret(), supabaseEvent("2"), http.StatusOK)
	p.wantStatus(own.GetEndpointSecret(), supabaseEvent("2"), http.StatusNotFound)
	eventually(t, func() bool { return strings.Count(p.log.String(), `"reason":"push_token_invalid"`) == 2 })
}

func TestOldInvalidTokenKeepsTheDevice(t *testing.T) {
	t.Parallel()
	h := start(t, nil)
	d := h.register(ios, "aa")
	must(t, d.updatePushToken("bb"))
	deleted, err := h.relay.store.DeleteDeviceWithToken(t.Context(), d.id, "aa")
	must(t, err)
	if deleted || h.count("SELECT count(*) FROM devices") != 1 {
		t.Fatal("a stale result deleted the device")
	}
	deleted, err = h.relay.store.DeleteDeviceWithToken(t.Context(), d.id, "bb")
	must(t, err)
	if !deleted {
		t.Error("the current token must delete the device")
	}
	if deleted, err = h.relay.store.DeleteDeviceWithToken(t.Context(), d.id, "bb"); err != nil || deleted {
		t.Errorf("got %v, %v for a deleted device", deleted, err)
	}
}

func TestPlatformWithoutConfiguration(t *testing.T) {
	t.Parallel()
	h := start(t, nil)
	d := h.register(ios, "aa")
	h.wantStatus(d.webhook(delidevv1.Service_SERVICE_SUPABASE).GetEndpointSecret(), supabaseEvent("1"), http.StatusOK)
	h.wantLogged("relay_push_dropped", "platform_not_configured")
}
