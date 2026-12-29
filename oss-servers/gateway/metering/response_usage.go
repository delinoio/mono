// SPDX-License-Identifier: Apache-2.0

package metering

import (
	"encoding/json"
	"math"
)

// ParseResponseReport keeps a valid provider charge even when its token
// breakdown is unusable. In that case the charge is known and token usage
// remains incomplete.
func ParseResponseReport(body []byte) (Usage, bool) {
	if usage, ok := parseUsage(body, true); ok {
		return usage, true
	}
	var charge json.Number
	if err := json.Unmarshal(usageFields(usageObject(body))["cost"], &charge); err != nil {
		return Usage{}, false
	}
	if _, ok := amount(charge.String()); !ok {
		return Usage{}, false
	}
	return Usage{ChargeUSD: charge.String(), Incomplete: true}, true
}

// CoversResponseUsage checks whether a final background response reports the
// quantities needed to price it. Call after ParseResponseReport verifies the usage values.
// An explicit provider charge is authoritative and needs no rate-card coverage.
func CoversResponseUsage(body []byte, usage, estimate Usage, price Price, longCacheWrite bool) bool {
	data := usageFields(usageObject(body))
	input := responseCount(data["prompt_tokens"], data["input_tokens"], data["promptTokenCount"])
	output := responseCount(data["completion_tokens"], data["output_tokens"], data["candidatesTokenCount"])
	total := responseCount(data["total_tokens"], data["totalTokenCount"])
	if input.inconsistent || output.inconsistent || !total.agreesWith(usage.Tokens()) {
		return false
	}
	tiered := len(price.Tiers) > 0
	price = price.At(usage.Input)
	cached := fallback(price.CachedUSD, price.InputUSD)
	write := fallback(price.CacheWriteUSD, price.InputUSD)
	reasoning := fallback(price.ReasoningUSD, price.OutputUSD)
	if !input.present && (tiered || rateMayCharge(price.InputUSD) || rateMayCharge(cached) || rateMayCharge(write)) ||
		!output.present && (rateMayCharge(price.OutputUSD) || rateMayCharge(reasoning)) {
		return false
	}

	outputDetails := data.nested("output_tokens_details")
	completionDetails := data.nested("completion_tokens_details")
	cache := responseCacheCounts(data)
	reasoningTokens := responseCount(outputDetails["reasoning_tokens"], completionDetails["reasoning_tokens"], data["thoughtsTokenCount"])
	images := responseCount(data["images"], data["image_count"])
	if !cache.reads.agreesWith(usage.Cached) || !cache.writes.agreesWith(usage.CacheWrite) ||
		!cache.short.agreesWith(usage.CacheWrite5m) || !cache.long.agreesWith(usage.CacheWrite1h) ||
		!reasoningTokens.agreesWith(usage.Reasoning) || !images.agreesWith(usage.Images) {
		return false
	}
	longCacheWrite = longCacheWrite || estimate.CacheWrite1h > 0
	needsWriteCount := ratesDiffer(write, price.InputUSD) ||
		(estimate.CacheWrite5m > 0 || longCacheWrite) && price.cacheWriteRateDiffersFromInput(fiveMinutes) ||
		longCacheWrite && price.cacheWriteRateDiffersFromInput(oneHour)
	if usage.Input > usage.CacheWrite && !cache.reads.present && ratesDiffer(cached, price.InputUSD) ||
		usage.Input > usage.Cached && !cache.writes.present && needsWriteCount ||
		usage.Output > 0 && !reasoningTokens.present && ratesDiffer(reasoning, price.OutputUSD) {
		return false
	}
	if usage.CacheWrite > 0 && !cache.short.present && !cache.long.present &&
		longCacheWrite && !price.sameCacheWriteLifetimeRates() {
		return false
	}

	return (images.present || estimate.Images == 0 || !rateMayCharge(price.ImageUSD)) &&
		(data["audio_ms"] != nil || estimate.AudioMS == 0 || !rateMayCharge(price.AudioSecondUSD)) &&
		(data["video_ms"] != nil || estimate.VideoMS == 0 || !rateMayCharge(price.VideoSecondUSD))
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
