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

func usageFields(root object) object {
	if data := root.nested("usage"); data != nil {
		return data
	}
	if data := root.nested("usageMetadata"); data != nil {
		return data
	}
	return root.nested("meta").nested("billed_units")
}

// Parse reads a native usage summary, including the final summary in a
// Responses stream and the final cumulative summary in a Gemini stream JSON
// array. It deliberately never infers usage from response text.
func Parse(body []byte) (Usage, bool) {
	body = bytes.TrimSpace(bytes.TrimPrefix(bytes.TrimSpace(body), []byte("data:")))
	if len(body) > 0 && body[0] == '[' {
		return parseGeminiStream(body)
	}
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
	data := usageFields(root)
	// A delta from Anthropic reports cumulative output but omits input. It
	// cannot represent an entire request without the earlier start event.
	if bytes.Equal(root["type"], []byte(`"message_delta"`)) && data["input_tokens"] == nil {
		return Usage{}, false
	}
	return parseUsage(data, false)
}

// GeminiStreamComplete reports whether one Gemini response event carries a
// finish or block reason. Google encodes an enum as its name or, with
// enum-encoding=int, as a number.
func GeminiStreamComplete(event []byte) bool {
	var root object
	if json.Unmarshal(event, &root) != nil {
		return false
	}
	return geminiStreamComplete(root)
}

// GeminiStreamArrayComplete reports whether a Gemini stream response is one
// JSON array whose last element carries a finish or block reason and that has
// no error element.
func GeminiStreamArrayComplete(body []byte) bool {
	var events []object
	if json.Unmarshal(body, &events) != nil {
		return false
	}
	return geminiArrayComplete(events)
}

// parseGeminiStream reads the final usage summary of a stream that Google
// returns as one JSON array. The stream is complete only when its last element
// carries a finish or block reason and no element is an error.
func parseGeminiStream(body []byte) (Usage, bool) {
	var events []object
	if json.Unmarshal(body, &events) != nil || !geminiArrayComplete(events) {
		return Usage{}, false
	}
	for i := len(events) - 1; i >= 0; i-- {
		if events[i]["usageMetadata"] == nil && events[i]["usage"] == nil {
			continue
		}
		return parseUsage(usageFields(events[i]), false)
	}
	return Usage{}, false
}

func geminiArrayComplete(events []object) bool {
	if len(events) == 0 {
		return false
	}
	for _, event := range events {
		if raw := event["error"]; raw != nil && !bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
			return false
		}
	}
	return geminiStreamComplete(events[len(events)-1])
}

func geminiStreamComplete(event object) bool {
	var feedback object
	if json.Unmarshal(event["promptFeedback"], &feedback) == nil && geminiEnum(feedback["blockReason"]) {
		return true
	}
	var candidates []object
	if json.Unmarshal(event["candidates"], &candidates) != nil || len(candidates) == 0 {
		return false
	}
	for _, candidate := range candidates {
		if !geminiEnum(candidate["finishReason"]) {
			return false
		}
	}
	return true
}

// geminiEnum accepts a non-empty named enum or a positive numeric enum value.
// Zero, FINISH_REASON_UNSPECIFIED and BLOCK_REASON_UNSPECIFIED name the
// unspecified enum value, not a terminal reason.
func geminiEnum(raw json.RawMessage) bool {
	if len(raw) == 0 || bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
		return false
	}
	var name string
	if json.Unmarshal(raw, &name) == nil {
		return name != "" && name != "FINISH_REASON_UNSPECIFIED" && name != "BLOCK_REASON_UNSPECIFIED"
	}
	var value int64
	return json.Unmarshal(raw, &value) == nil && value > 0
}

func parseUsage(data object, backgroundResponse bool) (Usage, bool) {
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
	// cachedContentTokenCount is a subset of promptTokenCount, which excludes
	// the separate toolUsePromptTokenCount that also adds to input.
	promptTokens := u.Input
	if data["toolUsePromptTokenCount"] != nil {
		toolUsePrompt := count(data, "toolUsePromptTokenCount")
		if toolUsePrompt > math.MaxInt64-u.Input {
			return Usage{}, false
		}
		u.Input += toolUsePrompt
	}
	if raw := data["cost"]; raw != nil && !bytes.Equal(raw, []byte("null")) {
		var n json.Number
		if json.Unmarshal(raw, &n) != nil || n == "" {
			return Usage{}, false
		}
		u.ChargeUSD = n.String()
		found = true
	}
	if !found {
		return Usage{}, false
	}
	inputDetails := data.nested("input_tokens_details")
	if inputDetails == nil {
		inputDetails = data.nested("prompt_tokens_details")
	}
	u.Cached = count(inputDetails, "cached_tokens")
	// OpenAI and OpenRouter itemize cache writes inside the input tokens. Bound
	// the count for compatible servers that report it outside, so that one
	// unusual detail does not discard the usage and its reported charge.
	u.CacheWrite = min(count(inputDetails, "cache_write_tokens", "cache_creation_input_tokens"), max(0, u.Input-u.Cached))
	if data["cachedContentTokenCount"] != nil {
		u.Cached = count(data, "cachedContentTokenCount")
		if u.Cached > promptTokens {
			return Usage{}, false
		}
	}
	if backgroundResponse {
		output, reasoning := responseOutputCounts(data)
		if output.inconsistent {
			return Usage{}, false
		}
		u.Output, u.Reasoning = output.count, reasoning.count
	} else {
		outputDetails := data.nested("output_tokens_details")
		if outputDetails == nil {
			outputDetails = data.nested("completion_tokens_details")
		}
		u.Reasoning = count(outputDetails, "reasoning_tokens")
		// Google itemizes thoughts outside the candidate count.
		if data["thoughtsTokenCount"] != nil {
			u.Reasoning = count(data, "thoughtsTokenCount")
			if u.Reasoning > math.MaxInt64-u.Output {
				return Usage{}, false
			}
			u.Output += u.Reasoning
		}
	}
	if backgroundResponse {
		if !normalizeResponseCache(data, &u) {
			return Usage{}, false
		}
	} else if data["cache_read_input_tokens"] != nil || data["cache_creation_input_tokens"] != nil {
		// Anthropic itemizes cache reads and writes outside regular input.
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
			creation := data.nested("cache_creation")
			// Read both lifetime counts so that an invalid count rejects the
			// summary. A write without the 1-hour lifetime is a 5-minute write,
			// whether it reports that lifetime or omits it.
			count(creation, "ephemeral_5m_input_tokens")
			u.CacheWrite1h = min(count(creation, "ephemeral_1h_input_tokens"), created)
			u.CacheWrite5m = created - u.CacheWrite1h
		}
	}
	if invalid || !u.valid() {
		return Usage{}, false
	}
	if raw := data["totalTokenCount"]; raw != nil {
		var total *int64
		if json.Unmarshal(raw, &total) != nil || total == nil || *total < 0 || *total != u.Tokens() {
			return Usage{}, false
		}
	}
	return u, true
}
