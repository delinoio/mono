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

// GeminiUsageEvidence separates cumulative lower bounds from quantities
// reported after the last generation frame.
type GeminiUsageEvidence struct {
	minimum      [geminiTokenFields]int64
	modalities   map[string]map[string]int64
	terminal     geminiTokenReport
	charge       string
	contradicted bool
}

// GeminiOutputEvidence carries lower bounds established by observed candidates.
type GeminiOutputEvidence struct {
	CandidateTokens, TextCandidates, ImageCandidates, ThoughtTokens int64
	PromptBlocked                                                   bool
}

type geminiTokenField uint8

const (
	geminiCached geminiTokenField = iota
	geminiPrompt
	geminiTool
	geminiCandidates
	geminiThoughts
	geminiTotal
	geminiTokenFields
)

const (
	geminiCacheTokenDetails     = "cacheTokensDetails"
	geminiPromptTokenDetails    = "promptTokensDetails"
	geminiCandidateTokenDetails = "candidatesTokensDetails"
)

var geminiTokenNames = [geminiTokenFields]struct{ count, details string }{
	geminiCached:     {"cachedContentTokenCount", geminiCacheTokenDetails},
	geminiPrompt:     {"promptTokenCount", geminiPromptTokenDetails},
	geminiTool:       {"toolUsePromptTokenCount", "toolUsePromptTokensDetails"},
	geminiCandidates: {"candidatesTokenCount", geminiCandidateTokenDetails},
	geminiThoughts:   {count: "thoughtsTokenCount"},
	geminiTotal:      {count: "totalTokenCount"},
}

type geminiTokenCount struct {
	value int64
	known bool
}

type geminiTokenReport [geminiTokenFields]geminiTokenCount

func (r geminiTokenReport) tokens() int64 {
	return r[geminiPrompt].value + r[geminiTool].value + r[geminiCandidates].value + r[geminiThoughts].value
}

func (r geminiTokenReport) hasAllComponents() bool {
	return r[geminiPrompt].known && r[geminiTool].known && r[geminiCandidates].known && r[geminiThoughts].known
}

// Observe checks each report. After generation finishes, compatible reports
// can supply or update quantities while preserving the other terminal facts.
func (e *GeminiUsageEvidence) Observe(metadata []byte, terminal bool, output GeminiOutputEvidence) bool {
	if e.contradicted {
		return false
	}
	e.contradicted = !e.observe(metadata, terminal, output)
	return !e.contradicted
}

func (e *GeminiUsageEvidence) observe(metadata []byte, terminal bool, output GeminiOutputEvidence) bool {
	var data geminijson.Object
	if json.Unmarshal(metadata, &data) != nil {
		return false
	}
	charge, valid := parseReportedCharge(data["cost"])
	if valid && charge != "" {
		_, valid = Cost(Usage{ChargeUSD: charge}, Price{})
	}
	if !valid {
		return false
	}

	var report geminiTokenReport
	if terminal {
		report = e.terminal
	}
	// The cache breakdown comes first so the prompt breakdown can check it.
	for field, names := range geminiTokenNames {
		if names.details != "" {
			raw, err := data.Lookup(names.details)
			if err != nil {
				return false
			}
			if raw != nil {
				count, valid := e.observeModalities(names.details, raw)
				if !valid {
					return false
				}
				e.minimum[field] = max(e.minimum[field], count)
			}
		}
		raw, err := data.Lookup(names.count)
		if err != nil {
			return false
		}
		if raw != nil {
			var decoded geminijson.Int32
			if json.Unmarshal(raw, &decoded) != nil || decoded < 0 {
				return false
			}
			count := int64(decoded)
			e.minimum[field] = max(e.minimum[field], count)
			report[field] = geminiTokenCount{value: count, known: true}
		}
	}

	if !report.agrees(e.bounds(output), output.PromptBlocked) {
		return false
	}
	if terminal {
		if charge != "" {
			if e.charge != "" {
				prior, _ := amount(e.charge)
				current, _ := amount(charge)
				if prior.Cmp(current) != 0 {
					return false
				}
			} else {
				e.charge = charge
			}
		}
		e.terminal = report
	}
	return true
}

