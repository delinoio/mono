// SPDX-License-Identifier: Apache-2.0

package native

import (
	"bytes"
	"encoding/json"
	"io"
	"regexp"
	"slices"
	"strings"

	"github.com/delinoio/mono/oss-servers/gateway/internal/geminijson"
	"github.com/delinoio/mono/oss-servers/gateway/metering"
)

type geminiStreamFrame struct {
	streamError
	Candidates  geminijson.Messages[geminiStreamCandidate]
	BlockReason json.RawMessage
	Usage       json.RawMessage
}

func (frame *geminiStreamFrame) UnmarshalJSON(raw []byte) error {
	var feedback json.RawMessage
	if err := geminijson.UnmarshalObject(raw, map[string]any{
		"type": &frame.Type, "error": &frame.Error,
		"candidates": &frame.Candidates, "promptFeedback": &feedback, "usageMetadata": &frame.Usage,
	}); err != nil {
		return err
	}
	if feedback != nil {
		return geminijson.UnmarshalObject(feedback, map[string]any{"blockReason": &frame.BlockReason})
	}
	return nil
}

type geminiStreamCandidate struct {
	Index        geminijson.Int32
	FinishReason json.RawMessage
	TokenCount   geminijson.Int32
	Content      struct {
		Parts geminijson.Messages[geminiStreamPart] `json:"parts"`
	}
}

func (candidate *geminiStreamCandidate) UnmarshalJSON(raw []byte) error {
	return geminijson.UnmarshalObject(raw, map[string]any{
		"index": &candidate.Index, "finishReason": &candidate.FinishReason,
		"tokenCount": &candidate.TokenCount, "content": &candidate.Content,
	})
}

type geminiStreamPart struct {
	Text                string
	Thought             bool
	InlineData          *geminiStreamMedia
	FileData            *geminiStreamMedia
	FunctionCall        *geminiStreamFunctionCall
	FunctionResponse    *struct{}
	ExecutableCode      *struct{}
	CodeExecutionResult *struct{}
	ToolCall            *geminiStreamToolCall
	ToolResponse        *struct{}
}

func (part *geminiStreamPart) UnmarshalJSON(raw []byte) error {
	var object geminijson.Object
	if err := json.Unmarshal(raw, &object); err != nil {
		return err
	}
	thought, err := object.Lookup("thought")
	if err != nil {
		return err
	}
	if thought != nil {
		if err := json.Unmarshal(thought, &part.Thought); err != nil {
			return err
		}
	}
	return object.DecodeOneof(map[string]any{
		"text": &part.Text, "inlineData": &part.InlineData, "fileData": &part.FileData,
		"functionCall": &part.FunctionCall, "functionResponse": &part.FunctionResponse,
		"executableCode": &part.ExecutableCode, "codeExecutionResult": &part.CodeExecutionResult,
		"toolCall": &part.ToolCall, "toolResponse": &part.ToolResponse,
	})
}

type geminiStreamFunctionCall struct {
	ID   string
	Name string
	Args geminijson.Object
}

func (call *geminiStreamFunctionCall) UnmarshalJSON(raw []byte) error {
	return geminijson.UnmarshalObject(raw, map[string]any{"id": &call.ID, "name": &call.Name, "args": &call.Args})
}

var geminiFunctionName = regexp.MustCompile(`^[A-Za-z0-9_-]{1,128}$`)

func (call *geminiStreamFunctionCall) valid() bool {
	return call != nil && geminiFunctionName.MatchString(call.Name)
}

type geminiStreamToolCall struct {
	ID   string
	Name string
	Type json.RawMessage
	Args geminijson.Object
}

func (call *geminiStreamToolCall) UnmarshalJSON(raw []byte) error {
	return geminijson.UnmarshalObject(raw, map[string]any{
		"id": &call.ID, "toolName": &call.Name, "toolType": &call.Type, "args": &call.Args,
	})
}

var geminiToolTypeName = regexp.MustCompile(`^[A-Z][A-Z0-9_]*$`)

