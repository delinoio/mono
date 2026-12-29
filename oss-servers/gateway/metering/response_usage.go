// SPDX-License-Identifier: Apache-2.0

package metering

import (
	"encoding/json"
	"math"
)

// ParseResponseReport reads an already verified terminal Responses object. A
// valid provider charge can be used when its token breakdown is incomplete.
func ParseResponseReport(body []byte) (Usage, bool) {
	data := verifiedResponseUsage(body)
	if usage, ok := parseUsage(data, true); ok {
		return usage, true
	}
	var charge json.Number
	if err := json.Unmarshal(data["cost"], &charge); err != nil {
		return Usage{}, false
	}
	if _, ok := amount(charge.String()); !ok {
		return Usage{}, false
	}
	return Usage{ChargeUSD: charge.String(), Incomplete: true}, true
}

func verifiedResponseUsage(body []byte) object {
	var response object
	if json.Unmarshal(body, &response) != nil {
		return nil
	}
	return usageFields(response)
}

// CoversResponseUsage checks whether a final background response reports the
// quantities needed to price it. Call after ParseResponseReport verifies the usage values.
// An explicit provider charge is authoritative and needs no rate-card coverage.
func CoversResponseUsage(body []byte, usage, estimate Usage, schedule Price, shortCacheWrite, longCacheWrite bool) bool {
	data := verifiedResponseUsage(body)
	if (estimate.AudioMS > 0 || estimate.AudioUnmeasured) && missingPricedAudio(data, schedule) {
		return false
	}
	input := responseCount(data["prompt_tokens"], data["input_tokens"], data["promptTokenCount"])
	output, reasoningTokens := responseOutputCounts(data)
	total := responseCount(data["total_tokens"], data["totalTokenCount"])
	if input.inconsistent || !output.agreesWith(usage.Output) || !total.agreesWith(usage.Tokens()) {
		return false
	}
	cache := responseCacheCounts(data)
	images := responseCount(data["images"], data["image_count"])
	if !cache.reads.agreesWith(usage.Cached) || !cache.writes.agreesWith(usage.CacheWrite) ||
		!cache.short.agreesWith(usage.CacheWrite5m) || !cache.long.agreesWith(usage.CacheWrite1h) ||
		!reasoningTokens.agreesWith(usage.Reasoning) || !images.agreesWith(usage.Images) {
		return false
	}
	longCacheWrite = longCacheWrite || estimate.CacheWrite1h > 0
	shortCacheWrite = shortCacheWrite || estimate.CacheWrite5m > 0 || longCacheWrite
	// Inclusive breakdowns only redistribute known input. A compatible report
	// can also count cache usage beside the input, making the reported input a
	// lower bound. A matching total rules out additional usage of that kind.
	split := cache.readsOutside || cache.writesOutside
	unknownInput := !input.present
	missingSeparateReads := !cache.reads.present && (unknownInput || !total.present && split)
	missingSeparateWrites := !cache.writes.present && (unknownInput || !total.present && (split || shortCacheWrite))
	maxInput := int64(math.MaxInt64) - usage.Output
	moreInput := usage.Input < maxInput && (unknownInput || missingSeparateReads || missingSeparateWrites)
	coversRates := func(rates Price) bool {
		cached := fallback(rates.CachedUSD, rates.InputUSD)
		write := fallback(rates.CacheWriteUSD, rates.InputUSD)
		reasoning := fallback(rates.ReasoningUSD, rates.OutputUSD)
		needsWriteCount := ratesDiffer(write, rates.InputUSD) ||
			shortCacheWrite && rates.cacheWriteRateDiffersFromInput(fiveMinutes) ||
			longCacheWrite && rates.cacheWriteRateDiffersFromInput(oneHour)
		return !(moreInput && (unknownInput && rateMayCharge(rates.InputUSD) || !rates.separateCacheIsFree(missingSeparateReads, missingSeparateWrites, longCacheWrite)) ||
			!output.present && (rateMayCharge(rates.OutputUSD) || rateMayCharge(reasoning)) ||
			usage.Input > usage.CacheWrite && !cache.reads.present && ratesDiffer(cached, rates.InputUSD) ||
			usage.Input > usage.Cached && !cache.writes.present && needsWriteCount ||
			usage.Output > 0 && !reasoningTokens.present && ratesDiffer(reasoning, rates.OutputUSD) ||
			usage.CacheWrite > 0 && !cache.short.present && !cache.long.present && longCacheWrite && !rates.sameCacheWriteLifetimeRates() ||
			!images.present && estimate.Images > 0 && rateMayCharge(rates.ImageUSD) ||
			data["video_ms"] == nil && estimate.VideoMS > 0 && rateMayCharge(rates.VideoSecondUSD))
	}
	current := schedule.At(usage.Input)
	charge, known := Cost(usage, current)
	if !known || !coversRates(current) {
		return false
	}
	if !moreInput {
		return true
	}
	// Unreported input can change the effective tier. Every reachable tier
	// must give the same charge and account for every omitted quantity.
	for _, tier := range schedule.Tiers {
		if tier.AboveInput < usage.Input || tier.AboveInput >= maxInput {
			continue
		}
		rates := schedule.At(tier.AboveInput + 1)
		if cost, ok := Cost(usage, rates); !ok || cost != charge || !coversRates(rates) {
			return false
		}
	}
	return true
}

