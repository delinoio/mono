// SPDX-License-Identifier: Apache-2.0

package monitor

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/delinoio/mono/oss-servers/gateway/schema"
	"go.opentelemetry.io/otel"
)

var now = time.Date(2026, time.December, 19, 13, 23, 0, 0, time.UTC)

const secret = "test-signing-secret-32-byte-fixture"

func setup(t *testing.T, rules ...Rule) *State {
	t.Helper()
	t.Setenv("WEBHOOKS", fmt.Sprintf(`[{"Workspace":"tenant","Name":"ops","URL":"https://hooks.example.test","Secret":%q}]`, secret))
	for i := range rules {
		rules[i].Destination = "ops"
		rules[i].MaxAttempts = 2
	}
	data, err := json.Marshal(Config{Rules: rules, Publish: []Publication{{Provider: "https://private.test", Model: "private-model", Label: "Assistant", Fields: []PublicField{"health", "incidents", "updated", "availability"}}}})
	if err != nil {
		t.Fatal(err)
	}
	var s State
	if _, err = s.Execute("tenant", "monitor.configure", data, now); err != nil {
		t.Fatal(err)
	}
	return &s
}

func TestAnomaly(t *testing.T) { //nolint:paralleltest // Not parallel: setup changes the process environment.
	for _, dim := range []Dimension{"workspace", "provider", "key", "model"} {
		for _, metric := range []Metric{"requests", "tokens", "cost", "error_rate"} {
			t.Run(string(dim+"/"+Dimension(metric)), func(t *testing.T) {
				s := setup(t, Rule{Name: "spending", Kind: Anomaly, Dimension: dim, Metric: metric, Threshold: 2})
				v := Sample{Workspace: "tenant", Provider: "upstream", Key: "keyid", Model: "model", Tokens: 2, MicroUSD: 3}
				// Only the matching UTC weekday and hour in this workspace can
				// contribute to the baseline. The average request count is 2.
				for week, n := range []int{1, 3} {
					for range n {
						s.Observe(v, now.AddDate(0, 0, -7*(week+1)))
					}
				}
				for range 10 {
					s.Observe(v, now.AddDate(0, 0, -8))
					s.Observe(v, now.AddDate(0, 0, -7).Add(time.Hour))
					other := v
					other.Workspace = "other"
					s.Observe(other, now.AddDate(0, 0, -7))
				}
				for range 6 {
					v.Failed = true
					s.Observe(v, now)
				}
				events := s.Workspaces["tenant"].Deliveries
				if len(events) != 1 {
					t.Fatalf("got %v", events)
				}
				e := events[0].Event
				baseline := map[Metric]float64{"requests": 2, "tokens": 4, "cost": 6, "error_rate": 0}[metric]
				observed := map[Metric]float64{"requests": 5, "tokens": 10, "cost": 15, "error_rate": 1}[metric]
				if e.Baseline != baseline || e.Observed != observed || !e.Start.Equal(now.Truncate(time.Hour)) || e.End.Sub(e.Start) != time.Hour ||
					e.Scope != map[Dimension]string{"workspace": "tenant", "provider": "upstream", "key": "keyid", "model": "model"}[dim] {
					t.Fatalf("unexpected event %+v", e)
				}
			})
		}
	}
}

