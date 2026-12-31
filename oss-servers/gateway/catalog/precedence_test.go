// SPDX-License-Identifier: Apache-2.0

package catalog

import (
	"cmp"
	"fmt"
	"testing"
	"time"

	"github.com/delinoio/mono/oss-servers/gateway/metering"
)

var pricedAt = time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)

func rateLayer(r Rates) Layer {
	l := Layer{Update{ID: "m"}, map[string]time.Time{}}
	l.set(Update{InputUSD: r.InputUSD, OutputUSD: r.OutputUSD, CachedUSD: r.CachedUSD, CacheWriteUSD: r.CacheWriteUSD, Tiers: r.Tiers}, pricedAt)
	return l
}

func resolved(layers map[Source]Layer) Model {
	return Model{Update: Update{ID: "m"}}.resolve(layers)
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
	t.Parallel()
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
	m = m.resolve(map[Source]Layer{Provider: m.layer(Provider)})
	if m.Tiers[0].CachedUSD != "0.000002" || m.CachedUSD != "" || m.Hidden != nil {
		t.Fatalf("%+v", m)
	}
}

func TestReplacedTierStillEndsTheTierBelow(t *testing.T) {
	t.Parallel()
	const micro, two, three = "0.000001", "0.000002", "0.000003"
	large := metering.Usage{Input: 30, Output: 100}
	for name, tc := range map[string]struct {
		higher, lower Rates
		want          int64
	}{
		"input-only tier above an output tier": {
			Rates{InputUSD: "0"},
			Rates{InputUSD: micro, OutputUSD: micro, Tiers: []metering.PriceTier{{AboveInput: 10, OutputUSD: two}, {AboveInput: 20, InputUSD: two}}}, 100,
		},
		"output-only tier above an input tier": {
			Rates{OutputUSD: "0"},
			Rates{InputUSD: micro, OutputUSD: micro, Tiers: []metering.PriceTier{{AboveInput: 10, InputUSD: two}, {AboveInput: 20, OutputUSD: two}}}, 30,
		},
		"a reset does not hide a later tier": {
			Rates{InputUSD: "0"},
			Rates{InputUSD: micro, OutputUSD: micro, Tiers: []metering.PriceTier{{AboveInput: 5, OutputUSD: two}, {AboveInput: 10, InputUSD: two}, {AboveInput: 20, OutputUSD: three}}}, 300,
		},
		"both sides replaced": {
			Rates{InputUSD: micro, OutputUSD: micro},
			Rates{InputUSD: two, OutputUSD: two, Tiers: []metering.PriceTier{{AboveInput: 10, InputUSD: three}, {AboveInput: 20, OutputUSD: three}}}, 130,
		},
	} {
		combinedCost(t, name, tc.higher, tc.lower, large, tc.want)
	}
	lower := Rates{InputUSD: micro, OutputUSD: two, CachedUSD: "0", Tiers: []metering.PriceTier{{AboveInput: 10, InputUSD: three}, {AboveInput: 20, OutputUSD: three}}}
	cached := metering.Usage{Input: 30, Cached: 30}
	combinedCost(t, "ordinary cache rate after a reset", Rates{OutputUSD: micro}, lower, cached, 0)
	combinedCost(t, "higher cache rate after a reset", Rates{OutputUSD: micro, CachedUSD: two}, lower, cached, 60)
	// A route's reasoning rate stays in force, because no output tier remains.
	p := lower.Fill(metering.Price{OutputUSD: micro, ReasoningUSD: "0"})
	if cost, known := metering.Cost(metering.Usage{Input: 30, Cached: 30, Output: 10, Reasoning: 10}, p); cost != 0 || !known {
		t.Fatalf("%d %t %+v", cost, known, p)
	}
	// Without a known input rate the reset still has a valid form.
	p = Rates{Tiers: []metering.PriceTier{{AboveInput: 10, InputUSD: two}, {AboveInput: 20, OutputUSD: two}}}.Fill(metering.Price{OutputUSD: micro})
	if _, known := metering.Cost(large, p); known || p.Validate() != nil {
		t.Fatalf("the tier below priced a request above the reset: %+v", p)
	}
}