func responseOutputCounts(data object) (output, reasoning responseQuantity) {
	output = responseCount(data["completion_tokens"], data["output_tokens"])
	candidates := responseCount(data["candidatesTokenCount"])
	thoughts := data["thoughtsTokenCount"]
	reasoning = responseCount(data.nested("output_tokens_details")["reasoning_tokens"],
		data.nested("completion_tokens_details")["reasoning_tokens"], thoughts)
	if output.inconsistent || candidates.inconsistent || reasoning.inconsistent {
		output.inconsistent = true
		return output, reasoning
	}
	if output.present {
		// Reasoning is already in an inclusive total. Compatible reports can
		// repeat that total as candidates or report candidates separately.
		if candidates.present && output.count != candidates.count {
			output.inconsistent = !reasoning.present || output.count-candidates.count != reasoning.count
		}
		return output, reasoning
	}
	if !candidates.present {
		return candidates, reasoning
	}
	if thoughts == nil {
		// An inclusive reasoning detail alone does not say whether the
		// candidate count already includes it.
		candidates.inconsistent = reasoning.count > 0
	} else if reasoning.count > math.MaxInt64-candidates.count {
		candidates.inconsistent = true
	} else {
		// Native Gemini candidate counts exclude separately reported thoughts.
		candidates.count += reasoning.count
	}
	return candidates, reasoning
}

func (p Price) separateCacheIsFree(reads, writes, long bool) bool {
	if reads && rateMayCharge(fallback(p.CachedUSD, p.InputUSD)) {
		return false
	}
	if !writes {
		return true
	}
	ordinary, known := p.writeRate(noCacheLifetime)
	short, knownShort := p.writeRate(fiveMinutes)
	extended, knownExtended := p.writeRate(oneHour)
	return known && ordinary.Sign() == 0 && knownShort && short.Sign() == 0 && (!long || knownExtended && extended.Sign() == 0)
}

func (p Price) cacheWriteRateDiffersFromInput(lifetime cacheLifetime) bool {
	write, knownWrite := p.writeRate(lifetime)
	input, knownInput := amount(p.InputUSD)
	return !knownWrite || !knownInput || write.Cmp(input) != 0
}

// If the request could use long writes and the report omits the split, the
// admission rates must give the same price for every possible lifetime.
func (p Price) sameCacheWriteLifetimeRates() bool {
	ordinary, known := p.writeRate(noCacheLifetime)
	short, knownShort := p.writeRate(fiveMinutes)
	long, knownLong := p.writeRate(oneHour)
	return known && knownShort && knownLong && short.Cmp(long) == 0 && ordinary.Cmp(long) == 0
}

