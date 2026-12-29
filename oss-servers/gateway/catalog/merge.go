// SPDX-License-Identifier: Apache-2.0

package catalog

import (
	"cmp"
	"maps"
	"slices"
	"time"

	"github.com/delinoio/mono/oss-servers/gateway/metering"
)

// field describes one independently sourced model fact. The names are the JSON
// names of Update and the keys of Model.Fields.
type field struct {
	name    string
	present func(Update) bool
	copy    func(dst *Update, src Update)
}

var fields = []field{
	{"InputUSD", func(u Update) bool { return u.InputUSD != "" }, func(d *Update, s Update) { d.InputUSD = s.InputUSD }},
	{"OutputUSD", func(u Update) bool { return u.OutputUSD != "" }, func(d *Update, s Update) { d.OutputUSD = s.OutputUSD }},
	{"CachedUSD", func(u Update) bool { return u.CachedUSD != "" }, func(d *Update, s Update) { d.CachedUSD = s.CachedUSD }},
	{"CacheWriteUSD", func(u Update) bool { return u.CacheWriteUSD != "" }, func(d *Update, s Update) { d.CacheWriteUSD = s.CacheWriteUSD }},
	{"Tiers", func(u Update) bool { return len(u.Tiers) > 0 }, func(d *Update, s Update) { d.Tiers = slices.Clone(s.Tiers) }},
	{"Context", func(u Update) bool { return u.Context > 0 }, func(d *Update, s Update) { d.Context = s.Context }},
	{"Features", func(u Update) bool { return u.Features != nil }, func(d *Update, s Update) {
		d.Features = slices.Clone(s.Features)
		d.FeaturesPartial = s.FeaturesPartial
	}},
	{"RetiresAt", func(u Update) bool { return u.RetiresAt != nil }, func(d *Update, s Update) { d.RetiresAt = s.RetiresAt }},
	{"Deprecated", func(u Update) bool { return u.Deprecated }, func(d *Update, s Update) { d.Deprecated = s.Deprecated }},
	{"Replacement", func(u Update) bool { return u.Replacement != "" }, func(d *Update, s Update) { d.Replacement = s.Replacement }},
}

// Layer holds the facts of one source and when each fact was read.
type Layer struct {
	Update
	At map[string]time.Time
}

func (l *Layer) set(u Update, now time.Time) {
	for _, f := range fields {
		if f.present(u) {
			f.copy(&l.Update, u)
			l.At[f.name] = now
		}
	}
}

func (f field) rate() bool {
	switch f.name {
	case "InputUSD", "OutputUSD", "CachedUSD", "CacheWriteUSD", "Tiers":
		return true
	}
	return false
}

// withRates returns the facts of l with the rates of another layer.
func (l Layer) withRates(rates Layer) Layer {
	out := Layer{l.Update, map[string]time.Time{}}
	for _, f := range fields {
		from := l
		if f.rate() {
			from = rates
			f.copy(&out.Update, rates.Update)
		}
		if at, ok := from.At[f.name]; ok {
			out.At[f.name] = at
		}
	}
	return out
}

func (l *Layer) clear(name string) {
	for _, f := range fields {
		if f.name == name {
			f.copy(&l.Update, Update{})
			delete(l.At, name)
		}
	}
}

// layer returns every fact of one source, including those that a source with a
// higher precedence replaces.
func (m Model) layer(source Source) Layer {
	if hidden, ok := m.Hidden[source]; ok {
		return Layer{hidden.Update, maps.Clone(hidden.At)}
	}
	l := Layer{Update{ID: m.ID}, map[string]time.Time{}}
	for _, f := range fields {
		if origin := m.Fields[f.name]; origin.Source == source && f.present(m.Update) {
			f.copy(&l.Update, m.Update)
			l.At[f.name] = origin.RefreshedAt
		}
	}
	return l
}

// precedence lists the sources from the highest to the lowest.
var precedence = []Source{Manual, Provider, ModelsDev}

// resolve takes each fact from the highest source that knows it.
//
// The rates of one source belong together: its cache rates and tiers describe
// its own input rate. Do not combine them with an input rate from a higher
// source. Otherwise a contract or zero rate that an operator supplied would
// gain cache charges from the list price. See Rates.cover for the tiers.
func (m Model) resolve(layers map[Source]Layer) Model {
	// An image-only index row is an incomplete provider feature report. Keep
	// the image capability it verifies while retaining other features from
	// models.dev. Resolve this before source precedence so sync and adoption
	// order produce the same effective list.
	provider := layers[Provider]
	modelsDev := layers[ModelsDev]
	if provider.FeaturesPartial && provider.Features != nil {
		features := slices.Clone(modelsDev.Features)
		for _, feature := range provider.Features {
			if !slices.Contains(features, feature) {
				features = append(features, feature)
			}
		}
		provider.Features = features
		layers = maps.Clone(layers)
		layers[Provider] = provider
	}
	next := m
	next.Update, next.Fields, next.Hidden = Update{ID: m.ID}, map[string]Origin{}, nil
	if id, ok := m.Fields["ID"]; ok {
		next.Fields["ID"] = id
	}
	hidden := map[Source]bool{}
	above := map[Source]Rates{}
	for _, source := range precedence {
		l := layers[source]
		above[source] = next.Rates()
		for _, f := range fields {
			if f.name == "Tiers" || !f.present(l.Update) {
				continue
			}
			_, replaced := next.Fields[f.name]
			if f.name == "CachedUSD" || f.name == "CacheWriteUSD" {
				replaced = replaced || above[source].InputUSD != ""
			}
			if replaced {
				hidden[source] = true
				continue
			}
			f.copy(&next.Update, l.Update)
			next.Fields[f.name] = Origin{source, l.At[f.name]}
		}
	}
	ordinary := next.Rates()
	for _, source := range precedence {
		l := layers[source]
		tiers := above[source].cover(l.Tiers, ordinary)
		_, replaced := next.Fields["Tiers"]
		if replaced && len(l.Tiers) > 0 || !slices.Equal(tiers, l.Tiers) {
			hidden[source] = true
		}
		if !replaced && len(tiers) > 0 {
			next.Tiers = tiers
			next.Fields["Tiers"] = Origin{source, l.At["Tiers"]}
		}
	}
	// Keep the replaced facts so that model.set can clear the value above
	// them without waiting for the next synchronization.
	for source := range hidden {
		next.hide(source, layers[source])
	}
	return next
}

