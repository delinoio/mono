// SPDX-License-Identifier: Apache-2.0

package metering

import "github.com/delinoio/mono/oss-servers/gateway/schema"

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

// CheckTiers requires ascending, unique and positive thresholds and at least
// one rate in each tier. rate checks the syntax of one rate at its path. The
// error locates the first problem below /Tiers and wraps cause.
func CheckTiers(cause error, tiers []PriceTier, rate func(path, value string) error) error {
	if len(tiers) > maxTiers {
		return schema.New(cause, "/Tiers", "A price can have at most 16 tiers.", "")
	}
	var last int64
	for i, t := range tiers {
		if t.AboveInput <= last {
			return schema.New(cause, schema.Path("Tiers", i, "AboveInput"), "Each threshold must be positive and higher than the threshold of the previous tier.", "Order the tiers by AboveInput.")
		}
		if t.InputUSD+t.OutputUSD+t.CachedUSD+t.CacheWriteUSD == "" {
			return schema.New(cause, schema.Path("Tiers", i), "A tier needs at least one rate.", "Set InputUSD, OutputUSD, CachedUSD or CacheWriteUSD.")
		}
		last = t.AboveInput
		for _, r := range []struct{ name, value string }{{"InputUSD", t.InputUSD}, {"OutputUSD", t.OutputUSD}, {"CachedUSD", t.CachedUSD}, {"CacheWriteUSD", t.CacheWriteUSD}} {
			if r.value == "" {
				continue
			}
			if err := rate(schema.Path("Tiers", i, r.name), r.value); err != nil {
				return err
			}
		}
	}
	return nil
}

// At returns the rates of a request with the given total input tokens.
func (p Price) At(input int64) Price {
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

// writesCostMore reports whether a cache write of this lifetime exceeds the
// input rate for a request of this size. An unknown rate is not comparable.
func (p Price) writesCostMore(input int64, lifetime cacheLifetime) bool {
	p = p.At(input)
	write, known := p.writeRate(lifetime)
	ordinary, ok := amount(p.InputUSD)
	return known && ok && write.Cmp(ordinary) > 0
}
