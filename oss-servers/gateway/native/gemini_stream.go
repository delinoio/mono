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
		TokenCount   int64           `json:"tokenCount"`
		Content      struct {
			Parts []geminiStreamPart `json:"parts"`
		} `json:"content"`
	} `json:"candidates"`
	Feedback struct {
		BlockReason json.RawMessage `json:"blockReason"`
	} `json:"promptFeedback"`
	Usage json.RawMessage `json:"usageMetadata"`
}

type geminiStreamPart struct {
	Text                string    `json:"text"`
	Thought             bool      `json:"thought"`
	InlineData          *struct{} `json:"inlineData"`
	FileData            *struct{} `json:"fileData"`
	FunctionCall        *struct{} `json:"functionCall"`
	FunctionResponse    *struct{} `json:"functionResponse"`
	ExecutableCode      *struct{} `json:"executableCode"`
	CodeExecutionResult *struct{} `json:"codeExecutionResult"`
	ToolCall            *struct{} `json:"toolCall"`
	ToolResponse        *struct{} `json:"toolResponse"`
}

func (part geminiStreamPart) hasContent() bool {
	// A thought signature can travel in a part with empty text. Only the
	// Part data fields provide evidence that content was emitted.
	return part.Text != "" || part.InlineData != nil || part.FileData != nil ||
		part.FunctionCall != nil || part.FunctionResponse != nil || part.ExecutableCode != nil ||
		part.CodeExecutionResult != nil || part.ToolCall != nil || part.ToolResponse != nil
}

type geminiCandidateProgress struct {
	frame    int
	tokens   int64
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
			prior := progress[candidate.Index]
			if candidate.Index < 0 || candidate.TokenCount < 0 || prior.frame == frameNumber {
				return nil
			}
			progress[candidate.Index] = geminiCandidateProgress{
				frame: frameNumber, tokens: max(prior.tokens, candidate.TokenCount),
				finished: geminiReasonSet(candidate.FinishReason, "FINISH_REASON_UNSPECIFIED"),
			}
			for _, part := range candidate.Content.Parts {
				hasOutput = hasOutput || !part.Thought && part.hasContent()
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
	// Each candidate count covers that candidate alone. Check their
	// combined lower bound against candidate output, excluding thoughts.
	remaining := summary.Output - summary.Reasoning
	for index, candidate := range progress {
		if !candidate.finished || int(index) >= len(progress) || candidate.tokens > remaining {
			return nil
		}
		remaining -= candidate.tokens
	}
	return summary
}
