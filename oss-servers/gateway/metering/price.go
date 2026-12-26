// SPDX-License-Identifier: Apache-2.0

// Package metering prices usage at request-time rates, without retaining content.
package metering

import (
	"errors"
	"math"
	"math/big"
	"regexp"

	"github.com/delinoio/mono/oss-servers/gateway/schema"
)

var ErrInvalid = errors.New("invalid metering parameters")

// Price contains decimal USD per token or media unit. Empty rates are unknown.
// Without overrides, cache reads, cache writes and reasoning tokens use the
// ordinary token rates. CacheWriteUSD is one rate for all cache lifetimes.
type Price struct {
	Free                                         bool
	InputUSD, OutputUSD, CachedUSD, ReasoningUSD string
	ImageUSD, AudioSecondUSD, VideoSecondUSD     string
	ExpectedOutput, BytesPerToken                int64
	// Omit empty values so that a stored record or configuration without these
	// rates keeps its previous JSON form.
	CacheWriteUSD string      `json:",omitempty"`
	Tiers         []PriceTier `json:",omitempty"`
}

// Allow scientific notation from provider APIs. Bound the exponent before
// handing untrusted decimal strings to arbitrary precision arithmetic.
var decimal = regexp.MustCompile(`^[0-9]+(\.[0-9]+)?([eE][-+]?[0-9]{1,2})?$`)

func amount(s string) (*big.Rat, bool) {
	if len(s) > 64 || !decimal.MatchString(s) {
		return nil, false
	}
	return new(big.Rat).SetString(s)
}

func (p Price) Validate() error {
	if p.ExpectedOutput < 0 {
		return schema.New(ErrInvalid, "/ExpectedOutput", "This number must not be negative.", "")
	}
	if p.BytesPerToken < 0 || p.BytesPerToken > 1024 {
		return schema.New(ErrInvalid, "/BytesPerToken", "This number must be from 0 to 1024.", "")
	}
	check := func(path, value string) error {
		r, ok := amount(value)
		if !ok {
			return schema.New(ErrInvalid, path, "A price must be a nonnegative decimal string in USD.", "Token prices are per token. For 2.50 USD per million tokens use 0.0000025.")
		}
		if p.Free && r.Sign() != 0 {
			return schema.New(ErrInvalid, path, "A free route cannot have a price.", "Remove the price or set Free to false.")
		}
		return nil
	}
	for _, rate := range []struct{ name, value string }{
		{"InputUSD", p.InputUSD}, {"OutputUSD", p.OutputUSD}, {"CachedUSD", p.CachedUSD}, {"CacheWriteUSD", p.CacheWriteUSD}, {"ReasoningUSD", p.ReasoningUSD},
		{"ImageUSD", p.ImageUSD}, {"AudioSecondUSD", p.AudioSecondUSD}, {"VideoSecondUSD", p.VideoSecondUSD},
	} {
		if rate.value == "" {
			continue
		}
		if err := check(schema.Path(rate.name), rate.value); err != nil {
			return err
		}
	}
	return CheckTiers(ErrInvalid, p.Tiers, check)
}

// Input includes its disjoint Cached (cache read) and CacheWrite subsets.
// Output includes its Reasoning subset. ChargeUSD is optional. An explicit
// provider charge of "0" differs from an absent charge.
type Usage struct {
	Input, Output, Cached, Reasoning int64
	CacheWrite                       int64 `json:",omitempty"`
	Images, AudioMS, VideoMS         int64
	ChargeUSD                        string
	Incomplete                       bool
}

func (u Usage) valid() bool {
	if u.Input < 0 || u.Output < 0 || u.Cached < 0 || u.CacheWrite < 0 || u.Reasoning < 0 ||
		u.Images < 0 || u.AudioMS < 0 || u.VideoMS < 0 || u.Cached > u.Input || u.CacheWrite > u.Input-u.Cached ||
		u.Reasoning > u.Output || u.Input > math.MaxInt64-u.Output {
		return false
	}
	if u.ChargeUSD == "" {
		return true
	}
	_, ok := amount(u.ChargeUSD)
	return ok
}

func (u Usage) Tokens() int64 { return u.Input + u.Output }

// Cost returns a combined micro-USD amount rounded once, half up. A missing
// price, invalid quantity or overflow is unverified and must not debit zero.
func Cost(u Usage, p Price) (int64, bool) {
	if !u.valid() || p.Validate() != nil {
		return 0, false
	}
	if u.ChargeUSD != "" {
		charge, _ := amount(u.ChargeUSD)
		return micros(charge)
	}
	if p.Free {
		return 0, true
	}
	if u.Incomplete {
		return 0, false
	}
	if u.Tokens() == 0 && u.Images == 0 && u.AudioMS == 0 && u.VideoMS == 0 && p.InputUSD == "" && p.OutputUSD == "" {
		return 0, false
	}
	// Batch totals of independent inputs also select the tier here. That can
	// only raise the recorded cost for the ascending tiers that providers use.
	p = p.At(u.Input)
	total := new(big.Rat)
	for _, unit := range []struct {
		rate         string
		count, scale int64
	}{
		{p.InputUSD, u.Input - u.Cached - u.CacheWrite, 1},
		{p.OutputUSD, u.Output - u.Reasoning, 1},
		{fallback(p.CachedUSD, p.InputUSD), u.Cached, 1},
		{fallback(p.CacheWriteUSD, p.InputUSD), u.CacheWrite, 1},
		{fallback(p.ReasoningUSD, p.OutputUSD), u.Reasoning, 1},
		{p.ImageUSD, u.Images, 1},
		{p.AudioSecondUSD, u.AudioMS, 1000},
		{p.VideoSecondUSD, u.VideoMS, 1000},
	} {
		if unit.count == 0 {
			continue
		}
		rate, ok := amount(unit.rate)
		if !ok {
			return 0, false
		}
		total.Add(total, rate.Mul(rate, big.NewRat(unit.count, unit.scale)))
	}
	return micros(total)
}

func fallback(value, defaultValue string) string {
	if value != "" {
		return value
	}
	return defaultValue
}

func micros(usd *big.Rat) (int64, bool) {
	scaled := new(big.Rat).Mul(usd, big.NewRat(1_000_000, 1))
	scaled.Add(scaled, big.NewRat(1, 2))
	n := new(big.Int).Quo(scaled.Num(), scaled.Denom())
	if !n.IsInt64() {
		return 0, false
	}
	return n.Int64(), true
}
