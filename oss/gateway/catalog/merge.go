// SPDX-License-Identifier: Apache-2.0

package catalog

import (
	"cmp"
	"maps"
	"slices"
	"time"

	"github.com/delinoio/mono/oss/gateway/metering"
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
	{"Features", func(u Update) bool { return u.Features != nil }, func(d *Update, s Update) { d.Features = slices.Clone(s.Features) }},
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
// gain cache charges from the list price. For the same reason a known output
// rate from a higher source also replaces the output rates of the tiers.
func (m Model) resolve(layers map[Source]Layer) Model {
	next := m
	next.Update, next.Fields, next.Hidden = Update{ID: m.ID}, map[string]Origin{}, nil
	if id, ok := m.Fields["ID"]; ok {
		next.Fields["ID"] = id
	}
	replaced := func(name string, by Source) bool {
		origin, known := next.Fields[name]
		return known && origin.Source != by
	}
	for _, source := range precedence {
		l, ok := layers[source]
		if !ok {
			continue
		}
		hidden := false
		inputReplaced, outputReplaced := replaced("InputUSD", source), replaced("OutputUSD", source)
		for _, f := range fields {
			if !f.present(l.Update) {
				continue
			}
			value := l.Update
			switch f.name {
			case "CachedUSD", "CacheWriteUSD":
				if inputReplaced {
					hidden = true
					continue
				}
			case "Tiers":
				value.Tiers = keepTiers(value.Tiers, !inputReplaced, !outputReplaced)
				hidden = hidden || !slices.Equal(value.Tiers, l.Tiers)
			}
			if replaced(f.name, source) {
				hidden = true
			} else if f.present(value) {
				f.copy(&next.Update, value)
				next.Fields[f.name] = Origin{source, l.At[f.name]}
			}
		}
		// Keep the replaced facts so that model.set can clear the value above
		// them without waiting for the next synchronization. The shared
		// reference retains the facts of models.dev.
		if hidden && source != ModelsDev {
			next.hide(source, l)
		}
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

func keepTiers(tiers []metering.PriceTier, input, output bool) []metering.PriceTier {
	var out []metering.PriceTier
	for _, t := range tiers {
		if !input {
			t.InputUSD, t.CachedUSD, t.CacheWriteUSD = "", "", ""
		}
		if !output {
			t.OutputUSD = ""
		}
		if t.InputUSD+t.OutputUSD+t.CachedUSD+t.CacheWriteUSD != "" {
			out = append(out, t)
		}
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
	if len(p.Tiers) == 0 {
		p.Tiers = keepTiers(r.Tiers, p.InputUSD == "", p.OutputUSD == "")
		for i := range p.Tiers {
			if t := &p.Tiers[i]; t.InputUSD != "" {
				t.CachedUSD = cmp.Or(p.CachedUSD, t.CachedUSD)
				t.CacheWriteUSD = cmp.Or(p.CacheWriteUSD, t.CacheWriteUSD)
			}
		}
	}
	if p.InputUSD == "" {
		p.InputUSD = r.InputUSD
		p.CachedUSD = cmp.Or(p.CachedUSD, r.CachedUSD)
		p.CacheWriteUSD = cmp.Or(p.CacheWriteUSD, r.CacheWriteUSD)
	}
	p.OutputUSD = cmp.Or(p.OutputUSD, r.OutputUSD)
	return p
}
