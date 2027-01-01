// SPDX-License-Identifier: Apache-2.0

package gateway

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/delinoio/mono/oss-servers/gateway/hybrid"
	"github.com/delinoio/mono/oss-servers/gateway/keys"
	"github.com/delinoio/mono/oss-servers/gateway/ledger"
	"github.com/delinoio/mono/oss-servers/gateway/metering"
	"github.com/delinoio/mono/oss-servers/gateway/monitor"
	"github.com/delinoio/mono/oss-servers/gateway/native"
	"github.com/delinoio/mono/oss-servers/gateway/privacy"
	"github.com/delinoio/mono/oss-servers/gateway/resources"
	"github.com/delinoio/mono/oss-servers/gateway/routing"
	"github.com/delinoio/mono/oss-servers/gateway/store"
	"github.com/jackc/pgx/v5"
)

type settlementFixture struct {
	g         gateway
	s         state
	now       time.Time
	a         keys.Access
	req       routing.Request
	c         routing.Candidate
	p         metering.Price
	quote     metering.Quote
	retention privacy.Request
}

func newSettlement(t *testing.T) *settlementFixture {
	t.Helper()
	now := time.Unix(1800000000, 0).UTC()
	f := &settlementFixture{
		g: gateway{cloud: &hybrid.Client{}}, now: now,
		a:         keys.Access{Workspace: "ws", KeyID: "virtual", Owner: "owner", RunID: "run"},
		req:       routing.Request{Workspace: "ws", Key: "virtual", Model: "alias", Session: "agent"},
		c:         routing.Candidate{Provider: "provider", Model: "model", Key: "credential", Account: "provider/account"},
		p:         metering.Price{InputUSD: "0.000001", OutputUSD: "0.000002"},
		quote:     metering.Quote{Usage: metering.Usage{Input: 1, Output: 2}, Expected: 5, Maximum: 201, Known: true},
		retention: privacy.Request{Workspace: "ws", Key: "virtual", ID: "request", Method: "POST", Path: "/v1/chat/completions", Idempotency: "idempotency-secret", Body: []byte("secret prompt"), Secret: make([]byte, 32), Partition: "issued", Model: "model", Version: "v1", Provider: "provider"},
	}
	if _, err := f.s.Privacy.Claim(f.retention, now); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.Ledger.Admit(ledger.Request{ID: "request", Workspace: "ws", Candidates: []ledger.Candidate{{Account: f.c.Account, Cost: 5, Tokens: 3, Scopes: []ledger.Scope{{ID: "ws", Limits: ledger.Limits{Budget: 6}}, {ID: "virtual"}}}}}, now); err != nil {
		t.Fatal(err)
	}
	f.s.Requests = map[string]*trace{"request": {ID: "request", Workspace: "ws", Key: "virtual", Run: "run", Alias: "alias", Status: "running", At: now.Add(-2 * time.Second), Attempts: []attempt{{Provider: "provider", Key: "credential", At: now.Add(-time.Second)}}}}
	f.s.Keys.Runs = map[string]*keys.Run{"run": {ID: "run", ParentID: "parent", Workspace: "ws", KeyID: "virtual"}, "parent": {ID: "parent", Workspace: "ws", KeyID: "virtual"}}
	return f
}

func (f *settlementFixture) finish(res native.Result) error {
	return f.g.finishAttempt(&f.s, "request", f.a, f.req, f.c, f.p, f.quote, res, f.retention, resources.Request{}, map[string]string{"\x00customer": "customer", "project": "team"}, f.now)
}
func TestSettlementActualAndOverspend(t *testing.T) {
	t.Parallel()
	f := newSettlement(t)
	f.s.Requests["request"].Shadow = true
	res := native.Result{Status: 200, First: time.Millisecond, Body: []byte(`{"content":"secret result","usage":{"input_tokens":2,"output_tokens":3}}`)}
	if err := f.finish(res); err != nil {
		t.Fatal(err)
	}
	if err := f.finish(res); !errors.Is(err, ledger.ErrInactive) {
		t.Fatal(err)
	}
	r := f.s.Usage.Records["ws"]["request"]
	if !r.Shadow || r.MicroUSD != 8 || r.Customer != "customer" || len(r.Tags) != 1 || r.Basis != metering.RateCard {
		t.Fatal(r)
	}
	tr := f.s.Requests["request"]
	if tr.DurationMS != 2000 || tr.FirstMS != 1001 || tr.TokensPerSecond != 3 || tr.Status != "completed" || tr.Estimated != 5 || tr.Maximum != 201 {
		t.Fatal(tr)
	}
	for _, a := range f.s.Ledger.Accounts {
		if a.Used != 8 || a.Reserved != 0 || a.Running != 0 || a.Tokens != 5 {
			t.Fatal(a)
		}
	}
	if len(f.s.Ledger.Alerts) != 1 || f.s.Ledger.Alerts[0].Kind != ledger.Overage {
		t.Fatal(f.s.Ledger.Alerts)
	}
	if len(f.s.Routing.Sessions) != 1 || f.s.Keys.Runs["parent"].Usage.MicroUSD != 8 || f.s.Hybrid.Windows[f.now.Truncate(time.Hour).Unix()].MicroUSD != 8 {
		t.Fatal("missing attribution")
	}
	raw, err := json.Marshal(f.s)
	if err != nil || bytes.Contains(raw, []byte("secret")) {
		t.Fatal("raw content persisted", err)
	}
}