// Every combination of a rate that a source supplies must price a request at
// the higher source's rate, or at the lower source's rate for that request
// size. The input rate of the higher source also replaces the cache rates.
func TestRateCombinations(t *testing.T) {
	t.Parallel()
	// One token of a kind costs a different amount in each source and tier.
	ordinary := Rates{InputUSD: "0.0001", OutputUSD: "0.0002", CachedUSD: "0.0003", CacheWriteUSD: "0.0004"}
	tier := metering.PriceTier{AboveInput: 10, InputUSD: "0.0011", OutputUSD: "0.0012", CachedUSD: "0.0013", CacheWriteUSD: "0.0014"}
	higher := Rates{InputUSD: "0.0021", OutputUSD: "0.0022", CachedUSD: "0.0023", CacheWriteUSD: "0.0024"}
	pick := func(bits int, r Rates) Rates {
		for i, rate := range []*string{&r.InputUSD, &r.OutputUSD, &r.CachedUSD, &r.CacheWriteUSD} {
			if bits&(1<<i) == 0 {
				*rate = ""
			}
		}
		return r
	}
	or := func(values ...string) string {
		for _, v := range values {
			if v != "" {
				return v
			}
		}
		return ""
	}
	for above := range 16 {
		for inTier := range 16 {
			top := pick(above, higher)
			tr := pick(inTier, Rates{InputUSD: tier.InputUSD, OutputUSD: tier.OutputUSD, CachedUSD: tier.CachedUSD, CacheWriteUSD: tier.CacheWriteUSD})
			lower := ordinary
			if inTier != 0 {
				lower.Tiers = []metering.PriceTier{{AboveInput: 10, InputUSD: tr.InputUSD, OutputUSD: tr.OutputUSD, CachedUSD: tr.CachedUSD, CacheWriteUSD: tr.CacheWriteUSD}}
			}
			for _, large := range []bool{false, true} {
				low := ordinary
				if large {
					low.OutputUSD = or(tr.OutputUSD, low.OutputUSD)
					low.CachedUSD = or(tr.CachedUSD, tr.InputUSD, low.CachedUSD)
					low.CacheWriteUSD = or(tr.CacheWriteUSD, tr.InputUSD, low.CacheWriteUSD)
					low.InputUSD = or(tr.InputUSD, low.InputUSD)
				}
				want := Rates{InputUSD: or(top.InputUSD, low.InputUSD), OutputUSD: or(top.OutputUSD, low.OutputUSD),
					CachedUSD: or(top.CachedUSD, top.InputUSD, low.CachedUSD), CacheWriteUSD: or(top.CacheWriteUSD, top.InputUSD, low.CacheWriteUSD)}
				size := int64(10)
				if large {
					size = 11
				}
				for name, tc := range map[string]struct {
					u    metering.Usage
					rate string
				}{
					"input":       {metering.Usage{Input: size}, want.InputUSD},
					"cache read":  {metering.Usage{Input: size, Cached: size}, want.CachedUSD},
					"cache write": {metering.Usage{Input: size, CacheWrite: size}, want.CacheWriteUSD},
				} {
					cost, _ := metering.Cost(metering.Usage{Input: size}, metering.Price{InputUSD: tc.rate})
					combinedCost(t, fmt.Sprintf("%s above=%04b tier=%04b size=%d", name, above, inTier, size), top, lower, tc.u, cost)
				}
				in, _ := metering.Cost(metering.Usage{Input: size}, metering.Price{InputUSD: want.InputUSD})
				out, _ := metering.Cost(metering.Usage{Output: 1}, metering.Price{OutputUSD: want.OutputUSD})
				combinedCost(t, fmt.Sprintf("output above=%04b tier=%04b size=%d", above, inTier, size), top, lower, metering.Usage{Input: size, Output: 1}, in+out)
			}
		}
	}
}