func (call *geminiStreamToolCall) valid() bool {
	if call == nil || !present(call.Type) {
		return false
	}
	var label string
	if json.Unmarshal(call.Type, &label) == nil {
		return label != "TOOL_TYPE_UNSPECIFIED" && geminiToolTypeName.MatchString(label)
	}
	var code geminijson.Int32
	return json.Unmarshal(call.Type, &code) == nil && code > 0
}

type geminiStreamMedia struct {
	MIMEType string
}

func (media *geminiStreamMedia) UnmarshalJSON(raw []byte) error {
	return geminijson.UnmarshalObject(raw, map[string]any{"mimeType": &media.MIMEType})
}

func (media *geminiStreamMedia) isImage() bool {
	return media != nil && strings.HasPrefix(strings.ToLower(media.MIMEType), "image/")
}

func (part geminiStreamPart) hasContent() bool {
	// A thought signature can travel in a part with empty text. Only the
	// Part data fields provide evidence that content was emitted.
	return part.Text != "" || part.InlineData != nil || part.FileData != nil ||
		part.FunctionCall != nil || part.FunctionResponse != nil || part.ExecutableCode != nil ||
		part.CodeExecutionResult != nil || part.ToolCall != nil || part.ToolResponse != nil
}

type geminiCandidateProgress struct {
	frame        int
	tokens       int64
	finishReason string
	hasText      bool
	hasImage     bool
	hasCall      bool
}

type geminiStreamEvidence struct {
	requestedCandidates int32
	frameNumber         int
	progress            map[int32]geminiCandidateProgress
	counts              metering.GeminiUsageEvidence
	summary             *metering.GeminiUsageSummary
	blockReason         string
	hasOutput           bool
	hasThoughts         bool
}

type geminiTerminalReasons struct {
	unspecified string
	numbered    []string
	namedOnly   []string
}

// Numeric enum values follow the Gemini v1 and v1beta protobuf definitions.
// The REST reference also documents terminal labels without numeric values.
var geminiFinishReasons = geminiTerminalReasons{
	unspecified: "FINISH_REASON_UNSPECIFIED",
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
	unspecified: "BLOCK_REASON_UNSPECIFIED",
	numbered: []string{
		1: "SAFETY",
		2: "OTHER",
		3: "BLOCKLIST",
		4: "PROHIBITED_CONTENT",
		5: "IMAGE_SAFETY",
	},
}

func (reasons geminiTerminalReasons) canonical(raw json.RawMessage) (string, bool) {
	if !present(raw) {
		return "", true
	}
	var label string
	if json.Unmarshal(raw, &label) == nil {
		if label == "" || label == reasons.unspecified {
			return "", true
		}
		return label, slices.Contains(reasons.numbered, label) || slices.Contains(reasons.namedOnly, label)
	}
	var code geminijson.Int32
	if json.Unmarshal(raw, &code) != nil || code < 0 || int(code) >= len(reasons.numbered) {
		return "", false
	}
	return reasons.numbered[code], code == 0 || reasons.numbered[code] != ""
}

func geminiJSONStreamUsage(body []byte, requestedCandidates int32) *metering.Usage {
	dec := json.NewDecoder(bytes.NewReader(body))
	if start, err := dec.Token(); err != nil || start != json.Delim('[') || requestedCandidates < 0 {
		return nil
	}
	evidence := geminiStreamEvidence{requestedCandidates: requestedCandidates}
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
	return evidence.finalUsage()
}

