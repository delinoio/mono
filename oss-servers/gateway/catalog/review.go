// SPDX-License-Identifier: Apache-2.0

package catalog

import (
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"maps"
	"math/big"
	"slices"
	"strings"
	"time"

	"github.com/delinoio/mono/oss-servers/gateway/metering"
	"github.com/delinoio/mono/oss-servers/gateway/schema"
)

// PriceReviewFactor is the largest change of a rate, up or down, that a sync
// applies without a review. Ordinary repricing stays within it. A wrong unit or
// a misplaced decimal point does not.
const PriceReviewFactor = 4

// Review is a price change that a sync did not apply. The current price stays
// in force until a person accepts the proposal or the source withdraws it.
type Review struct {
	// Proposal identifies the proposed rates, so that a decision cannot apply
	// to a proposal that replaced the one a person read.
	Proposal string
	Proposed Rates
	Source   Source
	At       time.Time
	Kept     bool `json:",omitempty"`
	// Held keeps the rates of each synchronized source that stay in force.
	Held map[Source]Layer `json:",omitempty"`
}

type Decision string

const (
	Accept Decision = "accept"
	Keep   Decision = "keep"
)

func (Decision) EnumValues() []string { return schema.Names(Accept, Keep) }

// PriceReview is one row of model.review.
type PriceReview struct {
	Provider, Model   string
	Current, Proposed Rates
	Source            Source
	At                time.Time
	Proposal          string
	Kept              bool
}

func proposal(r Rates) string {
	raw, _ := json.Marshal(r)
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:8])
}

func (r Rates) known() bool { return r.InputUSD != "" || r.OutputUSD != "" }

// zero reports a price whose known rates are all zero.
func (r Rates) zero() bool {
	if !r.known() || slices.ContainsFunc(r.Tiers, func(t metering.PriceTier) bool {
		return nonzero(t.InputUSD) || nonzero(t.OutputUSD) || nonzero(t.CachedUSD) || nonzero(t.CacheWriteUSD)
	}) {
		return false
	}
	return !nonzero(r.InputUSD) && !nonzero(r.OutputUSD) && !nonzero(r.CachedUSD) && !nonzero(r.CacheWriteUSD)
}

func nonzero(rate string) bool { return strings.Trim(rate, "0.") != "" }

func (r Rates) price() metering.Price {
	return metering.Price{InputUSD: r.InputUSD, OutputUSD: r.OutputUSD, CachedUSD: r.CachedUSD, CacheWriteUSD: r.CacheWriteUSD, Tiers: r.Tiers}
}

// jump reports a change that needs a review. An unknown or zero rate that gets
// a value applies at once, because it can only make the accounting stricter.
func jump(before, after string) bool {
	if !nonzero(before) || after == "" {
		return false
	}
	if !nonzero(after) {
		return true
	}
	old, ok := new(big.Rat).SetString(before)
	next, valid := new(big.Rat).SetString(after)
	if !ok || !valid {
		return true
	}
	factor := big.NewRat(PriceReviewFactor, 1)
	return next.Cmp(new(big.Rat).Mul(old, factor)) > 0 || old.Cmp(new(big.Rat).Mul(next, factor)) > 0
}

// synchronized lists the sources whose changes can need a review.
var synchronized = []Source{Provider, ModelsDev}

// held returns the rates in force of the synchronized sources. Without a
// pending review these are their latest rates.
func (m Model) held() map[Source]Layer {
	if m.Review != nil {
		return m.Review.Held
	}
	out := map[Source]Layer{}
	for _, source := range synchronized {
		out[source] = Layer{}.withRates(m.layer(source))
	}
	return out
}

// settle applies the layers, except for a price change that needs a review.
func (m Model) settle(layers map[Source]Layer, now time.Time) Model {
	return m.settleFrom(m.held(), layers, now)
}

// settleFrom compares the price that the latest rates of the synchronized
// sources give with the price that their held rates give. Both prices use the
// same manual values. A change of a manual value is a decision, so it applies
// at once and never causes a review by itself.
func (m Model) settleFrom(held, layers map[Source]Layer, now time.Time) Model {
	next := m.resolve(layers)
	inForce := maps.Clone(layers)
	for _, source := range synchronized {
		inForce[source] = layers[source].withRates(held[source])
	}
	current := m.resolve(inForce)
	input, output := suspicious(current.Rates(), next.Rates())
	if !input && !output {
		next.Review = nil
		next.record(m.Rates(), now)
		return next
	}
	proposed := next.Rates()
	review := Review{Proposal: proposal(proposed), Proposed: proposed, Source: next.changed(input), At: now, Held: map[Source]Layer{}}
	if m.Review != nil && m.Review.Proposal == review.Proposal {
		review.At, review.Kept = m.Review.At, m.Review.Kept
	}
	// Keep the latest facts of each source. The fields in force do not show the
	// proposed rates.
	current.Hidden = nil
	for _, source := range synchronized {
		if len(layers[source].At)+len(held[source].At) > 0 {
			current.hide(source, layers[source])
			review.Held[source] = held[source]
		}
	}
	current.Review = &review
	current.record(m.Rates(), now)
	return current
}

