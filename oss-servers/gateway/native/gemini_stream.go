// SPDX-License-Identifier: Apache-2.0

package native

import (
	"bytes"
	"encoding/json"
	"io"

	"github.com/delinoio/mono/oss-servers/gateway/metering"
)

type geminiStreamFrame struct {
	streamError
	Candidates []struct {
		FinishReason json.RawMessage `json:"finishReason"`
	} `json:"candidates"`
	Feedback struct {
		BlockReason json.RawMessage `json:"blockReason"`
	} `json:"promptFeedback"`
	Usage json.RawMessage `json:"usageMetadata"`
}

func (frame geminiStreamFrame) terminal() bool {
	if geminiReasonSet(frame.Feedback.BlockReason, "BLOCK_REASON_UNSPECIFIED") {
		return true
	}
	for _, candidate := range frame.Candidates {
		if !geminiReasonSet(candidate.FinishReason, "FINISH_REASON_UNSPECIFIED") {
			return false
		}
	}
	return len(frame.Candidates) > 0
}

func geminiReasonSet(raw json.RawMessage, unspecified string) bool {
	var label string
	if json.Unmarshal(raw, &label) == nil {
		return label != "" && label != unspecified
	}
	// Google REST clients can request enum values as integers. Zero is
	// unspecified for both finish and block reasons.
	var code int32
	return json.Unmarshal(raw, &code) == nil && code > 0
}

func geminiJSONStreamUsage(body []byte) *metering.Usage {
	dec := json.NewDecoder(bytes.NewReader(body))
	if start, err := dec.Token(); err != nil || start != json.Delim('[') {
		return nil
	}
	var summary json.RawMessage
	var complete bool
	for dec.More() {
		var frame *geminiStreamFrame
		if err := dec.Decode(&frame); err != nil || frame == nil || frame.failed() {
			return nil
		}
		if len(frame.Candidates) > 0 || frame.Feedback.BlockReason != nil {
			complete = frame.terminal()
			// A generation frame can add billable work. Require a summary
			// on the terminal frame or in a later usage-only frame.
			summary = nil
		}
		if frame.Usage != nil {
			// Summaries are cumulative. A final usage-only frame may follow
			// the terminal reason, and an invalid final summary is unknown.
			summary = frame.Usage
		}
	}
	if end, err := dec.Token(); err != nil || end != json.Delim(']') || !complete {
		return nil
	}
	if _, err := dec.Token(); err != io.EOF {
		return nil
	}
	usage, ok := metering.ParseGeminiUsage(summary)
	if !ok {
		return nil
	}
	return &usage
}
