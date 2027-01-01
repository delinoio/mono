// SPDX-License-Identifier: Apache-2.0

package guard

import (
	"bytes"
	"encoding/json"
	"iter"
	"strings"
	"unicode/utf8"
)

// view is a text that the rules match. A match is redacted in the released
// text, so each byte of a view has a position there.
type view struct {
	text string
	// offset is the position of text in the released text when at is nil.
	offset int
	// at gives the released range of each byte of a text with another spelling.
	at []span
}

type span struct{ start, end int32 }

func (v view) cover(from, to int) (int, int) {
	if v.at == nil {
		return v.offset + from, v.offset + to
	}
	return int(v.at[from].start), int(v.at[to-1].end)
}

// documentViews yields the texts that the rules match in a valid JSON document:
// the document, its form without insignificant whitespace, and each key, string
// and other literal in it. A string is matched with its characters unescaped. A
// decision about one key or value therefore does not depend on the text around
// it, and a pattern that spans several of them still applies.
func (g *inspector) documentViews(doc string) iter.Seq[view] {
	return func(yield func(view) bool) {
		if !yield(view{text: doc}) {
			return
		}
		var compact bytes.Buffer
		spaced := json.Compact(&compact, []byte(doc)) == nil && compact.Len() < len(doc)
		var at []span
		if spaced {
			at = make([]span, 0, compact.Len())
			compact.Reset()
		}
		keep := func(from, to int) bool {
			if !spaced {
				return true
			}
			compact.WriteString(doc[from:to])
			for i := from; i < to; i++ {
				if i%4096 == 0 && g.ctx.Err() != nil {
					return false
				}
				at = append(at, span{int32(i), int32(i + 1)})
			}
			return true
		}
		for i := 0; i < len(doc); {
			if g.ctx.Err() != nil {
				return
			}
			switch doc[i] {
			case ' ', '\t', '\r', '\n':
				i++
			case '{', '}', '[', ']', ':', ',':
				if !keep(i, i+1) {
					return
				}
				i++
			case '"':
				end := i + 1
				for doc[end] != '"' {
					if end%4096 <= 1 && g.ctx.Err() != nil {
						return
					}
					if doc[end] == '\\' {
						end++
					}
					end++
				}
				if !yield(g.stringView(doc, i+1, end)) || !keep(i, end+1) {
					return
				}
				i = end + 1
			default:
				end := i + 1
				for end < len(doc) && !strings.ContainsRune(" \t\r\n{}[]:,", rune(doc[end])) {
					if end%4096 == 0 && g.ctx.Err() != nil {
						return
					}
					end++
				}
				if !yield(view{text: doc[i:end], offset: i}) || !keep(i, end) {
					return
				}
				i = end
			}
		}
		if spaced {
			yield(view{text: compact.String(), at: at})
		}
	}
}

// stringView is the value of the JSON string part doc[start:end].
func (g *inspector) stringView(doc string, start, end int) view {
	raw := doc[start:end]
	if !strings.Contains(raw, `\`) {
		return view{text: raw, offset: start}
	}
	value := make([]byte, 0, len(raw))
	at := make([]span, 0, len(raw))
	for i, nextCheck := start, start; i < end; {
		if i >= nextCheck {
			if g.ctx.Err() != nil {
				return view{}
			}
			nextCheck = i + 4096
		}
		if doc[i] != '\\' {
			value = append(value, doc[i])
			at = append(at, span{int32(i), int32(i + 1)})
			i++
			continue
		}
		r, size := rune(doc[i+1]), 2
		switch doc[i+1] {
		case 'b':
			r = '\b'
		case 'f':
			r = '\f'
		case 'n':
			r = '\n'
		case 'r':
			r = '\r'
		case 't':
			r = '\t'
		case 'u':
			// literalJSON has joined the surrogate pairs. A surrogate that
			// remains is unpaired and reads as the replacement character.
			r, size = escapedRune(doc[i:]), 6
		}
		before := len(value)
		value = utf8.AppendRune(value, r)
		for range len(value) - before {
			at = append(at, span{int32(i), int32(i + size)})
		}
		i += size
	}
	return view{text: string(value), at: at}
}

// holdsArguments reports whether the value of the field key of obj is the
// arguments of a tool call. envelope is the field that holds obj.
func holdsArguments(envelope string, obj map[string]any, key string) bool {
	kind := text(obj, "type")
	switch key {
	case "input": // Anthropic tool use blocks.
		return kind == "tool_use" || kind == "server_tool_use" || kind == "mcp_tool_use"
	case "args": // Gemini function and built-in tool calls.
		switch envelope {
		case "functionCall", "function_call", "toolCall", "tool_call":
			return true
		}
	case "arguments":
		return strings.HasSuffix(kind, "_call") || envelope == "function" || envelope == "function_call"
	case "action", "operation": // Responses computer, shell and patch calls.
		return strings.HasSuffix(kind, "_call")
	}
	return false
}

// filterArguments filters tool call arguments that a protocol carries as a JSON
// value instead of an encoded document. It inspects them as the compact
// document, so that both forms get the same decision.
func (g *inspector) filterArguments(value any) (any, error) {
	var encoded bytes.Buffer
	encoder := json.NewEncoder(&encoded)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(value); err != nil {
		return nil, ErrPayload
	}
	doc := strings.TrimSuffix(encoded.String(), "\n")
	filtered, err := g.filterJSON(doc)
	if err != nil {
		return nil, err
	}
	// An unchanged value keeps the object of the payload.
	if filtered == doc {
		return value, nil
	}
	return decodeContext(g.ctx, []byte(filtered))
}