// Without parseable usage, a single embedContent request settles at its
// estimate, which counts the top-level content and title.
func TestSettlementGeminiEmbedContentEstimate(t *testing.T) {
	t.Parallel()
	f := newSettlement(t)
	f.quote = metering.Estimate([]byte(`{"model":"models/code","content":{"parts":[{"text":"abcdefgh"}]},"title":"abcd"}`), 0, f.p)
	if err := f.finish(native.Result{Status: 200, Body: []byte(`{"embedding":{"values":[0.1,0.2,0.3]}}`)}); err != nil {
		t.Fatal(err)
	}
	r := f.s.Usage.Records["ws"]["request"]
	if r.Basis != metering.EstimateOnly || r.Usage.Input != 3 || r.MicroUSD != 3 {
		t.Fatalf("%+v", r)
	}
	for _, a := range f.s.Ledger.Accounts {
		if a.Used != 3 || a.Reserved != 0 {
			t.Fatalf("%+v", a)
		}
	}
}

func TestManagementReconciliationEligibility(t *testing.T) {
	t.Parallel()
	for _, test := range []struct {
		name     string
		price    metering.Price
		result   native.Result
		basis    metering.Basis
		noHold   bool
		eligible bool
	}{
		{name: "provider", result: native.Result{Status: 200, Body: []byte(`{"usage":{"cost":0.000004}}`)}, basis: metering.Reported},
		{name: "free", price: metering.Price{Free: true}, result: native.Result{Status: 200}, basis: metering.Free},
		{name: "estimated", price: metering.Price{InputUSD: "0.000001", OutputUSD: "0.000001"}, result: native.Result{Status: 200}, basis: metering.EstimateOnly},
		{name: "unpriced", result: native.Result{Status: 200}, basis: metering.Unknown, eligible: true},
		{name: "unpriced with no hold", result: native.Result{Status: 200}, basis: metering.Unknown, noHold: true},
		{name: "uncertain free", price: metering.Price{Free: true}, result: native.Result{Status: 504, Uncertain: true}, basis: metering.Free, eligible: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			f := newSettlement(t)
			f.p = test.price
			if err := f.finish(test.result); err != nil {
				t.Fatal(err)
			}
			if record := f.s.Usage.Records["ws"]["request"]; record.Basis != test.basis {
				t.Fatalf("basis = %q, want %q", record.Basis, test.basis)
			}
			if test.noHold {
				delete(f.s.Ledger.Active, "request")
			}
			for action, input := range map[string]string{
				"request.get":  `{"ID":"request"}`,
				"request.list": `{}`,
				"usage.list":   `{"Provider":"provider"}`,
			} {
				out, err := f.g.dispatchManagement(&f.s, "owner", "ws", action, json.RawMessage(input), preparation{}, f.now)
				if err != nil {
					t.Fatal(err)
				}
				if action == "request.get" {
					out = []any{out}
				}
				encoded, err := json.Marshal(out)
				if err != nil {
					t.Fatal(err)
				}
				var rows []struct {
					ID                     string
					ReconciliationEligible *bool
				}
				if err := json.Unmarshal(encoded, &rows); err != nil {
					t.Fatal(err)
				}
				if len(rows) != 1 || rows[0].ID != "request" || rows[0].ReconciliationEligible == nil || *rows[0].ReconciliationEligible != test.eligible {
					t.Fatalf("%s: got %s, want request with eligibility %t", action, encoded, test.eligible)
				}
			}
		})
	}
}

func TestMissingAttributionKeepsReservation(t *testing.T) {
	t.Parallel()
	f := newSettlement(t)
	f.s.Requests["request"].Unsettled = true
	if err := f.s.Ledger.Uncertain("request"); err != nil {
		t.Fatal(err)
	}
	if _, err := f.g.reconcile(&f.s, "ws", json.RawMessage(`{"ID":"request","ChargeUSD":"0"}`), f.now); !errors.Is(err, errDenied) || !f.s.Ledger.Active["request"].Uncertain || len(f.s.Usage.Records["ws"]) != 0 {
		t.Fatal("reconciled without attribution", err)
	}
}

