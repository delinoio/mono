// SPDX-License-Identifier: Apache-2.0

package metering

// PriceTier replaces the ordinary rates for a request whose total input exceeds
// AboveInput. Cache reads and writes count toward that total. Providers charge
// every token of such a request at the tier rates, not only the tokens above
// the threshold.
//
// An empty InputUSD keeps the ordinary input-side rates that the tier does not
// name. A tier that names InputUSD without a cache rate charges those tokens at
// its input rate. An empty OutputUSD keeps the ordinary output rates.
type PriceTier struct {
	AboveInput                                    int64
	InputUSD, OutputUSD, CachedUSD, CacheWriteUSD string
}

// Bound the stored size of a price. Providers document one or two tiers.
const maxTiers = 16

// ValidTiers requires ascending, unique and positive thresholds and at least
// one rate in each tier. The caller checks the syntax of each rate.
func ValidTiers(tiers []PriceTier, rate func(string) bool) bool {
	if len(tiers) > maxTiers {
		return false
	}
	var last int64
	for _, t := range tiers {
		if t.AboveInput <= last || t.InputUSD+t.OutputUSD+t.CachedUSD+t.CacheWriteUSD == "" {
			return false
		}
		last = t.AboveInput
		for _, v := range []string{t.InputUSD, t.OutputUSD, t.CachedUSD, t.CacheWriteUSD} {
			if v != "" && !rate(v) {
				return false
			}
		}
	}
	return true
}

// at returns the rates of a request with the given total input tokens.
func (p Price) at(input int64) Price {
	var tier PriceTier
	for _, t := range p.Tiers {
		if input > t.AboveInput && t.AboveInput > tier.AboveInput {
			tier = t
		}
	}
	p.Tiers = nil
	if tier.InputUSD != "" {
		p.InputUSD, p.CachedUSD, p.CacheWriteUSD = tier.InputUSD, tier.CachedUSD, tier.CacheWriteUSD
	} else {
		p.CachedUSD = fallback(tier.CachedUSD, p.CachedUSD)
		p.CacheWriteUSD = fallback(tier.CacheWriteUSD, p.CacheWriteUSD)
	}
	if tier.OutputUSD != "" {
		// A tier has no separate reasoning rate. Providers bill reasoning as
		// output, so an ordinary override must not discount the tier.
		p.OutputUSD, p.ReasoningUSD = tier.OutputUSD, ""
	}
	return p
}

// writesCostMore reports whether a cache write exceeds the input rate for a
// request of this size. An unknown rate is not comparable.
func (p Price) writesCostMore(input int64) bool {
	p = p.at(input)
	write, known := amount(p.CacheWriteUSD)
	ordinary, ok := amount(p.InputUSD)
	return known && ok && write.Cmp(ordinary) > 0
}
