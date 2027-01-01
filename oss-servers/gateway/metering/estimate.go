// SPDX-License-Identifier: Apache-2.0

package metering

import (
	"bytes"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"sort"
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
	if p.Validate() != nil || maxOutput < 0 {
		return invalidEstimate()
	}
	return Measure(body).quote(maxOutput, p)
}

const (
	defaultBytesPerToken = 4
	maxBytesPerToken     = 1024
)

type measurementStatus uint8

const (
	invalidJSON measurementStatus = iota
	nonObjectJSON
	measuredObject
)

// inputSize holds UTF-8 text bytes and supplied token IDs.
type inputSize struct{ text, ids int64 }

func (s inputSize) tokens(width int64) int64 {
	return (s.text+width-1)/width + s.ids
}

// Measurement holds content-free quantities for pricing a native request at
// the settings of each candidate route.
type Measurement struct {
	inputSize
	tools, images, audioMS int64
	complete               bool
	status                 measurementStatus
	lifetime               cacheLifetime
	batch                  inputSize
	items                  []inputSize
	contextByWidth         *[maxBytesPerToken]int64
}

// RequestsLongCacheWrite reports whether a request can use the one-hour cache rate.
func (m Measurement) RequestsLongCacheWrite() bool { return m.lifetime == oneHour }

// RequestsShortCacheWrite reports whether the longest requested cache write is five minutes.
func (m Measurement) RequestsShortCacheWrite() bool { return m.lifetime == fiveMinutes }