// changed names the source of a proposal for the input or the output side.
func (m Model) changed(input bool) Source {
	names := []string{"OutputUSD", "Tiers"}
	if input {
		names = []string{"InputUSD", "CachedUSD", "CacheWriteUSD", "Tiers"}
	}
	for _, name := range names {
		if source := m.Fields[name].Source; slices.Contains(synchronized, source) {
			return source
		}
	}
	return ""
}

// suspicious compares the rates in force for a request below, between and above
// every tier threshold of the two prices. It reports each side of the price.
// Compare what a cache token costs. Without its own rate that is the input rate.
func suspicious(before, after Rates) (input, output bool) {
	sizes := []int64{0}
	for _, tiers := range [][]metering.PriceTier{before.Tiers, after.Tiers} {
		for _, t := range tiers {
			sizes = append(sizes, t.AboveInput+1)
		}
	}
	for _, size := range sizes {
		old, next := before.price().At(size), after.price().At(size)
		input = input || jump(old.InputUSD, next.InputUSD) ||
			jump(cmp.Or(old.CachedUSD, old.InputUSD), cmp.Or(next.CachedUSD, next.InputUSD)) ||
			jump(cmp.Or(old.CacheWriteUSD, old.InputUSD), cmp.Or(next.CacheWriteUSD, next.InputUSD))
		output = output || jump(old.OutputUSD, next.OutputUSD)
	}
	return input, output
}

func (s *State) reviews(workspace, provider string, all bool) []PriceReview {
	out := []PriceReview{}
	for name, inv := range s.Workspaces[workspace] {
		if provider != "" && name != provider {
			continue
		}
		for id := range inv.Models {
			// Show the same reviews as model.list, also before the maintenance
			// worker stores newer models.dev facts.
			m := s.current(workspace, name, id)
			if r := m.Review; r != nil && (all || !r.Kept) {
				out = append(out, PriceReview{Provider: name, Model: id, Current: m.Rates(), Proposed: r.Proposed, Source: r.Source, At: r.At, Proposal: r.Proposal, Kept: r.Kept})
			}
		}
	}
	slices.SortFunc(out, func(a, b PriceReview) int {
		if c := strings.Compare(a.Provider, b.Provider); c != 0 {
			return c
		}
		return strings.Compare(a.Model, b.Model)
	})
	return out
}

func (s *State) decide(workspace, provider, id, answered string, decision Decision, now time.Time) (Model, error) {
	switch {
	case !validID(provider):
		return Model{}, schema.New(ErrInvalid, "/Provider", invalidID, "")
	case !validID(id):
		return Model{}, schema.New(ErrInvalid, "/ID", invalidID, "Use the Model value from model.review.")
	case answered == "":
		return Model{}, schema.New(ErrInvalid, "/Proposal", "A decision needs the proposal that it answers.", "Use the Proposal value from model.review.")
	case decision != Accept && decision != Keep:
		return Model{}, schema.OneOf(ErrInvalid, "/Decision", decision)
	}
	noReview := schema.New(ErrInvalid, "/ID", "This model has no price change to decide.", "Call model.review to list the price changes.")
	inv := s.Workspaces[workspace][provider]
	if inv == nil || inv.Models[id].ID == "" {
		return Model{}, noReview
	}
	m := s.current(workspace, provider, id)
	if m.Review == nil {
		return Model{}, noReview
	}
	if m.Review.Proposal != answered {
		return Model{}, schema.New(ErrReviewChanged, "/Proposal", "The proposed price is not the one that this decision names.", "Call model.review and decide about the current proposal.")
	}
	if decision == Keep {
		review := *m.Review
		review.Kept = true
		m.Review = &review
	} else {
		previous := m.Rates()
		m = m.resolve(map[Source]Layer{Manual: m.layer(Manual), Provider: m.layer(Provider), ModelsDev: m.layer(ModelsDev)})
		m.Review = nil
		m.record(previous, now)
	}
	inv.Models[id] = m
	result, _ := s.Lookup(workspace, provider, id)
	return result, nil
}
