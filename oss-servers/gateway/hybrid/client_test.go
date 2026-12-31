// SPDX-License-Identifier: Apache-2.0

package hybrid

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"math"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect"
	v1 "github.com/delinoio/mono/protos/delino/gateway/v1"
	"github.com/delinoio/mono/protos/delino/gateway/v1/gatewayv1connect"
	"google.golang.org/protobuf/proto"
)

var epoch = time.Date(2026, 1, 1, 11, 0, 0, 0, time.UTC)

const signing = "0123456789abcdef0123456789abcdef"

type deliveryLoggingPeer struct {
	gatewayv1connect.UnimplementedHybridServiceHandler
}

func (deliveryLoggingPeer) Deliver(_ context.Context, req *connect.Request[v1.HybridEvent]) (*connect.Response[v1.HybridReceipt], error) {
	if req.Msg.EventId == "cloud-refused" {
		return nil, connect.NewError(connect.CodeResourceExhausted, errors.New("private peer diagnostic "+req.Header().Get("Authorization")))
	}
	return connect.NewResponse(&v1.HybridReceipt{
		InstallationId: req.Msg.InstallationId, EventId: "untrusted-receipt-id",
	}), nil
}

func TestHybridDeliveryLogs(t *testing.T) { //nolint:paralleltest // Not parallel: replaces the default logger.
	var output bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&output, nil)))
	t.Cleanup(func() { slog.SetDefault(previous) })

	const installation = "local-installation"
	const token = "private-delivery-token"
	handler := http.NewServeMux()
	path, rpc := gatewayv1connect.NewHybridServiceHandler(deliveryLoggingPeer{})
	handler.Handle(path, rpc)
	handler.HandleFunc("/webhook", func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "private webhook diagnostic "+signing, http.StatusServiceUnavailable)
	})
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	c, err := New(Config{
		Endpoint: server.URL, InstallationID: installation, WebhookURL: server.URL + "/webhook",
		Token: token, SigningKey: []byte(signing), Validity: time.Minute, MaxAttempts: 2,
	})
	if err != nil {
		t.Fatal(err)
	}
	c.now = func() time.Time { return epoch }
	s := State{LastReport: epoch, Outbox: map[string]Delivery{
		"cloud-bad-receipt": {ID: "cloud-bad-receipt", Status: &Report{}},
		"cloud-refused":     {ID: "cloud-refused", Status: &Report{}},
		"webhook":           {ID: "webhook", Status: &Report{}, Webhook: true},
	}}
	if err := c.Flush(t.Context(), func(f func(*State) error) error { return f(&s) }); err != ErrDelivery {
		t.Fatalf("Flush returned %v", err)
	}
	for _, d := range s.Outbox {
		if d.Attempts != 1 || d.Held || !d.Next.Equal(epoch.Add(time.Second)) {
			t.Errorf("delivery retry changed: %+v", d)
		}
	}
	type failure struct {
		EventID        string `json:"event_id"`
		InstallationID string `json:"installation_id"`
		Message        string `json:"msg"`
		Reason         string
		StatusClass    string `json:"status_class"`
	}
	var failures []failure
	for line := range strings.Lines(output.String()) {
		var f failure
		if err := json.Unmarshal([]byte(line), &f); err != nil {
			t.Fatal(err)
		}
		failures = append(failures, f)
	}
	want := []failure{
		{EventID: "cloud-bad-receipt", InstallationID: installation, Message: "hybrid delivery failed", Reason: "receipt_mismatch"},
		{EventID: "cloud-refused", InstallationID: installation, Message: "hybrid delivery failed", Reason: "resource_exhausted"},
		{EventID: "webhook", InstallationID: installation, Message: "hybrid delivery failed", Reason: "http_status", StatusClass: "5xx"},
	}
	if !slices.Equal(failures, want) {
		t.Errorf("logged failures %+v, want %+v", failures, want)
	}
	for _, private := range []string{token, signing, "private peer diagnostic", "private webhook diagnostic", "untrusted-receipt-id", server.URL} {
		if strings.Contains(output.String(), private) {
			t.Error("hybrid delivery logs contain private peer data")
		}
	}
}

type peer struct {
	t                    *testing.T
	mu                   sync.Mutex
	seen                 map[string][]byte
	sent                 []string
	charges              int64
	webhook              int
	cloudNow             time.Time
	statusReports        int
	status               *v1.HybridStatus
	offline, loseReceipt bool
}

