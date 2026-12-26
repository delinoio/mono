// SPDX-License-Identifier: Apache-2.0

package gateway

import (
	"encoding/json"
	"slices"
	"testing"
	"time"

	"github.com/delinoio/mono/oss-servers/gateway/config"
	"github.com/delinoio/mono/oss-servers/gateway/metering"
	"github.com/delinoio/mono/oss-servers/gateway/native"
)

var tieredPrice = metering.Price{
	InputUSD: "0.000001", OutputUSD: "0.000002", CachedUSD: "0.0000001", CacheWriteUSD: "0.00000125",
	Tiers: []metering.PriceTier{{AboveInput: 1000, InputUSD: "0.000002", OutputUSD: "0.000003", CachedUSD: "0.0000002", CacheWriteUSD: "0.0000025"}},
}

func TestSettlementCacheAndTierRates(t *testing.T) {
	t.Parallel()
	f := newSettlement(t)
	f.p = tieredPrice
	res := native.Result{Status: 200, Body: []byte(`{"usage":{"input_tokens":100,"cache_read_input_tokens":800,"cache_creation_input_tokens":400,"output_tokens":10}}`)}
	if err := f.finish(res); err != nil {
		t.Fatal(err)
	}
	r := f.s.Usage.Records["ws"]["request"]
	// 100 x 2 + 800 x 0.2 + 400 x 2.5 + 10 x 3 micro-USD.
	if r.MicroUSD != 1390 || r.Usage.CacheWrite != 400 || len(r.Price.Tiers) != 1 || f.s.Ledger.Accounts["ws"].Used != 1390 {
		t.Fatalf("%+v", r)
	}
}

func TestReconcileReplacesEstimatedCacheWrites(t *testing.T) {
	t.Parallel()
	f := newSettlement(t)
	f.quote.Input, f.quote.CacheWrite = 50, 50
	if err := f.finish(native.Result{Status: 504, Code: "timeout", Uncertain: true}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.g.reconcile(&f.s, "ws", json.RawMessage(`{"ID":"request","ChargeUSD":"0.00001","Input":20,"Output":2}`), f.now); err != nil {
		t.Fatal(err)
	}
	if u := f.s.Usage.Records["ws"]["request"].Usage; u.Input != 20 || u.CacheWrite != 0 {
		t.Fatalf("%+v", u)
	}
}

// A verified input total that replaces the estimated breakdown must also clear
// the cache-write lifetimes, or the usage is invalid and cannot be priced.
func TestReconcileReplacesEstimatedCacheWriteLifetimes(t *testing.T) {
	t.Parallel()
	for name, estimate := range map[string]metering.Usage{
		"five minutes": {Input: 50, CacheWrite: 50, CacheWrite5m: 50},
		"one hour":     {Input: 50, CacheWrite: 50, CacheWrite1h: 50},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newSettlement(t)
			f.quote.Input, f.quote.CacheWrite = estimate.Input, estimate.CacheWrite
			f.quote.CacheWrite5m, f.quote.CacheWrite1h = estimate.CacheWrite5m, estimate.CacheWrite1h
			if err := f.finish(native.Result{Status: 504, Code: "timeout", Uncertain: true}); err != nil {
				t.Fatal(err)
			}
			if _, err := f.g.reconcile(&f.s, "ws", json.RawMessage(`{"ID":"request","ChargeUSD":"0.00001","Input":20,"Output":2}`), f.now); err != nil {
				t.Fatal(err)
			}
			if u := f.s.Usage.Records["ws"]["request"].Usage; u.Input != 20 || u.CacheWrite != 0 || u.CacheWrite5m != 0 || u.CacheWrite1h != 0 {
				t.Fatalf("%+v", u)
			}
		})
	}
}

