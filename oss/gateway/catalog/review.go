// SPDX-License-Identifier: Apache-2.0

package catalog

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"math/big"
	"slices"
	"strings"
	"time"

	"github.com/delinoio/mono/oss/gateway/metering"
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
}

type Decision string

const (
	Accept Decision = "accept"
	Keep   Decision = "keep"
)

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

// settle applies the layers, except for a price change that needs a review.
// A side of the price that an operator sets or clears is a decision already.
func (m Model) settle(layers map[Source]Layer, now time.Time) Model {
	next := m.resolve(layers)
	input := m.Fields["InputUSD"].Source != Manual && next.Fields["InputUSD"].Source != Manual
	output := m.Fields["OutputUSD"].Source != Manual && next.Fields["OutputUSD"].Source != Manual
	previous := m.Rates()
	if !suspicious(previous, next.Rates(), input, output) {
		next.Review = nil
		next.record(previous, now)
		return next
	}
	proposed := next.Rates()
	source := next.Fields["InputUSD"].Source
	if !input || source == "" {
		source = next.Fields["OutputUSD"].Source
	}
	review := Review{Proposal: proposal(proposed), Proposed: proposed, Source: source, At: now}
	if m.Review != nil && m.Review.Proposal == review.Proposal {
		review.At, review.Kept = m.Review.At, m.Review.Kept
	}
	// Keep the complete layers. The fields in force no longer show them.
	for _, source := range []Source{Provider, ModelsDev} {
		if l, ok := layers[source]; ok && len(l.At) > 0 {
			next.hide(source, l)
		}
	}
	restore := func(name string) {
		for _, f := range fields {
			if f.name == name {
				f.copy(&next.Update, m.Update)
			}
		}
		if origin, ok := m.Fields[name]; ok {
			next.Fields[name] = origin
		} else {
			delete(next.Fields, name)
		}
	}
	if m.Fields["Tiers"].Source != Manual && next.Fields["Tiers"].Source != Manual {
		restore("Tiers")
		var higher Rates
		if !input {
			higher.InputUSD = next.InputUSD
		}
		if !output {
			higher.OutputUSD = next.OutputUSD
		}
		next.Tiers = higher.cover(m.Tiers, next.Rates())
		if len(next.Tiers) == 0 {
			delete(next.Fields, "Tiers")
		}
	}
	if input {
		restore("InputUSD")
		restore("CachedUSD")
		restore("CacheWriteUSD")
	}
	if output {
		restore("OutputUSD")
	}
	next.Review = &review
	next.record(previous, now)
	return next
}

// suspicious compares the rates in force for a request below, between and above
// every tier threshold of the two prices.
func suspicious(before, after Rates, input, output bool) bool {
	sizes := []int64{0}
	for _, tiers := range [][]metering.PriceTier{before.Tiers, after.Tiers} {
		for _, t := range tiers {
			sizes = append(sizes, t.AboveInput+1)
		}
	}
	for _, size := range sizes {
		old, next := before.price().At(size), after.price().At(size)
		if input && (jump(old.InputUSD, next.InputUSD) || jump(old.CachedUSD, next.CachedUSD) || jump(old.CacheWriteUSD, next.CacheWriteUSD)) ||
			output && jump(old.OutputUSD, next.OutputUSD) {
			return true
		}
	}
	return false
}

func (s *State) reviews(workspace, provider string, all bool) []PriceReview {
	out := []PriceReview{}
	for name, inv := range s.Workspaces[workspace] {
		if provider != "" && name != provider {
			continue
		}
		for id, m := range inv.Models {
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
	if !validID(provider) || !validID(id) || answered == "" || decision != Accept && decision != Keep {
		return Model{}, ErrInvalid
	}
	inv := s.Workspaces[workspace][provider]
	if inv == nil || inv.Models[id].Review == nil {
		return Model{}, ErrInvalid
	}
	m := inv.Models[id]
	if m.Review.Proposal != answered {
		return Model{}, ErrReviewChanged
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