func TestHealthIncidentRedaction(t *testing.T) { //nolint:paralleltest // Not parallel: setup changes the process environment.
	s := setup(t, Rule{Name: "down", Kind: Incident, Threshold: 2})
	v := Sample{Workspace: "tenant", Key: "private-key", Provider: "https://private.test", Model: "private-model", Failed: true, Mock: true, Tokens: 9000}
	s.Observe(v, now)
	v.Mock = false
	v.KeyFailure = true
	s.Observe(v, now)
	if s.Public(now)[0].Health != "unknown" {
		t.Fatal("key failure or mock degraded provider")
	}
	v.KeyFailure = false
	for i := range 3 {
		s.Observe(v, now.Add(time.Duration(i)*time.Second))
	}
	if len(s.Workspaces["tenant"].Deliveries) != 1 || s.Public(now)[0].Health != "degraded" {
		t.Fatal("missing or duplicate incident")
	}
	v.Failed = false
	recovery := now.Add(time.Minute)
	s.Observe(v, recovery)
	public := s.Public(recovery)
	row := public[0]
	if row.Health != "healthy" || row.Availability["2026-12-19"] != 25 || len(row.Incidents) != 1 || !row.Incidents[0].Started.Equal(now) || !row.Incidents[0].Recovered.Equal(recovery) {
		t.Fatalf("bad recovery %+v", row)
	}
	data, err := json.Marshal(public)
	if err != nil {
		t.Fatal(err)
	}
	for _, text := range []string{"tenant", "private", "Tokens", "9000", "Count", "Errors", "Key", "Provider", "Model", "RequestID", "https://"} {
		if bytes.Contains(data, []byte(text)) {
			t.Fatalf("public output contains %s", text)
		}
	}
	s.Workspaces["tenant"].Config.Publish[0].Fields = []PublicField{"health"}
	data, err = json.Marshal(s.Public(now.Add(2 * time.Hour)))
	if err != nil || string(data) != `[{"Label":"Assistant","Health":"stale"}]` {
		t.Fatalf("field selection %s %v", data, err)
	}
	private, err := s.Execute("tenant", "status.get", nil, now)
	if err != nil || len(private.([]Status)) != 1 {
		t.Fatal("missing private status")
	}
	s.Claim(now.AddDate(0, 0, 32))
	if s.Public(now.AddDate(0, 0, 32))[0].Health != "unknown" || len(s.Workspaces["tenant"].History) > 0 {
		t.Fatal("old telemetry still present")
	}
	if len(s.Workspaces["tenant"].Deliveries) != 1 {
		t.Fatal("purged unacknowledged delivery")
	}
}

func TestRejectInvalidConfigAndCrossWorkspace(t *testing.T) { //nolint:paralleltest // Not parallel: setup changes the process environment.
	s := setup(t)
	for _, input := range []string{
		`{"Publish":[{"Provider":"p","Model":"m","Label":"name","Fields":["key"]}]}`,
		`{"Publish":[{"Provider":"p","Model":"m","Label":"http://private","Fields":["health"]}]}`,
		`{"Rules":[{"Kind":"budget","Name":"b","Destination":"ops","Threshold":40}]}`,
		`{"Rules":[{"Kind":"anomaly","Name":"a","Destination":"ops","MaxAttempts":1,"Threshold":1}]}`,
		`{"Rules":[{"Kind":"budget","Name":"b","Destination":"other","MaxAttempts":1,"Threshold":40}]}`,
		`{"Unknown":""}`, `null`, `{}{}`,
	} {
		if _, err := s.Execute("tenant", "monitor.configure", []byte(input), now); err == nil {
			t.Fatalf("accepted %s", input)
		}
	}
	if len(s.Public(now)) != 1 {
		t.Fatal("changed active configuration")
	}
	if err := s.Stop("other", "ops", "run", 3, now); err == nil {
		t.Fatal("allowed another workspace's destination")
	}
}

func TestRuleDimensionAndMetricMustBeDeclared(t *testing.T) {
	kinds := []struct {
		kind      Kind
		dimension Dimension
		metric    Metric
		threshold float64
	}{
		{kind: Anomaly, dimension: ByWorkspace, metric: Requests, threshold: 2},
		{kind: Budget, threshold: 80},
		{kind: Incident, threshold: 2},
		{kind: Retirement, threshold: 2},
		{kind: PoolCapacity, threshold: 50},
		{kind: CredentialState, threshold: 2},
		{kind: Renewal, threshold: 2},
	}
	for _, test := range kinds {
		t.Run(string(test.kind), func(t *testing.T) {
			valid := Config{Rules: []Rule{{Name: "rule", Kind: test.kind, Dimension: test.dimension, Metric: test.metric, Threshold: test.threshold}}}
			for _, field := range []string{"Dimension", "Metric"} {
				t.Run(field, func(t *testing.T) {
					t.Setenv("WEBHOOKS", "[]")
					var s State
					raw, err := json.Marshal(valid)
					if err != nil {
						t.Fatal(err)
					}
					if _, err := s.Execute("tenant", "monitor.configure", raw, now); err != nil {
						t.Fatalf("configure valid rule: %v", err)
					}
					invalid := valid
					invalid.Rules = append([]Rule(nil), valid.Rules...)
					if field == "Dimension" {
						invalid.Rules[0].Dimension = "x"
					} else {
						invalid.Rules[0].Metric = "x"
					}
					raw, err = json.Marshal(invalid)
					if err != nil {
						t.Fatal(err)
					}
					_, err = s.Execute("tenant", "monitor.configure", raw, now)
					var inputErr *schema.Error
					if !errors.As(err, &inputErr) || inputErr.Field != "/Rules/0/"+field {
						t.Fatalf("configure accepted undeclared %s or returned the wrong path: %v", field, err)
					}
					result, err := s.Execute("tenant", "monitor.get", nil, now)
					if err != nil {
						t.Fatal(err)
					}
					got, ok := result.(struct {
						Config     Config
						Deliveries []Delivery
						Discarded  int
						Alerts     []Alert
					})
					if !ok || !slices.Equal(got.Config.Rules, valid.Rules) {
						t.Fatalf("invalid config changed stored rules: %#v", result)
					}
				})
			}
		})
	}
}