// Four sources can price a request. Give each of them every combination of an
// input rate with an output or cache-read rate, and give one of them a tier with
// the same rates. The expected price follows only from the documented rules.
func TestFourSourcePrecedence(t *testing.T) {
	t.Parallel()
	const sources = 4 // route, manual, provider, models.dev
	type side struct{ input, output, cached bool }
	rate := func(source, kind int, tier bool) string {
		n := 1000 + source*10 + kind
		if tier {
			n += 500
		}
		return fmt.Sprintf("0.00%04d", n)
	}
	size := map[bool]int64{false: 10, true: 11}
	// The output side does not depend on the cache rates. Vary one of them.
	for bits := range 2 << (2 * sources) {
		var has [sources]side
		for i := range has {
			b := bits >> (2 * i)
			has[i] = side{b&1 != 0, b&2 != 0, false}
			if bits>>(2*sources) != 0 {
				has[i].output, has[i].cached = false, has[i].output
			}
		}
		first := func(limit int, set func(side) bool) int {
			for i := range min(limit, sources) {
				if set(has[i]) {
					return i
				}
			}
			return -1
		}
		input, output, cached := func(s side) bool { return s.input }, func(s side) bool { return s.output }, func(s side) bool { return s.cached }
		for tiered := range has {
			if has[tiered] == (side{}) {
				continue
			}
			rates := func(i int) Rates {
				var r Rates
				tier := metering.PriceTier{AboveInput: 10}
				if has[i].input {
					r.InputUSD, tier.InputUSD = rate(i, 0, false), rate(i, 0, true)
				}
				if has[i].output {
					r.OutputUSD, tier.OutputUSD = rate(i, 1, false), rate(i, 1, true)
				}
				if has[i].cached {
					r.CachedUSD, tier.CachedUSD = rate(i, 2, false), rate(i, 2, true)
				}
				if i == tiered {
					r.Tiers = []metering.PriceTier{tier}
				}
				return r
			}
			p := resolved(map[Source]Layer{Manual: rateLayer(rates(1)), Provider: rateLayer(rates(2)), ModelsDev: rateLayer(rates(3))}).Rates().Fill(rates(0).route())
			if p.Validate() != nil {
				t.Fatalf("%v tier=%d: %+v", has, tiered, p)
			}
			for _, large := range []bool{false, true} {
				var want Rates
				owner := first(sources, input)
				if owner >= 0 {
					want.InputUSD = rate(owner, 0, false)
				}
				// Cache rates below the owner of the input rate do not apply.
				limit := sources
				if owner >= 0 {
					limit = owner + 1
				}
				want.CachedUSD = want.InputUSD
				if i := first(limit, cached); i >= 0 {
					want.CachedUSD = rate(i, 2, false)
				}
				if i := first(sources, output); i >= 0 {
					want.OutputUSD = rate(i, 1, false)
				}
				if large && first(tiered, input) < 0 {
					if has[tiered].input {
						want.InputUSD = rate(tiered, 0, true)
					}
					if first(tiered, cached) < 0 {
						if has[tiered].cached {
							want.CachedUSD = rate(tiered, 2, true)
						} else if has[tiered].input {
							want.CachedUSD = rate(tiered, 0, true)
						}
					}
				}
				if large && has[tiered].output && first(tiered, output) < 0 {
					want.OutputUSD = rate(tiered, 1, true)
				}
				got := p.At(size[large])
				if g := (Rates{InputUSD: got.InputUSD, OutputUSD: got.OutputUSD, CachedUSD: cmp.Or(got.CachedUSD, got.InputUSD)}); !g.equal(want) {
					t.Fatalf("%+v tier=%d large=%t: %+v, want %+v", has, tiered, large, g, want)
				}
			}
		}
	}
}
