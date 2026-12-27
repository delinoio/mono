// SPDX-License-Identifier: Apache-2.0

package metering

import (
	"bytes"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"
)

type Accuracy string

const (
	Exact       Accuracy = "exact"
	Estimated   Accuracy = "estimated"
	Unavailable Accuracy = "unavailable"
)

type Component struct {
	Name        string
	Quantity    int64
	Accuracy    Accuracy
	Calculation string
}

type Quote struct {
	Usage
	// ContextInput is the largest input that one model sequence must hold.
	// It equals Input except for a batch of independent embedding inputs,
	// where Input is the billed total and each item has its own context.
	ContextInput      int64
	Expected, Maximum int64
	Known             bool
	Components        []Component
}

// fieldKind says how the estimate reads a top-level request field.
type fieldKind int

const (
	// inputField carries text, token IDs or content parts of the input.
	inputField fieldKind = iota + 1
	// itemsField holds the per-item requests of batchEmbedContents.
	itemsField
	// toolField holds tool and output schemas, which count as serialized.
	toolField
	// imageField holds images.
	imageField
	// opaqueField names input that the request alone cannot measure.
	opaqueField
)

// requestFields are the top-level names that the estimate reads, also in a
// wrapped countTokens request. Any other field adds nothing.
var requestFields = map[string]fieldKind{
	"input": inputField, "prompt": inputField, "messages": inputField, "contents": inputField,
	// A single native Gemini embedContent request carries its input in the
	// top-level content and title, as each batchEmbedContents item does.
	"content": inputField, "title": inputField,
	"system": inputField, "systemInstruction": inputField, "system_instruction": inputField, "instructions": inputField,
	"query": inputField, "documents": inputField, "text": inputField, "instances": inputField, "Text": inputField,
	"requests": itemsField,
	"tools":    toolField, "tool_choice": toolField, "functions": toolField, "response_format": toolField, "toolConfig": toolField, "tool_config": toolField,
	"image": imageField, "images": imageField,
	"file": opaqueField, "audio": opaqueField, "video": opaqueField, "previous_response_id": opaqueField, "document": opaqueField, "cachedContent": opaqueField, "cached_content": opaqueField,
}

// wrappedRequestField is the field in which a native Gemini countTokens request
// can wrap its input.
const wrappedRequestField = "generateContentRequest"

// itemFields are the fields that the estimate reads of each requests item.
var itemFields = []string{"content", "title"}

// RequestFields returns the names that Estimate reads from a request, and from
// a request that it wraps. A provider can match them without regard to case,
// so a caller that accepts other names must refuse another spelling of these.
func RequestFields() []string {
	return append(slices.Collect(maps.Keys(requestFields)), wrappedRequestField)
}

// ItemFields returns the names that Estimate reads from each requests item.
func ItemFields() []string { return slices.Clone(itemFields) }

// requestedLifetime returns the longest cache lifetime that a request asks for
// with Anthropic cache_control fields.
func requestedLifetime(v any, depth int) cacheLifetime {
	longest := noCacheLifetime
	if depth > 64 {
		return longest
	}
	switch part := v.(type) {
	case []any:
		for _, child := range part {
			longest = max(longest, requestedLifetime(child, depth+1))
		}
	case map[string]any:
		if control, ok := part["cache_control"].(map[string]any); ok && control["type"] == "ephemeral" {
			longest = fiveMinutes
			if control["ttl"] == "1h" {
				longest = oneHour
			}
		}
		for _, child := range part {
			longest = max(longest, requestedLifetime(child, depth+1))
		}
	}
	return longest
}

// Estimate counts the selected candidate's native request without calling a
// provider. Unknown durations or attachment contents make the price unknown.
// A zero output cap means an operation without generated tokens.
func Estimate(body []byte, maxOutput int64, p Price) Quote {
	q, _ := estimate(body, maxOutput, p)
	return q
}

// sizes holds the content-free measures from which the estimation settings of
// a price derive the input tokens.
type sizes struct {
	// text and tools are UTF-8 bytes, and ids are token IDs of the input.
	text, tools, ids int64
	// The context fields hold the part that one model sequence must hold.
	contextText, contextIDs int64
	// lifetime is the longest cache lifetime that the request asks for.
	lifetime cacheLifetime
}

