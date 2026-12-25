// SPDX-License-Identifier: Apache-2.0

package catalog

import (
	"testing"
	"time"

	"github.com/delinoio/mono/oss/gateway/metering"
)

var pricedAt = time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)

func rateLayer(r Rates) Layer {
	l := Layer{Update{ID: "m"}, map[string]time.Time{}}
	l.set(Update{InputUSD: r.InputUSD, OutputUSD: r.OutputUSD, CachedUSD: r.CachedUSD, CacheWriteUSD: r.CacheWriteUSD, Tiers: r.Tiers}, pricedAt)
	return l
}

func resolved(layers map[Source]Layer) Model {
	return Model{Update: Update{ID: "m"}}.resolve(layers, pricedAt)
}

func (r Rates) route() metering.Price {
	return metering.Price{InputUSD: r.InputUSD, OutputUSD: r.OutputUSD, CachedUSD: r.CachedUSD, CacheWriteUSD: r.CacheWriteUSD, Tiers: r.Tiers}
}

// combinedCost prices one request for a source above another. Both ways to
// combine two sources must agree: a route over the catalog and a manual value
// over a provider value.
func combinedCost(t *testing.T, name string, higher, lower Rates, u metering.Usage, want int64) {
	t.Helper()
	provider := map[Source]Layer{Provider: rateLayer(lower)}
	both := map[Source]Layer{Manual: rateLayer(higher), Provider: rateLayer(lower)}
	for kind, p := range map[string]metering.Price{
		"route":  resolved(provider).Rates().Fill(higher.route()),
		"manual": resolved(both).Rates().Fill(metering.Price{}),
	} {
		if err := p.Validate(); err != nil {
			t.Errorf("%s over provider, %s: %v: %+v", kind, name, err, p)
		}
		if cost, known := metering.Cost(u, p); cost != want || !known {
			t.Errorf("%s over provider, %s: %d %t, want %d: %+v", kind, name, cost, known, want, p)
		}
	}
}

func TestHigherCacheRatesApplyInTiers(t *testing.T) {
	const micro = "0.000001"
	read := metering.Usage{Input: 20, Cached: 20}
	write := metering.Usage{Input: 20, CacheWrite: 20}
	for name, tier := range map[string]metering.PriceTier{
		"cache rates only":     {AboveInput: 10, CachedUSD: "0.000002", CacheWriteUSD: "0.000002"},
		"input rate only":      {AboveInput: 10, InputUSD: "0.000003"},
		"input and cache rate": {AboveInput: 10, InputUSD: "0.000003", CachedUSD: "0.000002", CacheWriteUSD: "0.000002"},
		"output rate only":     {AboveInput: 10, OutputUSD: "0.000003"},
	} {
		lower := Rates{InputUSD: micro, OutputUSD: micro, CachedUSD: "0.000005", CacheWriteUSD: "0.000005", Tiers: []metering.PriceTier{tier}}
		combinedCost(t, name+", cache read", Rates{CachedUSD: "0"}, lower, read, 0)
		combinedCost(t, name+", cache write", Rates{CacheWriteUSD: "0"}, lower, write, 0)
	}
	// Clearing the manual rate restores the tier of the provider.
	lower := rateLayer(Rates{InputUSD: micro, Tiers: []metering.PriceTier{{AboveInput: 10, CachedUSD: "0.000002"}}})
	m := resolved(map[Source]Layer{Manual: rateLayer(Rates{CachedUSD: "0"}), Provider: lower})
	m = m.resolve(map[Source]Layer{Provider: m.layer(Provider)}, pricedAt)
	if m.Tiers[0].CachedUSD != "0.000002" || m.CachedUSD != "" || m.Hidden != nil {
		t.Fatalf("%+v", m)
	}
}
