// SPDX-License-Identifier: Apache-2.0

package guard

import (
	"bytes"
	"encoding/json"
	"iter"
	"slices"
	"strconv"
	"strings"
)

// Protected streams are held until EOF. Arbitrary regular expressions and
// fragmented tool names cannot be checked on independently released deltas.
// Cap per-response buffering and fail closed when the cap is exceeded.
const MaxStreamBytes = 8 << 20

type Stream struct {
	policies      []Policy
	enabled, done bool
	buf           bytes.Buffer
}

func NewStream(policies ...Policy) *Stream {
	s := &Stream{policies: policies}
	for _, p := range policies {
		s.enabled = s.enabled || p.Enabled()
	}
	return s
}

func (s *Stream) Push(frame []byte) ([]byte, []Event, error) {
	if s.done {
		return nil, nil, ErrPayload
	}
	if !s.enabled {
		return frame, nil, nil
	}
	if len(frame) > MaxStreamBytes-s.buf.Len() {
		s.done = true
		s.buf = bytes.Buffer{}
		return nil, nil, ErrPayload
	}
	s.buf.Write(frame)
	return nil, nil, nil
}

func (s *Stream) Finish() ([]byte, []Event, error) {
	if s.done {
		return nil, nil, ErrPayload
	}
	s.done = true
	if !s.enabled {
		return nil, nil, nil
	}
	g, err := compile(s.policies)
	if err != nil {
		return nil, nil, err
	}
	raw := s.buf.Bytes()
	s.buf = bytes.Buffer{}
	out, err := g.stream(raw)
	if err != nil {
		return nil, g.events, err
	}
	return out, g.events, nil
}

type frame struct {
	meta []string
	data any
}

func parseFrame(raw string) (frame, error) {
	var f frame
	var parts []string
	for line := range strings.SplitSeq(raw, "\n") {
		key, value, _ := strings.Cut(line, ":")
		if key == "data" {
			parts = append(parts, strings.TrimPrefix(value, " "))
		} else {
			f.meta = append(f.meta, line)
		}
	}
	payload := strings.TrimSpace(strings.Join(parts, "\n"))
	if payload == "" || payload == "[DONE]" {
		return f, nil
	}
	v, err := decode([]byte(payload))
	if err != nil || v == nil {
		return f, ErrPayload
	}
	f.data = v
	return f, nil
}

func (g *inspector) stream(raw []byte) ([]byte, error) {
	// SSE accepts CR, LF and CRLF. Preserve the original bytes when unmodified.
	normalized := strings.ReplaceAll(strings.ReplaceAll(strings.TrimPrefix(string(raw), "\uFEFF"), "\r\n", "\n"), "\r", "\n")
	events := strings.SplitN(normalized, "\n\n", 32769)
	if len(events) > 32768 {
		return nil, ErrPayload
	}
	var frames []frame
	parts := fragments{
		fields: make(map[string][]field),
		chat:   make(map[string]*chatToolCalls),
	}
	for _, event := range events {
		f, err := parseFrame(event)
		if err != nil {
			return nil, err
		}
		for _, line := range f.meta {
			if _, err := g.filter(line, true); err != nil {
				return nil, err
			}
		}
		if carriesAudio(f.data) {
			if err := g.audio(); err != nil {
				return nil, err
			}
		}
		frames = append(frames, f)
		if obj, ok := f.data.(map[string]any); ok {
			if err = parts.add(obj, g.inspectTools, len(g.rules) > 0); err != nil {
				return nil, err
			}
		} else if f.data != nil {
			return nil, ErrPayload
		}
	}
	restore, err := parts.check(g)
	if err != nil {
		return nil, err
	}
	for _, f := range frames {
		if err = g.walk(f.data); err != nil {
			return nil, err
		}
	}
	restore()
	if len(g.events) == 0 {
		return raw, nil
	}
	for i, f := range frames {
		if f.data == nil {
			continue
		}
		payload, err := json.Marshal(f.data)
		if err != nil {
			return nil, ErrPayload
		}
		events[i] = strings.Join(append(f.meta, "data: "+string(payload)), "\n")
	}
	return []byte(strings.Join(events, "\n\n")), nil
}

// A Gemini stream without SSE puts its frames in a top-level JSON array.
func (g *inspector) walkGeminiStreamArray(frames []any) error {
	parts := fragments{fields: make(map[string][]field)}
	for _, frame := range frames {
		if obj, ok := frame.(map[string]any); ok {
			if err := parts.addGemini(obj, len(g.rules) > 0); err != nil {
				return err
			}
		}
	}
	restore, err := parts.check(g)
	if err != nil {
		return err
	}
	if err := g.walk(frames); err != nil {
		return err
	}
	restore()
	return nil
}