// Measure reads the native request once, without applying a route's price.
func Measure(body []byte) (m Measurement) {
	if !json.Valid(body) {
		return m
	}
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.UseNumber()
	var request map[string]any
	if dec.Decode(&request) != nil || request == nil {
		m.status = nonObjectJSON
		return m
	}
	m.status, m.complete = measuredObject, true
	var scan func(any, int)
	scan = func(v any, depth int) {
		if depth > 64 {
			m.complete = false
			return
		}
		switch part := v.(type) {
		case string:
			m.text += int64(len(part))
		case json.Number:
			m.ids++
		case []any:
			for _, child := range part {
				scan(child, depth+1)
			}
		case map[string]any:
			kind, _ := part["type"].(string)
			switch kind {
			case "image", "image_url", "input_image", "image_base64":
				m.images++
				return
			case "input_audio":
				audio, _ := part["input_audio"].(map[string]any)
				if ms, ok := wavDuration(audio); ok {
					m.audioMS += ms
				} else {
					m.complete = false
				}
				return
			case "audio", "video", "input_video", "file", "input_file", "document":
				m.complete = false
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
						m.images++
					} else {
						m.complete = false
					}
				case "image_url":
					m.images++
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
	// addItem counts one independent input of a batch with scan and records
	// its size, so that the context window can hold the largest item alone.
	addItem := func(scanItem func()) {
		start := m.inputSize
		scanItem()
		size := inputSize{text: m.text - start.text, ids: m.ids - start.ids}
		m.batch.text += size.text
		m.batch.ids += size.ids
		m.items = append(m.items, size)
	}
	count := func(k string, v any) {
		switch requestFields[k] {
		case inputField:
			// An embeddings request can carry independent inputs in an input
			// array, which the context window holds one at a time.
			if list, ok := v.([]any); ok && k == "input" && independentInputs(list) {
				for _, entry := range list {
					addItem(func() { scan(entry, 1) })
				}
				return
			}
			scan(v, 0)
		case itemsField:
			// A native Gemini batchEmbedContents request carries its inputs in
			// per-item EmbedContentRequest objects. Count only the embedded
			// content and title of each item, not its model or task selectors.
			list, ok := v.([]any)
			if !ok {
				m.complete = false
				return
			}
			for _, entry := range list {
				item, ok := entry.(map[string]any)
				if !ok {
					m.complete = false
					continue
				}
				addItem(func() {
					for _, name := range itemFields {
						if child, ok := item[name]; ok {
							scan(child, 1)
						}
					}
				})
			}
		case toolField:
			raw, err := json.Marshal(v)
			if err != nil {
				m.complete = false
				return
			}
			m.tools += int64(len(raw))
		case imageField:
			if list, ok := v.([]any); ok {
				m.images += int64(len(list))
			} else {
				m.images++
			}
		case opaqueField:
			m.complete = false
		}
	}
	for _, fields := range []map[string]any{request, nested} {
		for k, v := range fields {
			count(k, v)
		}
	}
	m.lifetime = requestedLifetime(request, 0)
	return m
}

// independentInputs reports whether an input array is a batch of independent
// embedding inputs: strings, or token ID arrays. A flat array of token IDs is
// one sequence, and an array of objects, such as the messages of a response,
// is one conversation.
func independentInputs(list []any) bool {
	if len(list) == 0 {
		return false
	}
	_, text := list[0].(string)
	for _, entry := range list {
		switch part := entry.(type) {
		case string:
			if !text {
				return false
			}
		case []any:
			if text {
				return false
			}
			for _, id := range part {
				if _, ok := id.(json.Number); !ok {
					return false
				}
			}
		default:
			return false
		}
	}
	return true
}

// contextSize keeps the first item with the largest token cost for this
// width. A batch embedding's context holds the shared input plus one item.
func (m Measurement) contextSize(width int64) inputSize {
	var largest inputSize
	var largestTokens int64
	for _, size := range m.items {
		if tokens := size.tokens(width); tokens > largestTokens {
			largest, largestTokens = size, tokens
		}
	}
	return inputSize{text: m.text - m.batch.text + largest.text, ids: m.ids - m.batch.ids + largest.ids}
}

type indexedText struct {
	index int
	bytes int64
}

// ForQuotes prepares the batch context sizes for repeated quotes at any
// allowed token width. Call it before taking the installation write lock.
func (m Measurement) ForQuotes() Measurement {
	if len(m.items) < 2 {
		return m
	}
	shared := inputSize{text: m.text - m.batch.text, ids: m.ids - m.batch.ids}
	// Within one ID count, an earlier item with at least as many text bytes
	// always wins over a later item. Keep only successive text maxima, in
	// input order, so that a quote can find the first tie by binary search.
	groups := map[int64][]indexedText{}
	for i, size := range m.items {
		group := groups[size.ids]
		if len(group) == 0 || size.text > group[len(group)-1].bytes {
			groups[size.ids] = append(group, indexedText{index: i, bytes: size.text})
		}
	}
	if len(groups) == 1 {
		for ids, group := range groups {
			// Without shared text, tied items have the same context cost.
			// A single remaining item also suffices at every width.
			if shared.text == 0 || len(group) == 1 {
				m.items = []inputSize{{text: group[len(group)-1].bytes, ids: ids}}
				return m
			}
		}
	}
	m.contextByWidth = new([maxBytesPerToken]int64)
	for width := int64(1); width <= maxBytesPerToken; width++ {
		largest := widestInput(groups, width)
		context := inputSize{text: shared.text + largest.text, ids: shared.ids + largest.ids}
		m.contextByWidth[width-1] = context.tokens(width)
	}
	m.items = nil
	return m
}

// widestInput uses the first item with the highest rounded token count.
// Items that tie before adding shared text can round differently afterward.
func widestInput(groups map[int64][]indexedText, width int64) inputSize {
	var largest inputSize
	var mostTokens int64
	var first int
	for ids, group := range groups {
		size := inputSize{text: group[len(group)-1].bytes, ids: ids}
		tokens := size.tokens(width)
		if tokens == 0 || tokens < mostTokens {
			continue
		}
		i := sort.Search(len(group), func(i int) bool {
			return (inputSize{text: group[i].bytes, ids: ids}).tokens(width) == tokens
		})
		if tokens > mostTokens || group[i].index < first {
			size.text = group[i].bytes
			largest, mostTokens, first = size, tokens, group[i].index
		}
	}
	return largest
}

func invalidEstimate() Quote {
	return Quote{
		Usage:      Usage{Incomplete: true},
		Components: []Component{{"request", 0, Unavailable, "Expected a JSON request, valid rates and nonnegative output limit."}},
	}
}

// Quote applies a candidate route's price and output limit to the measurement.
func (m Measurement) Quote(maxOutput int64, p Price) Quote {
	if p.Validate() != nil || maxOutput < 0 {
		return invalidEstimate()
	}
	return m.quote(maxOutput, p)
}

func (m Measurement) quote(maxOutput int64, p Price) Quote {
	switch m.status {
	case invalidJSON:
		return invalidEstimate()
	case nonObjectJSON:
		return Quote{Usage: Usage{Incomplete: true}}
	}
	expected := p.ExpectedOutput
	if expected == 0 {
		expected = 256
	}
	width := p.BytesPerToken
	if width == 0 {
		width = defaultBytesPerToken
	}
	q := Quote{Usage: Usage{
		Output: min(maxOutput, expected), Images: m.images, AudioMS: m.audioMS, Incomplete: !m.complete,
	}}
	for _, item := range []struct {
		name string
		size int64
	}{{"text", m.text}, {"tools", m.tools}} {
		if item.size == 0 {
			continue
		}
		count := (item.size + width - 1) / width
		q.Input += count
		q.Components = append(q.Components, Component{item.name, count, Estimated, fmt.Sprintf("Round UTF-8 bytes up at %d bytes per token.", width)})
	}
	if m.ids > 0 {
		q.Input += m.ids
		q.Components = append(q.Components, Component{"token_ids", m.ids, Exact, "Count supplied token IDs."})
	}
	q.ContextInput = q.Input
	if m.contextByWidth != nil {
		q.ContextInput = q.Input - m.inputSize.tokens(width) + m.contextByWidth[width-1]
	} else if len(m.items) > 0 {
		q.ContextInput = q.Input - m.inputSize.tokens(width) + m.contextSize(width).tokens(width)
	}
	if q.Images > 0 {
		q.Components = append(q.Components, Component{"images", q.Images, Exact, "Count image parts at the candidate image rate."})
	}
	if q.AudioMS > 0 {
		q.Components = append(q.Components, Component{"audio_ms", q.AudioMS, Exact, "Count inline PCM samples and round each duration up to milliseconds."})
	}
	if q.Incomplete {
		q.Components = append(q.Components, Component{"attachment", 0, Unavailable, "Attachment length, content or duration requires native metering."})
	}
	if maxOutput > 0 {
		q.Components = append(q.Components, Component{"output", q.Output, Estimated, fmt.Sprintf("Use up to %d expected tokens and %d tokens for the maximum.", expected, maxOutput)})
	}
	// The request does not tell whether the provider reads or writes its cache.
	// Reserve for a write of the whole input when that costs more than ordinary
	// input. A cache read never costs more than this.
	if q.Input > 0 && p.writesCostMore(q.Input, m.lifetime) {
		q.CacheWrite = q.Input
		switch m.lifetime {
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
	return q
}
