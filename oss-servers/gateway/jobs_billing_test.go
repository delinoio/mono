// SPDX-License-Identifier: Apache-2.0

package gateway

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/delinoio/mono/oss-servers/gateway/metering"
)

type costTransport func(*http.Request) (*http.Response, error)

func (f costTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestOpenAIStatement(t *testing.T) { //nolint:paralleltest // Not parallel: changes the process environment.
	const env = "STORE_TEST_BILLING"
	t.Setenv(env, "example")
	src := billingSource{TokenEnv: env, Project: "proj_a"}
	const page = `{"object":"page","has_more":false,"data":[{"object":"bucket","start_time":86400,"end_time":172800,"results":[{"object":"organization.costs.result","project_id":"proj_a","amount":{"value":0.0000015,"currency":"usd"}}]}]}`
	for _, tc := range []struct {
		old, new string
		amount   int64
	}{
		{"", "", 2}, {"0.0000015", "0", 0}, {"0.0000015", "null", -1}, {"usd", "eur", -1}, {"proj_a", "proj_b", -1}, {"false", "true", -1}, {"172800", "172801", -1}, {"data", "missing", -1},
	} {
		client := &http.Client{Transport: costTransport(func(req *http.Request) (*http.Response, error) {
			q := req.URL.Query()
			if req.URL.Host != "api.openai.com" || req.URL.Path != "/v1/organization/costs" || req.Header.Get("Authorization") != "Bearer example" || q.Get("start_time") != "86400" || q.Get("end_time") != "172800" || q.Get("project_ids") != "proj_a" || q.Get("group_by") != "project_id" {
				t.Error("incorrect billing request")
			}
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(strings.Replace(page, tc.old, tc.new, 1)))}, nil
		})}
		got, err := src.fetch(t.Context(), client, time.Unix(86400, 0))
		if tc.amount < 0 && err == nil || tc.amount >= 0 && (err != nil || got != tc.amount) {
			t.Fatalf("%+v: %d %v", tc, got, err)
		}
	}
}

func TestScheduledBilling(t *testing.T) { //nolint:paralleltest // Not parallel: changes the process environment.
	const raw = `[{"Workspace":"w","Provider":"ai","Account":"team","Project":"proj_a","TokenEnv":"STORE_TEST_BILLING","Days":1,"IntervalMinutes":60}]`
	t.Setenv("STORE_TEST_BILLING", "example")
	for _, bad := range []string{strings.Replace(raw, "60", "0", 1), strings.Replace(raw, "Days", "Unknown", 1), strings.Replace(raw, "proj_a", "", 1), raw[:len(raw)-1] + "," + raw[1:]} {
		if _, err := billingSources(bad, 48*time.Hour); err == nil {
			t.Fatal("invalid source")
		}
	}
	sources, err := billingSources(raw, 48*time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	g := gateway{billing: sources}
	now := time.Date(2026, 8, 2, 13, 0, 0, 0, time.UTC)
	var s state
	sp := s.space("w")
	if _, _, ok := g.claimBilling(&s, now); ok {
		t.Fatal("missing provider")
	}
	sp.Config.Providers = map[string]provider{"ai": {BaseURL: "https://api.openai.com"}}
	_, st, ok := g.claimBilling(&s, now)
	if !ok || st.Account != "ai/team" || st.From.Day() != 1 || st.To.Hour() != 0 {
		t.Fatal(st)
	}
	if _, _, ok := g.claimBilling(&s, now.Add(time.Minute)); ok {
		t.Fatal("duplicate claim")
	}
	query := func(ws string) metering.Reconciliation {
		b, _ := json.Marshal(map[string]any{"Provider": st.Provider, "Account": st.Account, "Currency": "USD", "From": st.From, "To": st.To})
		r, err := s.Usage.Execute(ws, "billing.get", b, now)
		if err != nil {
			t.Fatal(err)
		}
		return r.(metering.Reconciliation)
	}
	if r := query("w"); r.Statement != nil || r.DeltaMicroUSD != nil || !r.Sync.Failed {
		t.Fatal(r)
	}
	if err := s.Usage.FinishStatement("w", st, now, now, true); err != nil {
		t.Fatal(err)
	}
	if r := query("w"); r.Statement == nil || *r.DeltaMicroUSD != 0 || r.Sync.Failed {
		t.Fatal(r)
	}
	if r := query("other"); r.Statement != nil || r.Sync != nil {
		t.Fatal(r)
	}
	later := now.Add(time.Hour)
	if _, _, ok := g.claimBilling(&s, later); !ok {
		t.Fatal("refresh skipped")
	}
	st.MicroUSD = 400
	for _, attempt := range []time.Time{now, later} {
		if err := s.Usage.FinishStatement("w", st, attempt, later, attempt == now); err != nil {
			t.Fatal(err)
		}
	}
	if r := query("w"); !r.Sync.Failed || !r.Statement.LastSync.Equal(now) || r.Statement.MicroUSD != 0 {
		t.Fatal(r)
	}
	s.Usage.Purge(st.To)
	if r := query("w"); r.Sync != nil || r.Statement != nil {
		t.Fatal(r)
	}
}

func TestBillingClaimsOldestDuePeriod(t *testing.T) {
	t.Parallel()
	g := gateway{billing: []billingSource{
		{Workspace: "w", Provider: "ai", Account: "first", Days: 2, IntervalMinutes: 15},
		{Workspace: "w", Provider: "ai", Account: "second", Days: 1, IntervalMinutes: 60},
	}}
	var s state
	s.space("w").Config.Providers = map[string]provider{"ai": {BaseURL: "https://api.openai.com"}}
	start := time.Date(2026, 8, 3, 0, 0, 0, 0, time.UTC)
	// Simulate a backlog where the first period is due again on every tick.
	for i, want := range []struct {
		account string
		day     int
	}{
		{"first", 2}, {"first", 1}, {"second", 2},
		{"first", 2}, {"first", 1}, {"first", 2}, {"second", 2},
	} {
		now := start.Add(time.Duration(i) * 15 * time.Minute)
		src, st, ok := g.claimBilling(&s, now)
		if !ok || src.Account != want.account || st.From.Day() != want.day || st.Account != "ai/"+want.account {
			t.Fatalf("tick %d: got %q, %+v, %t, want %+v", i, src.Account, st, ok, want)
		}
	}
}
