// SPDX-License-Identifier: Apache-2.0

package relay

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"

	delidevv1 "github.com/delinoio/mono/protos/delino/delidev/v1"
	"github.com/delinoio/mono/protos/delino/delidev/v1/delidevv1connect"
)

const (
	// arrival is the longest wait for a message that must arrive.
	arrival = 10 * time.Second
	// silence is the wait for a message that must not arrive.
	silence = 150 * time.Millisecond
)

// watch is an open stream in a test.
type watch struct {
	t        testing.TB
	messages chan *delidevv1.WatchEventsResponse
	done     chan error
	cancel   context.CancelFunc
}

// watch opens a stream and waits until the relay accepted it.
func (d device) watch() *watch {
	d.h.t.Helper()
	ctx, cancel := context.WithCancel(d.h.t.Context())
	w := &watch{t: d.h.t, messages: make(chan *delidevv1.WatchEventsResponse, 1000), done: make(chan error, 1), cancel: cancel}
	stream, err := d.h.client.WatchEvents(ctx, request(d.credential, &delidevv1.WatchEventsRequest{}))
	must(d.h.t, err)
	go func() {
		for stream.Receive() {
			w.messages <- stream.Msg()
		}
		w.done <- stream.Err()
		_ = stream.Close()
	}()
	d.h.t.Cleanup(cancel)
	if w.next().GetKeepalive() == nil {
		d.h.t.Fatal("the first message must be a keepalive")
	}
	return w
}

func (w *watch) next() *delidevv1.WatchEventsResponse {
	w.t.Helper()
	select {
	case m := <-w.messages:
		return m
	case <-time.After(arrival):
		w.t.Fatal("no message arrived")
		return nil
	}
}

func (w *watch) event() *delidevv1.Event {
	w.t.Helper()
	for {
		if e := w.next().GetEvent(); e != nil {
			return e
		}
	}
}

func (w *watch) wantNone() {
	w.t.Helper()
	select {
	case m := <-w.messages:
		w.t.Fatalf("got an unexpected message: %v", m)
	case <-time.After(silence):
	}
}

func (w *watch) end() error {
	w.t.Helper()
	select {
	case err := <-w.done:
		return err
	case <-time.After(arrival):
		w.t.Fatal("the stream did not end")
		return nil
	}
}

// close ends the stream like an app that goes away, and waits until the relay
// noticed.
func (w *watch) close(d device) {
	w.t.Helper()
	w.cancel()
	eventually(w.t, func() bool {
		d.h.relay.hub.mu.Lock()
		defer d.h.relay.hub.mu.Unlock()
		return d.h.relay.hub.streams[d.id] == nil
	})
}

func eventually(t testing.TB, condition func() bool) {
	t.Helper()
	for deadline := time.Now().Add(arrival); time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
		if condition() {
			return
		}
	}
	t.Fatal("the condition did not become true")
}

func TestMobileDevicesHaveNoStream(t *testing.T) {
	t.Parallel()
	h := start(t, nil)
	stream, err := h.client.WatchEvents(t.Context(), request(h.register(ios, "aa").credential, &delidevv1.WatchEventsRequest{}))
	must(t, err)
	if stream.Receive() {
		t.Error("got a message")
	}
	wantCode(t, stream.Err(), connect.CodeFailedPrecondition)
}

func TestStreamKeepaliveAndEnd(t *testing.T) {
	t.Parallel()
	h := start(t, func(c *Config) { c.keepalive, c.streamTime = 20*time.Millisecond, 300*time.Millisecond })
	h.relay.streamJitter = 1
	w := h.register(linux, "").watch()
	for range 3 {
		if w.next().GetKeepalive() == nil {
			t.Fatal("got another message than a keepalive")
		}
	}
	if err := w.end(); err != nil {
		t.Errorf("the stream ended with %v, want no error", err)
	}
}

