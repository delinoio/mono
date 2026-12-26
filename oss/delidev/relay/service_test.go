// SPDX-License-Identifier: Apache-2.0

package relay

import (
	"net/http"
	"net/netip"
	"strings"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect"

	"github.com/delinoio/mono/go/uuidv7"
	delidevv1 "github.com/delinoio/mono/protos/delino/delidev/v1"
	"github.com/delinoio/mono/protos/delino/delidev/v1/delidevv1connect"
)

const (
	ios     = delidevv1.Platform_PLATFORM_IOS
	android = delidevv1.Platform_PLATFORM_ANDROID
	linux   = delidevv1.Platform_PLATFORM_LINUX

	webhookSource = delidevv1.EventSource_EVENT_SOURCE_WEBHOOK
	checkSource   = delidevv1.EventSource_EVENT_SOURCE_CHECK_REQUEST
)

func (h *harness) count(query string, args ...any) int {
	h.t.Helper()
	var n int
	must(h.t, h.relay.store.QueryRowForTest(h.t.Context(), query, args...).Scan(&n))
	return n
}

func TestRegisterStoresOnlyHashes(t *testing.T) {
	t.Parallel()
	h := start(t, nil)
	d := h.register(android, "android-token")
	if !uuidv7.Valid(d.id) || len(d.credential) != 43 {
		t.Fatalf("got ID %q and a credential of %d characters", d.id, len(d.credential))
	}
	e := d.webhook(delidevv1.Service_SERVICE_SENTRY)
	if e.GetEndpointSecret() == e.GetSubscriptionSecret() || len(e.GetEndpointSecret()) != 43 || len(e.GetSubscriptionSecret()) != 43 {
		t.Fatal("the endpoint must have two different secrets of 32 bytes")
	}
	for _, secret := range []string{d.credential, e.GetEndpointSecret(), e.GetSubscriptionSecret()} {
		if h.count("SELECT count(*) FROM devices d, endpoints e WHERE d::text LIKE '%' || $1 || '%' OR e::text LIKE '%' || $1 || '%'", secret) != 0 {
			t.Error("the database contains a secret")
		}
	}
	h.wantNotLogged(d.credential, e.GetEndpointSecret(), e.GetSubscriptionSecret(), "android-token")
	if log := h.log.String(); !strings.Contains(log, d.id) || !strings.Contains(log, e.GetEndpointId()) || !strings.Contains(log, `"service_id":"sentry"`) {
		t.Errorf("the log must name the device, the endpoint and the service: %s", log)
	}
}

func TestRegisterValidatesPlatformAndToken(t *testing.T) {
	t.Parallel()
	h := start(t, nil)
	for name, req := range map[string]*delidevv1.RegisterDeviceRequest{
		"no platform":        {},
		"unknown platform":   {Platform: 99},
		"desktop with token": {Platform: linux, PushToken: "aa"},
		"ios not hex":        {Platform: ios, PushToken: "xyz"},
		"ios path":           {Platform: ios, PushToken: "../../aa"},
		"android space":      {Platform: android, PushToken: "a b"},
		"android newline":    {Platform: android, PushToken: "a\nb"},
		"too long":           {Platform: android, PushToken: strings.Repeat("a", maxPushTokenBytes+1)},
	} {
		_, err := h.client.RegisterDevice(t.Context(), connect.NewRequest(req))
		if connect.CodeOf(err) != connect.CodeInvalidArgument {
			t.Errorf("%s: got %v, want invalid_argument", name, err)
		}
	}
	if n := h.count("SELECT count(*) FROM devices"); n != 0 {
		t.Errorf("got %d devices, want none", n)
	}
	// The user can grant the permission for notifications later.
	h.register(ios, "")
}

func TestRegistrationLimitCountsEachSourceAddress(t *testing.T) {
	t.Parallel()
	h := start(t, func(c *Config) {
		limits := DefaultLimits()
		limits.Registrations = Rate{Burst: 2, Period: time.Hour}
		c.Limits = &limits
		c.TrustedProxies = []netip.Prefix{netip.MustParsePrefix("127.0.0.0/8")}
	})
	register := func(address string) error {
		req := connect.NewRequest(&delidevv1.RegisterDeviceRequest{Platform: linux})
		req.Header().Set("X-Forwarded-For", address)
		_, err := h.client.RegisterDevice(t.Context(), req)
		return err
	}
	must(t, register("192.0.2.1"))
	// The caller controls every entry before the last one.
	must(t, register("198.51.100.9, 192.0.2.1"))
	wantCode(t, register("203.0.113.7, 192.0.2.1"), connect.CodeResourceExhausted)
	must(t, register("192.0.2.2"))
	h.clock.Advance(time.Hour)
	must(t, register("192.0.2.1"))
}

