// SPDX-License-Identifier: Apache-2.0

package catalog

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/delinoio/mono/oss-servers/gateway/metering"
)

// priceSource changes the price of one model through one synchronized source.
type priceSource struct {
	t   *testing.T
	s   *State
	now time.Time
	by  Source
}

func (p *priceSource) set(r Rates) Model {
	p.t.Helper()
	p.now = p.now.Add(24 * time.Hour)
	u := Update{ID: "m", InputUSD: r.InputUSD, OutputUSD: r.OutputUSD, CachedUSD: r.CachedUSD, CacheWriteUSD: r.CacheWriteUSD, Tiers: r.Tiers}
	if p.by == Provider {
		if err := p.s.Sync("w", "p", []Update{u}, p.now); err != nil {
			p.t.Fatal(err)
		}
	} else {
		attach(p.s, referenceOf(p.now, "vendor", u), Metered)
		if !p.s.Adopt("w", "p", "m") {
			p.t.Fatal("not adopted")
		}
	}
	m, _ := p.s.Lookup("w", "p", "m")
	return m
}

func (p *priceSource) accept(m Model) Model {
	p.t.Helper()
	raw, _ := json.Marshal(map[string]string{"Provider": "p", "ID": "m", "Proposal": m.Review.Proposal, "Decision": "accept"})
	out, err := p.s.Execute("w", "model.resolve", raw, p.now)
	if err != nil {
		p.t.Fatal(err)
	}
	return out.(Model)
}

func eachSource(t *testing.T, run func(t *testing.T, p *priceSource)) {
	for _, source := range synchronized {
		t.Run(string(source), func(t *testing.T) { run(t, &priceSource{t, &State{}, day, source}) })
	}
}

func listPrice() Rates {
	return Rates{InputUSD: "1", OutputUSD: "10", CachedUSD: "0.5", CacheWriteUSD: "2", Tiers: []metering.PriceTier{
		{AboveInput: 10, InputUSD: "2", OutputUSD: "20", CachedUSD: "1", CacheWriteUSD: "4"},
	}}
}

func TestManualEditsNeedNoReview(t *testing.T) {
	t.Parallel()
	list := listPrice()
	for _, field := range []string{"InputUSD", "OutputUSD", "CachedUSD", "CacheWriteUSD", "Tiers"} {
		for _, value := range []string{"0", "1000"} {
			t.Run(field+"="+value, func(t *testing.T) {
				eachSource(t, func(t *testing.T, p *priceSource) {
					edit := `"` + value + `"`
					if field == "Tiers" {
						edit = `[{"AboveInput":5,"InputUSD":"` + value + `","OutputUSD":"` + value + `"}]`
					}
					p.set(list)
					m := setModel(t, p.s, `{"Provider":"p","ID":"m","`+field+`":`+edit+`}`, p.now)
					if m.Review != nil || m.Fields[field].Source != Manual {
						t.Fatalf("the edit waits: %+v", m)
					}
					// A large change of the replaced rates does not matter, and a
					// change of another rate still needs a review.
					reload(t, p.s)
					other := list
					other.OutputUSD, other.Tiers = "100", nil
					if field == "OutputUSD" {
						other.OutputUSD, other.InputUSD = list.OutputUSD, "100"
					}
					before := m.Rates()
					m = p.set(other)
					if m.Review == nil || !m.Rates().equal(before) {
						t.Fatalf("a change beside the edit applied at once: %+v", m)
					}
					p.set(list)
					m = setModel(t, p.s, `{"Provider":"p","ID":"m","Clear":["`+field+`"]}`, p.now)
					if m.Review != nil || !m.Rates().equal(list) {
						t.Fatalf("clearing did not restore the list price: %+v", m)
					}
				})
			})
		}
	}
}