func TestInvalidMetricErrorListsOnlyRuleKindValues(t *testing.T) {
	t.Parallel()
	for _, test := range []struct {
		kind    Kind
		allowed []string
		forbid  string
	}{
		{kind: Anomaly, allowed: []string{"requests", "tokens", "cost", "error_rate"}, forbid: "depletion"},
		{kind: PoolCapacity, allowed: []string{"unavailable", "depletion"}, forbid: "requests"},
	} {
		t.Run(string(test.kind), func(t *testing.T) {
			err := (Config{Rules: []Rule{{Name: "rule", Kind: test.kind, Dimension: ByWorkspace, Metric: "x", Threshold: 2}}}).Validate("tenant")
			var inputErr *schema.Error
			if !errors.As(err, &inputErr) || inputErr.Field != "/Rules/0/Metric" {
				t.Fatalf("unexpected metric validation error: %v", err)
			}
			for _, value := range test.allowed {
				if !strings.Contains(inputErr.Message, value) {
					t.Errorf("metric error omits allowed value %q: %s", value, inputErr.Message)
				}
			}
			if strings.Contains(inputErr.Message, test.forbid) {
				t.Errorf("metric error lists disallowed value %q: %s", test.forbid, inputErr.Message)
			}
		})
	}
}

func TestBudgetRuleKeepsEmptyAndDeclaredMonitoringValues(t *testing.T) {
	t.Setenv("WEBHOOKS", "[]")
	for _, rule := range []Rule{
		{Name: "empty", Kind: Budget, Threshold: 80},
		{Name: "declared", Kind: Budget, Dimension: ByWorkspace, Metric: Requests, Threshold: 80},
	} {
		var s State
		raw, err := json.Marshal(Config{Rules: []Rule{rule}})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := s.Execute("tenant", "monitor.configure", raw, now); err != nil {
			t.Fatalf("configure %s rule: %v", rule.Name, err)
		}
		s.Notify("tenant", Budget, "workspace", 81, now)
		if alerts := recorded(t, &s, now); len(alerts) != 1 || alerts[0].Event.Rule != rule {
			t.Fatalf("unexpected alert for %s rule: %+v", rule.Name, alerts)
		}
	}
}

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestSignedDelivery(t *testing.T) { //nolint:paralleltest // Not parallel: setup changes the process environment.
	s := setup(t, Rule{Name: "limits", Kind: Budget, Threshold: 80}, Rule{Name: "retirement", Kind: Retirement, Threshold: 7})
	for i := range 2 {
		s.Notify("tenant", Budget, "weekly", 81, now.Add(time.Duration(i)*time.Second))
	}
	if len(s.Workspaces["tenant"].Deliveries) != 1 {
		t.Fatal("repeated threshold crossing")
	}
	j, ok := s.Claim(now)
	if !ok {
		t.Fatal("missing first attempt")
	}
	stamp := j.Event.ID
	raw, err := json.Marshal(s)
	if err != nil || bytes.Contains(raw, []byte(secret)) {
		t.Fatal("state serialization")
	}
	var restored State
	if err := json.Unmarshal(raw, &restored); err != nil {
		t.Fatal(err)
	}
	s = &restored
	if _, ok := s.Claim(now); ok {
		t.Fatal("overlapping lease")
	}
	s.Finish(j, false, now)
	if _, ok := s.Claim(now); ok {
		t.Fatal("no backoff")
	}
	next := now.Add(time.Second)
	second, ok := s.Claim(next)
	if !ok || second.Event.ID != stamp {
		t.Fatal("missing retry")
	}
	s.Finish(j, true, next)
	s.Finish(second, false, next)
	if _, ok := s.Claim(next.Add(time.Hour)); ok {
		t.Fatal("automatic retry after limit")
	}
	payload := []byte(fmt.Sprintf(`{"ID":%q}`, stamp))
	if _, err = s.Execute("other", "monitor.replay", payload, next); err == nil {
		t.Fatal("cross-tenant replay")
	}
	if _, err = s.Execute("tenant", "monitor.replay", payload, next); err != nil {
		t.Fatal(err)
	}
	replay, ok := s.Claim(next)
	if !ok || replay.Event.ID != stamp {
		t.Fatal("replay changed ID")
	}
	success := replay.send(context.Background(), roundTrip(func(r *http.Request) (*http.Response, error) {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Fatal(err)
		}
		mac := hmac.New(sha256.New, []byte(secret))
		mac.Write(body)
		if r.Header.Get("X-Delino-Gateway-Event-ID") != stamp || r.Header.Get("X-Delino-Gateway-Signature") != "sha256="+hex.EncodeToString(mac.Sum(nil)) || !bytes.Contains(body, []byte(stamp)) {
			t.Fatal("invalid webhook signature or identity")
		}
		return &http.Response{StatusCode: 204, Body: http.NoBody}, nil
	}))
	if !success {
		t.Fatal("failed delivery")
	}
	s.Finish(replay, true, next)
	if _, err = s.Execute("tenant", "monitor.replay", payload, next); err == nil {
		t.Fatal("replayed acknowledged event")
	}
	if _, ok = s.Claim(next.Add(time.Hour)); ok {
		t.Fatal("duplicate delivery")
	}
	s.Notify("tenant", Retirement, "model", 7, next)
	if j, ok = s.Claim(next); !ok || j.Event.Rule.Kind != Retirement {
		t.Fatal("missing retirement")
	}
}