func (m *Model) hide(source Source, l Layer) {
	if m.Hidden == nil {
		m.Hidden = map[Source]Layer{}
	}
	m.Hidden[source] = l
}

// Bound the history that a daily synchronization can add to the state.
const maxHistory = 100

func (m *Model) record(previous Rates, now time.Time) {
	if previous.equal(m.Rates()) {
		return
	}
	m.History = append(slices.Clone(m.History), Price{At: now, Rates: m.Rates()})
	if extra := len(m.History) - maxHistory; extra > 0 {
		m.History = m.History[extra:]
	}
}

// cover returns the tiers of a lower source under the ordinary rates that a
// higher source or a route supplies. A higher rate also replaces the rates of
// the same kind in the tiers. A higher input rate replaces the complete input
// side, for the reason that resolve describes.
//
// Only the highest tier that a request exceeds applies. A tier that loses all
// of its rates therefore still ends the tier below it. Such a tier restates the
// ordinary rates of the combined price.
func (higher Rates) cover(tiers []metering.PriceTier, ordinary Rates) []metering.PriceTier {
	var out []metering.PriceTier
	for _, t := range tiers {
		if higher.InputUSD != "" {
			t.InputUSD, t.CachedUSD, t.CacheWriteUSD = "", "", ""
		} else {
			// A tier without an input rate or this cache rate already keeps the
			// ordinary cache rate.
			if t.InputUSD+t.CachedUSD != "" {
				t.CachedUSD = cmp.Or(higher.CachedUSD, t.CachedUSD)
			}
			if t.InputUSD+t.CacheWriteUSD != "" {
				t.CacheWriteUSD = cmp.Or(higher.CacheWriteUSD, t.CacheWriteUSD)
			}
		}
		if higher.OutputUSD != "" {
			t.OutputUSD = ""
		}
		if t == (metering.PriceTier{AboveInput: t.AboveInput}) {
			if len(out) == 0 {
				continue
			}
			t.InputUSD, t.CachedUSD, t.CacheWriteUSD = ordinary.InputUSD, ordinary.CachedUSD, ordinary.CacheWriteUSD
			if t.InputUSD+t.CachedUSD+t.CacheWriteUSD == "" {
				// Restate the output rate only when no input rate is known,
				// because it also replaces a separate reasoning rate.
				t.OutputUSD = ordinary.OutputUSD
			}
		}
		out = append(out, t)
	}
	return out
}

// Rates is the token price of a model. Every rate is decimal USD per token.
type Rates struct {
	InputUSD, OutputUSD string
	CachedUSD           string               `json:",omitempty"`
	CacheWriteUSD       string               `json:",omitempty"`
	Tiers               []metering.PriceTier `json:",omitempty"`
}

func (u Update) Rates() Rates {
	return Rates{u.InputUSD, u.OutputUSD, u.CachedUSD, u.CacheWriteUSD, u.Tiers}
}

func (r Rates) equal(other Rates) bool {
	return r.InputUSD == other.InputUSD && r.OutputUSD == other.OutputUSD && r.CachedUSD == other.CachedUSD &&
		r.CacheWriteUSD == other.CacheWriteUSD && slices.Equal(r.Tiers, other.Tiers)
}

// Fill supplies the rates that a route leaves unset. A route that names its
// own input rate keeps its cache rates and tiers, for the reason that resolve
// describes.
func (r Rates) Fill(p metering.Price) metering.Price {
	if p.Free {
		return p
	}
	higher := Rates{InputUSD: p.InputUSD, OutputUSD: p.OutputUSD, CachedUSD: p.CachedUSD, CacheWriteUSD: p.CacheWriteUSD}
	if p.InputUSD == "" {
		p.InputUSD = r.InputUSD
		p.CachedUSD = cmp.Or(p.CachedUSD, r.CachedUSD)
		p.CacheWriteUSD = cmp.Or(p.CacheWriteUSD, r.CacheWriteUSD)
	}
	p.OutputUSD = cmp.Or(p.OutputUSD, r.OutputUSD)
	if len(p.Tiers) == 0 {
		p.Tiers = higher.cover(r.Tiers, Rates{InputUSD: p.InputUSD, OutputUSD: p.OutputUSD, CachedUSD: p.CachedUSD, CacheWriteUSD: p.CacheWriteUSD})
	}
	return p
}