func TestSettlementUncertainAndReconcile(t *testing.T) {
	t.Parallel()
	for _, test := range []string{"uncertain", "unpriced", "lost", "blocked"} {
		t.Run(test, func(t *testing.T) {
			f := newSettlement(t)
			switch test {
			case "lost":
				// Simulate recovery using only durable state, without a credential lookup.
				f.s.Attribution = map[string]attribution{"request": {Price: f.p}}
				raw, err := json.Marshal(f.s.Ledger)
				if err != nil {
					t.Fatal(err)
				}
				f.s.Ledger = ledger.State{}
				if err := json.Unmarshal(raw, &f.s.Ledger); err != nil {
					t.Fatal(err)
				}
				tr := f.s.Requests["request"]
				tr.Status = "uncertain"
				tr.Unsettled = true
				if err := f.s.Ledger.Uncertain("request"); err != nil {
					t.Fatal(err)
				}
			case "unpriced":
				f.p = metering.Price{}
				if err := f.finish(native.Result{Status: 200}); err != nil {
					t.Fatal(err)
				}
			case "blocked":
				if err := f.finish(native.Result{Status: 403, Code: "policy_denied"}); err != nil {
					t.Fatal(err)
				}
			default:
				if err := f.finish(native.Result{Status: 504, Code: "timeout", Uncertain: true}); err != nil {
					t.Fatal(err)
				}
			}
			a := f.s.Ledger.Accounts["ws"]
			if !f.s.Requests["request"].Unsettled || a.Running != 0 || a.Reserved != 5 || len(f.s.Hybrid.Windows) != 0 {
				t.Fatal(a)
			}
			input := json.RawMessage(`{"ID":"request","ChargeUSD":"0.000009","Input":4,"Output":2}`)
			if _, err := f.g.reconcile(&f.s, "other", input, f.now); !errors.Is(err, errDenied) {
				t.Fatal(err)
			}
			if _, err := f.g.reconcile(&f.s, "ws", json.RawMessage(`{"ID":"request","ChargeUSD":"-1"}`), f.now); !errors.Is(err, errInvalid) {
				t.Fatal(err)
			}
			if _, err := f.g.reconcile(&f.s, "ws", input, f.now); err != nil {
				t.Fatal(err)
			}
			if _, err := f.g.reconcile(&f.s, "ws", input, f.now); !errors.Is(err, errDenied) {
				t.Fatal(err)
			}
			if got := f.s.Usage.Records["ws"]["request"].Account; got != f.c.Account {
				t.Fatalf("account = %q", got)
			}
			if a.Running != 0 || a.Reserved != 0 || a.Used != 9 || a.Tokens != 6 || f.s.Usage.Records["ws"]["request"].Basis != metering.Reported || f.s.Keys.Runs["parent"].Usage.MicroUSD != 9 {
				t.Fatal(a)
			}
			if v, err := f.s.Privacy.Claim(f.retention, f.now); err != nil || v.Status != privacy.Unavailable {
				t.Fatal(v, err)
			}
		})
	}
}

func TestSettlementExclusionsAndRetention(t *testing.T) {
	t.Parallel()
	for _, test := range []string{"mock", "rejected", "cache", "stream", "job"} {
		t.Run(test, func(t *testing.T) {
			f := newSettlement(t)
			cfg := &f.s.space("ws").Config
			cfg.StoreResults = true
			cfg.CacheSeconds = 30
			f.retention.AllowStore = true
			f.retention.CacheTTL = time.Minute
			result := native.Result{Status: 200, Body: []byte(`{"id":"job"}`)}
			switch test {
			case "mock":
				f.s.Requests["request"].Mock = true
				f.c.Mock = true
			case "rejected":
				result = native.Result{Status: 429, Code: "rate_limit"}
			case "stream":
				result.Header = http.Header{"Content-Type": {"text/event-stream"}}
			case "job":
				f.retention.Path = "/v1/batches"
				f.retention.Idempotency = "batch-id"
				if _, err := f.s.Privacy.Claim(f.retention, f.now); err != nil {
					t.Fatal(err)
				}
				f.s.Resources.Records = map[string]resources.Record{"job": {Workspace: "ws", Key: "virtual", Kind: resources.Batch}}
			}
			if err := f.finish(result); err != nil {
				t.Fatal(err)
			}
			switch test {
			case "mock", "rejected":
				if len(f.s.Usage.Records) != 0 || len(f.s.Hybrid.Windows) != 0 || f.s.Ledger.Accounts["ws"].Used != 0 {
					t.Fatal("billed test or rejected work")
				}
			case "cache":
				if b, ok := f.s.Privacy.Lookup(f.retention, f.now); !ok || !bytes.Equal(b, result.Body) {
					t.Fatal("missing filtered body")
				}
				if _, ok := f.s.Privacy.Lookup(f.retention, f.now.Add(31*time.Second)); ok {
					t.Fatal("retained too long")
				}
				if f.s.Usage.Records["ws"]["request"].Basis != metering.EstimateOnly {
					t.Fatal("expected estimate")
				}
			case "stream":
				if len(f.s.Privacy.Results) > 0 {
					t.Fatal("cached a stream")
				}
			case "job":
				if v, err := f.s.Privacy.Claim(f.retention, f.now); err != nil || v.JobID != "job" {
					t.Fatal(v, err)
				}
			}
		})
	}
}

