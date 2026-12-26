// SPDX-License-Identifier: Apache-2.0

package guard

import (
	"bytes"
	"encoding/json"
	"math"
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
	parts := fragments{}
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
			if err = parts.add(obj); err != nil {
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

type field struct {
	obj map[string]any
	key string
}
type fragments map[string][]field

// placeholder names the group of empty tool inputs that stream fragments
// replace.
const placeholder = "placeholder"

func (p fragments) collect(group string, obj map[string]any, key string) {
	if _, ok := obj[key].(string); ok {
		p[group] = append(p[group], field{obj, key})
	}
}

// index returns the canonical form of a protocol index, or fallback when the
// object has none. SDKs group fragments by the numeric value of an index, so 1,
// 1.0 and 1e0 name one group. SDKs can read any other value differently, so it
// fails the stream.
func index(obj map[string]any, key string, fallback int) (string, error) {
	value, ok := obj[key]
	if !ok {
		return strconv.Itoa(fallback), nil
	}
	number, ok := value.(json.Number)
	if !ok {
		return "", ErrPayload
	}
	n, err := number.Float64()
	if err != nil || n < 0 || n > math.MaxInt32 || n != math.Trunc(n) {
		return "", ErrPayload
	}
	return strconv.Itoa(int(n)), nil
}

func (p fragments) add(obj map[string]any) error {
	// Separate parallel choices, tool calls and output items. A fragment-only
	// chat delta can contain arguments but no name. Keep its position to
	// authorize all pieces of the call as a single operation.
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
		audio, _ := delta["audio"].(map[string]any)
		p.collect(group+"/audio/transcript", audio, "transcript")
		if fn, ok := delta["function_call"].(map[string]any); ok {
			p.call(group+"/legacy", fn)
		}
		calls, _ := delta["tool_calls"].([]any)
		for j, c := range calls {
			call, _ := c.(map[string]any)
			fn, ok := call["function"].(map[string]any)
			if !ok {
				return ErrPayload
			}
			n, err := index(call, "index", j)
			if err != nil {
				return err
			}
			p.call(group+"/"+n, fn)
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
			p[group] = append(p[group], field{block, "input"})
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
	candidates, _ := obj["candidates"].([]any)
	for i, v := range candidates {
		choice, _ := v.(map[string]any)
		content, _ := choice["content"].(map[string]any)
		parts, _ := content["parts"].([]any)
		n, err := index(choice, "index", i)
		if err != nil {
			return err
		}
		for _, v := range parts {
			part, _ := v.(map[string]any)
			p.collect("gemini/"+n, part, "text")
		}
	}
	return nil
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
	p[group+"/name"] = append(p[group+"/name"], field{fn, "name"})
	p.collect(group+"/args", fn, "arguments")
}

// Check original fragments together, then let the ordinary object walker
// inspect every field with fully assembled tool names. Restore each native
// name delta before encoding. Move masked text to the first fragment so that
// downstream concatenation yields the filtered string without splitting UTF-8.
// Tool argument and audio transcript fragments are checked only in assembled
// form.
func (p fragments) check(g *inspector) (func(), error) {
	var undo []func()
	for group, fields := range p {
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
			for _, f := range p[message+placeholder] {
				input := f.obj[f.key]
				delete(f.obj, f.key)
				undo = append(undo, func() { f.obj[f.key] = input })
			}
		}
		var value string
		var err error
		if isArguments(fields[0]) {
			value, err = g.filterJSON(all.String())
		} else {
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
		if isArguments(fields[0]) || isTranscript(fields[0]) {
			// The assembled value is already filtered as one document. A single
			// fragment can parse as JSON or match a rule, or a text mask can
			// split a JSON token, only because of provider chunk boundaries. Hide
			// the fragments from the object walker and put them back before
			// encoding.
			for _, f := range fields {
				filtered := f.obj[f.key]
				delete(f.obj, f.key)
				undo = append(undo, func() { f.obj[f.key] = filtered })
			}
		}
	}
	return func() {
		for _, restore := range undo {
			restore()
		}
	}, nil
}