func TestStopLease(t *testing.T) { //nolint:paralleltest // Not parallel: setup changes the process environment.
	s := setup(t)
	for i := range 2 {
		if err := s.Stop("tenant", "ops", "run", 1, now.Add(time.Duration(i)*time.Second)); err != nil {
			t.Fatal(err)
		}
	}
	if len(s.Workspaces["tenant"].Deliveries) != 1 {
		t.Fatal("duplicate stop")
	}
	if _, ok := s.Claim(now); !ok {
		t.Fatal("stop missing")
	}
	if _, ok := s.Claim(now.Add(time.Minute)); ok || !s.Workspaces["tenant"].Deliveries[0].Held {
		t.Fatal("expired last attempt did not enter hold")
	}
}

func TestTelemetry(t *testing.T) {
	var s State
	s.Observe(Sample{Workspace: "private", Key: "secret", Mock: true, Failed: true}, now)
	rec := httptest.NewRecorder()
	Metrics().ServeHTTP(rec, httptest.NewRequest("GET", "/metrics", nil))
	body := rec.Body.String()
	if !strings.Contains(body, `delino_gateway_errors_total{traffic="mock"}`) || strings.Contains(body, "private") || strings.Contains(body, "secret") {
		t.Fatal(body)
	}
	var spans bytes.Buffer
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/traces" {
			t.Errorf("path %q", r.URL.Path)
		}
		_, _ = io.Copy(&spans, r.Body)
		w.Header().Set("Content-Type", "application/x-protobuf")
		w.WriteHeader(200)
	}))
	t.Cleanup(srv.Close)
	for _, prefix := range []string{"OTEL_EXPORTER_OTLP_", "OTEL_EXPORTER_OTLP_TRACES_"} {
		for _, suffix := range []string{"COMPRESSION", "HEADERS", "PROTOCOL", "ENDPOINT", "TIMEOUT", "CERTIFICATE", "CLIENT_CERTIFICATE", "CLIENT_KEY"} {
			t.Setenv(prefix+suffix, "")
		}
	}
	t.Setenv("OTEL_TRACES_SAMPLER", "always_on")
	t.Setenv("OTEL_EXPORTER_OTLP_ENDPOINT", srv.URL)

	prior := otel.GetTracerProvider()
	defer otel.SetTracerProvider(prior)
	shutdown, err := Init(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	_, end := Start(t.Context(), "request-123")
	end()
	if err = shutdown(t.Context()); err != nil {
		t.Fatal(err)
	}
	srv.Close()
	if !strings.Contains(spans.String(), "request-123") {
		t.Fatal("no request correlation in OTLP trace")
	}
}