type responseCacheQuantities struct {
	reads, writes, short, long  responseQuantity
	readsOutside, writesOutside bool
	invalidLifetimes            bool
}

func responseCacheCounts(data object) responseCacheQuantities {
	input := data.nested("input_tokens_details")
	prompt := data.nested("prompt_tokens_details")
	lifetimes := data.nested("cache_creation")
	read, write := data["cache_read_input_tokens"], data["cache_creation_input_tokens"]
	return responseCacheQuantities{
		reads: responseCount(input["cached_tokens"], prompt["cached_tokens"], data["cachedContentTokenCount"], read),
		writes: responseCount(input["cache_write_tokens"], input["cache_creation_input_tokens"],
			prompt["cache_write_tokens"], prompt["cache_creation_input_tokens"], write),
		short:            responseCount(lifetimes["ephemeral_5m_input_tokens"]),
		long:             responseCount(lifetimes["ephemeral_1h_input_tokens"]),
		invalidLifetimes: data["cache_creation"] != nil && string(data["cache_creation"]) != "null" && lifetimes == nil,
		// Standalone Anthropic counts sit outside the ordinary input count.
		// A count also named in an inclusive input breakdown is the same usage.
		readsOutside: read != nil && input["cached_tokens"] == nil && prompt["cached_tokens"] == nil && data["cachedContentTokenCount"] == nil,
		writesOutside: write != nil && input["cache_write_tokens"] == nil && input["cache_creation_input_tokens"] == nil &&
			prompt["cache_write_tokens"] == nil && prompt["cache_creation_input_tokens"] == nil,
	}
}

func normalizeResponseCache(data object, usage *Usage) bool {
	c := responseCacheCounts(data)
	if c.reads.inconsistent || c.writes.inconsistent || c.short.inconsistent || c.long.inconsistent || c.invalidLifetimes {
		return false
	}
	usage.Cached, usage.CacheWrite = c.reads.count, c.writes.count
	if c.readsOutside {
		if c.reads.count > math.MaxInt64-usage.Input {
			return false
		}
		usage.Input += c.reads.count
	}
	if c.writesOutside {
		if c.writes.count > math.MaxInt64-usage.Input {
			return false
		}
		usage.Input += c.writes.count
	}

	if !c.short.present && !c.long.present {
		if c.writesOutside && data["prompt_tokens"] == nil {
			usage.CacheWrite5m = c.writes.count
		}
		return true
	}
	if !c.writes.present || c.short.count > c.writes.count || c.long.count > c.writes.count-c.short.count {
		return false
	}
	usage.CacheWrite5m, usage.CacheWrite1h = c.short.count, c.long.count
	remaining := c.writes.count - c.short.count - c.long.count
	switch {
	case !c.short.present:
		usage.CacheWrite5m = remaining
	case !c.long.present:
		usage.CacheWrite1h = remaining
	default:
		return remaining == 0
	}
	return true
}

type responseQuantity struct {
	count        int64
	present      bool
	inconsistent bool
}

func (q responseQuantity) agreesWith(count int64) bool {
	return !q.inconsistent && (!q.present || q.count == count)
}

// A null quantity differs from an explicit zero. Multiple spellings must agree.
func responseCount(fields ...json.RawMessage) responseQuantity {
	var q responseQuantity
	for _, raw := range fields {
		if raw == nil {
			continue
		}
		var n *int64
		if err := json.Unmarshal(raw, &n); err != nil || n == nil || *n < 0 || q.present && q.count != *n {
			q.inconsistent = true
			break
		}
		q.count, q.present = *n, true
	}
	return q
}

func rateMayCharge(rate string) bool {
	p, known := amount(rate)
	return !known || p.Sign() != 0
}

func ratesDiffer(rate, ordinary string) bool {
	if rate == ordinary {
		return false
	}
	a, knownA := amount(rate)
	b, knownB := amount(ordinary)
	return !knownA || !knownB || a.Cmp(b) != 0
}
