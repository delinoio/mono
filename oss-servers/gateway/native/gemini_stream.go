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

type geminiStreamEvidence struct {
	frameNumber int
	progress    map[int32]geminiCandidateProgress
	counts      metering.GeminiUsageEvidence
	summary     *metering.Usage
	blocked     bool
	hasOutput   bool
	hasThoughts bool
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
	var evidence geminiStreamEvidence
	for dec.More() {
		var frame *geminiStreamFrame
		if err := dec.Decode(&frame); err != nil || !evidence.observe(frame) {
			return nil
		}
	}
	if end, err := dec.Token(); err != nil || end != json.Delim(']') {
		return nil
	}
	if _, err := dec.Token(); err != io.EOF {
		return nil
	}
	return evidence.finalUsage(requestedCandidates)
}

func (e *geminiStreamEvidence) observe(frame *geminiStreamFrame) bool {
	if frame == nil || frame.failed() {
		return false
	}
	e.frameNumber++
	if len(frame.Candidates) > 0 || frame.Feedback.BlockReason != nil {
		// Require a summary on or after the last generation frame.
		e.summary = nil
	}
	e.blocked = e.blocked || geminiReasonSet(frame.Feedback.BlockReason, "BLOCK_REASON_UNSPECIFIED")
	if e.progress == nil && len(frame.Candidates) > 0 {
		e.progress = make(map[int32]geminiCandidateProgress)
	}
	for _, candidate := range frame.Candidates {
		prior := e.progress[candidate.Index]
		if candidate.Index < 0 || candidate.TokenCount < 0 || prior.frame == e.frameNumber {
			return false
		}
		e.progress[candidate.Index] = geminiCandidateProgress{
			frame: e.frameNumber, tokens: max(prior.tokens, candidate.TokenCount),
			finished: geminiReasonSet(candidate.FinishReason, "FINISH_REASON_UNSPECIFIED"),
		}
		for _, part := range candidate.Content.Parts {
			e.hasOutput = e.hasOutput || !part.Thought && part.hasContent()
			e.hasThoughts = e.hasThoughts || part.Thought
		}
	}
	if frame.Usage != nil {
		e.summary = e.counts.Observe(frame.Usage, len(e.progress) > 0)
	}
	return true
}

func (e *geminiStreamEvidence) finalUsage(requestedCandidates int32) *metering.Usage {
	if e == nil || e.summary == nil || requestedCandidates < 0 {
		return nil
	}
	if e.blocked {
		// Prompt-level blocks finish the request without any candidates.
		if len(e.progress) == 0 {
			return e.summary
		}
		return nil
	}
	if len(e.progress) < max(1, int(requestedCandidates)) ||
		e.hasOutput && e.summary.Output == e.summary.Reasoning || e.hasThoughts && e.summary.Reasoning == 0 {
		return nil
	}
	// Each candidate count covers that candidate alone. Check their
	// combined lower bound against candidate output, excluding thoughts.
	remaining := e.summary.Output - e.summary.Reasoning
	for index, candidate := range e.progress {
		if !candidate.finished || int(index) >= len(e.progress) || candidate.tokens > remaining {
			return nil
		}
		remaining -= candidate.tokens
	}
	return e.summary
}
