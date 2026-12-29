// SPDX-License-Identifier: Apache-2.0

package metering

import (
	"bytes"
	"encoding/json"
	"math"
)

type object map[string]json.RawMessage

func (o object) nested(name string) object {
	var v object
	if json.Unmarshal(o[name], &v) != nil {
		return nil
	}
	return v
}

// ReportsMedia says which input media quantities the usage summary of an
// object names. Parse reads an absent quantity as zero.
func ReportsMedia(body []byte) (images, audio bool) {
	var root object
	if json.Unmarshal(body, &root) != nil {
		return false, false
	}
	data := root.nested("usage")
	return data["images"] != nil || data["image_count"] != nil, data["audio_ms"] != nil
}

// CoversResponseMedia requires explicit quantities of potentially billable
// input media. An estimate cannot tell how much media a cancelled job used.
func CoversResponseMedia(body []byte, estimate Usage, price Price) bool {
	media := usageObject(body).nested("usage")
	needsCount := func(quantity int64, rate string) bool {
		if quantity == 0 {
			return false
		}
		p, known := amount(rate)
		return !known || p.Sign() != 0
	}
	return (media["images"] != nil || media["image_count"] != nil || !needsCount(estimate.Images, price.ImageUSD)) &&
		(media["audio_ms"] != nil || !needsCount(estimate.AudioMS, price.AudioSecondUSD)) &&
		(media["video_ms"] != nil || !needsCount(estimate.VideoMS, price.VideoSecondUSD))
}

func usageObject(body []byte) object {
	body = bytes.TrimSpace(bytes.TrimPrefix(bytes.TrimSpace(body), []byte("data:")))
	var root object
	if json.Unmarshal(body, &root) != nil {
		return nil
	}
	if nested := root.nested("response"); nested != nil {
		return nested
	}
	return root
}

// Parse reads a native usage summary, including the final summary in a
// Responses stream. It deliberately never infers usage from response text.
func Parse(body []byte) (Usage, bool) {
	root := usageObject(body)
	// Anthropic starts with provisional counts. Only a merged summary
	// can account for subsequent cumulative output deltas.
	var event string
	if json.Unmarshal(root["type"], &event) == nil && event == "message_start" {
		return Usage{}, false
	}
	if nested := root.nested("message"); nested != nil {
		root = nested
	}
	data := root.nested("usage")
	if data == nil {
		data = root.nested("usageMetadata")
	}
	if data == nil {
		data = root.nested("meta").nested("billed_units")
	}
	if data == nil {
		return Usage{}, false
	}

	var invalid, found bool
	count := func(obj object, names ...string) int64 {
		for _, name := range names {
			if raw, ok := obj[name]; ok {
				found = true
				var n int64
				if bytes.Equal(raw, []byte("null")) || json.Unmarshal(raw, &n) != nil || n < 0 {
					invalid = true
				}
				return n
			}
		}
		return 0
	}
	u := Usage{
		Input:   count(data, "prompt_tokens", "input_tokens", "promptTokenCount"),
		Output:  count(data, "completion_tokens", "output_tokens", "candidatesTokenCount"),
		Images:  count(data, "images", "image_count"),
		AudioMS: count(data, "audio_ms"),
		VideoMS: count(data, "video_ms"),
	}
	if raw := data["cost"]; raw != nil && !bytes.Equal(raw, []byte("null")) {
		var n json.Number
		if json.Unmarshal(raw, &n) != nil || n == "" {
			return Usage{}, false
		}
		u.ChargeUSD = n.String()
		found = true
	}
	// A delta from Anthropic reports cumulative output but omits input. It
	// cannot represent an entire request without the earlier start event.
	if !found || bytes.Equal(root["type"], []byte(`"message_delta"`)) && data["input_tokens"] == nil {
		return Usage{}, false
	}
	inputDetails := data.nested("input_tokens_details")
	if inputDetails == nil {
		inputDetails = data.nested("prompt_tokens_details")
	}
	outputDetails := data.nested("output_tokens_details")
	if outputDetails == nil {
		outputDetails = data.nested("completion_tokens_details")
	}
	u.Cached = count(inputDetails, "cached_tokens")
	// OpenAI and OpenRouter itemize cache writes inside the input tokens. Bound
	// the count for compatible servers that report it outside, so that one
	// unusual detail does not discard the usage and its reported charge.
	u.CacheWrite = min(count(inputDetails, "cache_write_tokens", "cache_creation_input_tokens"), max(0, u.Input-u.Cached))
	u.Reasoning = count(outputDetails, "reasoning_tokens")
	if data["cachedContentTokenCount"] != nil {
		u.Cached = count(data, "cachedContentTokenCount")
	}
	// Google itemizes thoughts outside the candidate count. Anthropic
	// itemizes cache reads and writes outside regular input tokens.
	if data["thoughtsTokenCount"] != nil {
		u.Reasoning = count(data, "thoughtsTokenCount")
		if u.Reasoning > math.MaxInt64-u.Output {
			return Usage{}, false
		}
		u.Output += u.Reasoning
	}
	if data["cache_read_input_tokens"] != nil || data["cache_creation_input_tokens"] != nil {
		u.Cached = count(data, "cache_read_input_tokens")
		created := count(data, "cache_creation_input_tokens")
		if math.MaxInt64-u.Cached-u.Input < created {
			return Usage{}, false
		}
		u.Input += u.Cached + created
		u.CacheWrite = created
		// Anthropic prices these writes by lifetime. Its default lifetime is 5
		// minutes, so a write without a reported one has it. An OpenAI-style
		// summary has prompt_tokens and keeps writes without a lifetime.
		if data["prompt_tokens"] == nil {
			u.CacheWrite1h = min(count(data.nested("cache_creation"), "ephemeral_1h_input_tokens"), created)
			u.CacheWrite5m = created - u.CacheWrite1h
		}
	}
	if invalid || !u.valid() {
		return Usage{}, false
	}
	return u, true
}