func TestSourceAddress(t *testing.T) {
	t.Parallel()
	proxies := []netip.Prefix{netip.MustParsePrefix("10.0.0.0/8")}
	for _, test := range []struct {
		peer, forwarded, want string
	}{
		{"192.0.2.1:80", "", "192.0.2.1"},
		{"192.0.2.1:80", "198.51.100.1", "192.0.2.1"},
		{"10.0.0.1:80", "198.51.100.1", "198.51.100.1"},
		{"10.0.0.1:80", "203.0.113.1, 198.51.100.1, 10.0.0.2", "198.51.100.1"},
		{"10.0.0.1:80", "not an address", "10.0.0.1"},
		{"[::ffff:192.0.2.1]:80", "", "192.0.2.1"},
		{"[2001:db8:1:2:3:4:5:6]:80", "", "2001:db8:1:2::/64"},
		{"pipe", "198.51.100.1", "unknown"},
	} {
		header := http.Header{}
		if test.forwarded != "" {
			header.Set("X-Forwarded-For", test.forwarded)
		}
		if got := sourceAddress(proxies, test.peer, header); got != test.want {
			t.Errorf("sourceAddress(%q, %q) = %q, want %q", test.peer, test.forwarded, got, test.want)
		}
	}
}

func TestEveryOtherRPCNeedsACredential(t *testing.T) {
	t.Parallel()
	h := start(t, nil)
	deleted := h.register(linux, "")
	must(t, deleted.delete())
	for name, credential := range map[string]string{"none": "", "malformed": "abc", "unknown": strings.Repeat("A", 43), "deleted": deleted.credential} {
		d := device{h: h, credential: credential}
		_, create := d.createEndpoint(delidevv1.Service_SERVICE_SENTRY, webhookSource)
		stream, err := h.client.WatchEvents(t.Context(), request(credential, &delidevv1.WatchEventsRequest{}))
		must(t, err)
		if stream.Receive() {
			t.Errorf("%s: WatchEvents sent a message", name)
		}
		id := newConnectionID(t)
		for rpc, err := range map[string]error{
			"UpdatePushToken": d.updatePushToken("aa"), "DeleteDevice": d.delete(), "CreateEndpoint": create,
			"SubscribeEndpoint": d.subscribe("abc"), "UnsubscribeEndpoint": d.unsubscribe(id), "DeleteEndpoint": d.deleteEndpoint(id),
			"WatchEvents": stream.Err(),
		} {
			if connect.CodeOf(err) != connect.CodeUnauthenticated {
				t.Errorf("%s credential, %s: got %v, want unauthenticated", name, rpc, err)
			}
		}
	}
	// An endpoint or subscription secret is not a device credential.
	e := h.register(linux, "").webhook(delidevv1.Service_SERVICE_SENTRY)
	for _, secret := range []string{e.GetEndpointSecret(), e.GetSubscriptionSecret()} {
		wantCode(t, device{h: h, credential: secret}.delete(), connect.CodeUnauthenticated)
	}
}

func TestPushTokenBelongsToTheLastDevice(t *testing.T) {
	t.Parallel()
	h := start(t, nil)
	token := func(d device) string {
		var token *string
		must(t, h.relay.store.QueryRowForTest(t.Context(), "SELECT push_token FROM devices WHERE id = $1", d.id).Scan(&token))
		if token == nil {
			return ""
		}
		return *token
	}
	first := h.register(ios, "AABB")
	if got := token(first); got != "aabb" {
		t.Fatalf("got token %q, want the lowercase form", got)
	}
	second := h.register(ios, "aabb")
	if token(first) != "" || token(second) != "aabb" {
		t.Fatal("a new registration must take the token of the old one")
	}
	must(t, first.updatePushToken("aaBB"))
	if token(first) != "aabb" || token(second) != "" {
		t.Fatal("an update must take the token of the other device")
	}
	other := h.register(android, "aabb")
	if token(first) != "aabb" || token(other) != "aabb" {
		t.Fatal("tokens of different platforms are independent")
	}
	wantCode(t, first.updatePushToken(""), connect.CodeInvalidArgument)
	wantCode(t, first.updatePushToken("xx"), connect.CodeInvalidArgument)
	wantCode(t, h.register(linux, "").updatePushToken("aa"), connect.CodeFailedPrecondition)
}