func TestOTLPDisabledAndInvalid(t *testing.T) {
	t.Setenv("OTEL_EXPORTER_OTLP_ENDPOINT", "")
	t.Setenv("OTEL_EXPORTER_OTLP_TRACES_ENDPOINT", "")
	shutdown, err := Init(t.Context())
	if err != nil || shutdown(t.Context()) != nil {
		t.Fatalf("disabled exporter %v", err)
	}
	t.Setenv("OTEL_EXPORTER_OTLP_ENDPOINT", "https://user:private@collector.example.org")
	if _, err = Init(t.Context()); err == nil || strings.Contains(err.Error(), "private") {
		t.Fatal("accepted credentials in URL or exposed secret")
	}
}

func TestWindowLatchRetention(t *testing.T) { //nolint:paralleltest // Not parallel: setup changes the process environment.
	s := setup(t, Rule{Name: "limits", Kind: Budget, Threshold: 80})
	w := s.Workspaces["tenant"]
	end := now.Add(time.Hour)
	s.NotifyUntil("tenant", Budget, "customer/daily/a", 90, end, now)
	s.NotifyUntil("tenant", Budget, "customer/daily/a", 95, end, now)
	s.NotifyUntil("tenant", Budget, "customer/daily/b", 10, end, now)
	if len(w.Deliveries) != 1 || len(w.Active) != 1 || !w.Ends["limits:customer/daily/a"].Equal(end) {
		t.Fatal("window latch", w.Deliveries, w.Active, w.Ends)
	}
	// The latch survives late settlements within the retention period.
	w.purge(end.Add(29 * 24 * time.Hour))
	if !w.Active["limits:customer/daily/a"] {
		t.Fatal("purged a retained window latch")
	}
	w.purge(end.Add(31 * 24 * time.Hour))
	if len(w.Active) != 0 || len(w.Ends) != 0 {
		t.Fatal("kept an expired window latch", w.Active, w.Ends)
	}
}