func (e *geminiStreamEvidence) observe(frame *geminiStreamFrame) bool {
	if frame == nil || frame.failed() {
		return false
	}
	e.frameNumber++
	blockReason, valid := geminiBlockReasons.canonical(frame.BlockReason)
	if !valid || blockReason != "" && e.blockReason != "" && blockReason != e.blockReason {
		return false
	}
	if blockReason != "" && e.blockReason == "" {
		e.blockReason = blockReason
		e.summary = nil
	}
	if e.blockReason != "" && (len(e.progress) > 0 || len(frame.Candidates) > 0) {
		return false
	}
	if e.progress == nil && len(frame.Candidates) > 0 {
		e.progress = make(map[int32]geminiCandidateProgress)
	}
	for _, candidate := range frame.Candidates {
		index := int32(candidate.Index)
		prior := e.progress[index]
		reason, valid := geminiFinishReasons.canonical(candidate.FinishReason)
		if !valid || index < 0 || candidate.TokenCount < 0 || prior.frame == e.frameNumber {
			return false
		}
		alreadyFinished := prior.finishReason != ""
		if alreadyFinished {
			if reason != "" && reason != prior.finishReason {
				return false
			}
		} else {
			if e.summary != nil && e.summary.ChargeUSD != "" {
				return false
			}
			// A new generation frame needs its own or a later summary.
			e.summary = nil
			prior.finishReason = reason
		}
		prior.frame = e.frameNumber
		prior.tokens = max(prior.tokens, int64(candidate.TokenCount))
		for _, part := range candidate.Content.Parts {
			content := part.hasContent()
			if alreadyFinished && content {
				return false
			}
			prior.hasText = prior.hasText || !part.Thought && part.Text != ""
			prior.hasImage = prior.hasImage || !part.Thought && (part.InlineData.isImage() || part.FileData.isImage())
			prior.hasCall = prior.hasCall || !part.Thought && (part.FunctionCall.valid() || part.ToolCall.valid())
			e.hasOutput = e.hasOutput || !part.Thought && content
			e.hasThoughts = e.hasThoughts || part.Thought && content
		}
		e.progress[index] = prior
	}
	complete := e.complete()
	if frame.Usage != nil {
		e.summary = e.counts.Observe(frame.Usage, len(e.progress) > 0, complete)
		if e.summary == nil {
			return false
		}
	}
	return !complete || e.summary == nil || e.coversOutput(false)
}

func (e *geminiStreamEvidence) complete() bool {
	if e.blockReason != "" {
		return len(e.progress) == 0
	}
	if len(e.progress) < max(1, int(e.requestedCandidates)) {
		return false
	}
	for index, candidate := range e.progress {
		if candidate.finishReason == "" || int(index) >= len(e.progress) {
			return false
		}
	}
	return true
}

func (e *geminiStreamEvidence) coversOutput(assumeMissingZero bool) bool {
	if e.blockReason != "" {
		return !e.summary.CandidateTokensObserved
	}
	knownCandidates := assumeMissingZero || e.summary.CandidateTokensKnown
	knownThoughts := assumeMissingZero || e.summary.ThoughtTokensKnown
	output := e.summary.Output - e.summary.Reasoning
	if e.hasThoughts && knownThoughts && e.summary.Reasoning == 0 {
		return false
	}
	if !knownCandidates {
		return true
	}
	if e.hasOutput && output == 0 {
		return false
	}
	// Answer text and typed images establish independent lower bounds for a
	// candidate. A call proves output as well and can overlap those bounds.
	remaining := output
	var textCandidates, imageCandidates int64
	for _, candidate := range e.progress {
		var observed int64
		if candidate.hasText {
			textCandidates++
			observed++
		}
		if candidate.hasImage {
			imageCandidates++
			observed++
		}
		if candidate.hasCall {
			observed = max(observed, 1)
		}
		minimum := max(candidate.tokens, observed)
		if minimum > remaining {
			return false
		}
		remaining -= minimum
	}
	return e.counts.CoversCandidateModalities(output, textCandidates, imageCandidates)
}

func (e *geminiStreamEvidence) finalUsage() *metering.Usage {
	if e == nil || e.summary == nil || !e.complete() {
		return nil
	}
	rateCard := e.summary.ChargeUSD == ""
	if rateCard && !e.summary.RateCardReady || !e.coversOutput(rateCard) {
		return nil
	}
	return &e.summary.Usage
}