func TestConcurrentRegistrationsWithOneToken(t *testing.T) {
	t.Parallel()
	h := start(t, nil)
	var wg sync.WaitGroup
	errs := make(chan error, 20)
	for range cap(errs) {
		wg.Go(func() {
			_, _, err := h.relay.store.Register(t.Context(), android, "shared")
			errs <- err
		})
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Error(err)
		}
	}
	if n := h.count("SELECT count(*) FROM devices WHERE push_token = 'shared'"); n != 1 {
		t.Errorf("got %d owners of the token, want 1", n)
	}
}

func TestCreateEndpointValidatesTheSource(t *testing.T) {
	t.Parallel()
	h := start(t, nil)
	d := h.register(linux, "")
	for service := range serviceIDs {
		_, webhook := d.createEndpoint(service, webhookSource)
		if (webhook == nil) != (service != delidevv1.Service_SERVICE_SEARCH_CONSOLE) {
			t.Errorf("%v with webhooks: got %v", service, webhook)
		}
		_, check := d.createEndpoint(service, checkSource)
		if (check == nil) != (service == delidevv1.Service_SERVICE_SEARCH_CONSOLE || service == delidevv1.Service_SERVICE_SUPABASE) {
			t.Errorf("%v with check requests: got %v", service, check)
		}
	}
	_, err := d.createEndpoint(delidevv1.Service_SERVICE_UNSPECIFIED, webhookSource)
	wantCode(t, err, connect.CodeInvalidArgument)
	_, err = d.createEndpoint(delidevv1.Service_SERVICE_SENTRY, delidevv1.EventSource_EVENT_SOURCE_UNSPECIFIED)
	wantCode(t, err, connect.CodeInvalidArgument)
	for _, id := range []string{"", "x", "00000000-0000-4000-8000-000000000000"} {
		_, err := h.client.CreateEndpoint(t.Context(), request(d.credential, &delidevv1.CreateEndpointRequest{
			Service: delidevv1.Service_SERVICE_SENTRY, EventSource: webhookSource, ConnectionId: id,
		}))
		wantCode(t, err, connect.CodeInvalidArgument)
	}
}

func TestSharedEndpoint(t *testing.T) {
	t.Parallel()
	h := start(t, nil)
	phone, laptop, stranger := h.register(ios, "aa"), h.register(linux, ""), h.register(linux, "")
	e := phone.webhook(delidevv1.Service_SERVICE_GRAFANA)
	id := e.GetEndpointId()
	exists := func() bool { return h.count("SELECT count(*) FROM endpoints WHERE id = $1", id) == 1 }

	// Neither the endpoint secret nor the endpoint ID lets a device subscribe.
	wantCode(t, stranger.subscribe(e.GetEndpointSecret()), connect.CodeNotFound)
	wantCode(t, stranger.subscribe(id), connect.CodeNotFound)

	res, err := h.client.SubscribeEndpoint(t.Context(), request(laptop.credential, &delidevv1.SubscribeEndpointRequest{SubscriptionSecret: e.GetSubscriptionSecret()}))
	must(t, err)
	if res.Msg.GetEndpointId() != id || res.Msg.GetService() != delidevv1.Service_SERVICE_GRAFANA || res.Msg.GetEventSource() != webhookSource || !uuidv7.Valid(res.Msg.GetConnectionId()) {
		t.Fatalf("got %v", res.Msg)
	}
	must(t, laptop.subscribe(e.GetSubscriptionSecret()))
	if n := h.count("SELECT count(*) FROM subscriptions WHERE endpoint_id = $1", id); n != 2 {
		t.Fatalf("got %d subscriptions, want 2", n)
	}

	// A device that does not subscribe cannot learn that the endpoint exists.
	unknown := newConnectionID(t)
	for _, target := range []string{id, unknown} {
		wantCode(t, stranger.unsubscribe(target), connect.CodeNotFound)
		wantCode(t, stranger.deleteEndpoint(target), connect.CodeNotFound)
	}
	if stranger.deleteEndpoint(id).Error() != stranger.deleteEndpoint(unknown).Error() {
		t.Error("the errors for an existing and an unknown endpoint differ")
	}
	wantCode(t, laptop.deleteEndpoint("x"), connect.CodeInvalidArgument)

	must(t, phone.unsubscribe(id))
	if !exists() {
		t.Fatal("the endpoint must stay while a device subscribes to it")
	}
	wantCode(t, phone.deleteEndpoint(id), connect.CodeNotFound)
	must(t, laptop.unsubscribe(id))
	if exists() {
		t.Fatal("the endpoint must go with its last subscription")
	}
	wantCode(t, phone.subscribe(e.GetSubscriptionSecret()), connect.CodeNotFound)
}