func TestPlanUsesCatalogCacheAndTierRates(t *testing.T) {
	t.Parallel()
	s, a, q, now := plannerFixture()
	alias := s.space("w").Config.Aliases["coding"]
	alias.Routes = []route{{Provider: "p", Model: "m", Context: 10_000, Price: metering.Price{BytesPerToken: 1}}}
	s.space("w").Config.Aliases["coding"] = alias
	set := `{"Provider":"p","ID":"m","InputUSD":"0.000001","OutputUSD":"0.000002","CachedUSD":"0.0000001","CacheWriteUSD":"0.00000125","Tiers":[{"AboveInput":7,"InputUSD":"0.000002","OutputUSD":"0.000003","CacheWriteUSD":"0.0000025"}]}`
	if _, err := s.Catalog.Execute("w", "model.set", json.RawMessage(set), now); err != nil {
		t.Fatal(err)
	}
	d, err := plan(s, a, q, nil, "", "id", "", nil, now)
	if err != nil {
		t.Fatal(err)
	}
	// Eight input tokens exceed the tier: 8 x 2.5 + 256 x 3 micro-USD.
	if p := d.Prices[0]; p.CachedUSD != "0.0000001" || len(p.Tiers) != 1 || d.Quotes[0].Expected != 788 || d.Admission.Candidates[0].Cost != 788 {
		t.Fatalf("%+v %+v", p, d.Quotes[0])
	}
	// A route that names both ordinary rates keeps today's price.
	alias.Routes[0].Price = metering.Price{InputUSD: "0", OutputUSD: "0", BytesPerToken: 1}
	if d, err = plan(s, a, q, nil, "", "id", "", nil, now); err != nil || d.Quotes[0].Expected != 0 || !d.Quotes[0].Known || d.Prices[0].Free {
		t.Fatalf("%+v %v", d.Quotes, err)
	}
}

func TestCacheAndTierRatesInSettings(t *testing.T) {
	t.Parallel()
	var s state
	now := time.Now().UTC()
	settingsCall(t, &s, "w", "provider.set", map[string]any{"Name": "p", "BaseURL": "https://api.example.org"}, true)
	alias := func(tier int64, write string) map[string]any {
		return map[string]any{"Name": "coding", "Routes": []any{map[string]any{"Provider": "p", "Model": "m", "InputUSD": "1", "OutputUSD": "2", "CacheWriteUSD": write, "Tiers": []any{map[string]any{"AboveInput": tier, "InputUSD": "3"}}}}}
	}
	settingsCall(t, &s, "w", "alias.set", alias(0, "1"), false)
	settingsCall(t, &s, "w", "alias.set", alias(10, "-1"), false)
	settingsCall(t, &s, "w", "alias.set", alias(10, "1.25"), true)
	doc, err := json.Marshal(settingsCall(t, &s, "w", "config.get", map[string]any{}, true))
	if err != nil {
		t.Fatal(err)
	}
	// The YAML parser accepts the JSON form of the same configuration.
	if p := settingsCall(t, &s, "w", "config.preview", map[string]any{"YAML": string(doc)}, true).(config.Preview); len(p.Changes) != 0 {
		t.Fatal(p.Changes)
	}
	if err := s.Usage.Record(metering.Record{ID: "r", Workspace: "w", At: now, Provider: "p", Model: "m", Usage: metering.Usage{Input: 2000, CacheWrite: 1500}, Price: tieredPrice}); err != nil {
		t.Fatal(err)
	}
	const password = "example-password"
	archive := settingsCall(t, &s, "w", "backup.create", map[string]any{"Password": password}, true).(map[string][]byte)["Archive"]
	want := s.Usage.Records["w"]["r"]
	s.space("w").Config.Aliases = nil
	delete(s.Usage.Records["w"], "r")
	in := map[string]any{"Password": password, "Archive": archive}
	in["Confirmation"] = settingsCall(t, &s, "w", "backup.restore", in, true).(config.Preview).Confirmation
	settingsCall(t, &s, "w", "backup.restore", in, true)
	r := s.Usage.Records["w"]["r"]
	if r.MicroUSD != want.MicroUSD || r.Usage != want.Usage || !slices.Equal(r.Price.Tiers, want.Price.Tiers) {
		t.Fatalf("%+v", r)
	}
	if p := s.space("w").Config.Aliases["coding"].Routes[0].Price; p.CacheWriteUSD != "1.25" || len(p.Tiers) != 1 || p.Tiers[0].InputUSD != "3" {
		t.Fatalf("%+v", p)
	}
}