// HTTP/2 resets a stream when its write deadline expires, also when it is idle.
func TestIdleStreamOutlivesTheWriteTimeout(t *testing.T) {
	t.Parallel()
	h := start(t, func(c *Config) { c.writeTime, c.keepalive = 100*time.Millisecond, time.Hour })
	protocols := new(http.Protocols)
	protocols.SetUnencryptedHTTP2(true)
	transport := &http.Transport{Protocols: protocols}
	defer transport.CloseIdleConnections()
	h.client = delidevv1connect.NewRelayServiceClient(&http.Client{Transport: transport}, h.server.URL)
	d := h.register(linux, "")
	e := d.webhook(delidevv1.Service_SERVICE_SUPABASE)
	w := d.watch()
	time.Sleep(400 * time.Millisecond)
	h.wantStatus(e.GetEndpointSecret(), supabaseEvent("1"), http.StatusOK)
	w.event()
}

func TestLateNoticeKeepsTheExpiry(t *testing.T) {
	t.Parallel()
	h := start(t, nil)
	body, err := proto.Marshal(&delidevv1.WatchEventsResponse{Message: &delidevv1.WatchEventsResponse_Event{Event: &delidevv1.Event{Title: "old"}}})
	must(t, err)
	send := func(device string, expires time.Time) {
		t.Helper()
		payload, err := json.Marshal(notice{Origin: "other", Kind: noticeMessage, Devices: []string{device}, ID: "id", Body: body, Expires: expires})
		must(t, err)
		h.relay.bus.receive(string(payload))
	}
	send("late", h.clock.Now())
	send("in time", h.clock.Now().Add(time.Second))
	h.relay.hub.mu.Lock()
	defer h.relay.hub.mu.Unlock()
	held := h.relay.hub.held["in time"]
	if len(h.relay.hub.held) != 1 || len(held) != 1 || !held[0].expires.Equal(h.clock.Now().Add(time.Second)) {
		t.Errorf("got %+v", h.relay.hub.held)
	}
}

func TestStreamTimesMatchTheContract(t *testing.T) {
	t.Parallel()
	if keepaliveInterval+writeTimeout/2 > 30*time.Second {
		t.Error("the relay must send a keepalive at least every 30 seconds")
	}
	if streamMin+streamJitter+writeTimeout >= 14*time.Minute {
		t.Error("the stream must end before 14 minutes")
	}
}

func TestEventsWaitForTheNextStream(t *testing.T) {
	t.Parallel()
	h := start(t, nil)
	d := h.register(linux, "")
	e := d.webhook(delidevv1.Service_SERVICE_SUPABASE)
	post := func(id string) { t.Helper(); h.wantStatus(e.GetEndpointSecret(), supabaseEvent(id), http.StatusOK) }

	post("before the first stream")
	w := d.watch()
	first := w.event()
	w.close(d)

	post("1")
	h.clock.Advance(2 * time.Minute)
	post("2")
	h.clock.Advance(3*time.Minute - time.Second)
	w = d.watch()
	second, third := w.event(), w.event()
	if first.GetEventId() >= second.GetEventId() || second.GetEventId() >= third.GetEventId() {
		t.Error("the events are not in their order")
	}
	w.wantNone()
	w.close(d)

	post("3")
	h.clock.Advance(5 * time.Minute)
	d.watch().wantNone()
	h.wantNotLogged("ref-1")
}

func TestHeldEventsExpireAndAreBounded(t *testing.T) {
	t.Parallel()
	c := newClock()
	h := newHub(c.Now)
	for i := range maxPending + 5 {
		h.publish("d", message{id: string(rune('a' + i)), expires: c.Now().Add(holdTime)})
	}
	if n := len(h.held["d"]); n != maxPending || h.held["d"][0].id != string(rune('a'+5)) {
		t.Errorf("got %d held messages, want the newest %d", n, maxPending)
	}
	c.Advance(holdTime)
	h.expire()
	if len(h.held) != 0 {
		t.Error("the expired messages are still in memory")
	}
}

func TestNewStreamReplacesTheOldOne(t *testing.T) {
	t.Parallel()
	h := start(t, nil)
	d := h.register(linux, "")
	e := d.webhook(delidevv1.Service_SERVICE_SUPABASE)
	old := d.watch()
	current := d.watch()
	wantCode(t, old.end(), connect.CodeAborted)
	h.wantStatus(e.GetEndpointSecret(), supabaseEvent("1"), http.StatusOK)
	current.event()
	current.wantNone()
}