func TestDeleteEndpointForAllDevices(t *testing.T) {
	t.Parallel()
	h := start(t, nil)
	a, b := h.register(linux, ""), h.register(linux, "")
	e := a.webhook(delidevv1.Service_SERVICE_SENTRY)
	must(t, b.subscribe(e.GetSubscriptionSecret()))
	must(t, b.deleteEndpoint(e.GetEndpointId()))
	wantCode(t, a.unsubscribe(e.GetEndpointId()), connect.CodeNotFound)
	if n := h.count("SELECT count(*) FROM subscriptions"); n != 0 {
		t.Errorf("got %d subscriptions, want none", n)
	}
}

func TestDeleteDeviceKeepsSharedEndpoints(t *testing.T) {
	t.Parallel()
	h := start(t, nil)
	a, b := h.register(linux, ""), h.register(linux, "")
	shared, own := a.webhook(delidevv1.Service_SERVICE_SENTRY), a.webhook(delidevv1.Service_SERVICE_SENTRY)
	must(t, b.subscribe(shared.GetSubscriptionSecret()))
	must(t, a.delete())
	if h.count("SELECT count(*) FROM endpoints WHERE id = $1", shared.GetEndpointId()) != 1 {
		t.Error("the shared endpoint is gone")
	}
	if h.count("SELECT count(*) FROM endpoints WHERE id = $1", own.GetEndpointId()) != 0 {
		t.Error("the endpoint without a subscription is still there")
	}
}

func TestConcurrentUnsubscribeAndSubscribe(t *testing.T) {
	t.Parallel()
	h := start(t, nil)
	for range 10 {
		a, b := h.register(linux, ""), h.register(linux, "")
		e := a.webhook(delidevv1.Service_SERVICE_SENTRY)
		var wg sync.WaitGroup
		var subscribed error
		wg.Go(func() { must(t, a.unsubscribe(e.GetEndpointId())) })
		wg.Go(func() { subscribed = b.subscribe(e.GetSubscriptionSecret()) })
		wg.Wait()
		// Either the endpoint is gone and the subscription failed, or both exist.
		if subscribed != nil {
			wantCode(t, subscribed, connect.CodeNotFound)
		}
		want := 0
		if subscribed == nil {
			want = 1
		}
		if n := h.count("SELECT count(*) FROM endpoints e JOIN subscriptions s ON s.endpoint_id = e.id WHERE e.id = $1", e.GetEndpointId()); n != want {
			t.Fatalf("got %d subscribed endpoints, want %d", n, want)
		}
		if n := h.count("SELECT count(*) FROM endpoints WHERE id = $1", e.GetEndpointId()); n != want {
			t.Fatalf("got %d endpoints, want %d", n, want)
		}
		must(t, b.delete())
	}
}