func TestConfigurePreservesUnchangedAlertLatches(t *testing.T) {
	t.Setenv("WEBHOOKS", fmt.Sprintf(`[{"Workspace":"tenant","Name":"ops","URL":"https://hooks.example.test","Secret":%q}]`, secret))
	for _, mode := range []string{"record only", "webhook"} {
		t.Run(mode, func(t *testing.T) {
			var s State
			rules := []Rule{
				{Name: "annual", Kind: Budget, Threshold: 80},
				{Name: "annual retirement", Kind: Retirement, Threshold: 7},
				{Name: "renewal", Kind: Renewal, Threshold: 3},
			}
			if mode == "webhook" {
				for i := range rules {
					rules[i].Destination = "ops"
					rules[i].MaxAttempts = 2
				}
			}
			at := now
			configure := func(cfg Config) {
				t.Helper()
				raw, err := json.Marshal(cfg)
				if err != nil {
					t.Fatal(err)
				}
				if _, err := s.Execute("tenant", "monitor.configure", raw, at); err != nil {
					t.Fatal(err)
				}
			}
			configure(Config{Rules: rules})
			w := s.Workspaces["tenant"]
			scope := "workspace/daily/2026-12-19T00:00:00Z"
			budgetKey := "annual:" + scope
			end := now.Add(8 * time.Hour)
			due := now.Add(24 * time.Hour)
			evaluate := func() {
				at = at.Add(time.Minute)
				s.NotifyUntil("tenant", Budget, scope, 90, end, at)
				s.Notify("tenant", Retirement, "fixture/model", 2, at)
				s.NotifyDays("tenant", Renewal, "plan", due, at)
			}
			alerts := func() []Event {
				t.Helper()
				if mode == "webhook" {
					if len(w.Alerts) != 0 {
						t.Fatal("webhook rule also recorded an alert")
					}
					return deliverAll(&s, at)
				}
				if len(w.Deliveries) != 0 {
					t.Fatal("record-only rule queued a delivery")
				}
				var events []Event
				for _, a := range w.Alerts {
					if a.Recorded.Equal(at) {
						events = append(events, a.Event)
					}
				}
				return events
			}
			expect := func(want ...Kind) {
				t.Helper()
				var got []Kind
				for _, e := range alerts() {
					got = append(got, e.Rule.Kind)
				}
				if !slices.Equal(got, want) {
					t.Fatalf("events at %v = %v, want %v", at, got, want)
				}
			}
			evaluate()
			expect(Budget, Retirement, Renewal)

			reordered := []Rule{rules[2], rules[0], rules[1], {Name: "outage", Kind: Incident, Threshold: 2}}
			published := []Publication{{Provider: "fixture", Model: "model", Label: "Fixture", Fields: []PublicField{"health"}}}
			for _, cfg := range []Config{{Rules: rules}, {Rules: reordered}, {Rules: reordered, Publish: published}} {
				configure(cfg)
				if len(w.Active) != 3 || len(w.Ends) != 2 || !w.Ends[budgetKey].Equal(end) ||
					!w.Ends["renewal:plan/"+due.Format(time.DateOnly)].Equal(due) {
					t.Fatalf("lost alert state after reconfiguration: %v, %v", w.Active, w.Ends)
				}
				evaluate()
				expect()
			}

			changed := slices.Clone(rules)
			changed[0].Threshold = 85
			configure(Config{Rules: changed[:2]})
			if len(w.Active) != 1 || len(w.Ends) != 0 {
				t.Fatalf("kept state for a changed or removed rule: %v, %v", w.Active, w.Ends)
			}
			evaluate()
			expect(Budget)

			configure(Config{Rules: changed})
			evaluate()
			expect(Renewal)

			s.Notify("tenant", Retirement, "fixture/model", 9, at)
			evaluate()
			expect(Retirement)
		})
	}
}

// incidentIDs returns the event IDs of the incident deliveries for a scope.
func incidentIDs(s *State, scope string) []string {
	var ids []string
	for _, d := range s.Workspaces["tenant"].Deliveries {
		if d.Event.Scope == scope {
			ids = append(ids, d.Event.ID)
		}
	}
	return ids
}

// deliverAll acknowledges every due delivery and returns the sent events.
func deliverAll(s *State, at time.Time) []Event {
	var events []Event
	for {
		j, ok := s.Claim(at)
		if !ok {
			return events
		}
		events = append(events, j.Event)
		s.Finish(j, true, at)
	}
}

func openIncident(t *testing.T) (*State, Sample) {
	t.Helper()
	s := setup(t, Rule{Name: "down", Kind: Incident, Threshold: 2})
	v := Sample{Workspace: "tenant", Provider: "upstream", Model: "m", Failed: true}
	s.Observe(v, now)
	s.Observe(v, now.Add(time.Second))
	return s, v
}

