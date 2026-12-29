// SPDX-License-Identifier: Apache-2.0

package metering

import "encoding/json"

// ParseResponseReport keeps a valid provider charge even when its token
// breakdown is unusable. In that case the charge is known and token usage
// remains incomplete.
func ParseResponseReport(body []byte) (Usage, bool) {
	if usage, ok := Parse(body); ok {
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
// quantities needed to price it. Call after Parse verifies the usage values.
// An explicit provider charge is authoritative and needs no rate-card coverage.
func CoversResponseUsage(body []byte, usage, estimate Usage, price Price) bool {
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

	inputDetails := data.nested("input_tokens_details")
	promptDetails := data.nested("prompt_tokens_details")
	outputDetails := data.nested("output_tokens_details")
	completionDetails := data.nested("completion_tokens_details")
	cacheReads := responseCount(inputDetails["cached_tokens"], promptDetails["cached_tokens"], data["cache_read_input_tokens"], data["cachedContentTokenCount"])
	cacheWrites := responseCount(inputDetails["cache_write_tokens"], inputDetails["cache_creation_input_tokens"],
		promptDetails["cache_write_tokens"], promptDetails["cache_creation_input_tokens"], data["cache_creation_input_tokens"])
	reasoningTokens := responseCount(outputDetails["reasoning_tokens"], completionDetails["reasoning_tokens"], data["thoughtsTokenCount"])
	images := responseCount(data["images"], data["image_count"])
	// The rate-card charge must use the reported quantities. The general
	// parser can prefer one detail object or clamp a cache-write count.
	if !cacheReads.agreesWith(usage.Cached) || !cacheWrites.agreesWith(usage.CacheWrite) ||
		!reasoningTokens.agreesWith(usage.Reasoning) || !images.agreesWith(usage.Images) {
		return false
	}
	if usage.Input > usage.CacheWrite && !cacheReads.present && ratesDiffer(cached, price.InputUSD) ||
		usage.Input > usage.Cached && !cacheWrites.present && (ratesDiffer(write, price.InputUSD) || estimate.CacheWrite5m > 0 || estimate.CacheWrite1h > 0) ||
		usage.Output > 0 && !reasoningTokens.present && ratesDiffer(reasoning, price.OutputUSD) {
		return false
	}

	return (images.present || estimate.Images == 0 || !rateMayCharge(price.ImageUSD)) &&
		(data["audio_ms"] != nil || estimate.AudioMS == 0 || !rateMayCharge(price.AudioSecondUSD)) &&
		(data["video_ms"] != nil || estimate.VideoMS == 0 || !rateMayCharge(price.VideoSecondUSD))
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
