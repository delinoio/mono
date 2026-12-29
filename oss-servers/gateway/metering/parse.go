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
	data := usageFields(root)
	// A delta from Anthropic reports cumulative output but omits input. It
	// cannot represent an entire request without the earlier start event.
	if bytes.Equal(root["type"], []byte(`"message_delta"`)) && data["input_tokens"] == nil {
		return Usage{}, false
	}
	return parseUsage(data, false)
}

// ParseGeminiStreamArray reads the last usage summary in a Gemini JSON stream.
// A later report supersedes earlier cumulative counts even if it is unusable.
func ParseGeminiStreamArray(body []byte) (Usage, bool) {
	decoder := json.NewDecoder(bytes.NewReader(body))
	if token, err := decoder.Token(); err != nil || token != json.Delim('[') {
		return Usage{}, false
	}
	var report json.RawMessage
	for decoder.More() {
		var event struct {
			UsageMetadata json.RawMessage `json:"usageMetadata"`
		}
		if err := decoder.Decode(&event); err != nil {
			return Usage{}, false
		}
		if event.UsageMetadata != nil {
			report = event.UsageMetadata
		}
	}
	if token, err := decoder.Token(); err != nil || token != json.Delim(']') || len(bytes.Trim(body[decoder.InputOffset():], " \t\r\n")) != 0 {
		return Usage{}, false
	}
	var data object
	if json.Unmarshal(report, &data) != nil {
		return Usage{}, false
	}
	return parseUsage(data, false)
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
	var toolUsePrompt int64
	if !backgroundResponse {
		toolUsePrompt = count(data, "toolUsePromptTokenCount")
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
			u.CacheWrite1h = min(count(data.nested("cache_creation"), "ephemeral_1h_input_tokens"), created)
			u.CacheWrite5m = created - u.CacheWrite1h
		}
	}
	// Gemini reports tool results as additional uncached input. Validate the
	// cache breakdown against the original prompt before adding these tokens.
	if invalid || !u.valid() || toolUsePrompt > math.MaxInt64-u.Tokens() {
		return Usage{}, false
	}
	u.Input += toolUsePrompt
	return u, true
}