func TestOpenIncidentAnnouncedOnce(t *testing.T) { //nolint:paralleltest // Not parallel: openIncident changes the process environment.
	s, v := openIncident(t)
	acknowledged := now.Add(3 * time.Minute)
	first := deliverAll(s, acknowledged)
	if len(first) != 1 {
		t.Fatal("missing incident", first)
	}
	later := []time.Duration{30 * 24 * time.Hour, 30*24*time.Hour + time.Hour}
	for hour := time.Hour; hour <= 31*24*time.Hour; hour += time.Hour {
		later = append(later, hour)
	}
	slices.Sort(later)
	for _, after := range later {
		at := acknowledged.Add(after)
		s.Observe(v, at)
		// The state is durable JSON between two passes.
		raw, err := json.Marshal(s)
		if err != nil {
			t.Fatal(err)
		}
		s = &State{}
		if err := json.Unmarshal(raw, s); err != nil {
			t.Fatal(err)
		}
		if sent := deliverAll(s, at); len(sent) != 0 {
			t.Fatal("announced the open incident again after", after, sent)
		}
	}
	if ids := incidentIDs(s, "upstream/m"); len(ids) != 0 {
		t.Fatal("kept or recreated the acknowledged delivery", ids)
	}

	// Another model has its own incident.
	other := v
	other.Model = "n"
	at := acknowledged.Add(32 * 24 * time.Hour)
	s.Observe(other, at)
	s.Observe(other, at)
	s.Observe(v, at)
	if sent := deliverAll(s, at); len(sent) != 1 || sent[0].Scope != "upstream/n" {
		t.Fatal("separate scope", sent)
	}

	// A failure after a recovery is a new incident.
	v.Failed = false
	s.Observe(v, at.Add(time.Minute))
	v.Failed = true
	reopened := at.Add(2 * time.Hour)
	for i := range 3 {
		s.Observe(v, reopened.Add(time.Duration(i)*time.Second))
	}
	sent := deliverAll(s, reopened.Add(time.Minute))
	if len(sent) != 1 || sent[0].Scope != "upstream/m" || !sent[0].Start.Equal(reopened) || sent[0].ID == first[0].ID {
		t.Fatal("reopened incident", sent)
	}
	// Only the open incidents of m and n stay announced.
	s.Claim(reopened.Add(2 * time.Hour))
	if got := s.Workspaces["tenant"].Announced; len(got) != 2 {
		t.Fatal("kept the announcement of a recovered incident", got)
	}
}

func TestPurgeDoesNotReconstructAnnouncements(t *testing.T) { //nolint:paralleltest // Not parallel: openIncident changes the process environment.
	s, _ := openIncident(t)
	acknowledged := now.Add(time.Minute)
	if len(deliverAll(s, acknowledged)) != 1 {
		t.Fatal("missing incident")
	}
	w := s.Workspaces["tenant"]
	w.Announced = nil
	w.purge(acknowledged.Add(time.Hour))
	if len(w.Announced) != 0 {
		t.Fatal("inferred an announcement during purge")
	}
}

func TestPendingDeliveryKeepsID(t *testing.T) { //nolint:paralleltest // Not parallel: openIncident changes the process environment.
	s, v := openIncident(t)
	ids := incidentIDs(s, "upstream/m")
	at := now.Add(31 * 24 * time.Hour)
	s.Observe(v, at)
	sent := deliverAll(s, at)
	if len(sent) != 1 || len(ids) != 1 || sent[0].ID != ids[0] {
		t.Fatal("lost or replaced the pending delivery", ids, sent)
	}
}

// view is the delivery part of the monitor.get result.
func view(t *testing.T, s *State) (deliveries []Delivery, discarded int) {
	t.Helper()
	result, err := s.Execute("tenant", "monitor.get", nil, now)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(result)
	if err != nil {
		t.Fatal(err)
	}
	var out struct {
		Deliveries []Delivery
		Discarded  int
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatal(err)
	}
	return out.Deliveries, out.Discarded
}

func failAll(s *State, at time.Time) {
	for {
		j, ok := s.Claim(at)
		if !ok {
			return
		}
		s.Finish(j, false, at)
	}
}

func TestHeldDeliveryRetention(t *testing.T) { //nolint:paralleltest // Not parallel: setup changes the process environment.
	s := setup(t, Rule{Name: "limits", Kind: Budget, Threshold: 80})
	s.Notify("tenant", Budget, "acknowledged", 90, now)
	deliverAll(s, now)
	s.Notify("tenant", Budget, "replayed", 90, now)
	s.Notify("tenant", Budget, "expired", 90, now)
	failAll(s, now)
	held := now.Add(time.Second)
	failAll(s, held)
	s.Notify("tenant", Budget, "pending", 90, held)
	deliveries, discarded := view(t, s)
	if len(deliveries) != 4 || discarded != 0 || !deliveries[1].Held || !deliveries[1].HeldAt.Equal(held) {
		t.Fatal("hold", deliveries, discarded)
	}

	// The retention ends for the acknowledged record only.
	w := s.Workspaces["tenant"]
	w.purge(held.Add(latchRetention))
	if deliveries, discarded = view(t, s); len(deliveries) != 3 || discarded != 0 {
		t.Fatal("retained records", deliveries, discarded)
	}

	// A record in the retention period can be replayed. A replay ends the hold.
	payload := []byte(fmt.Sprintf(`{"ID":%q}`, deliveries[0].Event.ID))
	if _, err := s.Execute("tenant", "monitor.replay", payload, held.Add(latchRetention)); err != nil {
		t.Fatal(err)
	}
	if !w.Deliveries[0].HeldAt.IsZero() {
		t.Fatal("kept the hold time after a replay")
	}

	// The pending records stay, however old they are.
	later := held.Add(latchRetention + 2*time.Hour)
	w.purge(later)
	deliveries, discarded = view(t, s)
	if len(deliveries) != 2 || discarded != 1 || deliveries[0].Event.Scope != "replayed" || deliveries[1].Event.Scope != "pending" {
		t.Fatal("discard", deliveries, discarded)
	}
	w.purge(later.Add(365 * 24 * time.Hour))
	if deliveries, discarded = view(t, s); len(deliveries) != 2 || discarded != 1 {
		t.Fatal("discarded a pending delivery", deliveries, discarded)
	}
}