func (p *peer) Fetch(_ context.Context, r *connect.Request[v1.HybridFetchRequest]) (*connect.Response[v1.HybridRevision], error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if r.Header().Get("Authorization") != "Bearer installation-token" || r.Msg.InstallationId != "customer" ||
		len(r.Msg.ProtoReflect().GetUnknown()) != 0 {
		p.t.Error("unexpected sync envelope")
	}
	if p.offline {
		return nil, connect.NewError(connect.CodeUnavailable, errors.New("private upstream diagnostic"))
	}
	return connect.NewResponse(&v1.HybridRevision{InstallationId: "customer", Version: 3, Configuration: []byte("private policy"), ExpiresUnix: epoch.Add(time.Hour).Unix()}), nil
}

func (p *peer) verify(data []byte, sig string) {
	mac := hmac.New(sha256.New, []byte(signing))
	mac.Write(data)
	if !hmac.Equal([]byte(sig), []byte("sha256="+hex.EncodeToString(mac.Sum(nil)))) || bytes.Contains(data, []byte("private")) {
		p.t.Error("invalid signature or forbidden data")
	}
}

func (p *peer) Deliver(_ context.Context, r *connect.Request[v1.HybridEvent]) (*connect.Response[v1.HybridReceipt], error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	event := r.Msg
	if event.InstallationId != "customer" || event.EventId == "" || r.Header().Get("Authorization") != "Bearer installation-token" || event.Data == nil || len(event.ProtoReflect().GetUnknown()) != 0 {
		p.t.Error("unexpected delivery envelope")
	}
	b, err := (proto.MarshalOptions{Deterministic: true}).Marshal(event)
	if err != nil {
		return nil, err
	}
	p.verify(b, r.Header().Get(signatureHeader))
	id := event.EventId
	if u := event.GetUsage(); u != nil {
		p.sent = append(p.sent, id)
		// Cloud accepts only usage from an hour that has ended on its clock.
		if !p.cloudNow.IsZero() && u.HourUnix >= p.cloudNow.UTC().Truncate(time.Hour).Unix() {
			return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("usage hour is still open"))
		}
		if u.HourUnix != epoch.Add(-time.Hour).Unix() || u.Requests != 2 || u.MicroUsd != 50 || u.InputTokens != 3 || u.OutputTokens != 4 || len(u.ProtoReflect().GetUnknown()) != 0 {
			p.t.Error("unexpected usage")
		}
		if old, ok := p.seen[id]; ok {
			if !bytes.Equal(old, b) {
				p.t.Error("payload changed on retry")
			}
		} else {
			p.seen[id] = b
			p.charges += u.MicroUsd
		}
		if p.loseReceipt {
			id = "wrong-ID"
		}
	} else if event.GetStatus() == nil || len(event.GetStatus().ProtoReflect().GetUnknown()) != 0 {
		p.t.Error("expected status")
	} else {
		p.statusReports++
		p.status = event.GetStatus()
	}
	return connect.NewResponse(&v1.HybridReceipt{InstallationId: "customer", EventId: id}), nil
}

func (p *peer) webhookHandler(w http.ResponseWriter, r *http.Request) {
	p.mu.Lock()
	defer p.mu.Unlock()
	body, err := io.ReadAll(r.Body)
	var event v1.HybridEvent
	if err != nil || proto.Unmarshal(body, &event) != nil || event.GetStatus() == nil || event.InstallationId != "customer" || r.Header.Get("Authorization") != "" || r.Method != http.MethodPost {
		p.t.Error("unexpected webhook")
	}
	p.verify(body, r.Header.Get(signatureHeader))
	p.webhook++
	w.WriteHeader(http.StatusNoContent)
}

func fixture(t *testing.T, now *time.Time) (*Client, *peer) {
	t.Helper()
	p := &peer{t: t, seen: make(map[string][]byte)}
	mux := http.NewServeMux()
	mux.Handle(gatewayv1connect.NewHybridServiceHandler(p))
	mux.HandleFunc("/webhook", p.webhookHandler)
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	c, err := New(Config{Endpoint: srv.URL, InstallationID: "customer", WebhookURL: srv.URL + "/webhook", Token: "installation-token", SigningKey: []byte(signing), Validity: time.Minute, MaxAttempts: 2})
	if err != nil {
		t.Fatal(err)
	}
	c.now = func() time.Time { return *now }
	return c, p
}