func TestManualEditDuringReview(t *testing.T) {
	t.Parallel()
	eachSource(t, func(t *testing.T, p *priceSource) {
		list := listPrice()
		p.set(list)
		next := listPrice()
		next.OutputUSD, next.Tiers[0].OutputUSD = "100", "200"
		p.set(next)
		m := setModel(t, p.s, `{"Provider":"p","ID":"m","CachedUSD":"0"}`, p.now)
		if m.CachedUSD != "0" || m.Tiers[0].CachedUSD != "0" || m.OutputUSD != "10" || m.Tiers[0].OutputUSD != "20" || m.Review == nil || m.Review.Proposed.OutputUSD != "100" || m.Review.Proposed.CachedUSD != "0" || m.Review.Source != p.by {
			t.Fatalf("%+v", m)
		}
		reload(t, p.s)
		if m = p.accept(m); m.CachedUSD != "0" || m.OutputUSD != "100" || m.Tiers[0].OutputUSD != "200" || m.Review != nil {
			t.Fatalf("%+v", m)
		}
		m = setModel(t, p.s, `{"Provider":"p","ID":"m","Clear":["CachedUSD"]}`, p.now)
		if m.Review != nil || !m.Rates().equal(next) {
			t.Fatalf("%+v", m)
		}
		// Clearing a rate on the pending side does not accept the proposal.
		p.set(list)
		if m = p.accept(p.set(list)); !m.Rates().equal(list) {
			t.Fatalf("%+v", m)
		}
		next.InputUSD = "100"
		p.set(next)
		setModel(t, p.s, `{"Provider":"p","ID":"m","OutputUSD":"7"}`, p.now)
		m = setModel(t, p.s, `{"Provider":"p","ID":"m","Clear":["OutputUSD"]}`, p.now)
		if m.Review == nil || !m.Rates().equal(list) || !m.Review.Proposed.equal(next) {
			t.Fatalf("%+v", m)
		}
	})
}

// Losing the models.dev facts must not apply a pending price of the provider.
func TestReconcileKeepsProviderReview(t *testing.T) {
	t.Parallel()
	p := &priceSource{t, &State{}, day, Provider}
	attach(p.s, referenceOf(day, "vendor", Update{ID: "m", OutputUSD: "10"}), Metered)
	p.set(Rates{InputUSD: "1"})
	attach(p.s, referenceOf(p.now, "vendor", Update{ID: "m", OutputUSD: "10"}), Metered)
	p.s.Adopt("w", "p", "m")
	if m := p.set(Rates{InputUSD: "100"}); m.Review == nil || m.OutputUSD != "10" {
		t.Fatalf("%+v", m)
	}
	p.s.Attach(p.s.reference, func(string) map[string]Mapping { return nil })
	if !p.s.Reconcile("w", p.now) {
		t.Fatal("kept the facts of another vendor")
	}
	m, _ := p.s.Lookup("w", "p", "m")
	if m.InputUSD != "1" || m.OutputUSD != "" || m.Review == nil || m.Review.Proposed.InputUSD != "100" || m.Review.Source != Provider || m.ReferenceID != "" {
		t.Fatalf("%+v", m)
	}
	if m = p.accept(m); m.InputUSD != "100" || m.OutputUSD != "" {
		t.Fatalf("%+v", m)
	}
}

// Each rate needs a review for a large change in both directions, from each
// synchronized source, in the ordinary price and in a tier.
func TestReviewCombinations(t *testing.T) {
	t.Parallel()
	base := Rates{InputUSD: "4", OutputUSD: "4", CachedUSD: "4", CacheWriteUSD: "4", Tiers: []metering.PriceTier{
		{AboveInput: 10, InputUSD: "4", OutputUSD: "4", CachedUSD: "4", CacheWriteUSD: "4"},
	}}
	fields := map[string]struct {
		ordinary func(*Rates) *string
		tier     func(*metering.PriceTier) *string
	}{
		"input":       {func(r *Rates) *string { return &r.InputUSD }, func(t *metering.PriceTier) *string { return &t.InputUSD }},
		"output":      {func(r *Rates) *string { return &r.OutputUSD }, func(t *metering.PriceTier) *string { return &t.OutputUSD }},
		"cache read":  {func(r *Rates) *string { return &r.CachedUSD }, func(t *metering.PriceTier) *string { return &t.CachedUSD }},
		"cache write": {func(r *Rates) *string { return &r.CacheWriteUSD }, func(t *metering.PriceTier) *string { return &t.CacheWriteUSD }},
	}
	for name, field := range fields {
		for _, inTier := range []bool{false, true} {
			for value, waits := range map[string]bool{"0": true, "0.9": true, "1": false, "16": false, "17": true} {
				eachSource(t, func(t *testing.T, p *priceSource) {
					p.set(base)
					next := base
					next.Tiers = []metering.PriceTier{base.Tiers[0]}
					if inTier {
						*field.tier(&next.Tiers[0]) = value
					} else {
						*field.ordinary(&next) = value
					}
					m := p.set(next)
					if (m.Review != nil) != waits {
						t.Fatalf("%s=%s tier=%t: %+v", name, value, inTier, m)
					}
					if waits {
						reload(t, p.s)
						if m, _ = p.s.Lookup("w", "p", "m"); !m.Rates().equal(base) || m.Review.Source != p.by || !m.Review.Proposed.equal(next) {
							t.Fatalf("%s=%s tier=%t: %+v", name, value, inTier, m)
						}
						m = p.accept(m)
					}
					if !m.Rates().equal(next) || m.Review != nil {
						t.Fatalf("%s=%s tier=%t: %+v", name, value, inTier, m)
					}
				})
			}
		}
	}
}

