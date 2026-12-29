// SPDX-License-Identifier: Apache-2.0

package native

import (
	"bytes"
	"encoding/json"
	"io"
	"slices"

	"github.com/delinoio/mono/oss-servers/gateway/metering"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/types/known/wrapperspb"
)

type geminiStreamFrame struct {
	streamError
	Candidates []struct {
		Index        geminiInt32     `json:"index"`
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

// geminiInt32 uses ProtoJSON's exact integer parser for decimal and exponent
// notation, including quoted numbers in integer fields.
type geminiInt32 int32

func (n *geminiInt32) UnmarshalJSON(raw []byte) error {
	if bytes.Equal(raw, []byte("null")) {
		*n = 0
		return nil
	}
	var value wrapperspb.Int32Value
	if err := protojson.Unmarshal(raw, &value); err != nil {
		return err
	}
	*n = geminiInt32(value.Value)
	return nil
}

type geminiTerminalReasons struct {
	numbered  []string
	namedOnly []string
}

// Numeric enum values follow the Gemini v1 and v1beta protobuf definitions.
// The REST reference also documents terminal labels without numeric values.
var geminiFinishReasons = geminiTerminalReasons{
	numbered: []string{
		1:  "STOP",
		2:  "MAX_TOKENS",
		3:  "SAFETY",
		4:  "RECITATION",
		5:  "OTHER",
		6:  "LANGUAGE",
		7:  "BLOCKLIST",
		8:  "PROHIBITED_CONTENT",
		9:  "SPII",
		10: "MALFORMED_FUNCTION_CALL",
		11: "IMAGE_SAFETY",
		12: "UNEXPECTED_TOOL_CALL",
		13: "TOO_MANY_TOOL_CALLS",
		14: "IMAGE_PROHIBITED_CONTENT",
		15: "IMAGE_OTHER",
		16: "NO_IMAGE",
		17: "IMAGE_RECITATION",
	},
	namedOnly: []string{"MISSING_THOUGHT_SIGNATURE", "MALFORMED_RESPONSE", "ESCALATION", "PUP_LIMITED_DISABLED"},
}

var geminiBlockReasons = geminiTerminalReasons{
	numbered: []string{
		1: "SAFETY",
		2: "OTHER",
		3: "BLOCKLIST",
		4: "PROHIBITED_CONTENT",
		5: "IMAGE_SAFETY",
	},
}

func (reasons geminiTerminalReasons) contains(raw json.RawMessage) bool {
	if !present(raw) {
		return false
	}
	var label string
	if json.Unmarshal(raw, &label) == nil {
		return label != "" && (slices.Contains(reasons.numbered, label) || slices.Contains(reasons.namedOnly, label))
	}
	var code geminiInt32
	return json.Unmarshal(raw, &code) == nil && code > 0 && int(code) < len(reasons.numbered) && reasons.numbered[code] != ""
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
	e.blocked = e.blocked || geminiBlockReasons.contains(frame.Feedback.BlockReason)
	if e.progress == nil && len(frame.Candidates) > 0 {
		e.progress = make(map[int32]geminiCandidateProgress)
	}
	for _, candidate := range frame.Candidates {
		index := int32(candidate.Index)
		prior := e.progress[index]
		if index < 0 || candidate.TokenCount < 0 || prior.frame == e.frameNumber {
			return false
		}
		e.progress[index] = geminiCandidateProgress{
			frame: e.frameNumber, tokens: max(prior.tokens, candidate.TokenCount),
			finished: geminiFinishReasons.contains(candidate.FinishReason),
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