func TestExpiryAndRecovery(t *testing.T) {
	t.Parallel()
	now := epoch
	c, p := fixture(t, &now)
	var s State
	if s.Allowed(now) {
		t.Fatal("started without a policy")
	}
	rev, err := c.Fetch(t.Context())
	if err != nil || !rev.Expires.Equal(now.Add(time.Minute)) {
		t.Fatal("lease not capped", err)
	}
	var active string
	apply := func(data []byte) error {
		if string(data) != "private policy" {
			return errors.New("private config error")
		}
		active = string(data)
		return nil
	}
	if err = s.Apply(rev, now, apply); err != nil || active != "private policy" || !s.Allowed(now) {
		t.Fatal("missing activation", err)
	}
	now = now.Add(time.Second)
	for _, bad := range []Revision{
		{InstallationID: "other", Version: 4, Configuration: rev.Configuration, Expires: rev.Expires},
		{InstallationID: "customer", Version: 2, Configuration: rev.Configuration, Expires: rev.Expires},
		{InstallationID: "customer", Version: 3, Configuration: []byte("changed"), Expires: rev.Expires},
		{InstallationID: "customer", Version: 4, Configuration: []byte("invalid"), Expires: rev.Expires},
		{InstallationID: "customer", Version: 4, Configuration: rev.Configuration, Expires: now},
	} {
		if err = s.Apply(bad, now, apply); err != ErrRevision || !s.SyncFailed || s.LastSync != epoch || s.Version != 3 || !s.Expires.Equal(rev.Expires) || !s.Allowed(now) {
			t.Fatal("bad activation", err)
		}
	}
	p.mu.Lock()
	p.offline = true
	p.mu.Unlock()
	if _, err = c.Fetch(t.Context()); err != ErrSync {
		t.Fatal("expected sanitized error", err)
	}
	s.Failed(now)
	now = rev.Expires
	if s.Allowed(now) || s.Status(now).Serving {
		t.Fatal("accepted at expiry")
	}
	p.mu.Lock()
	p.offline = false
	p.mu.Unlock()
	fresh, err := c.Fetch(t.Context())
	if err != nil || s.Apply(fresh, now, apply) != nil || !s.Allowed(now) || s.SyncFailed {
		t.Fatal("renewal failed", err)
	}
}

func TestFlushWaitsToSealUsageHour(t *testing.T) {
	t.Parallel()
	for _, skew := range []time.Duration{30 * time.Second, 5*time.Minute - time.Second} {
		t.Run(skew.String(), func(t *testing.T) {
			var now time.Time
			c, p := fixture(t, &now)
			var s State
			for _, u := range []Usage{{Input: 1, Output: 4, MicroUSD: 30}, {Input: 2, MicroUSD: 20}} {
				if err := s.Record(epoch.Add(-time.Minute), u); err != nil {
					t.Fatal(err)
				}
			}
			update := func(fn func(*State) error) error { return fn(&s) }
			flushAt := func(offset time.Duration, wantUsage, wantStatus int) {
				t.Helper()
				now = epoch.Add(offset)
				p.mu.Lock()
				p.cloudNow = now.Add(-skew)
				p.mu.Unlock()
				if err := c.Flush(t.Context(), update); err != nil {
					t.Fatalf("flush at %v: %v", offset, err)
				}
				p.mu.Lock()
				defer p.mu.Unlock()
				if len(p.sent) != wantUsage || p.statusReports != wantStatus || p.webhook != wantStatus {
					t.Fatalf("flush at %v sent %d usage events, %d Cloud status reports and %d webhook status reports, want %d, %d and %d", offset, len(p.sent), p.statusReports, p.webhook, wantUsage, wantStatus, wantStatus)
				}
				if len(s.Outbox) != 0 {
					t.Fatalf("flush at %v left %d outbox entries", offset, len(s.Outbox))
				}
			}
			flushAt(0, 0, 1)
			if err := s.Record(epoch.Add(30*time.Second), Usage{MicroUSD: 7}); err != nil {
				t.Fatal(err)
			}
			flushAt(59*time.Second, 0, 1)
			for minute := 1; minute < 5; minute++ {
				flushAt(time.Duration(minute)*time.Minute, 0, minute+1)
			}
			flushAt(5*time.Minute-time.Second, 0, 5)
			previousHour := epoch.Add(-time.Hour).Unix()
			if got := s.Windows[previousHour]; got != (Totals{Requests: 2, Input: 3, Output: 4, MicroUSD: 50}) {
				t.Fatalf("previous hour before the margin: %+v", got)
			}
			flushAt(5*time.Minute, 1, 6)
			flushAt(5*time.Minute+time.Second, 1, 6)
			if got := s.Windows[epoch.Unix()]; len(s.Windows) != 1 || got != (Totals{Requests: 1, MicroUSD: 7}) {
				t.Fatalf("remaining usage windows: %+v", s.Windows)
			}
		})
	}
}

