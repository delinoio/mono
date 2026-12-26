// SPDX-License-Identifier: Apache-2.0

package relay

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect"

	"github.com/delinoio/mono/go/uuidv7"
	"github.com/delinoio/mono/oss-servers/delidev/internal/testdb"
	delidevv1 "github.com/delinoio/mono/protos/delino/delidev/v1"
	"github.com/delinoio/mono/protos/delino/delidev/v1/delidevv1connect"
)

// clock is a clock that a test moves.
type clock struct {
	mu  sync.Mutex
	now time.Time
}

func newClock() *clock { return &clock{now: time.Date(2027, 1, 2, 3, 4, 5, 0, time.UTC)} }

func (c *clock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *clock) Advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
}

// logBuffer keeps the log of a relay, so that a test can look for secrets.
type logBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *logBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *logBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// harness is one relay process on a test database.
type harness struct {
	t      testing.TB
	relay  *Relay
	server *httptest.Server
	client delidevv1connect.RelayServiceClient
	clock  *clock
	log    *logBuffer
	url    string
}

// start runs a relay on a new database. change can edit its configuration.
func start(t testing.TB, change func(*Config)) *harness {
	t.Helper()
	return startOn(t, testdb.New(t), newClock(), change)
}

func startOn(t testing.TB, url string, c *clock, change func(*Config)) *harness {
	t.Helper()
	h := &harness{t: t, clock: c, log: &logBuffer{}, url: url}
	cfg := Config{DatabaseURL: url, now: c.Now, Logger: slog.New(slog.NewJSONHandler(h.log, &slog.HandlerOptions{Level: slog.LevelDebug}))}
	if change != nil {
		change(&cfg)
	}
	var err error
	if h.relay, err = Open(t.Context(), cfg); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(h.relay.Close)
	ctx, stop := context.WithCancel(context.Background())
	stopped := make(chan struct{})
	go func() { defer close(stopped); h.relay.Run(ctx) }()
	t.Cleanup(func() { stop(); <-stopped })
	select {
	case <-h.relay.bus.listening:
	case <-time.After(arrival):
		t.Fatal("the relay does not listen")
	}
	h.server = httptest.NewUnstartedServer(nil)
	h.server.Config = NewServer(h.relay.Handler())
	h.server.Start()
	// The server waits for its connections, so the streams must end first.
	t.Cleanup(h.server.Close)
	t.Cleanup(h.relay.CloseStreams)
	h.client = delidevv1connect.NewRelayServiceClient(h.server.Client(), h.server.URL)
	return h
}

// device is a registered device in a test.
type device struct {
	h          *harness
	id         string
	credential string
}

func request[T any](credential string, message *T) *connect.Request[T] {
	req := connect.NewRequest(message)
	if credential != "" {
		req.Header().Set("Authorization", "Bearer "+credential)
	}
	return req
}

func (h *harness) register(platform delidevv1.Platform, token string) device {
	h.t.Helper()
	res, err := h.client.RegisterDevice(h.t.Context(), request("", &delidevv1.RegisterDeviceRequest{Platform: platform, PushToken: token}))
	if err != nil {
		h.t.Fatal(err)
	}
	return device{h: h, id: res.Msg.GetDeviceId(), credential: res.Msg.GetDeviceCredential()}
}

func newConnectionID(t testing.TB) string {
	t.Helper()
	id, err := uuidv7.NewString()
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func (d device) createEndpoint(service delidevv1.Service, source delidevv1.EventSource) (*delidevv1.CreateEndpointResponse, error) {
	d.h.t.Helper()
	res, err := d.h.client.CreateEndpoint(d.h.t.Context(), request(d.credential, &delidevv1.CreateEndpointRequest{
		Service: service, ConnectionId: newConnectionID(d.h.t), EventSource: source,
	}))
	if err != nil {
		return nil, err
	}
	return res.Msg, nil
}

func (d device) webhook(service delidevv1.Service) *delidevv1.CreateEndpointResponse {
	d.h.t.Helper()
	res, err := d.createEndpoint(service, delidevv1.EventSource_EVENT_SOURCE_WEBHOOK)
	if err != nil {
		d.h.t.Fatal(err)
	}
	return res
}

func (d device) subscribe(secret string) error {
	_, err := d.h.client.SubscribeEndpoint(d.h.t.Context(), request(d.credential, &delidevv1.SubscribeEndpointRequest{SubscriptionSecret: secret}))
	return err
}

func (d device) unsubscribe(endpointID string) error {
	_, err := d.h.client.UnsubscribeEndpoint(d.h.t.Context(), request(d.credential, &delidevv1.UnsubscribeEndpointRequest{EndpointId: endpointID}))
	return err
}

func (d device) deleteEndpoint(endpointID string) error {
	_, err := d.h.client.DeleteEndpoint(d.h.t.Context(), request(d.credential, &delidevv1.DeleteEndpointRequest{EndpointId: endpointID}))
	return err
}

func (d device) delete() error {
	_, err := d.h.client.DeleteDevice(d.h.t.Context(), request(d.credential, &delidevv1.DeleteDeviceRequest{}))
	return err
}

func (d device) updatePushToken(token string) error {
	_, err := d.h.client.UpdatePushToken(d.h.t.Context(), request(d.credential, &delidevv1.UpdatePushTokenRequest{PushToken: token}))
	return err
}

func wantCode(t testing.TB, err error, code connect.Code) {
	t.Helper()
	var connectErr *connect.Error
	if !errors.As(err, &connectErr) || connectErr.Code() != code {
		t.Fatalf("got error %v, want code %v", err, code)
	}
}

func must(t testing.TB, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

// wantNotLogged fails when the log contains one of the texts.
func (h *harness) wantNotLogged(texts ...string) {
	h.t.Helper()
	log := h.log.String()
	if log == "" {
		h.t.Fatal("the log is empty")
	}
	for _, text := range texts {
		if text == "" {
			h.t.Fatal("cannot look for an empty text")
		}
		if strings.Contains(log, text) {
			h.t.Errorf("the log contains %q", text)
		}
	}
}

func (h *harness) wantLogged(texts ...string) {
	h.t.Helper()
	for _, text := range texts {
		if !strings.Contains(h.log.String(), text) {
			h.t.Errorf("the log does not contain %q", text)
		}
	}
}

func get(t testing.TB, url string) (int, string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	must(t, err)
	res, err := http.DefaultClient.Do(req)
	must(t, err)
	defer func() { _ = res.Body.Close() }()
	var body bytes.Buffer
	_, err = body.ReadFrom(res.Body)
	must(t, err)
	return res.StatusCode, body.String()
}