func TestSettlementPostgres(t *testing.T) {
	t.Parallel()
	url := os.Getenv("DELINO_GATEWAY_TEST_DATABASE_URL")
	if url == "" {
		t.Skip("requires isolated PostgreSQL")
	}
	f := newSettlement(t)
	ctx := context.Background()
	name := newID()
	db, err := store.Open[state](ctx, url, name, make([]byte, 32))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	cleanup, err := pgx.Connect(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	defer cleanup.Close(ctx)
	defer cleanup.Exec(ctx, "DELETE FROM delino_gateway_state WHERE installation=$1", name)
	f.g.db = db
	if err := db.Update(ctx, func(s *state) error { *s = f.s; return nil }); err != nil {
		t.Fatal(err)
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	var wg sync.WaitGroup
	errs := make(chan error, 2)
	for range 2 {
		wg.Go(func() {
			_, err := f.g.settle(cancelled, &call{id: "request", retention: f.retention}, f.a, f.req, f.c, f.p, f.quote, native.Result{Status: 200}, resources.Request{}, f.now)
			errs <- err
		})
	}
	wg.Wait()
	a, b := <-errs, <-errs
	if !(a == nil && errors.Is(b, ledger.ErrInactive) || b == nil && errors.Is(a, ledger.ErrInactive)) {
		t.Fatal(a, b)
	}
	if err := db.View(ctx, func(s *state) error {
		if s.Ledger.Accounts["ws"].Used != 5 || s.Keys.Runs["parent"].Usage.Requests != 1 || s.Hybrid.Windows[f.now.Truncate(time.Hour).Unix()].Requests != 1 {
			t.Fatal("settlement duplicated")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func TestSettlementMediaAndManagedRetention(t *testing.T) {
	t.Parallel()
	f := newSettlement(t)
	f.quote.Images = 1
	f.p.ImageUSD = "0.000002"
	f.retention.AllowStore = true
	f.retention.CacheTTL = time.Minute
	cfg := &f.s.space("ws").Config
	cfg.StoreResults = true
	cfg.CacheSeconds = 30
	res := native.Result{Status: 200, Body: []byte(`{"usage":{"input_tokens":1,"output_tokens":2}}`)}
	if err := f.g.finishAttempt(&f.s, "request", f.a, f.req, f.c, f.p, f.quote, res, f.retention, resources.Request{Managed: true}, nil, f.now); err != nil {
		t.Fatal(err)
	}
	if f.s.Ledger.Accounts["ws"].Used != 7 || len(f.s.Privacy.Results) != 0 {
		t.Fatal("incorrect media settlement or retained a managed response")
	}
}

func TestBudgetMonitoringWithoutLedgerThresholds(t *testing.T) {
	t.Parallel()
	f := newSettlement(t)
	w := &monitor.Workspace{Config: monitor.Config{Rules: []monitor.Rule{{Name: "spend", Kind: monitor.Budget, Threshold: 80, Destination: "ops", MaxAttempts: 1}}}, Active: map[string]bool{}}
	f.s.Monitor.Workspaces = map[string]*monitor.Workspace{"ws": w}
	limits := ledger.Limits{Budget: 100, Windows: []ledger.Window{{Period: ledger.Daily, Amount: 100, Reset: "00:00", TimeZone: "UTC", Action: ledger.Block}}}
	for i, charge := range []int64{79, 2, 1, 81} {
		at := f.now
		if i == 3 {
			at = at.AddDate(0, 0, 1)
			limits.Budget = 0
		}
		id := []string{"below", "above", "still", "next"}[i]
		req := ledger.Request{ID: id, Workspace: "ws", Candidates: []ledger.Candidate{{Cost: charge, Scopes: []ledger.Scope{{ID: "customer", Limits: limits}}}}}
		if _, err := f.s.Ledger.Admit(req, at); err != nil {
			t.Fatal(err)
		}
		tr := &trace{ID: id, Workspace: "ws", At: at}
		if err := f.g.debit(&f.s, tr, metering.Record{MicroUSD: charge}, false, at); err != nil {
			t.Fatal(err)
		}
		if len(w.Deliveries) != []int{0, 2, 2, 3}[i] || len(f.s.Ledger.Alerts) != 0 {
			t.Fatal(i, w.Deliveries, f.s.Ledger.Alerts)
		}
	}
}

// A late settlement for an earlier calendar window must not change the
// threshold latch of the window that is current when it settles.
func TestBudgetLatchIsScopedToCalendarWindow(t *testing.T) {
	t.Parallel()
	f := newSettlement(t)
	w := &monitor.Workspace{Config: monitor.Config{Rules: []monitor.Rule{{Name: "spend", Kind: monitor.Budget, Threshold: 80, Destination: "ops", MaxAttempts: 1}}}, Active: map[string]bool{}}
	f.s.Monitor.Workspaces = map[string]*monitor.Workspace{"ws": w}
	limits := ledger.Limits{Windows: []ledger.Window{{Period: ledger.Daily, Amount: 100, Reset: "00:00", TimeZone: "UTC", Action: ledger.Block}}}
	day1, day2 := f.now, f.now.AddDate(0, 0, 1)
	admit := func(id string, charge int64, at time.Time) {
		req := ledger.Request{ID: id, Workspace: "ws", Candidates: []ledger.Candidate{{Cost: charge, Scopes: []ledger.Scope{{ID: "customer", Limits: limits}}}}}
		if _, err := f.s.Ledger.Admit(req, at); err != nil {
			t.Fatal(err)
		}
	}
	settle := func(id string, charge int64, at time.Time) {
		if err := f.g.debit(&f.s, &trace{ID: id, Workspace: "ws", At: at}, metering.Record{MicroUSD: charge}, false, day2); err != nil {
			t.Fatal(err)
		}
	}
	// The day-1 attempt stays unsettled until after day 2 starts.
	admit("late", 90, day1)
	admit("below", 10, day2)
	settle("below", 10, day2)
	settle("late", 90, day1)
	if len(w.Deliveries) != 1 || !strings.HasSuffix(w.Deliveries[0].Event.Scope, "/daily/"+day1.Truncate(24*time.Hour).Format(time.RFC3339)) {
		t.Fatal("late day-1 crossing", w.Deliveries)
	}
	admit("cross", 75, day2)
	settle("cross", 75, day2)
	if len(w.Deliveries) != 2 || !strings.HasSuffix(w.Deliveries[1].Event.Scope, "/daily/"+day2.Truncate(24*time.Hour).Format(time.RFC3339)) {
		t.Fatal("day-2 crossing suppressed by the day-1 latch", w.Deliveries)
	}
}

func TestPreparationFailureIsNotProviderOutage(t *testing.T) {
	t.Parallel()
	f := newSettlement(t)
	local := native.Result{Status: 503, Code: "dispatch_unavailable", Retryable: true}
	if providerOutcome(local) != "" || providerOutcome(native.Result{Status: 503, Code: "upstream_failure"}) != routing.Failure {
		t.Fatal("incorrect fallback health classification")
	}
	if err := f.finish(local); err != nil {
		t.Fatal(err)
	}
	if f.s.Routing.Health(f.c).Attempts != 0 || f.s.Requests["request"].Status != "failed" {
		t.Fatal("local failure counted against provider")
	}
}

func TestCachedRequestDebit(t *testing.T) {
	t.Parallel()
	f := newSettlement(t)
	tr := f.s.Requests["request"]
	tr.Attempts = nil
	tr.Hit = true
	if err := f.g.debit(&f.s, tr, metering.Record{}, false, f.now); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"run", "parent"} {
		if got := f.s.Keys.Runs[id].Usage; got != (keys.Caps{Requests: 1}) {
			t.Fatal(id, got)
		}
	}
	events := f.s.Keys.Events["run"]
	if len(events) != 1 || events[0].Kind != "request" || events[0].RequestID != tr.ID || len(f.s.Ledger.Active) != 0 || len(f.s.Hybrid.Windows) != 0 {
		t.Fatal(events)
	}
}

// A completed event stream can omit usage. The admission estimate is not
// metering evidence, so the hold stays until an operator reconciles it.
func TestSettlementStreamWithoutUsage(t *testing.T) {
	t.Parallel()
	sse := http.Header{"Content-Type": {"text/event-stream; charset=utf-8"}}
	for _, test := range []struct {
		name   string
		result native.Result
		free   bool
		held   bool
		used   int64
		status string
	}{
		{name: "missing", result: native.Result{Status: 200, Header: sse}, held: true, status: "completed"},
		{name: "unusable", result: native.Result{Status: 200, Header: sse, Body: []byte(`{"usage":null}`)}, held: true, status: "completed"},
		{name: "reported", result: native.Result{Status: 200, Header: sse, Body: []byte(`{"usage":{"prompt_tokens":2,"completion_tokens":3}}`)}, used: 8, status: "completed"},
		{name: "interrupted", result: native.Result{Status: 502, Code: "uncertain", Uncertain: true, Committed: true, Header: sse}, held: true, status: "uncertain"},
		{name: "free", result: native.Result{Status: 200, Header: sse}, free: true, status: "completed"},
	} {
		t.Run(test.name, func(t *testing.T) {
			f := newSettlement(t)
			if test.free {
				f.p = metering.Price{Free: true}
			}
			if err := f.finish(test.result); err != nil {
				t.Fatal(err)
			}
			tr := f.s.Requests["request"]
			a := f.s.Ledger.Accounts["ws"]
			if tr.Status != test.status || tr.Unsettled != test.held || a.Running != 0 || a.Used != test.used {
				t.Fatal(tr, a)
			}
			if !test.held {
				return
			}
			r := f.s.Usage.Records["ws"]["request"]
			if r.Basis != metering.Unknown || r.MicroUSD != 0 || a.Reserved != 5 || a.PendingTokens != 3 || len(f.s.Hybrid.Windows) != 0 {
				t.Fatal(r, a)
			}
			input := json.RawMessage(`{"ID":"request","ChargeUSD":"0.000009","Input":4,"Output":2}`)
			if _, err := f.g.reconcile(&f.s, "ws", input, f.now); err != nil {
				t.Fatal(err)
			}
			if a.Reserved != 0 || a.Used != 9 || a.Tokens != 6 || f.s.Usage.Records["ws"]["request"].Basis != metering.Reported {
				t.Fatal(a)
			}
		})
	}
}

// A Gemini stream arrives as server-sent events or as one JSON array. The
// array form is complete only when its last element has a finish or block
// reason and no element is an error. Missing or unreadable usage on a priced
// stream keeps the reservation.
func TestSettlementGeminiStreamArray(t *testing.T) {
	t.Parallel()
	const path = "/v1beta/models/alias:streamGenerateContent"
	jsonHeader := http.Header{"Content-Type": {"application/json"}}
	for _, test := range []struct {
		name          string
		status        string
		result        native.Result
		free          bool
		held          bool
		input, output int64
		used          int64
	}{
		{
			name: "reported", status: "completed",
			result: native.Result{Status: 200, Header: jsonHeader, Body: []byte(
				`[{"candidates":[{"content":{"parts":[{"text":"Hel"}]}}],"usageMetadata":{"promptTokenCount":10,"candidatesTokenCount":2}},{"candidates":[{"content":{"parts":[{"text":"lo"}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":10,"candidatesTokenCount":20}}]`)},
			input: 10, output: 20, used: 50,
		},
		{
			name: "numeric finish reason", status: "completed",
			result: native.Result{Status: 200, Header: jsonHeader, Body: []byte(
				`[{"candidates":[{"content":{"parts":[{"text":"hi"}]}}],"usageMetadata":{"promptTokenCount":10,"candidatesTokenCount":20,"totalTokenCount":30}},{"candidates":[{"finishReason":1}],"usageMetadata":{"promptTokenCount":10,"candidatesTokenCount":20,"totalTokenCount":30}}]`)},
			input: 10, output: 20, used: 50,
		},
		{
			name: "tool use prompt tokens", status: "completed",
			result: native.Result{Status: 200, Header: jsonHeader, Body: []byte(
				`[{"candidates":[{"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":10,"candidatesTokenCount":20,"toolUsePromptTokenCount":100,"totalTokenCount":130}}]`)},
			input: 110, output: 20, used: 150,
		},
		{
			name: "cached tokens outside prompt", status: "completed",
			result: native.Result{Status: 200, Header: jsonHeader, Body: []byte(
				`[{"candidates":[{"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":10,"candidatesTokenCount":20,"cachedContentTokenCount":15,"toolUsePromptTokenCount":100,"totalTokenCount":130}}]`)},
			held: true,
		},
		{
			name: "unspecified string reason", status: "uncertain",
			result: native.Result{Status: 200, Header: jsonHeader, Body: []byte(
				`[{"candidates":[{"finishReason":"FINISH_REASON_UNSPECIFIED"}],"usageMetadata":{"promptTokenCount":10,"candidatesTokenCount":20,"totalTokenCount":30}}]`)},
			held: true,
		},
		{
			name: "blocked", status: "completed",
			result: native.Result{Status: 200, Header: jsonHeader, Body: []byte(
				`[{"promptFeedback":{"blockReason":"SAFETY"},"usageMetadata":{"promptTokenCount":10,"candidatesTokenCount":0}}]`)},
			input: 10, output: 0, used: 10,
		},
		{
			name: "missing usage", status: "completed",
			result: native.Result{Status: 200, Header: jsonHeader, Body: []byte(`[{"candidates":[{"finishReason":"STOP"}]}]`)},
			held:   true,
		},
		{
			name: "missing finish reason", status: "uncertain",
			result: native.Result{Status: 200, Header: jsonHeader, Body: []byte(
				`[{"candidates":[{"content":{"parts":[{"text":"hi"}]}}],"usageMetadata":{"promptTokenCount":10,"candidatesTokenCount":20}}]`)},
			held: true,
		},
		{
			name: "numeric unspecified reason", status: "uncertain",
			result: native.Result{Status: 200, Header: jsonHeader, Body: []byte(
				`[{"candidates":[{"finishReason":0}],"usageMetadata":{"promptTokenCount":10,"candidatesTokenCount":20,"totalTokenCount":30}}]`)},
			held: true,
		},
		{
			name: "total mismatch", status: "completed",
			result: native.Result{Status: 200, Header: jsonHeader, Body: []byte(
				`[{"candidates":[{"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":10,"candidatesTokenCount":20,"toolUsePromptTokenCount":100,"totalTokenCount":125}}]`)},
			held: true,
		},
		{
			name: "error element", status: "uncertain",
			result: native.Result{Status: 200, Header: jsonHeader, Body: []byte(
				`[{"error":{"code":500,"message":"fail"}},{"candidates":[{"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":10,"candidatesTokenCount":20}}]`)},
			held: true,
		},
		{
			name: "free", status: "completed",
			result: native.Result{Status: 200, Header: jsonHeader, Body: []byte(`[{"candidates":[{"finishReason":"STOP"}]}]`)},
			free:   true,
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			f := newSettlement(t)
			f.retention.Path = path
			f.s.Privacy = privacy.State{}
			if _, err := f.s.Privacy.Claim(f.retention, f.now); err != nil {
				t.Fatal(err)
			}
			if test.free {
				f.p = metering.Price{Free: true}
			}
			if err := f.finish(test.result); err != nil {
				t.Fatal(err)
			}
			tr := f.s.Requests["request"]
			a := f.s.Ledger.Accounts["ws"]
			if tr.Status != test.status || tr.Unsettled != test.held || a.Running != 0 || a.Used != test.used {
				t.Fatal(tr, a)
			}
			wantClaim := privacy.Unavailable
			if test.status == "uncertain" {
				wantClaim = privacy.Uncertain
			}
			if v, err := f.s.Privacy.Claim(f.retention, f.now); err != nil || v.Status != wantClaim {
				t.Fatalf("claim = %+v, %v; want %s", v, err, wantClaim)
			}
			rec := f.s.Usage.Records["ws"]["request"]
			if test.held {
				if rec.Basis != metering.Unknown || rec.MicroUSD != 0 || a.Reserved != 5 || a.PendingTokens != 3 || len(f.s.Hybrid.Windows) != 0 {
					t.Fatal(rec, a)
				}
				return
			}
			if test.free {
				if rec.Basis != metering.Free || a.Reserved != 0 {
					t.Fatal(rec, a)
				}
				return
			}
			if rec.Basis != metering.RateCard || rec.Estimated || rec.Usage.Input != test.input || rec.Usage.Output != test.output || rec.MicroUSD != test.used || a.Reserved != 0 {
				t.Fatal(rec, a)
			}
		})
	}
}

// An array without its terminal signal is an uncertain attempt. Its
// idempotency claim stays with the reservation past the default retention
// until usage.reconcile settles both.
func TestGeminiStreamUncertainRetainsIdempotencyClaim(t *testing.T) {
	t.Parallel()
	f := newSettlement(t)
	const path = "/v1beta/models/alias:streamGenerateContent"
	f.retention.Path = path
	f.s.Privacy = privacy.State{}
	if _, err := f.s.Privacy.Claim(f.retention, f.now); err != nil {
		t.Fatal(err)
	}
	err := f.finish(native.Result{Status: 200, Header: http.Header{"Content-Type": {"application/json"}}, Body: []byte(
		`[{"candidates":[{"content":{"parts":[{"text":"hi"}]}}],"usageMetadata":{"promptTokenCount":10,"candidatesTokenCount":20}}]`)})
	if err != nil {
		t.Fatal(err)
	}
	tr := f.s.Requests["request"]
	if tr.Status != "uncertain" || !tr.Unsettled {
		t.Fatal(tr)
	}
	later := f.now.Add(2 * privacy.DefaultRetention)
	f.s.Privacy.Purge(later)
	if v, err := f.s.Privacy.Claim(f.retention, later); err != nil || v.Status != privacy.Uncertain || v.ID != tr.ID {
		t.Fatalf("claim after retention = %+v, %v", v, err)
	}
	changed := f.retention
	changed.Body = []byte("another prompt")
	if _, err := f.s.Privacy.Claim(changed, later); !errors.Is(err, privacy.ErrConflict) {
		t.Fatalf("reused idempotency key for another request: %v", err)
	}
	if _, err := f.g.reconcile(&f.s, "ws", json.RawMessage(`{"ID":"request","ChargeUSD":"0.000050","Input":10,"Output":20}`), later); err != nil {
		t.Fatal(err)
	}
	if tr.Status != "reconciled" || tr.Unsettled {
		t.Fatal(tr)
	}
	if _, active := f.s.Ledger.Active["request"]; active {
		t.Fatal("reconciled request kept its hold")
	}
	a := f.s.Ledger.Accounts["ws"]
	if a.Used != 50 || a.Tokens != 30 || a.Reserved != 0 {
		t.Fatal(a)
	}
	if v, err := f.s.Privacy.Claim(f.retention, later); err != nil || v.Status != privacy.Unavailable {
		t.Fatalf("claim after reconcile = %+v, %v", v, err)
	}
	if v, err := f.s.Privacy.Claim(f.retention, later.Add(privacy.DefaultRetention+time.Second)); err != nil || v.Status != privacy.New {
		t.Fatalf("claim after settled retention = %+v, %v", v, err)
	}
}

func TestRealtimeSettlement(t *testing.T) {
	t.Parallel()
	closed := native.Result{Status: http.StatusSwitchingProtocols, Committed: true}
	for _, tc := range []struct {
		name, status string
		result       native.Result
		free, mock   bool
		held, hosted bool
	}{
		{name: "priced", status: "completed", result: closed, held: true, hosted: true},
		{name: "free", status: "completed", result: closed, free: true, hosted: true},
		{name: "client upgrade rejected", status: "failed", result: native.Result{Status: 400, Code: "invalid_upgrade", Committed: true, ClientRejected: true}},
		{name: "abnormal close", status: "uncertain", result: native.Result{Status: 502, Code: "uncertain", Committed: true, Uncertain: true}, held: true},
		{name: "timeout", status: "uncertain", result: native.Result{Status: 504, Code: "timeout", Committed: true, Uncertain: true}, held: true},
		{name: "policy denied", status: "uncertain", result: native.Result{Status: 403, Code: "policy_denied", Committed: true}, held: true},
		{name: "mock unsupported", status: "failed", result: native.Result{Status: 400, Code: "unsupported_mock_realtime"}, mock: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newSettlement(t)
			f.retention.Method, f.retention.Path, f.retention.Idempotency = http.MethodGet, "/v1/realtime", ""
			f.s.Privacy = privacy.State{}
			tr := f.s.Requests["request"]
			tr.Mock = tc.mock
			if tc.free {
				f.p = metering.Price{Free: true}
			}
			if err := f.finish(tc.result); err != nil {
				t.Fatal(err)
			}
			a := f.s.Ledger.Accounts["ws"]
			hold, active := f.s.Ledger.Active["request"]
			if tr.Status != tc.status || tr.Unsettled != tc.held || active != tc.held || a.Running != 0 || a.Used != 0 {
				t.Fatal(tr, a, hold)
			}
			if got := chargeInference(tr, f.retention); got != tc.hosted {
				t.Fatalf("hosted charge = %v, want %v", got, tc.hosted)
			}
			usage, recorded := f.s.Usage.Records["ws"]["request"]
			if !tc.held {
				if a.Reserved != 0 || recorded != tc.free {
					t.Fatal(a, usage)
				}
				return
			}
			if !hold.Uncertain || a.Reserved != 5 || a.PendingTokens != 3 || usage.Basis != metering.Unknown || usage.MicroUSD != 0 {
				t.Fatal(hold, a, usage)
			}
			if tc.status == "completed" {
				input := json.RawMessage(`{"ID":"request","ChargeUSD":"0.000009","Input":4,"Output":2}`)
				if _, err := f.g.reconcile(&f.s, "ws", input, f.now); err != nil {
					t.Fatal(err)
				}
				if tr.Unsettled || tr.Status != "completed" || a.Reserved != 0 || a.Used != 9 || a.Tokens != 6 || f.s.Usage.Records["ws"]["request"].Basis != metering.Reported {
					t.Fatal(tr, a)
				}
			}
		})
	}
}

// A restart after dispatch leaves no usage record. The record that
// usage.reconcile rebuilds must keep what a normal settlement records.
func TestReconcileRebuildsAttributionPostgres(t *testing.T) {
	t.Parallel()
	for _, test := range []struct {
		name, charge string
		free         bool
	}{
		{name: "priced", charge: "0.000009"},
		{name: "free", charge: "0", free: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			g, person, token := operationTestDB(t)
			g.idempotencyTTL = 24 * time.Hour
			g.requestTTL, g.usageTTL = 24*time.Hour, 24*time.Hour
			ctx := t.Context()
			route := `{"Provider":"loop","Model":"model-actual","Key":"cred","Context":2048,"InputUSD":"0.000001","OutputUSD":"0.000001"}`
			if test.free {
				route = `{"Provider":"loop","Model":"model-actual","Key":"cred","Context":2048,"Free":true}`
			}
			if err := g.db.Update(ctx, func(s *state) error {
				now := time.Now()
				for _, input := range []struct{ action, raw string }{
					{"provider.set", `{"Name":"loop","RequiresKey":true,"BaseURL":"https://provider.example.test"}`},
					{"credential.set", `{"Name":"cred","Provider":"loop","Secret":"provider-test"}`},
					{"alias.set", `{"Name":"coding","Routes":[` + route + `]}`},
				} {
					if _, err := g.configure(s, person.Actor, person.Workspace, input.action, []byte(input.raw), now); err != nil {
						return err
					}
				}
				a, err := s.Keys.Authenticate(token, "", now)
				if err != nil {
					return err
				}
				cfg := &s.space(person.Workspace).Config
				if cfg.Keys == nil {
					cfg.Keys = map[string]policy{}
				}
				cfg.Keys[a.KeyID] = policy{TrustedCustomer: true}
				return nil
			}); err != nil {
				t.Fatal(err)
			}
			body := `{"model":"coding","messages":[{"role":"user","content":"hello"}]}`
			r := httptest.NewRequest("POST", "/v1/chat/completions", strings.NewReader(body))
			r.Header.Set("Content-Type", "application/json")
			r.Header.Set("Authorization", "Bearer "+token)
			r.Header.Set("X-Delino-Gateway-Customer", "acme")
			op := &call{id: newID(), start: time.Now().UTC(), tags: map[string]string{"project": "atlas", "\x00customer": "acme"}}
			var err error
			if op.original, err = native.Parse(r, []byte(body)); err != nil {
				t.Fatal(err)
			}
			d, err := g.admit(ctx, r, op)
			if err != nil || d.queued {
				t.Fatal("admission", err, d.queued)
			}
			if err := g.prepare(ctx, r, op, &d); err != nil {
				t.Fatal(err)
			}
			// The process stops here. The sweep of another replica marks the
			// request as uncertain after its deadline.
			if err := g.db.Update(ctx, func(s *state) error { return g.sweep(s, op.deadline.Add(time.Minute)) }); err != nil {
				t.Fatal(err)
			}
			reconcile := func(charge string) error {
				return g.db.Update(ctx, func(s *state) error {
					_, err := g.reconcile(s, person.Workspace, json.RawMessage(`{"ID":"`+op.id+`","ChargeUSD":"`+charge+`"}`), time.Now().UTC())
					return err
				})
			}
			if test.free {
				if err := reconcile("0.000009"); !errors.Is(err, errInvalid) {
					t.Fatal("charged a free request", err)
				}
			}
			if err := reconcile(test.charge); err != nil {
				t.Fatal(err)
			}
			if err := g.db.View(ctx, func(s *state) error {
				for _, query := range []string{`{"Customer":"acme"}`, `{"Tags":{"project":"atlas"}}`} {
					rows, err := s.Usage.Execute(person.Workspace, "usage.list", json.RawMessage(query), time.Time{})
					if err != nil {
						return err
					}
					if got := rows.([]metering.Record); len(got) != 1 || got[0].ID != op.id || got[0].Price.Free != test.free || len(got[0].Tags) != 1 {
						t.Errorf("query %s: %+v", query, got)
					}
				}
				for group, name := range map[string]string{"customer": "acme", "tag:project": "atlas"} {
					report, err := s.Usage.Execute(person.Workspace, "usage.get", json.RawMessage(`{"GroupBy":"`+group+`"}`), time.Time{})
					if err != nil {
						return err
					}
					if got := report.(metering.Report).Groups; got[name].Requests != 1 {
						t.Errorf("group %s: %+v", group, got)
					}
				}
				if len(s.Attribution) != 0 || len(s.Ledger.Active) != 0 {
					t.Error("settled request still holds state", s.Attribution, s.Ledger.Active)
				}
				return nil
			}); err != nil {
				t.Fatal(err)
			}
		})
	}
}