func TestDeletedDeviceLosesItsStream(t *testing.T) {
	t.Parallel()
	h := start(t, nil)
	other := startOn(t, h.url, h.clock, nil)
	here, there := h.register(linux, ""), other.register(linux, "")
	a, b := here.watch(), there.watch()
	must(t, here.delete())
	wantCode(t, a.end(), connect.CodeUnauthenticated)
	must(t, device{h: h, id: there.id, credential: there.credential}.delete())
	wantCode(t, b.end(), connect.CodeUnauthenticated)
}

func TestShutdownEndsTheStreams(t *testing.T) {
	t.Parallel()
	h := start(t, nil)
	d := h.register(linux, "")
	w := d.watch()
	h.relay.CloseStreams()
	h.relay.CloseStreams()
	wantCode(t, w.end(), connect.CodeUnavailable)
	stream, err := h.client.WatchEvents(t.Context(), request(d.credential, &delidevv1.WatchEventsRequest{}))
	must(t, err)
	if stream.Receive() {
		t.Error("a stopping relay accepted a stream")
	}
	wantCode(t, stream.Err(), connect.CodeUnavailable)
}

func TestEventsReachStreamsOfOtherProcesses(t *testing.T) {
	t.Parallel()
	h := start(t, nil)
	other := startOn(t, h.url, h.clock, nil)
	d := h.register(linux, "")
	there := device{h: other, id: d.id, credential: d.credential}
	e := d.webhook(delidevv1.Service_SERVICE_SUPABASE)

	w := there.watch()
	h.wantStatus(e.GetEndpointSecret(), supabaseEvent("1"), http.StatusOK)
	w.event()
	// This process held the event, and must forget it after the delivery.
	eventually(t, func() bool {
		h.relay.hub.mu.Lock()
		defer h.relay.hub.mu.Unlock()
		return len(h.relay.hub.held) == 0
	})
	w.close(there)
	w = d.watch()
	w.wantNone()
	w.close(d)

	// Both processes hold an event, so the device can connect to either one.
	h.wantStatus(e.GetEndpointSecret(), supabaseEvent("2"), http.StatusOK)
	eventually(t, func() bool {
		other.relay.hub.mu.Lock()
		defer other.relay.hub.mu.Unlock()
		return len(other.relay.hub.held[d.id]) == 1
	})
	there.watch().event()
	other.wantNotLogged("ref-1")
}

func TestNoticeSizes(t *testing.T) {
	t.Parallel()
	h := start(t, nil)
	other := startOn(t, h.url, h.clock, nil)
	devices := make([]string, 2*maxNoticeDevices+1)
	for i := range devices {
		devices[i] = newConnectionID(t)
	}
	resource := strings.Repeat("가", 200)
	h.relay.bus.send(devices, newConnectionID(t), &delidevv1.WatchEventsResponse{Message: &delidevv1.WatchEventsResponse_Event{Event: &delidevv1.Event{
		EventId: newConnectionID(t), ConnectionId: newConnectionID(t), Title: strings.Repeat("😀", 120), ResourceId: &resource,
	}}})
	eventually(t, func() bool {
		other.relay.hub.mu.Lock()
		defer other.relay.hub.mu.Unlock()
		return len(other.relay.hub.held) == len(devices)
	})
}

func TestListenerReconnects(t *testing.T) {
	t.Parallel()
	h := start(t, nil)
	other := startOn(t, h.url, h.clock, nil)
	d := h.register(linux, "")
	e := d.webhook(delidevv1.Service_SERVICE_SUPABASE)
	if n := h.count("SELECT count(pg_terminate_backend(pid)) FROM pg_stat_activity WHERE datname = current_database() AND query = 'LISTEN delidev_relay'"); n != 2 {
		t.Fatalf("terminated %d listeners, want 2", n)
	}
	w := device{h: other, id: d.id, credential: d.credential}.watch()
	next := 0
	eventually(t, func() bool {
		next++
		h.wantStatus(e.GetEndpointSecret(), supabaseEvent(string(rune('a'+next))), http.StatusOK)
		select {
		case <-w.messages:
			return true
		case <-time.After(50 * time.Millisecond):
			return false
		}
	})
	other.wantLogged("relay_listener_lost")
}
