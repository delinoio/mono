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
	_, input, validInput := responseCount(data, "prompt_tokens", "input_tokens", "promptTokenCount")
	_, output, validOutput := responseCount(data, "completion_tokens", "output_tokens", "candidatesTokenCount")
	total, hasTotal, validTotal := responseCount(data, "total_tokens", "totalTokenCount")
	if !validInput || !validOutput || !validTotal || hasTotal && total != usage.Tokens() {
		return false
	}
	tiered := len(price.Tiers) > 0
	price = price.At(usage.Input)
	cached := fallback(price.CachedUSD, price.InputUSD)
	write := fallback(price.CacheWriteUSD, price.InputUSD)
	reasoning := fallback(price.ReasoningUSD, price.OutputUSD)
	if !input && (tiered || rateMayCharge(price.InputUSD) || rateMayCharge(cached) || rateMayCharge(write)) ||
		!output && (rateMayCharge(price.OutputUSD) || rateMayCharge(reasoning)) {
		return false
	}

	inputDetails := data.nested("input_tokens_details")
	if inputDetails == nil {
		inputDetails = data.nested("prompt_tokens_details")
	}
	outputDetails := data.nested("output_tokens_details")
	if outputDetails == nil {
		outputDetails = data.nested("completion_tokens_details")
	}
	cachedReported := inputDetails["cached_tokens"] != nil || data["cache_read_input_tokens"] != nil || data["cachedContentTokenCount"] != nil
	writesReported := inputDetails["cache_write_tokens"] != nil || inputDetails["cache_creation_input_tokens"] != nil || data["cache_creation_input_tokens"] != nil
	reasoningReported := outputDetails["reasoning_tokens"] != nil || data["thoughtsTokenCount"] != nil
	if usage.Input > usage.CacheWrite && !cachedReported && ratesDiffer(cached, price.InputUSD) ||
		usage.Input > usage.Cached && !writesReported && (ratesDiffer(write, price.InputUSD) || estimate.CacheWrite5m > 0 || estimate.CacheWrite1h > 0) ||
		usage.Output > 0 && !reasoningReported && ratesDiffer(reasoning, price.OutputUSD) {
		return false
	}

	return (data["images"] != nil || data["image_count"] != nil || estimate.Images == 0 || !rateMayCharge(price.ImageUSD)) &&
		(data["audio_ms"] != nil || estimate.AudioMS == 0 || !rateMayCharge(price.AudioSecondUSD)) &&
		(data["video_ms"] != nil || estimate.VideoMS == 0 || !rateMayCharge(price.VideoSecondUSD))
}

// A null quantity differs from an explicit zero. Multiple spellings must agree.
func responseCount(data object, names ...string) (count int64, present, valid bool) {
	for _, name := range names {
		raw, ok := data[name]
		if !ok {
			continue
		}
		var n *int64
		if err := json.Unmarshal(raw, &n); err != nil || n == nil || *n < 0 || present && count != *n {
			return 0, true, false
		}
		count, present = *n, true
	}
	return count, present, true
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