func TestReviewWithoutCacheRate(t *testing.T) {
	t.Parallel()
	eachSource(t, func(t *testing.T, p *priceSource) {
		cached := Rates{InputUSD: "1", CachedUSD: "0.01"}
		p.set(cached)
		m := p.set(Rates{InputUSD: "1"})
		if m.CachedUSD != "0.01" || m.Review == nil || m.Review.Source != p.by {
			t.Fatalf("cache reads cost 100 times more at once: %+v", m)
		}
		if m = p.accept(m); m.CachedUSD != "" {
			t.Fatalf("%+v", m)
		}
		if m = p.set(cached); m.CachedUSD != "" || m.Review == nil {
			t.Fatalf("cache reads cost 100 times less at once: %+v", m)
		}
	})
}

func TestReviewOfEditedModelWithoutRoute(t *testing.T) {
	t.Parallel()
	for _, refreshed := range []bool{false, true} {
		p := &priceSource{t, &State{}, day, ModelsDev}
		models := func(price string) *Reference {
			return referenceOf(p.now, "vendor", Update{ID: "edited", InputUSD: price}, Update{ID: "idle", InputUSD: price}, Update{ID: "unknown", InputUSD: price})
		}
		// An edit before the first models.dev data is an edit too.
		setModel(t, p.s, `{"Provider":"p","ID":"unknown","Context":10}`, day)
		attach(p.s, models("1"), Metered)
		setModel(t, p.s, `{"Provider":"p","ID":"edited","Context":10}`, day)
		if !p.s.AdoptStored("w") || p.s.AdoptStored("w") {
			t.Fatal("unexpected adoption")
		}
		p.now = p.now.Add(24 * time.Hour)
		attach(p.s, models("100"), Metered)
		if refreshed && !p.s.AdoptStored("w") {
			t.Fatal("not adopted")
		}
		if n := len(p.s.Workspaces["w"]["p"].Models); n != 2 {
			t.Fatal("stored a model that nobody edited", n)
		}
		rows := pending(t, p.s, `{}`)
		if len(rows) != 2 || rows[0].Model != "edited" || rows[1].Model != "unknown" {
			t.Fatalf("%+v", rows)
		}
		for _, row := range rows {
			m := listed(t, p.s)[row.Model]
			if m.Review == nil || m.Review.Proposal != row.Proposal || m.InputUSD != "1" || row.Current.InputUSD != "1" {
				t.Fatalf("the list and the review differ: %+v %+v", m, row)
			}
			raw, _ := json.Marshal(map[string]string{"Provider": "p", "ID": row.Model, "Proposal": row.Proposal, "Decision": "accept"})
			if out, err := p.s.Execute("w", "model.resolve", raw, p.now); err != nil || out.(Model).InputUSD != "100" || out.(Model).Context != 10 {
				t.Fatalf("%+v %v", out, err)
			}
		}
		if len(pending(t, p.s, `{"All":true}`)) != 0 {
			t.Fatal("an answered proposal came back")
		}
	}
}