func TestHeldDeliveryWithoutHoldTime(t *testing.T) { //nolint:paralleltest // Not parallel: setup changes the process environment.
	s := setup(t, Rule{Name: "limits", Kind: Budget, Threshold: 80})
	s.Notify("tenant", Budget, "old", 90, now)
	w := s.Workspaces["tenant"]
	d := &w.Deliveries[0]
	d.Held = true
	if s.ValidState() {
		t.Fatal("accepted a held delivery without its hold time")
	}
	d.HeldAt = now
	if !s.ValidState() {
		t.Fatal("rejected a complete held delivery")
	}
}

func TestDiscardedIncidentNotAnnouncedAgain(t *testing.T) { //nolint:paralleltest // Not parallel: openIncident changes the process environment.
	s, v := openIncident(t)
	failAll(s, now.Add(time.Minute))
	failAll(s, now.Add(2*time.Minute))
	if deliveries, _ := view(t, s); len(deliveries) != 1 || !deliveries[0].Held {
		t.Fatal("not held", deliveries)
	}
	at := now.Add(31 * 24 * time.Hour)
	s.Observe(v, at)
	if deliveries, discarded := view(t, s); len(deliveries) != 0 || discarded != 1 {
		t.Fatal("announced the incident again after the discard", deliveries, discarded)
	}
}

func TestPublicLabelsAcrossWorkspaces(t *testing.T) { //nolint:paralleltest // Not parallel: setup changes the process environment.
	s := setup(t)
	configure := func(workspace string, labels ...string) error {
		var cfg Config
		for _, label := range labels {
			cfg.Publish = append(cfg.Publish, Publication{Provider: "p", Model: label, Label: label, Fields: []PublicField{PublicHealth}})
		}
		raw, err := json.Marshal(cfg)
		if err != nil {
			t.Fatal(err)
		}
		_, err = s.Execute(workspace, "monitor.configure", raw, now)
		return err
	}
	published := func() string {
		var labels []string
		for _, row := range s.Public(now) {
			labels = append(labels, row.Label)
		}
		return strings.Join(labels, ",")
	}

	// setup publishes "Assistant" for the workspace "tenant".
	err := configure("second", "Search", "Assistant")
	var rejected *schema.Error
	if !errors.As(err, &rejected) || rejected.Field != "/Publish/1/Label" || strings.Contains(rejected.Message+rejected.Hint, "tenant") {
		t.Fatal("shared label", err)
	}
	if published() != "Assistant" {
		t.Fatal("a rejected configuration changed the page", published())
	}
	if err := configure("second", "Search"); err != nil {
		t.Fatal(err)
	}
	if published() != "Assistant,Search" {
		t.Fatal("unique labels", published())
	}

	if !s.ValidState() {
		t.Fatal("rejected unique labels")
	}
	s.workspace("second").Config.Publish[0].Label = "Assistant"
	if s.ValidState() {
		t.Fatal("accepted duplicate labels")
	}
	if err := configure("second", "Assistant", "Images"); err == nil {
		t.Fatal("retained a duplicate label")
	}
	if err := configure("second", "Images"); err != nil {
		t.Fatal(err)
	}
	if !s.ValidState() || published() != "Assistant,Images" {
		t.Fatal("did not restore unique labels")
	}
	if err := configure("second", "Assistant"); err == nil {
		t.Fatal("accepted a shared label again")
	}
}