type field struct {
	obj map[string]any
	key string
}
type fragments struct {
	fields map[string][]field
	chat   map[string]*chatToolCalls
}

type chatToolCall struct {
	group, index, id string
}

type chatToolCalls struct {
	indexed   map[string]*chatToolCall
	indexless []string
	latest    *chatToolCall
}

// placeholder names the group of empty tool inputs that stream fragments
// replace.
const placeholder = "placeholder"

func (p fragments) collect(group string, obj map[string]any, key string) {
	if _, ok := obj[key].(string); ok {
		p.fields[group] = append(p.fields[group], field{obj, key})
	}
}

// index returns the canonical form of a protocol index, or fallback when the
// object has none. Use the exact JSON number so 1, 1.0 and 1e0 name one group
// and a fraction near an integer still fails the stream.
func index(obj map[string]any, key string, fallback int) (string, error) {
	value, ok := obj[key]
	if !ok {
		return strconv.Itoa(fallback), nil
	}
	number, ok := value.(json.Number)
	if !ok {
		return "", ErrPayload
	}
	unsigned, negative := strings.CutPrefix(number.String(), "-")
	mantissa, exponent := unsigned, ""
	if at := strings.IndexAny(unsigned, "eE"); at >= 0 {
		mantissa, exponent = unsigned[:at], unsigned[at+1:]
	}
	whole, fraction, _ := strings.Cut(mantissa, ".")
	digits := strings.TrimLeft(whole+fraction, "0")
	if digits == "" {
		return "0", nil
	}
	if negative {
		return "", ErrPayload
	}

	power := 0
	if exponent != "" {
		var err error
		power, err = strconv.Atoi(exponent)
		if err != nil {
			return "", ErrPayload
		}
	}
	// After trimming trailing zeros, the exponent must move the decimal
	// point past the last remaining digit for the number to be an integer.
	significant := strings.TrimRight(digits, "0")
	minimumPower := len(fraction) - (len(digits) - len(significant))
	if power < minimumPower {
		return "", ErrPayload
	}
	const maximum = "2147483647"
	zeros := power - minimumPower
	// A negative difference here signals overflow. Bound the result before
	// padding so even extreme exponents cannot grow the allocation.
	if zeros < 0 || zeros > len(maximum)-len(significant) {
		return "", ErrPayload
	}
	canonical := significant + strings.Repeat("0", zeros)
	if len(canonical) == len(maximum) && canonical > maximum {
		return "", ErrPayload
	}
	return canonical, nil
}

func (p fragments) add(obj map[string]any, inspectTools, inspectContent bool) error {
	// Separate parallel choices, tool calls and output items.
	choices, _ := obj["choices"].([]any)
	for i, v := range choices {
		choice, _ := v.(map[string]any)
		delta, _ := choice["delta"].(map[string]any)
		n, err := index(choice, "index", i)
		if err != nil {
			return err
		}
		group := "chat/" + n
		for _, key := range []string{"content", "reasoning", "reasoning_content", "refusal"} {
			p.collect(group+"/"+key, delta, key)
		}
		if chunks, ok := delta["content"].([]any); ok && inspectContent {
			if err := p.collectChatChunks(group, chunks); err != nil {
				return err
			}
		}
		audio, _ := delta["audio"].(map[string]any)
		p.collect(group+"/audio/transcript", audio, "transcript")
		if fn, ok := delta["function_call"].(map[string]any); ok {
			p.call(group+"/legacy", fn)
		}
		calls, _ := delta["tool_calls"].([]any)
		if len(calls) > 0 {
			if err := p.addChatCalls(group, calls, inspectTools); err != nil {
				return err
			}
		}
	}
	// An Anthropic stream starts a tool use block with an empty input and sends
	// its arguments as partial_json fragments.
	if block, ok := obj["content_block"].(map[string]any); ok && text(obj, "type") == "content_block_start" {
		if input, ok := block["input"].(map[string]any); ok && len(input) == 0 {
			n, err := index(obj, "index", 0)
			if err != nil {
				return err
			}
			group := "message/" + n + "/" + placeholder
			p.fields[group] = append(p.fields[group], field{block, "input"})
		}
	}
	// Responses and Anthropic have independent output and content indexes.
	if delta, ok := obj["delta"].(map[string]any); ok {
		n, err := index(obj, "index", 0)
		if err != nil {
			return err
		}
		for _, key := range []string{"text", "partial_json", "thinking"} {
			p.collect("message/"+n+"/"+key, delta, key)
		}
	}
	if _, ok := obj["delta"].(string); ok {
		output, err := index(obj, "output_index", 0)
		if err != nil {
			return err
		}
		content, err := index(obj, "content_index", 0)
		if err != nil {
			return err
		}
		p.collect("response/"+text(obj, "type")+"/"+output+"/"+content, obj, "delta")
	}
	return p.addGemini(obj, inspectContent)
}

