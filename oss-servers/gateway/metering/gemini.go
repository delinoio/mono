// SPDX-License-Identifier: Apache-2.0

package metering

import (
	"bytes"
	"encoding/json"
	"io"
)

type geminiChunk struct {
	Type       string          `json:"type"`
	Error      json.RawMessage `json:"error"`
	Usage      json.RawMessage `json:"usageMetadata"`
	Candidates []struct {
		FinishReason json.RawMessage `json:"finishReason"`
	} `json:"candidates"`
	PromptFeedback struct {
		BlockReason json.RawMessage `json:"blockReason"`
	} `json:"promptFeedback"`
}

func geminiTerminalReason(raw json.RawMessage, unspecified string) bool {
	var name string
	if json.Unmarshal(raw, &name) == nil {
		return name != "" && name != unspecified
	}
	// Google can encode enums as integers. Zero means unspecified.
	var code int32
	return json.Unmarshal(raw, &code) == nil && code > 0
}

func (c geminiChunk) complete() bool {
	if geminiTerminalReason(c.PromptFeedback.BlockReason, "BLOCK_REASON_UNSPECIFIED") {
		return true
	}
	for _, candidate := range c.Candidates {
		if !geminiTerminalReason(candidate.FinishReason, "FINISH_REASON_UNSPECIFIED") {
			return false
		}
	}
	return len(c.Candidates) > 0
}

// ParseGeminiArray reads the last usage summary of a complete Gemini JSON
// array stream. Reports are cumulative, so the summaries are never added.
func ParseGeminiArray(body []byte) (Usage, bool) {
	d := json.NewDecoder(bytes.NewReader(body))
	if token, err := d.Token(); err != nil || token != json.Delim('[') {
		return Usage{}, false
	}
	var usage json.RawMessage
	var last *geminiChunk
	for d.More() {
		last = nil
		if d.Decode(&last) != nil || last == nil || last.Type == "error" ||
			last.Error != nil && !bytes.Equal(last.Error, []byte("null")) {
			return Usage{}, false
		}
		if last.Usage != nil {
			usage = last.Usage
		}
	}
	if token, err := d.Token(); err != nil || token != json.Delim(']') || last == nil || !last.complete() {
		return Usage{}, false
	}
	if _, err := d.Token(); err != io.EOF {
		return Usage{}, false
	}
	var data object
	if json.Unmarshal(usage, &data) != nil {
		return Usage{}, false
	}
	return parseUsage(data, false)
}