// HasTerminalCharge reports whether a charge was reported after completion.
func (e *GeminiUsageEvidence) HasTerminalCharge() bool {
	return e.charge != ""
}

// ResetTerminalQuantities discards exact quantities when later generation
// makes a previous completion provisional. The lower bounds still apply.
func (e *GeminiUsageEvidence) ResetTerminalQuantities() {
	e.terminal = geminiTokenReport{}
}

// CoversTerminal also checks candidate evidence that arrives without a
// usageMetadata field after completion.
func (e *GeminiUsageEvidence) CoversTerminal(output GeminiOutputEvidence) bool {
	return !e.contradicted && e.terminal.agrees(e.bounds(output), output.PromptBlocked)
}

// FinalUsage returns the verified charge or enough usage to price at rates.
func (e *GeminiUsageEvidence) FinalUsage(hasCandidates bool, output GeminiOutputEvidence) *Usage {
	report, floors := e.terminal, e.bounds(output)
	if e.contradicted || !report.agrees(floors, output.PromptBlocked) {
		return nil
	}
	if e.charge == "" {
		// An omitted optional count can represent zero at the rate card only
		// when every lower bound and any reported total agree.
		if !report[geminiPrompt].known ||
			hasCandidates && !report[geminiCandidates].known && !report[geminiTotal].known ||
			report.tokens() < floors[geminiTotal] ||
			report[geminiTotal].known && report.tokens() != report[geminiTotal].value {
			return nil
		}
		for field := geminiTokenField(0); field < geminiTotal; field++ {
			if report[field].value < floors[field] {
				return nil
			}
		}
	}
	cached := report[geminiCached].value
	if !report[geminiPrompt].known {
		// The ledger represents cached tokens as a subset of reported input.
		cached = 0
	}
	return &Usage{
		Input:  report[geminiPrompt].value + report[geminiTool].value,
		Output: report[geminiCandidates].value + report[geminiThoughts].value,
		Cached: cached, Reasoning: report[geminiThoughts].value, ChargeUSD: e.charge,
	}
}

func (e *GeminiUsageEvidence) bounds(output GeminiOutputEvidence) [geminiTokenFields]int64 {
	floors := e.minimum
	floors[geminiPrompt] = max(floors[geminiPrompt], floors[geminiCached],
		geminiModalityMinimum(e.modalities[geminiPromptTokenDetails], e.modalities[geminiCacheTokenDetails]))
	floors[geminiCandidates] = max(floors[geminiCandidates], output.CandidateTokens, geminiModalityMinimum(
		e.modalities[geminiCandidateTokenDetails], map[string]int64{"TEXT": output.TextCandidates, "IMAGE": output.ImageCandidates}))
	floors[geminiThoughts] = max(floors[geminiThoughts], output.ThoughtTokens)
	return floors
}

func (report geminiTokenReport) agrees(floors [geminiTokenFields]int64, blocked bool) bool {
	if blocked && floors[geminiCandidates] != 0 {
		return false
	}
	for field, count := range report {
		if count.known && count.value < floors[field] {
			return false
		}
	}
	remaining := report[geminiTotal].value
	if report[geminiTotal].known {
		for _, field := range []geminiTokenField{geminiPrompt, geminiTool, geminiCandidates, geminiThoughts} {
			if floors[field] > remaining {
				return false
			}
			remaining -= floors[field]
		}
		return !report.hasAllComponents() || report.tokens() == report[geminiTotal].value
	}
	return !report.hasAllComponents() || report.tokens() >= floors[geminiTotal]
}

// geminiModalityMinimum adds bounds for different modalities and takes the
// larger bound where the two sources can overlap.
func geminiModalityMinimum(first, second map[string]int64) int64 {
	var minimum int64
	for modality, tokens := range first {
		bound := max(tokens, second[modality])
		if bound > math.MaxInt64-minimum {
			return math.MaxInt64
		}
		minimum += bound
	}
	for modality, tokens := range second {
		if _, covered := first[modality]; !covered {
			if tokens > math.MaxInt64-minimum {
				return math.MaxInt64
			}
			minimum += tokens
		}
	}
	return minimum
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