func TestDeviceLimits(t *testing.T) {
	t.Parallel()
	h := start(t, func(c *Config) {
		c.Limits = &Limits{Registrations: Rate{Burst: 100, Period: time.Hour}, EndpointCreations: Rate{Burst: 3, Period: time.Hour}, Subscriptions: 2}
	})
	d, other := h.register(linux, ""), h.register(linux, "")
	shared := other.webhook(delidevv1.Service_SERVICE_SENTRY)
	first := d.webhook(delidevv1.Service_SERVICE_SENTRY)
	d.webhook(delidevv1.Service_SERVICE_SENTRY)
	_, err := d.createEndpoint(delidevv1.Service_SERVICE_SENTRY, webhookSource)
	wantCode(t, err, connect.CodeResourceExhausted)
	wantCode(t, d.subscribe(shared.GetSubscriptionSecret()), connect.CodeResourceExhausted)
	// The device already has this subscription, so the limit does not apply.
	must(t, d.subscribe(first.GetSubscriptionSecret()))
	must(t, d.unsubscribe(first.GetEndpointId()))
	must(t, d.subscribe(shared.GetSubscriptionSecret()))
	must(t, d.unsubscribe(shared.GetEndpointId()))
	// The creation rate is used up although the device has room.
	_, err = d.createEndpoint(delidevv1.Service_SERVICE_SENTRY, webhookSource)
	wantCode(t, err, connect.CodeResourceExhausted)
	h.clock.Advance(time.Hour)
	d.webhook(delidevv1.Service_SERVICE_SENTRY)
}

func TestInactiveDevicesAreDeleted(t *testing.T) {
	t.Parallel()
	h := start(t, nil)
	idle, active := h.register(linux, ""), h.register(linux, "")
	own, shared := idle.webhook(delidevv1.Service_SERVICE_SENTRY), idle.webhook(delidevv1.Service_SERVICE_SENTRY)
	must(t, active.subscribe(shared.GetSubscriptionSecret()))

	h.clock.Advance(100 * 24 * time.Hour)
	must(t, active.subscribe(shared.GetSubscriptionSecret()))
	h.clock.Advance(80 * 24 * time.Hour)
	h.relay.cleanup(t.Context())
	if n := h.count("SELECT count(*) FROM devices"); n != 2 {
		t.Fatalf("got %d devices after exactly 180 days, want 2", n)
	}
	h.clock.Advance(time.Second)
	h.relay.cleanup(t.Context())
	if h.count("SELECT count(*) FROM devices WHERE id = $1", active.id) != 1 || h.count("SELECT count(*) FROM devices") != 1 {
		t.Fatal("only the device that contacted the relay must stay")
	}
	if h.count("SELECT count(*) FROM endpoints WHERE id = $1", own.GetEndpointId()) != 0 || h.count("SELECT count(*) FROM endpoints") != 1 {
		t.Fatal("only the shared endpoint must stay")
	}
	wantCode(t, idle.delete(), connect.CodeUnauthenticated)
	if !strings.Contains(h.log.String(), `"reason":"inactive"`) {
		t.Error("the log does not name the reason")
	}
}

func TestHealthAndUnknownRoutes(t *testing.T) {
	t.Parallel()
	h := start(t, nil)
	if status, body := get(t, h.server.URL+"/healthz"); status != http.StatusOK || body != "ok\n" {
		t.Errorf("got %d %q", status, body)
	}
	if status, _ := get(t, h.server.URL+"/v1/hook/mistyped-secret?token=query-secret"); status != http.StatusNotFound {
		t.Errorf("got %d, want 404", status)
	}
	h.wantNotLogged("mistyped-secret", "query-secret")
	h.relay.store.Close()
	if status, body := get(t, h.server.URL+"/healthz"); status != http.StatusServiceUnavailable || body != "unavailable\n" {
		t.Errorf("without a database: got %d %q", status, body)
	}
}

func TestLargeMessageIsRejected(t *testing.T) {
	t.Parallel()
	h := start(t, nil)
	_, err := h.client.RegisterDevice(t.Context(), connect.NewRequest(&delidevv1.RegisterDeviceRequest{Platform: android, PushToken: strings.Repeat("a", maxMessageBytes)}))
	wantCode(t, err, connect.CodeResourceExhausted)
}

func TestGRPCClient(t *testing.T) {
	t.Parallel()
	h := start(t, nil)
	transport := &http.Transport{Protocols: new(http.Protocols)}
	transport.Protocols.SetUnencryptedHTTP2(true)
	t.Cleanup(transport.CloseIdleConnections)
	client := delidevv1connect.NewRelayServiceClient(&http.Client{Transport: transport}, h.server.URL, connect.WithGRPC())
	_, err := client.RegisterDevice(t.Context(), connect.NewRequest(&delidevv1.RegisterDeviceRequest{Platform: linux}))
	must(t, err)
}
