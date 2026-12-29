// SPDX-License-Identifier: Apache-2.0

package metering

import (
	"bytes"
	"encoding/json"
	"math"
	"strconv"

	"github.com/delinoio/mono/oss-servers/gateway/internal/geminijson"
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

// Parse reads a native usage summary, including the final summary in a
// Responses stream. It deliberately never infers usage from response text.
func Parse(body []byte) (Usage, bool) {
	body = bytes.TrimSpace(bytes.TrimPrefix(bytes.TrimSpace(body), []byte("data:")))
	var root object
	if json.Unmarshal(body, &root) != nil {
		return Usage{}, false
	}
	if nested := root.nested("response"); nested != nil {
		root = nested
	}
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
	// A delta from Anthropic reports cumulative output but omits input. It
	// cannot represent an entire request without the earlier start event.
	if data == nil || bytes.Equal(root["type"], []byte(`"message_delta"`)) && data["input_tokens"] == nil {
		return Usage{}, false
	}
	return parseUsage(data)
}

// GeminiUsageEvidence tracks the highest reported cumulative counts in a
// Gemini JSON stream. A later summary must account for all observed usage.
type GeminiUsageEvidence struct {
	prompt, tool, candidates, thoughts, cached, total int64
	invalidEvidence                                   bool
	modalities                                        map[string]map[string]int64
	terminalCharge                                    string
}

// GeminiUsageSummary distinguishes omitted token quantities from zero when a
// final provider charge can establish spend without a full token breakdown.
type GeminiUsageSummary struct {
	Usage
	CandidateTokensKnown    bool
	ThoughtTokensKnown      bool
	CandidateTokensObserved bool
	RateCardReady           bool
}

const (
	geminiCacheTokenDetails     = "cacheTokensDetails"
	geminiPromptTokenDetails    = "promptTokensDetails"
	geminiCandidateTokenDetails = "candidatesTokensDetails"
)

// Observe checks each report before retaining its evidence. A contradiction
// poisons the stream. Missing counts can be supplied by a later report.
func (e *GeminiUsageEvidence) Observe(metadata []byte, hasCandidates, terminal bool) *GeminiUsageSummary {
	if e.invalidEvidence {
		return nil
	}
	summary := e.observe(metadata, hasCandidates, terminal)
	e.invalidEvidence = summary == nil
	return summary
}

func (e *GeminiUsageEvidence) observe(metadata []byte, hasCandidates, terminal bool) *GeminiUsageSummary {
	var data geminijson.Object
	if json.Unmarshal(metadata, &data) != nil {
		return nil
	}
	if data.Normalize(
		"promptTokenCount", geminiPromptTokenDetails,
		"toolUsePromptTokenCount", "toolUsePromptTokensDetails",
		"candidatesTokenCount", geminiCandidateTokenDetails,
		"thoughtsTokenCount", "cachedContentTokenCount", geminiCacheTokenDetails, "totalTokenCount",
	) != nil {
		return nil
	}
	charge, valid := parseReportedCharge(data["cost"])
	if valid && charge != "" {
		_, valid = Cost(Usage{ChargeUSD: charge}, Price{})
	}
	if !valid {
		return nil
	}
	known := func(name string) bool { return data[name] != nil }
	consistent := true
	count := func(name, details string, lowerBound *int64) int64 {
		var decoded geminijson.Int32
		if raw := data[name]; raw != nil && (json.Unmarshal(raw, &decoded) != nil || decoded < 0) {
			consistent = false
			return 0
		}
		n := int64(decoded)
		if raw := data[details]; details != "" && raw != nil {
			reported, compatible := e.observeModalities(details, raw)
			consistent = consistent && compatible
			*lowerBound = max(*lowerBound, reported)
		}
		consistent = consistent && (!known(name) || n >= *lowerBound)
		*lowerBound = max(*lowerBound, n)
		return n
	}
	// Read cached detail first so this frame's prompt breakdown can verify it.
	cached := count("cachedContentTokenCount", geminiCacheTokenDetails, &e.cached)
	prompt := count("promptTokenCount", geminiPromptTokenDetails, &e.prompt)
	tool := count("toolUsePromptTokenCount", "toolUsePromptTokensDetails", &e.tool)
	candidates := count("candidatesTokenCount", geminiCandidateTokenDetails, &e.candidates)
	thoughts := count("thoughtsTokenCount", "", &e.thoughts)
	total := count("totalTokenCount", "", &e.total)
	reportedSum := prompt + tool + candidates + thoughts
	allComponentsKnown := known("promptTokenCount") && known("toolUsePromptTokenCount") &&
		known("candidatesTokenCount") && known("thoughtsTokenCount")
	if !consistent || known("promptTokenCount") && !e.coversPrompt(prompt) ||
		allComponentsKnown && reportedSum < e.total {
		return nil
	}
	if known("totalTokenCount") {
		remaining := total
		for _, floor := range []int64{e.tool, e.candidates, e.thoughts} {
			if floor > remaining {
				return nil
			}
			remaining -= floor
		}
		if !e.coversPrompt(remaining) || allComponentsKnown && reportedSum != total {
			return nil
		}
	}
	if terminal && charge != "" {
		if e.terminalCharge != "" {
			prior, _ := amount(e.terminalCharge)
			current, _ := amount(charge)
			if prior.Cmp(current) != 0 {
				return nil
			}
		} else {
			e.terminalCharge = charge
		}
	}
	// Rate-card pricing needs actual quantities covering all lower bounds.
	// Missing optional counts can represent zero only when those bounds and
	// the reported total agree with that interpretation.
	rateCardReady := known("promptTokenCount") &&
		(!hasCandidates || known("candidatesTokenCount") || known("totalTokenCount")) &&
		prompt >= e.prompt && tool >= e.tool && candidates >= e.candidates &&
		thoughts >= e.thoughts && cached >= e.cached && reportedSum >= e.total &&
		(!known("totalTokenCount") || reportedSum == total)
	if !known("promptTokenCount") {
		// The ledger represents cached tokens as a subset of reported input.
		// Their evidence stays in e.cached until a prompt count is supplied.
		cached = 0
	}
	return &GeminiUsageSummary{
		Usage: Usage{
			Input: prompt + tool, Output: candidates + thoughts, Cached: cached,
			Reasoning: thoughts, ChargeUSD: e.terminalCharge,
		},
		CandidateTokensKnown: known("candidatesTokenCount"), ThoughtTokensKnown: known("thoughtsTokenCount"),
		CandidateTokensObserved: e.candidates > 0, RateCardReady: rateCardReady,
	}
}

func (e *GeminiUsageEvidence) coversPrompt(prompt int64) bool {
	return prompt >= max(e.prompt, e.cached) &&
		geminiModalitiesFit(prompt, e.modalities[geminiPromptTokenDetails], e.modalities[geminiCacheTokenDetails])
}

// CoversCandidateModalities checks the combined lower bound for distinct
// modalities. Each content observation can overlap with its provider count.
func (e *GeminiUsageEvidence) CoversCandidateModalities(total, text, images int64) bool {
	return geminiModalitiesFit(total, e.modalities[geminiCandidateTokenDetails], map[string]int64{"TEXT": text, "IMAGE": images})
}

// geminiModalitiesFit adds disjoint modality bounds. Reports of the same
// modality can overlap, so only the larger of those bounds counts.
func geminiModalitiesFit(remaining int64, first, second map[string]int64) bool {
	for modality, tokens := range first {
		remaining -= max(tokens, second[modality])
		if remaining < 0 {
			return false
		}
	}
	for modality, tokens := range second {
		if _, covered := first[modality]; !covered {
			remaining -= tokens
			if remaining < 0 {
				return false
			}
		}
	}
	return true
}

type geminiModalityCount struct {
	Modality   json.RawMessage
	TokenCount geminijson.Int32
}

func (detail *geminiModalityCount) UnmarshalJSON(raw []byte) error {
	return geminijson.UnmarshalObject(raw, map[string]any{"modality": &detail.Modality, "tokenCount": &detail.TokenCount})
}

func (e *GeminiUsageEvidence) observeModalities(field string, raw json.RawMessage) (int64, bool) {
	var details geminijson.Messages[geminiModalityCount]
	if json.Unmarshal(raw, &details) != nil {
		return 0, false
	}
	current := make(map[string]int64)
	var total int64
	for _, detail := range details {
		modality, ok := geminiModality(detail.Modality)
		tokens := int64(detail.TokenCount)
		if !ok || tokens < 0 || tokens > math.MaxInt64-total {
			return 0, false
		}
		total += tokens
		if modality != "" {
			current[modality] += tokens
		}
	}

	// A breakdown can omit modalities. Its scalar must still cover prior
	// evidence for omitted modalities as well as newly reported ones.
	floor := e.modalities[field]
	if floor == nil && len(current) > 0 {
		if e.modalities == nil {
			e.modalities = make(map[string]map[string]int64)
		}
		floor = make(map[string]int64)
		e.modalities[field] = floor
	}
	compatible := true
	var cachedSubset map[string]int64
	if field == geminiPromptTokenDetails {
		cachedSubset = e.modalities[geminiCacheTokenDetails]
	}
	for modality, tokens := range current {
		compatible = compatible && tokens >= max(floor[modality], cachedSubset[modality])
		floor[modality] = max(tokens, floor[modality])
	}
	var identified int64
	for _, tokens := range floor {
		if tokens > math.MaxInt64-identified {
			return 0, false
		}
		identified += tokens
	}
	return max(total, identified), compatible
}

func geminiModality(raw json.RawMessage) (string, bool) {
	var name string
	if len(raw) == 0 || json.Unmarshal(raw, &name) == nil {
		if name == "MODALITY_UNSPECIFIED" {
			name = ""
		}
		return name, true
	}
	var code geminijson.Int32
	if json.Unmarshal(raw, &code) != nil || code < 0 {
		return "", false
	}
	// Google REST can encode the same enum by name or by number. The
	// unspecified value supplies an aggregate bound only.
	names := [...]string{"", "TEXT", "IMAGE", "VIDEO", "AUDIO", "DOCUMENT"}
	if int(code) < len(names) {
		return names[code], true
	}
	return "#" + strconv.FormatInt(int64(code), 10), true
}

// parseReportedCharge reads the decimal formats supported by native usage
// streams. An omitted or null charge does not establish a reported amount.
func parseReportedCharge(raw json.RawMessage) (string, bool) {
	if raw == nil || bytes.Equal(raw, []byte("null")) {
		return "", true
	}
	var n json.Number
	if json.Unmarshal(raw, &n) != nil || n == "" {
		return "", false
	}
	return n.String(), true
}

func parseUsage(data object) (Usage, bool) {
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
	charge, valid := parseReportedCharge(data["cost"])
	if !valid || !found && charge == "" {
		return Usage{}, false
	}
	u.ChargeUSD = charge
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