func estimate(body []byte, maxOutput int64, p Price) (q Quote, measured sizes) {
	q.Incomplete = true
	if p.Validate() != nil || maxOutput < 0 || !json.Valid(body) {
		q.Components = []Component{{"request", 0, Unavailable, "Expected a JSON request, valid rates and nonnegative output limit."}}
		return q, measured
	}
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.UseNumber()
	var request map[string]any
	if dec.Decode(&request) != nil || request == nil {
		return q, measured
	}
	expected := p.ExpectedOutput
	if expected == 0 {
		expected = 256
	}
	q.Output = min(maxOutput, expected)
	width := p.BytesPerToken
	if width == 0 {
		width = 4
	}
	complete := true
	var text, tools, ids int64
	// batchText and batchIDs hold the totals of every batch item; itemText
	// and itemIDs hold the largest item, measured in estimated tokens.
	var batchText, batchIDs, itemText, itemIDs int64
	tokens := func(size, idCount int64) int64 { return (size+width-1)/width + idCount }
	var scan func(any, int)
	scan = func(v any, depth int) {
		if depth > 64 {
			complete = false
			return
		}
		switch part := v.(type) {
		case string:
			text += int64(len(part))
		case json.Number:
			ids++
		case []any:
			for _, child := range part {
				scan(child, depth+1)
			}
		case map[string]any:
			kind, _ := part["type"].(string)
			switch kind {
			case "image", "image_url", "input_image", "image_base64":
				q.Images++
				return
			case "input_audio":
				audio, _ := part["input_audio"].(map[string]any)
				if ms, ok := wavDuration(audio); ok {
					q.AudioMS += ms
				} else {
					complete = false
				}
				return
			case "audio", "video", "input_video", "file", "input_file", "document":
				complete = false
				return
			}
			for k, child := range part {
				switch k {
				case "inlineData", "inline_data", "fileData", "file_data":
					media, _ := child.(map[string]any)
					mime, _ := media["mimeType"].(string)
					if mime == "" {
						mime, _ = media["mime_type"].(string)
					}
					if strings.HasPrefix(mime, "image/") {
						q.Images++
					} else {
						complete = false
					}
				case "image_url":
					q.Images++
				case "type":
					continue
				default:
					scan(child, depth+1)
				}
			}
		}
	}
	// A native Gemini countTokens request can wrap its input in
	// generateContentRequest. Count those fields like top-level ones.
	nested, _ := request[wrappedRequestField].(map[string]any)
	count := func(k string, v any) {
		switch requestFields[k] {
		case inputField:
			scan(v, 0)
		case itemsField:
			// A native Gemini batchEmbedContents request carries its inputs in
			// per-item EmbedContentRequest objects. Count only the embedded
			// content and title of each item, not its model or task selectors.
			list, ok := v.([]any)
			if !ok {
				complete = false
				return
			}
			for _, entry := range list {
				item, ok := entry.(map[string]any)
				if !ok {
					complete = false
					continue
				}
				startText, startIDs := text, ids
				for _, name := range itemFields {
					if child, ok := item[name]; ok {
						scan(child, 1)
					}
				}
				size, count := text-startText, ids-startIDs
				batchText, batchIDs = batchText+size, batchIDs+count
				if tokens(size, count) > tokens(itemText, itemIDs) {
					itemText, itemIDs = size, count
				}
			}
		case toolField:
			raw, err := json.Marshal(v)
			if err != nil {
				complete = false
				return
			}
			tools += int64(len(raw))
		case imageField:
			if list, ok := v.([]any); ok {
				q.Images += int64(len(list))
			} else {
				q.Images++
			}
		case opaqueField:
			complete = false
		}
	}
	for _, fields := range []map[string]any{request, nested} {
		for k, v := range fields {
			count(k, v)
		}
	}
	for _, item := range []struct {
		name string
		size int64
	}{{"text", text}, {"tools", tools}} {
		if item.size == 0 {
			continue
		}
		count := (item.size + width - 1) / width
		q.Input += count
		q.Components = append(q.Components, Component{item.name, count, Estimated, fmt.Sprintf("Round UTF-8 bytes up at %d bytes per token.", width)})
	}
	if ids > 0 {
		q.Input += ids
		q.Components = append(q.Components, Component{"token_ids", ids, Exact, "Count supplied token IDs."})
	}
	// The provider embeds each batch item separately, so a context window
	// applies to the shared fields plus one item, not to the whole batch.
	q.ContextInput = q.Input
	measured = sizes{text: text, tools: tools, ids: ids, contextText: text, contextIDs: ids, lifetime: requestedLifetime(request, 0)}
	if batchText > 0 || batchIDs > 0 {
		measured.contextText, measured.contextIDs = text-batchText+itemText, ids-batchIDs+itemIDs
		q.ContextInput = q.Input - tokens(text, ids) + tokens(measured.contextText, measured.contextIDs)
	}
	if q.Images > 0 {
		q.Components = append(q.Components, Component{"images", q.Images, Exact, "Count image parts at the candidate image rate."})
	}
	if q.AudioMS > 0 {
		q.Components = append(q.Components, Component{"audio_ms", q.AudioMS, Exact, "Count inline PCM samples and round each duration up to milliseconds."})
	}
	q.Incomplete = !complete
	if !complete {
		q.Components = append(q.Components, Component{"attachment", 0, Unavailable, "Attachment length, content or duration requires native metering."})
	}
	if maxOutput > 0 {
		q.Components = append(q.Components, Component{"output", q.Output, Estimated, fmt.Sprintf("Use up to %d expected tokens and %d tokens for the maximum.", expected, maxOutput)})
	}
	// The request does not tell whether the provider reads or writes its cache.
	// Reserve for a write of the whole input when that costs more than ordinary
	// input. A cache read never costs more than this.
	if q.Input > 0 && p.writesCostMore(q.Input, measured.lifetime) {
		q.CacheWrite = q.Input
		switch measured.lifetime {
		case fiveMinutes:
			q.CacheWrite5m = q.Input
		case oneHour:
			q.CacheWrite1h = q.Input
		}
		q.Components = append(q.Components, Component{"cache_write", q.CacheWrite, Estimated, "Assume that the provider writes all input to its cache."})
	}
	var known, capKnown bool
	q.Expected, known = Cost(q.Usage, p)
	atCap := q.Usage
	atCap.Output = maxOutput
	q.Maximum, capKnown = Cost(atCap, p)
	q.Known = known && capKnown
	if !q.Known {
		q.Components = append(q.Components, Component{"cost", 0, Unavailable, "A rate or quantity is unavailable. Do not treat the estimate as a zero charge."})
	}
	return q, measured
}
