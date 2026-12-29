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
		Index        int32           `json:"index"`
		FinishReason json.RawMessage `json:"finishReason"`
		Content      struct {
			Parts []struct {
				Thought bool `json:"thought"`
			} `json:"parts"`
		} `json:"content"`
	} `json:"candidates"`
	Feedback struct {
		BlockReason json.RawMessage `json:"blockReason"`
	} `json:"promptFeedback"`
	Usage json.RawMessage `json:"usageMetadata"`
}

type geminiCandidateProgress struct {
	frame    int
	finished bool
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

func geminiJSONStreamUsage(body []byte, requestedCandidates int32) *metering.Usage {
	dec := json.NewDecoder(bytes.NewReader(body))
	if start, err := dec.Token(); err != nil || start != json.Delim('[') || requestedCandidates < 0 {
		return nil
	}
	progress := make(map[int32]geminiCandidateProgress)
	var evidence metering.GeminiUsageEvidence
	var summary *metering.Usage
	var blocked, hasOutput, hasThoughts bool
	for frameNumber := 1; dec.More(); frameNumber++ {
		var frame *geminiStreamFrame
		if err := dec.Decode(&frame); err != nil || frame == nil || frame.failed() {
			return nil
		}
		if len(frame.Candidates) > 0 || frame.Feedback.BlockReason != nil {
			// Require a summary on or after the last generation frame.
			summary = nil
		}
		blocked = blocked || geminiReasonSet(frame.Feedback.BlockReason, "BLOCK_REASON_UNSPECIFIED")
		for _, candidate := range frame.Candidates {
			if candidate.Index < 0 || progress[candidate.Index].frame == frameNumber {
				return nil
			}
			progress[candidate.Index] = geminiCandidateProgress{
				frame: frameNumber, finished: geminiReasonSet(candidate.FinishReason, "FINISH_REASON_UNSPECIFIED"),
			}
			for _, part := range candidate.Content.Parts {
				hasOutput = hasOutput || !part.Thought
				hasThoughts = hasThoughts || part.Thought
			}
		}
		if frame.Usage != nil {
			summary = evidence.Observe(frame.Usage, len(progress) > 0)
		}
	}
	if end, err := dec.Token(); err != nil || end != json.Delim(']') {
		return nil
	}
	if _, err := dec.Token(); err != io.EOF || summary == nil {
		return nil
	}
	if blocked {
		// Prompt-level blocks finish the request without any candidates.
		if len(progress) == 0 {
			return summary
		}
		return nil
	}
	if len(progress) < max(1, int(requestedCandidates)) ||
		hasOutput && summary.Output == summary.Reasoning || hasThoughts && summary.Reasoning == 0 {
		return nil
	}
	for index, candidate := range progress {
		if !candidate.finished || int(index) >= len(progress) {
			return nil
		}
	}
	return summary
}