func (p fragments) addGemini(obj map[string]any, inspectContent bool) error {
	candidates, _ := obj["candidates"].([]any)
	for i, v := range candidates {
		choice, _ := v.(map[string]any)
		content, _ := choice["content"].(map[string]any)
		parts, _ := content["parts"].([]any)
		n, err := index(choice, "index", i)
		if err != nil {
			return err
		}
		if !inspectContent {
			continue
		}
		for _, v := range parts {
			part, _ := v.(map[string]any)
			if _, ok := part["text"].(string); !ok {
				continue
			}
			thought, ok := part["thought"].(bool)
			if !ok && part["thought"] != nil {
				return ErrPayload
			}
			group := "gemini/" + n + "/answer"
			if thought {
				group = "gemini/" + n + "/thought"
			}
			p.fields[group] = append(p.fields[group], field{part, "text"})
		}
	}
	return nil
}

func (p fragments) collectChatChunks(group string, chunks []any) error {
	for _, chunk := range chunks {
		obj, _ := chunk.(map[string]any)
		thinking, _ := obj["thinking"].([]any)
		if text(obj, "type") == "thinking" && thinking != nil {
			for _, part := range thinking {
				if err := p.collectChatText(group+"/reasoning_content", part); err != nil {
					return err
				}
			}
		} else if err := p.collectChatText(group+"/content", chunk); err != nil {
			return err
		}
	}
	return nil
}

func (p fragments) collectChatText(group string, chunk any) error {
	obj, _ := chunk.(map[string]any)
	if _, ok := obj["text"].(string); ok && text(obj, "type") == "text" {
		p.collect(group, obj, "text")
		return nil
	}
	if hasChunkText(chunk) {
		return ErrPayload
	}
	return nil
}

// Unknown chunk types can carry text below another object or list.
func hasChunkText(v any) bool {
	switch obj := v.(type) {
	case map[string]any:
		for key, child := range obj {
			if _, ok := child.(string); ok && key != "text" && key != "thinking" {
				continue
			}
			if hasChunkText(child) {
				return true
			}
		}
	case []any:
		for _, child := range obj {
			if hasChunkText(child) {
				return true
			}
		}
	case string:
		return true
	}
	return false
}

func (p fragments) addChatCalls(choice string, calls []any, inspectTools bool) error {
	state := p.chat[choice]
	if state == nil {
		state = &chatToolCalls{indexed: make(map[string]*chatToolCall)}
		p.chat[choice] = state
	}
	for i, v := range calls {
		call, _ := v.(map[string]any)
		fn, ok := call["function"].(map[string]any)
		if !ok {
			return ErrPayload
		}
		id := text(call, "id")
		current := state.latest
		if _, indexed := call["index"]; indexed {
			n, err := index(call, "index", 0)
			if err != nil {
				return err
			}
			current = state.indexed[n]
			if current == nil {
				current = &chatToolCall{group: choice + "/" + n, index: n}
				state.indexed[n] = current
			}
			if inspectTools && current.id != "" && id != "" && current.id != id {
				return ErrPayload
			}
		} else if i > 0 || current == nil || (id != "" && current.id != id) ||
			(current.index != "" && containsCallIndex(calls[1:], current.index)) {
			group := choice + "/indexless/" + strconv.Itoa(len(state.indexless))
			current = &chatToolCall{group: group}
			state.indexless = append(state.indexless, group)
		}
		if id != "" {
			current.id = id
		}
		p.call(current.group, fn)
		state.latest = current
	}
	return nil
}

// An explicit entry in this frame owns its index. An earlier indexless entry
// cannot continue that call without joining two entries from the same frame.
func containsCallIndex(calls []any, want string) bool {
	for _, v := range calls {
		call, _ := v.(map[string]any)
		n, err := index(call, "index", -1)
		if err == nil && n == want {
			return true
		}
	}
	return false
}

// isArguments reports whether a fragment group assembles tool call arguments.
// Check the field, because Responses argument deltas use the generic key.
func isArguments(f field) bool {
	if f.key == "arguments" || f.key == "partial_json" {
		return true
	}
	return f.key == "delta" && strings.HasSuffix(text(f.obj, "type"), "_arguments.delta")
}

