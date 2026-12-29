// SPDX-License-Identifier: Apache-2.0

package guard

import (
	"bytes"
	"context"
	"encoding/json"
	"iter"
	"strings"
)

// view is a text that the rules match. A match is redacted in the released
// text, so each byte of a view has a position there.
type view struct {
	text string
	// offset is the position of text in the released text when at is nil.
	offset int
	// at gives the released range of each byte of a text with another spelling.
	at spanTable
}

type span struct{ start, end int32 }

// Keep position maps in pages so a large argument never allocates its entire
// map between cancellation checks.
type spanTable [][]span

func (table *spanTable) add(from, to int) {
	last := len(*table) - 1
	if last < 0 {
		*table = append(*table, make([]span, 0, 8))
		last = 0
	} else if len((*table)[last]) == jsonReadSize {
		*table = append(*table, make([]span, 0, jsonReadSize))
		last++
	}
	(*table)[last] = append((*table)[last], span{int32(from), int32(to)})
}

func (table spanTable) get(index int) span {
	return table[index/jsonReadSize][index%jsonReadSize]
}

func (v view) cover(from, to int) (int, int) {
	if v.at == nil {
		return v.offset + from, v.offset + to
	}
	return int(v.at.get(from).start), int(v.at.get(to - 1).end)
}

// documentViews yields the texts that the rules match in a valid JSON document:
// the document, its form without insignificant whitespace, and each key, string
// and other literal in it. A string is matched with its characters unescaped. A
// decision about one key or value therefore does not depend on the text around
// it, and a pattern that spans several of them still applies.
func documentViews(ctx context.Context, doc string) iter.Seq2[view, error] {
	return func(yield func(view, error) bool) {
		if !yield(view{text: doc}, nil) {
			return
		}
		compactLen := 0
		done, err := scanDocument(ctx, doc, func(from, to int, escaped bool) bool {
			compactLen += to - from
			switch doc[from] {
			case '{', '}', '[', ']', ':', ',':
				return true
			case '"':
				v, err := stringView(ctx, doc, from+1, to-1, escaped)
				return yield(v, err) && err == nil
			default:
				return yield(view{text: doc[from:to], offset: from}, nil)
			}
		})
		if err != nil {
			yield(view{}, err)
			return
		}
		if !done || compactLen == len(doc) {
			return
		}
		if err := ctx.Err(); err != nil {
			yield(view{}, err)
			return
		}
		var compact strings.Builder
		compact.Grow(compactLen)
		var at spanTable
		var copyErr error
		_, err = scanDocument(ctx, doc, func(from, to int, _ bool) bool {
			for start := from; start < to; start += jsonReadSize {
				if copyErr = ctx.Err(); copyErr != nil {
					return false
				}
				end := min(to, start+jsonReadSize)
				compact.WriteString(doc[start:end])
				for i := start; i < end; i++ {
					at.add(i, i+1)
				}
			}
			return true
		})
		if err == nil {
			err = copyErr
		}
		if err != nil {
			yield(view{}, err)
			return
		}
		yield(view{text: compact.String(), at: at}, nil)
	}
}

// scanDocument visits the non-space tokens of a validated JSON document in
// source order. A false result from visit ends the scan.
func scanDocument(ctx context.Context, doc string, visit func(from, to int, escaped bool) bool) (bool, error) {
	nextCheck := 0
	for i := 0; i < len(doc); {
		if i >= nextCheck {
			if err := ctx.Err(); err != nil {
				return false, err
			}
			nextCheck = i + jsonReadSize
		}
		start := i
		c := doc[i]
		i++
		escaped := false
		switch c {
		case ' ', '\t', '\r', '\n':
			continue
		case '{', '}', '[', ']', ':', ',':
		case '"':
			for i < len(doc) && doc[i] != '"' {
				if err := ctx.Err(); err != nil {
					return false, err
				}
				n, partEscaped, err := scanJSONStringPart(doc[i:], false)
				if err != nil {
					return false, err
				}
				i += n
				escaped = escaped || partEscaped
			}
			if i == len(doc) {
				return false, ErrPayload
			}
			i++
		default:
			for i < len(doc) && strings.IndexByte(" \t\r\n{}[]:,", doc[i]) < 0 {
				if i >= nextCheck {
					if err := ctx.Err(); err != nil {
						return false, err
					}
					nextCheck = i + jsonReadSize
				}
				i++
			}
		}
		if !visit(start, i, escaped) {
			return false, nil
		}
	}
	return true, ctx.Err()
}

// stringView is the value of the JSON string part doc[start:end].
func stringView(ctx context.Context, doc string, start, end int, escaped bool) (view, error) {
	raw := doc[start:end]
	if err := ctx.Err(); err != nil {
		return view{}, err
	}
	if !escaped {
		return view{text: raw, offset: start}, nil
	}
	var value strings.Builder
	value.Grow(len(raw))
	var at spanTable
	nextCheck := start
	for i := start; i < end; {
		if i >= nextCheck {
			if err := ctx.Err(); err != nil {
				return view{}, err
			}
			nextCheck = i + jsonReadSize
		}
		if doc[i] != '\\' {
			value.WriteByte(doc[i])
			at.add(i, i+1)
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
		n, _ := value.WriteRune(r)
		for range n {
			at.add(i, i+size)
		}
		i += size
	}
	return view{text: value.String(), at: at}, ctx.Err()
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
	doc, err := g.argumentText(value)
	if err != nil {
		return nil, err
	}
	filtered, err := g.filterJSON(doc)
	if err != nil {
		return nil, err
	}
	order, err := compareJSONText(g.ctx, filtered, doc)
	if err != nil {
		return nil, err
	}
	// An unchanged value keeps the object of the payload.
	if order == 0 {
		return value, nil
	}
	return decodeJSONText(g.ctx, filtered)
}

func (g *inspector) argumentText(value any) (string, error) {
	if g.ctx.Done() != nil {
		output, err := encodeJSONContext(g.ctx, value, false)
		if err != nil {
			return "", err
		}
		return output.text()
	}
	var encoded bytes.Buffer
	encoder := json.NewEncoder(&encoded)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(value); err != nil {
		return "", ErrPayload
	}
	return strings.TrimSuffix(encoded.String(), "\n"), nil
}
