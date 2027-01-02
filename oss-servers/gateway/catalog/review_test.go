// SPDX-License-Identifier: Apache-2.0

package catalog

import (
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/delinoio/mono/oss-servers/gateway/metering"
)

func referenceOf(at time.Time, id string, models ...Update) *Reference {
	section := Section{RefreshedAt: at, Models: map[string]Update{}}
	for _, m := range models {
		section.Models[m.ID] = m
	}
	return &Reference{Providers: map[string]Section{id: section}}
}

func attach(s *State, r *Reference, kind Kind) {
	s.Attach(r, func(string) map[string]Mapping { return map[string]Mapping{"p": {"vendor", kind}} })
}

func listed(t *testing.T, s *State) map[string]Model {
	t.Helper()
	rows, err := s.Execute("w", "model.list", nil, day)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]Model{}
	for _, m := range rows.([]Model) {
		out[m.ID] = m
	}
	return out
}

func pending(t *testing.T, s *State, input string) []PriceReview {
	t.Helper()
	rows, err := s.Execute("w", "model.review", json.RawMessage(input), day)
	if err != nil {
		t.Fatal(err)
	}
	return rows.([]PriceReview)
}

func TestReferencePrecedence(t *testing.T) {
	t.Parallel()
	var s State
	full := Update{ID: "m", InputUSD: "4", OutputUSD: "20", CachedUSD: "1", CacheWriteUSD: "5", Context: 1000, Features: []string{"tools"}, Deprecated: true}
	attach(&s, referenceOf(day, "vendor", full, Update{ID: "idle", InputUSD: "1"}), Metered)
	if rows := listed(t, &s); len(rows) != 2 || rows["m"].Fields["ID"].Source != ModelsDev || rows["m"].Fields["CachedUSD"] != (Origin{ModelsDev, day}) || !rows["m"].Deprecated {
		t.Fatalf("%+v", rows)
	}
	if len(s.Workspaces) != 0 {
		t.Fatal("a list stored a copy of the catalog")
	}
	if !s.Adopt("w", "p", "m") || s.Adopt("w", "p", "m") || s.Adopt("w", "p", "missing") || s.Adopt("w", "other", "m") {
		t.Fatal("unexpected adoption")
	}
	if len(s.Workspaces["w"]["p"].Models) != 1 {
		t.Fatal("adopted a model that no route uses")
	}
	if _, ok := s.Lookup("other", "p", "m"); ok {
		t.Fatal("cross-workspace adoption")
	}
	reload(t, &s)
	// The provider index knows the model but has no cache rates.
	if err := s.Sync("w", "p", []Update{{ID: "m", InputUSD: "3", Context: 500}}, day.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	attach(&s, referenceOf(day.Add(24*time.Hour), "vendor", full, Update{ID: "idle", InputUSD: "1"}), Metered)
	s.Adopt("w", "p", "m")
	m, _ := s.Lookup("w", "p", "m")
	if m.InputUSD != "3" || m.OutputUSD != "20" || m.CachedUSD != "" || m.Context != 500 || !slices.Equal(m.Features, []string{"tools"}) {
		t.Fatalf("%+v", m)
	}
	if m.Fields["InputUSD"].Source != Provider || m.Fields["OutputUSD"] != (Origin{ModelsDev, day.Add(24 * time.Hour)}) {
		t.Fatalf("%+v", m.Fields)
	}
	// models.dev adds no model to a provider with its own index.
	if rows := listed(t, &s); len(rows) != 1 {
		t.Fatalf("%+v", rows)
	}
	if s.Adopt("w", "p", "idle") {
		t.Fatal("adopted a model that the provider does not list")
	}
	setModel(t, &s, `{"Provider":"p","ID":"m","InputUSD":"1","OutputUSD":"2"}`, day.Add(25*time.Hour))
	m = setModel(t, &s, `{"Provider":"p","ID":"m","Clear":["InputUSD","OutputUSD"]}`, day.Add(26*time.Hour))
	if m.InputUSD != "3" || m.OutputUSD != "20" {
		t.Fatalf("%+v", m)
	}
	// An older copy on another replica never replaces newer facts.
	attach(&s, referenceOf(day, "vendor", Update{ID: "m", OutputUSD: "19"}), Metered)
	if s.Adopt("w", "p", "m") {
		t.Fatal("adopted older data")
	}
	if err := s.Sync("w", "p", []Update{{ID: "m", InputUSD: "3"}}, day.Add(27*time.Hour)); err != nil {
		t.Fatal(err)
	}
	if m, _ = s.Lookup("w", "p", "m"); m.OutputUSD != "20" {
		t.Fatalf("%+v", m)
	}
}

func TestReferenceOnlyProvidersHaveEmptySyncStatus(t *testing.T) {
	t.Parallel()
	var s State
	reference := &Reference{Providers: map[string]Section{
		"vendor-a": {RefreshedAt: day, Models: map[string]Update{"a": {ID: "a", Context: 1000}}},
		"vendor-b": {RefreshedAt: day, Models: map[string]Update{"b": {ID: "b", Context: 2000}}},
	}}
	mappings := map[string]Mapping{"p": {"vendor-a", Metered}, "q": {"vendor-b", Metered}}
	s.Attach(reference, func(string) map[string]Mapping { return mappings })
	setModel(t, &s, `{"Provider":"p","ID":"a","Context":4096}`, day.Add(time.Hour))
	status := func(provider string) (SyncStatus, error) {
		t.Helper()
		result, err := s.Execute("w", "model.status", json.RawMessage(`{"Provider":"`+provider+`"}`), day)
		if err != nil {
			return SyncStatus{}, err
		}
		return result.(SyncStatus), nil
	}
	for _, provider := range []string{"p", "q"} {
		got, err := status(provider)
		if err != nil || got != (SyncStatus{}) {
			t.Fatalf("%s: %+v %v", provider, got, err)
		}
	}
	if inv := s.Workspaces["w"]["q"]; inv != nil {
		t.Fatalf("status lookup created inventory: %+v", inv)
	}
	if _, err := status("unknown"); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("unknown provider: %v", err)
	}
	// An actual attempt replaces the empty status.
	attempt := day.Add(2 * time.Hour)
	if err := s.Sync("w", "q", []Update{{ID: "b"}}, attempt); err != nil {
		t.Fatal(err)
	}
	if got, err := status("q"); err != nil || !got.LastAttempt.Equal(attempt) || !got.LastSuccess.Equal(attempt) || got.Failed {
		t.Fatalf("after sync: %+v %v", got, err)
	}
}