func TestRestartBackoffAndReplay(t *testing.T) {
	t.Parallel()
	now := epoch
	c, p := fixture(t, &now)
	p.loseReceipt = true
	var s State
	for _, u := range []Usage{{Input: 1, Output: 4, MicroUSD: 30}, {Input: 2, MicroUSD: 20}, {Mock: true, MicroUSD: 900}} {
		if err := s.Record(now.Add(-time.Minute), u); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.Record(now, Usage{MicroUSD: 7}); err != nil {
		t.Fatal(err)
	}
	now = now.Add(5 * time.Minute)
	// Each transaction sees an independent copy as it would on another replica.
	update := func(fn func(*State) error) error {
		data, err := json.Marshal(s)
		if err != nil {
			return err
		}
		var next State
		if err = json.Unmarshal(data, &next); err != nil {
			return err
		}
		if err = fn(&next); err != nil {
			return err
		}
		s = next
		return nil
	}
	flush := func(want error) {
		t.Helper()
		if err := c.Flush(t.Context(), update); err != want {
			t.Fatalf("flush = %v, want %v", err, want)
		}
	}
	flush(ErrDelivery)
	if len(s.Outbox) != 1 || len(s.Windows) != 1 || s.Status(now).Pending != 1 {
		t.Fatal("window or acknowledgement error")
	}
	flush(nil)
	now = now.Add(time.Second)
	flush(ErrDelivery)
	status := s.Status(now)
	if status.Held != 1 || len(status.HeldIDs) != 1 || !strings.Contains(status.Disclosure, "UTC") {
		t.Fatal("expected held alert")
	}
	id := status.HeldIDs[0]
	now = now.Add(30 * time.Second)
	flush(nil)
	p.mu.Lock()
	p.loseReceipt = false
	p.mu.Unlock()
	if s.Replay(id) != nil || s.Replay(id) != ErrReplay {
		t.Fatal("expected one replay")
	}
	flush(nil)
	if s.Replay(id) != ErrReplay || len(s.Outbox) != 0 {
		t.Fatal("replayed acknowledged aggregate")
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if !slices.Equal(p.sent, []string{id, id, id}) || p.charges != 50 || p.webhook != 1 {
		t.Errorf("deliveries %v, charges %d, webhooks %d", p.sent, p.charges, p.webhook)
	}
}

func TestFlushDropsDisabledWebhookDeliveries(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name       string
		lastReport time.Time
		reportDue  bool
	}{
		{name: "status due", lastReport: epoch.Add(-time.Minute), reportDue: true},
		{name: "status throttled", lastReport: epoch},
	} {
		t.Run(tc.name, func(t *testing.T) {
			now := epoch
			configured, p := fixture(t, &now)
			cfg := configured.cfg
			cfg.WebhookURL = ""
			c, err := New(cfg)
			if err != nil {
				t.Fatal(err)
			}
			c.now = configured.now
			heldUsage := Delivery{ID: "held-usage", Hour: now.Add(-time.Hour).Unix(), Totals: Totals{Requests: 2}, Attempts: cfg.MaxAttempts, Held: true}
			pendingUsage := Delivery{ID: "pending-usage", Hour: now.Add(-time.Hour).Unix(), Totals: Totals{Requests: 1}, Attempts: 1, Next: now.Add(time.Minute)}
			s := State{InstallationID: cfg.InstallationID, LastReport: tc.lastReport, Outbox: map[string]Delivery{
				"pending-webhook": {ID: "pending-webhook", Webhook: true, Status: &Report{}},
				"held-webhook":    {ID: "held-webhook", Webhook: true, Status: &Report{}, Attempts: cfg.MaxAttempts, Held: true},
				heldUsage.ID:      heldUsage,
				pendingUsage.ID:   pendingUsage,
			}}
			if err := c.Flush(t.Context(), func(f func(*State) error) error { return f(&s) }); err != nil {
				t.Errorf("Flush returned %v", err)
			}
			if len(s.Outbox) != 2 || s.Outbox[heldUsage.ID] != heldUsage || s.Outbox[pendingUsage.ID] != pendingUsage {
				t.Errorf("outbox = %+v, want only the original Cloud usage entries", s.Outbox)
			}
			status := s.Status(now)
			if status.Held != 1 || !slices.Equal(status.HeldIDs, []string{heldUsage.ID}) || status.Pending != 1 {
				t.Errorf("status = %+v, want only the held and pending Cloud usage", status)
			}
			p.mu.Lock()
			defer p.mu.Unlock()
			if (p.status != nil) != tc.reportDue {
				t.Errorf("Cloud status = %v, want report due %t", p.status, tc.reportDue)
			}
			if p.status != nil && p.status.Held != 1 {
				t.Errorf("Cloud held count = %d, want 1", p.status.Held)
			}
		})
	}
}

func TestFlushKeepsConfiguredWebhookDeliveryReplayable(t *testing.T) {
	t.Parallel()
	now := epoch
	c, p := fixture(t, &now)
	held := Delivery{ID: "held-webhook", Webhook: true, Status: &Report{}, Attempts: c.cfg.MaxAttempts, Held: true}
	s := State{InstallationID: c.cfg.InstallationID, LastReport: now, Outbox: map[string]Delivery{held.ID: held}}
	update := func(f func(*State) error) error { return f(&s) }
	if err := c.Flush(t.Context(), update); err != nil {
		t.Fatal(err)
	}
	if got := s.Outbox[held.ID]; got != held {
		t.Fatalf("held webhook = %+v, want %+v", got, held)
	}
	if err := s.Replay(held.ID); err != nil {
		t.Fatal(err)
	}
	if err := c.Flush(t.Context(), update); err != nil {
		t.Fatal(err)
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.webhook != 1 || len(s.Outbox) != 0 {
		t.Errorf("replayed webhook deliveries = %d, outbox = %+v", p.webhook, s.Outbox)
	}
}

func TestLeaseAndOverflow(t *testing.T) {
	t.Parallel()
	var s State
	if s.Record(epoch, Usage{Input: -1}) != ErrUsage || s.Record(epoch, Usage{MicroUSD: math.MaxInt64}) != nil || s.Record(epoch, Usage{MicroUSD: 1}) != ErrUsage {
		t.Fatal("invalid usage")
	}
	now := epoch.Add(time.Hour + 5*time.Minute)
	s.LastReport = now
	s.seal(now, false)
	first, ok := s.claim(now, 2)
	if !ok {
		t.Fatal("no claim")
	}
	if _, ok = s.claim(now, 2); ok {
		t.Fatal("duplicate claim")
	}
	next, ok := s.claim(first.Next, 2)
	if !ok || next.ID != first.ID {
		t.Fatal("crashed sender not recovered")
	}
	s.finish(first, false, first.Next, 2)
	if s.Outbox[first.ID].Attempts != 2 {
		t.Fatal("stale completion overwrote new lease")
	}
	if _, ok = s.claim(next.Next, 2); ok || !s.Outbox[first.ID].Held {
		t.Fatal("retry limit ignored")
	}
}

func TestRequireExplicitSettings(t *testing.T) {
	t.Parallel()
	cfg := Config{Endpoint: "https://cloud.example", InstallationID: "test", Token: "installation-token", SigningKey: []byte(signing), MaxAttempts: 1, Validity: time.Second}
	for _, change := range []func(*Config){
		func(c *Config) { c.MaxAttempts = 0 },
		func(c *Config) { c.Validity = 0 },
		func(c *Config) { c.SigningKey = nil },
		func(c *Config) { c.Token = "" },
		func(c *Config) { c.Endpoint = "http://cloud.example" },
		func(c *Config) { c.WebhookURL = "https://user:pass@webhook.example" },
	} {
		invalid := cfg
		change(&invalid)
		if _, err := New(invalid); err != ErrConfig {
			t.Fatal("accepted invalid settings")
		}
	}
}

func TestConcurrentFlushAndInstallationBinding(t *testing.T) {
	t.Parallel()
	now := epoch
	c, p := fixture(t, &now)
	s := State{InstallationID: "other", Version: 1, LastSync: epoch, Expires: epoch.Add(time.Hour)}
	var lock sync.Mutex
	update := func(fn func(*State) error) error {
		lock.Lock()
		defer lock.Unlock()
		return fn(&s)
	}
	if c.Allowed(&s, now) || c.Flush(t.Context(), update) != ErrConfig {
		t.Fatal("unexpected installation binding")
	}
	s.InstallationID = c.cfg.InstallationID
	if !c.Allowed(&s, now) || c.Allowed(&s, now.Add(c.cfg.Validity)) {
		t.Fatal("local lease cap ignored")
	}
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			if err := c.Flush(t.Context(), update); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.webhook != 1 || len(s.Outbox) != 0 {
		t.Fatal("status claimed more than once or unacknowledged")
	}
}