// isTranscript reports whether a fragment group assembles the transcript of an
// audio answer. Responses transcript deltas use the generic key.
func isTranscript(f field) bool {
	if f.key == "transcript" {
		return true
	}
	return f.key == "delta" && strings.HasSuffix(text(f.obj, "type"), "transcript.delta")
}

func (p fragments) call(group string, fn map[string]any) {
	p.fields[group+"/name"] = append(p.fields[group+"/name"], field{fn, "name"})
	p.collect(group+"/args", fn, "arguments")
}

// Match the assembled text and each original fragment so rules anchored to a
// fragment still apply. All matches point into the same unmodified text.
func fragmentViews(assembled string, fields []field) iter.Seq[view] {
	return func(yield func(view) bool) {
		if !yield(view{text: assembled}) || len(fields) == 1 {
			return
		}
		offset := 0
		for _, f := range fields {
			fragment := text(f.obj, f.key)
			if !yield(view{text: fragment, offset: offset}) {
				return
			}
			offset += len(fragment)
		}
	}
}

// Check original fragments together, then let the ordinary object walker
// inspect every field with fully assembled tool names. Restore each native
// name delta before encoding. Move masked text to the first fragment so that
// downstream concatenation yields the filtered string without splitting UTF-8.
// Tool arguments, audio transcripts and chat answer and reasoning content are
// checked only in assembled form. Gemini text also matches each original fragment.
func (p fragments) check(g *inspector) (func(), error) {
	var undo []func()
	for group, fields := range p.fields {
		if strings.HasSuffix(group, placeholder) {
			continue
		}
		var all strings.Builder
		isName := fields[0].key == "name"
		for _, f := range fields {
			v, ok := f.obj[f.key]
			if ok && v != nil {
				str, ok := v.(string)
				if !ok {
					return nil, ErrPayload
				}
				all.WriteString(str)
			}
		}
		// The assembled arguments replace the empty input of the block start, so
		// that input is not a document of its own.
		if message, ok := strings.CutSuffix(group, "partial_json"); ok && all.Len() > 0 {
			for _, f := range p.fields[message+placeholder] {
				input := f.obj[f.key]
				delete(f.obj, f.key)
				undo = append(undo, func() { f.obj[f.key] = input })
			}
		}
		var value string
		var err error
		geminiContent := strings.HasPrefix(group, "gemini/")
		switch {
		case isArguments(fields[0]):
			value, err = g.filterJSON(all.String())
		case geminiContent:
			value, err = g.filterViews(all.String(), false, fragmentViews(all.String(), fields))
		default:
			value, err = g.filter(all.String(), isName)
		}
		if err != nil {
			return nil, err
		}
		if isName {
			if len(value) > 128 {
				return nil, ErrPayload
			}
			if g.inspectTools {
				if err := g.tool(value, "function"); err != nil {
					return nil, err
				}
			}
			for _, f := range fields {
				old, exists := f.obj[f.key]
				undo = append(undo, func() {
					if exists {
						f.obj[f.key] = old
					} else {
						delete(f.obj, f.key)
					}
				})
				f.obj[f.key] = value
			}
		} else if value != all.String() {
			for _, f := range fields {
				f.obj[f.key] = ""
			}
			fields[0].obj[fields[0].key] = value
		}
		chatContent := strings.HasPrefix(group, "chat/") &&
			(strings.HasSuffix(group, "/content") || strings.HasSuffix(group, "/reasoning_content"))
		if isArguments(fields[0]) || isTranscript(fields[0]) || chatContent || geminiContent {
			// Hide fields already filtered above so the walker cannot match
			// a fragment in isolation or read a marker inserted by a mask.
			for _, f := range fields {
				filtered := f.obj[f.key]
				delete(f.obj, f.key)
				undo = append(undo, func() { f.obj[f.key] = filtered })
			}
		}
	}
	if g.inspectTools {
		if err := p.checkMergedChatNames(g); err != nil {
			return nil, err
		}
	}
	return func() {
		for _, restore := range undo {
			restore()
		}
	}, nil
}

// Some clients concatenate names without indexes. Apply name denials to that
// spelling too, until those clients group calls by identity. Allow lists apply
// only to the actual names checked above.
func (p fragments) checkMergedChatNames(g *inspector) error {
	for _, calls := range p.chat {
		if len(calls.indexless) < 2 {
			continue
		}
		var merged strings.Builder
		for _, group := range calls.indexless {
			first := p.fields[group+"/name"][0]
			merged.WriteString(text(first.obj, first.key))
		}
		name := merged.String()
		for _, policy := range g.policies {
			if slices.Contains(policy.DenyNames, name) {
				g.record(Event{Rule: "tool.deny_name", Tool: name, Outcome: "blocked"})
				return ErrBlocked
			}
		}
	}
	return nil
}