func TestPartialProviderImageFeaturesPreserveReferenceFeatures(t *testing.T) {
	t.Parallel()
	want := []string{"streaming", "tools", "structured_outputs", "reasoning", "images"}
	for _, providerFirst := range []bool{false, true} {
		var s State
		attach(&s, referenceOf(day, "vendor", Update{ID: "m", Features: want}), Metered)
		if providerFirst {
			if err := s.Sync("w", "p", []Update{{ID: "m", Features: []string{"images"}, FeaturesPartial: true}}, day); err != nil {
				t.Fatal(err)
			}
			if !s.Adopt("w", "p", "m") {
				t.Fatal("model.dev features were not adopted")
			}
		} else {
			if !s.Adopt("w", "p", "m") {
				t.Fatal("model.dev features were not adopted")
			}
			if err := s.Sync("w", "p", []Update{{ID: "m", Features: []string{"images"}, FeaturesPartial: true}}, day); err != nil {
				t.Fatal(err)
			}
		}
		reload(t, &s)
		m, ok := s.Lookup("w", "p", "m")
		if !ok || !slices.Equal(m.Features, want) || m.Fields["Features"].Source != Provider || !m.FeaturesPartial {
			t.Fatalf("providerFirst=%t model=%+v", providerFirst, m)
		}
	}
	var s State
	attach(&s, referenceOf(day, "vendor", Update{ID: "m", Features: want}), Metered)
	if !s.Adopt("w", "p", "m") {
		t.Fatal("model.dev features were not adopted")
	}
	if err := s.Sync("w", "p", []Update{{ID: "m"}}, day.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if m, _ := s.Lookup("w", "p", "m"); !slices.Equal(m.Features, want) {
		t.Fatalf("an index row without feature data changed reference features: %+v", m)
	}
}

func TestIndexWithdrawsReferenceModels(t *testing.T) {
	t.Parallel()
	var s State
	attach(&s, referenceOf(day, "vendor", Update{ID: "gone", InputUSD: "1"}, Update{ID: "manual", InputUSD: "1", Context: 10}), Metered)
	s.Adopt("w", "p", "gone")
	setModel(t, &s, `{"Provider":"p","ID":"manual","OutputUSD":"2"}`, day)
	if err := s.Sync("w", "p", []Update{{ID: "listed"}}, day.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	rows := listed(t, &s)
	if len(rows) != 2 || rows["gone"].ID != "" || rows["manual"].InputUSD != "" || rows["manual"].Context != 0 || rows["manual"].OutputUSD != "2" || rows["manual"].Stale {
		t.Fatalf("%+v", rows)
	}
}

func TestReconcileChangedVendor(t *testing.T) {
	t.Parallel()
	var s State
	attach(&s, referenceOf(day, "vendor", Update{ID: "m", InputUSD: "1"}), Metered)
	s.Adopt("w", "p", "m")
	if s.Reconcile("w", day) {
		t.Fatal("reconciled an unchanged provider")
	}
	s.Attach(s.reference, func(string) map[string]Mapping { return map[string]Mapping{"p": {"another", Metered}} })
	if !s.Reconcile("w", day) {
		t.Fatal("kept another vendor's price")
	}
	if _, ok := s.Lookup("w", "p", "m"); ok {
		t.Fatal("kept another vendor's model")
	}
}

func TestZeroReferencePrice(t *testing.T) {
	t.Parallel()
	zero := Update{ID: "m", InputUSD: "0", OutputUSD: "0", CachedUSD: "0", Context: 10}
	for kind, want := range map[Kind]string{Metered: "", Subscription: "0"} {
		var s State
		attach(&s, referenceOf(day, "vendor", zero), kind)
		s.Adopt("w", "p", "m")
		m, _ := s.Lookup("w", "p", "m")
		if m.InputUSD != want || m.OutputUSD != want || m.Context != 10 {
			t.Errorf("%s: %+v", kind, m)
		}
		price := m.Rates().Fill(metering.Price{})
		cost, known := metering.Cost(metering.Usage{Input: 10, Output: 10}, price)
		if price.Free || cost != 0 || known != (kind == Subscription) {
			t.Errorf("%s: %+v %d %t", kind, price, cost, known)
		}
	}
	// A manual price does not turn the missing price into a known one.
	var edited State
	attach(&edited, referenceOf(day, "vendor", zero), Metered)
	setModel(t, &edited, `{"Provider":"p","ID":"m","InputUSD":"1","OutputUSD":"2"}`, day)
	attach(&edited, referenceOf(day.Add(time.Hour), "vendor", zero), Metered)
	edited.AdoptStored("w")
	if m := setModel(t, &edited, `{"Provider":"p","ID":"m","Clear":["InputUSD","OutputUSD"]}`, day.Add(2*time.Hour)); m.Rates().known() || m.Review != nil {
		t.Fatalf("clearing a manual price made the model free: %+v", m)
	}
	// One zero rate is a real price, for example of an embedding model.
	var s State
	attach(&s, referenceOf(day, "vendor", Update{ID: "m", InputUSD: "0.1", OutputUSD: "0"}), Metered)
	s.Adopt("w", "p", "m")
	if m, _ := s.Lookup("w", "p", "m"); m.OutputUSD != "0" {
		t.Fatalf("%+v", m)
	}
}

func TestSuspicious(t *testing.T) {
	t.Parallel()
	base := Rates{InputUSD: "4", OutputUSD: "20", CachedUSD: "0.4", CacheWriteUSD: "5"}
	with := func(change func(*Rates)) Rates { r := base; change(&r); return r }
	for name, tc := range map[string]struct {
		next Rates
		want bool
	}{
		"same":              {base, false},
		"at the factor":     {with(func(r *Rates) { r.InputUSD = "16" }), false},
		"above the factor":  {with(func(r *Rates) { r.InputUSD = "16.1" }), true},
		"down at factor":    {with(func(r *Rates) { r.OutputUSD = "5" }), false},
		"down below factor": {with(func(r *Rates) { r.OutputUSD = "4.9" }), true},
		"zero":              {with(func(r *Rates) { r.OutputUSD = "0.000" }), true},
		"zero cache":        {with(func(r *Rates) { r.CachedUSD = "0" }), true},
		"unknown output":    {with(func(r *Rates) { r.OutputUSD = "" }), false},
		// A cache token without its own rate costs the input rate.
		"no cache read rate":  {with(func(r *Rates) { r.CachedUSD = "" }), true},
		"no cache write rate": {with(func(r *Rates) { r.CacheWriteUSD = "" }), false},
		"tier without cache rate": {with(func(r *Rates) {
			r.Tiers = []metering.PriceTier{{AboveInput: 100, InputUSD: "4"}}
		}), true},
		"ordinary tier": {with(func(r *Rates) {
			r.Tiers = []metering.PriceTier{{AboveInput: 100, InputUSD: "8", CachedUSD: "0.8", CacheWriteUSD: "10"}}
		}), false},
		"tier far above": {with(func(r *Rates) { r.Tiers = []metering.PriceTier{{AboveInput: 100, InputUSD: "800"}} }), true},
	} {
		if input, output := suspicious(base, tc.next); (input || output) != tc.want {
			t.Error(name)
		}
	}
	if input, output := suspicious(with(func(r *Rates) { r.CachedUSD = "" }), base); !input || output {
		t.Error("a new cache rate far below the input rate needs a review")
	}
	for _, before := range []Rates{{}, {InputUSD: "0", OutputUSD: "0"}} {
		if input, output := suspicious(before, base); input || output {
			t.Error("a first price or the end of a zero price needs no review")
		}
	}
}

func TestPriceReview(t *testing.T) {
	t.Parallel()
	var s State
	now := day
	sync := func(input, output string) Model {
		t.Helper()
		now = now.Add(24 * time.Hour)
		if err := s.Sync("w", "p", []Update{{ID: "m", InputUSD: input, OutputUSD: output, CachedUSD: "0.4", Context: int64(now.Day())}}, now); err != nil {
			t.Fatal(err)
		}
		reload(t, &s)
		m, _ := s.Lookup("w", "p", "m")
		return m
	}
	if m := sync("4", "20"); m.Review != nil || m.InputUSD != "4" {
		t.Fatalf("a first price waited: %+v", m)
	}
	first := now
	m := sync("0", "20")
	if m.InputUSD != "4" || m.CachedUSD != "0.4" || m.Fields["InputUSD"].RefreshedAt != first || m.Context != int64(now.Day()) || len(m.History) != 1 {
		t.Fatalf("the current price changed: %+v", m)
	}
	rows := pending(t, &s, `{}`)
	if len(rows) != 1 || rows[0].Provider != "p" || rows[0].Model != "m" || rows[0].Current.InputUSD != "4" || rows[0].Proposed.InputUSD != "0" || rows[0].Source != Provider || !rows[0].At.Equal(now) || rows[0].Proposal == "" {
		t.Fatalf("%+v", rows)
	}
	asked := now
	if sync("0", "20"); !pending(t, &s, `{}`)[0].At.Equal(asked) {
		t.Fatal("the same proposal asked again")
	}
	resolve := func(proposal, decision string) (any, error) {
		raw, _ := json.Marshal(map[string]string{"Provider": "p", "ID": "m", "Proposal": proposal, "Decision": decision})
		return s.Execute("w", "model.resolve", raw, now)
	}
	if _, err := resolve(rows[0].Proposal, "maybe"); !errors.Is(err, ErrInvalid) {
		t.Fatal(err)
	}
	if _, err := resolve("other", "accept"); !errors.Is(err, ErrReviewChanged) {
		t.Fatal(err)
	}
	if m, err := resolve(rows[0].Proposal, "keep"); err != nil || m.(Model).InputUSD != "4" {
		t.Fatal(m, err)
	}
	if sync("0", "20"); len(pending(t, &s, `{}`)) != 0 || len(pending(t, &s, `{"All":true}`)) != 1 {
		t.Fatal("a kept price was asked again")
	}
	// A different proposal asks again, and its predecessor cannot be accepted.
	m = sync("0.1", "20")
	next := pending(t, &s, `{}`)
	if len(next) != 1 || next[0].Proposed.InputUSD != "0.1" || m.InputUSD != "4" {
		t.Fatalf("%+v", next)
	}
	if _, err := resolve(rows[0].Proposal, "accept"); !errors.Is(err, ErrReviewChanged) {
		t.Fatal(err)
	}
	accepted, err := resolve(next[0].Proposal, "accept")
	if err != nil || accepted.(Model).InputUSD != "0.1" || accepted.(Model).Review != nil || accepted.(Model).Hidden != nil || len(accepted.(Model).History) != 2 {
		t.Fatalf("%+v %v", accepted, err)
	}
	if m = sync("0.1", "20"); m.InputUSD != "0.1" || m.Review != nil {
		t.Fatalf("%+v", m)
	}
	// A withdrawn proposal needs no decision.
	sync("9", "20")
	if m = sync("0.2", "20"); m.InputUSD != "0.2" || len(pending(t, &s, `{}`)) != 0 {
		t.Fatalf("%+v", m)
	}
	if _, err := resolve(next[0].Proposal, "accept"); !errors.Is(err, ErrInvalid) {
		t.Fatal(err)
	}
}

func TestPriceReviewWithManualRate(t *testing.T) {
	t.Parallel()
	var s State
	sync := func(at time.Time, u Update) Model {
		t.Helper()
		u.ID = "m"
		if err := s.Sync("w", "p", []Update{u}, at); err != nil {
			t.Fatal(err)
		}
		m, _ := s.Lookup("w", "p", "m")
		return m
	}
	tiers := []metering.PriceTier{{AboveInput: 10, InputUSD: "8", OutputUSD: "40"}}
	sync(day, Update{InputUSD: "4", OutputUSD: "20", Tiers: tiers})
	if m := sync(day.Add(time.Hour), Update{InputUSD: "4", OutputUSD: "200", Tiers: tiers}); m.OutputUSD != "20" || len(m.Tiers) != 1 {
		t.Fatalf("%+v", m)
	}
	// A manual input rate applies at once and leaves the other side in review.
	m := setModel(t, &s, `{"Provider":"p","ID":"m","InputUSD":"100"}`, day.Add(2*time.Hour))
	if m.InputUSD != "100" || m.OutputUSD != "20" || m.Review == nil || m.Review.Proposed.OutputUSD != "200" || m.Tiers[0].InputUSD != "" {
		t.Fatalf("%+v", m)
	}
	m = setModel(t, &s, `{"Provider":"p","ID":"m","OutputUSD":"150"}`, day.Add(3*time.Hour))
	if m.OutputUSD != "150" || m.Review != nil {
		t.Fatalf("%+v", m)
	}
	// Clearing is a decision too.
	m = setModel(t, &s, `{"Provider":"p","ID":"m","Clear":["OutputUSD"]}`, day.Add(4*time.Hour))
	if m.OutputUSD != "200" || m.Review != nil {
		t.Fatalf("%+v", m)
	}
}

func TestReferencePriceReview(t *testing.T) {
	t.Parallel()
	var s State
	adopt := func(at time.Time, u Update) Model {
		t.Helper()
		u.ID = "m"
		attach(&s, referenceOf(at, "vendor", u), Metered)
		s.Adopt("w", "p", "m")
		reload(t, &s)
		attach(&s, referenceOf(at, "vendor", u), Metered)
		m, _ := s.Lookup("w", "p", "m")
		return m
	}
	adopt(day, Update{InputUSD: "4", OutputUSD: "20"})
	m := adopt(day.Add(24*time.Hour), Update{InputUSD: "0", OutputUSD: "0", Context: 7})
	if m.InputUSD != "4" || m.Context != 7 || m.Review == nil || m.Review.Source != ModelsDev {
		t.Fatalf("%+v", m)
	}
	// Another change must not lose the pending proposal.
	if m = setModel(t, &s, `{"Provider":"p","ID":"m","Replacement":"n"}`, day.Add(25*time.Hour)); m.Review == nil || m.InputUSD != "4" {
		t.Fatalf("%+v", m)
	}
	raw, _ := json.Marshal(map[string]string{"Provider": "p", "ID": "m", "Proposal": m.Review.Proposal, "Decision": "accept"})
	if _, err := s.Execute("w", "model.resolve", raw, day.Add(26*time.Hour)); err != nil {
		t.Fatal(err)
	}
	m = adopt(day.Add(48*time.Hour), Update{InputUSD: "0", OutputUSD: "0", Context: 7})
	if m.InputUSD != "0" || m.OutputUSD != "0" || m.Review != nil {
		t.Fatalf("an accepted zero price came back: %+v", m)
	}
}

func TestHistoryBound(t *testing.T) {
	t.Parallel()
	var s State
	for i := range maxHistory + 20 {
		price := "1"
		if i%2 == 1 {
			price = "2"
		}
		if err := s.Sync("w", "p", []Update{{ID: "m", InputUSD: price}}, day.Add(time.Duration(i)*time.Hour)); err != nil {
			t.Fatal(err)
		}
	}
	if m, _ := s.Lookup("w", "p", "m"); len(m.History) != maxHistory || !m.History[maxHistory-1].At.Equal(day.Add((maxHistory+19)*time.Hour)) {
		t.Fatal(len(m.History))
	}
}

func TestStateHoldsNoCatalog(t *testing.T) {
	t.Parallel()
	var s State
	s.Attach(EmbeddedReference(), func(string) map[string]Mapping { return map[string]Mapping{"p": {"openrouter", Metered}} })
	raw, err := json.Marshal(s)
	if err != nil || len(raw) > 512 || strings.Contains(string(raw), "openai/") {
		t.Fatal(len(raw), err)
	}
}

func TestEditDuringFailedSync(t *testing.T) {
	t.Parallel()
	var s State
	attach(&s, referenceOf(day, "vendor", Update{ID: "listed", InputUSD: "1"}), Metered)
	for _, id := range []string{"listed", "manual"} {
		setModel(t, &s, `{"Provider":"p","ID":"`+id+`","OutputUSD":"2"}`, day)
	}
	if err := s.Sync("w", "p", nil, day.Add(time.Hour)); err != ErrUnavailable {
		t.Fatal(err)
	}
	for _, id := range []string{"listed", "manual"} {
		if m := setModel(t, &s, `{"Provider":"p","ID":"`+id+`","Context":10}`, day.Add(2*time.Hour)); !m.Stale {
			t.Fatalf("the failed index is not reported: %+v", m)
		}
	}
	if err := s.Sync("w", "p", []Update{{ID: "other"}}, day.Add(3*time.Hour)); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"listed", "manual"} {
		if m, ok := s.Lookup("w", "p", id); !ok || m.Stale {
			t.Fatalf("an edit kept the failure of the index: %+v", m)
		}
	}
}
