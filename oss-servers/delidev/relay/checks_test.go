// SPDX-License-Identifier: Apache-2.0

package relay

import (
	"slices"
	"strings"
	"testing"
	"time"

	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/delinoio/mono/go/uuidv7"
	"github.com/delinoio/mono/oss-servers/delidev/internal/pushfixture"
	"github.com/delinoio/mono/oss-servers/delidev/internal/store"
	delidevv1 "github.com/delinoio/mono/protos/delino/delidev/v1"
)

func (d device) check(service delidevv1.Service, connection string) *delidevv1.CreateEndpointResponse {
	d.h.t.Helper()
	res, err := d.h.client.CreateEndpoint(d.h.t.Context(), request(d.credential, &delidevv1.CreateEndpointRequest{
		Service: service, ConnectionId: connection, EventSource: checkSource,
	}))
	must(d.h.t, err)
	return res.Msg
}

func TestCheckRequestsAreCombined(t *testing.T) {
	t.Parallel()
	p := startPush(t)
	const (
		supabase = delidevv1.Service_SERVICE_SUPABASE
		console  = delidevv1.Service_SERVICE_SEARCH_CONSOLE
	)
	phone, laptop := p.register(ios, "aa"), p.register(linux, "")
	first, second, daily := newConnectionID(t), newConnectionID(t), newConnectionID(t)
	phone.webhook(supabase)
	phone.check(supabase, first)
	shared := phone.check(console, daily)
	must(t, laptop.subscribe(shared.GetSubscriptionSecret()))
	w := laptop.watch()
	p.clock.Advance(30 * time.Minute)
	phone.check(supabase, second)

	run := func() { p.relay.requestChecks(t.Context()) }
	want := func(ids ...string) {
		t.Helper()
		got := received(t, p.apns)
		connections := strings.Split(got.Data["connection_ids"], ",")
		slices.Sort(connections)
		slices.Sort(ids)
		if got.Title != "" || got.Data["kind"] != "check" || !uuidv7.Valid(got.Data["check_id"]) || !slices.Equal(connections, ids) {
			t.Errorf("got %+v, want a check of %v", got, ids)
		}
	}
	run()
	wantNoPush(t, p.apns)
	p.clock.Advance(30 * time.Minute)
	run()
	want(first)
	// The second connection is due, but the phone got a check 30 minutes ago.
	p.clock.Advance(30 * time.Minute)
	run()
	wantNoPush(t, p.apns)
	p.clock.Advance(30 * time.Minute)
	run()
	want(first, second)
	for range 21 {
		p.clock.Advance(time.Hour)
		run()
		want(first, second)
	}
	w.wantNone()
	p.clock.Advance(time.Hour)
	run()
	want(first, second, daily)
	if got := w.next().GetCheckRequest(); !uuidv7.Valid(got.GetCheckId()) || !slices.Equal(got.GetConnectionIds(), []string{daily}) {
		t.Errorf("got %v on the desktop", got)
	}
	p.clock.Advance(23 * time.Hour)
	run()
	w.wantNone()
	// After a time without a relay, the device gets one request and not one for
	// each missed time.
	p.clock.Advance(5 * 24 * time.Hour)
	run()
	run()
	if got := w.next().GetCheckRequest(); got == nil {
		t.Error("the desktop got no check request")
	}
	w.wantNone()
	p.wantNotLogged(`"aa"`)
}

func TestOneProcessSendsEachCheck(t *testing.T) {
	t.Parallel()
	p := startPush(t)
	for range 5 {
		p.register(android, newConnectionID(t)).check(delidevv1.Service_SERVICE_SUPABASE, newConnectionID(t))
	}
	other := startOn(t, p.url, p.clock, p.configure)
	p.clock.Advance(time.Hour)
	done := make(chan struct{})
	go func() { defer close(done); other.relay.requestChecks(t.Context()) }()
	p.relay.requestChecks(t.Context())
	<-done
	tokens := map[string]bool{}
	for range 5 {
		tokens[received(t, p.fcm).Token] = true
	}
	wantNoPush(t, p.fcm)
	if len(tokens) != 5 {
		t.Errorf("got checks for %d devices, want 5", len(tokens))
	}
}

func TestLargestMessagesFitInAPush(t *testing.T) {
	t.Parallel()
	const limit = 4096
	connections := make([]string, DefaultLimits().Subscriptions)
	for i := range connections {
		connections[i] = newConnectionID(t)
	}
	resource := strings.Repeat("\u2028", 200)
	event := eventMessage(&delidevv1.Event{
		EventId: newConnectionID(t), Service: delidevv1.Service_SERVICE_SEARCH_CONSOLE, ConnectionId: newConnectionID(t),
		EventType: delidevv1.EventType_EVENT_TYPE_ORGANIZATION_CHANGED, Title: strings.Repeat("<", 120), ResourceId: &resource, ReceivedAt: timestamppb.Now(),
	})
	check := checkMessage(&delidevv1.CheckRequest{CheckId: newConnectionID(t), ConnectionIds: connections}, time.Now())
	apns, fcm := pushfixture.NewAPNs(t), pushfixture.NewFCM(t)
	p := &pushHarness{apns: apns, fcm: fcm}
	h := start(t, p.configure)
	for _, m := range []struct {
		name string
		data map[string]string
		add  func(store.Device)
	}{
		{"event", event.Data, func(d store.Device) { h.relay.push(t.Context(), d, "event", event) }},
		{"check", check.Data, func(d store.Device) { h.relay.push(t.Context(), d, "check", check) }},
	} {
		m.add(store.Device{ID: "a", Platform: ios, PushToken: "aa"})
		m.add(store.Device{ID: "b", Platform: android, PushToken: "token"})
		for _, s := range []*pushfixture.Server{apns, fcm} {
			select {
			case r := <-s.Requests:
				if len(r.Body) > limit {
					t.Errorf("%s has %d bytes", m.name, len(r.Body))
				}
			case <-time.After(arrival):
				t.Fatalf("%s did not arrive: %s", m.name, h.log.String())
			}
		}
	}
}
