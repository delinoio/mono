// SPDX-License-Identifier: Apache-2.0

package guard

import (
	"context"
	"encoding/json"
	"strconv"
	"strings"
	"unicode/utf8"
)

const jsonReadSize = 4096

type jsonInput interface{ string | []byte }

// boundedJSON decodes request payloads in bounded pieces. A Decoder can check
// cancellation between reads, but it normalizes an entire string token after
// reading it. This cursor bounds both the scan and the normalization, and
// delegates escape decoding to encoding/json on each complete string piece.
// Use Decoder directly once it can cancel during token normalization.
type boundedJSON[B jsonInput] struct {
	ctx        context.Context
	body       B
	pos        int
	syntaxOnly bool
}

func decodeBoundedJSON[B jsonInput](ctx context.Context, body B) (any, error) {
	d := boundedJSON[B]{ctx: ctx, body: body}
	return d.root()
}

// validJSONContext validates argument syntax without decoding the document.
// Match json.Valid here, including its treatment of duplicate keys and depth.
func validJSONContext(ctx context.Context, text string) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	if ctx.Done() == nil || len(text) <= jsonReadSize {
		return json.Valid([]byte(text)), ctx.Err()
	}
	d := boundedJSON[string]{ctx: ctx, body: text, syntaxOnly: true}
	_, err := d.root()
	return err == nil, ctx.Err()
}

func (d *boundedJSON[B]) root() (any, error) {
	value, err := d.value(0)
	if err != nil {
		return nil, err
	}
	if err := d.space(); err != nil {
		return nil, err
	}
	if d.pos != len(d.body) {
		return nil, ErrPayload
	}
	return value, nil
}

func (d *boundedJSON[B]) peek() byte {
	if d.pos == len(d.body) {
		return 0
	}
	return d.body[d.pos]
}

func (d *boundedJSON[B]) take(b byte) bool {
	if d.peek() != b {
		return false
	}
	d.pos++
	return true
}

func (d *boundedJSON[B]) space() error {
	for {
		if err := d.ctx.Err(); err != nil {
			return err
		}
		limit := min(len(d.body), d.pos+jsonReadSize)
		for d.pos < limit {
			switch d.body[d.pos] {
			case ' ', '\t', '\r', '\n':
				d.pos++
			default:
				return nil
			}
		}
		if d.pos == len(d.body) {
			return nil
		}
	}
}

func (d *boundedJSON[B]) value(depth int) (any, error) {
	if err := d.space(); err != nil {
		return nil, err
	}
	if !d.syntaxOnly && depth > 128 {
		return nil, ErrPayload
	}
	next := d.peek()
	if d.syntaxOnly && depth >= 10000 && (next == '{' || next == '[') {
		return nil, ErrPayload
	}
	switch next {
	case '{':
		return d.object(depth)
	case '[':
		return d.array(depth)
	case '"':
		return d.quoted()
	case 't':
		return d.literal("true", true)
	case 'f':
		return d.literal("false", false)
	case 'n':
		return d.literal("null", nil)
	default:
		return d.number()
	}
}

func (d *boundedJSON[B]) literal(word string, value any) (any, error) {
	if len(d.body)-d.pos < len(word) || string(d.body[d.pos:d.pos+len(word)]) != word {
		return nil, ErrPayload
	}
	d.pos += len(word)
	return value, nil
}

func (d *boundedJSON[B]) object(depth int) (map[string]any, error) {
	d.pos++
	var obj map[string]any
	if !d.syntaxOnly {
		obj = make(map[string]any)
	}
	if err := d.space(); err != nil {
		return nil, err
	}
	if d.take('}') {
		return obj, nil
	}
	for {
		if d.peek() != '"' {
			return nil, ErrPayload
		}
		key, err := d.quoted()
		if err != nil {
			return nil, err
		}
		if _, exists := obj[key]; exists {
			return nil, ErrPayload
		}
		if err := d.space(); err != nil {
			return nil, err
		}
		if !d.take(':') {
			return nil, ErrPayload
		}
		value, err := d.value(depth + 1)
		if err != nil {
			return nil, err
		}
		if !d.syntaxOnly {
			obj[key] = value
		}
		more, err := d.more('}')
		if err != nil || !more {
			return obj, err
		}
	}
}

func (d *boundedJSON[B]) array(depth int) ([]any, error) {
	d.pos++
	var items []any
	if !d.syntaxOnly {
		items = []any{}
	}
	if err := d.space(); err != nil {
		return nil, err
	}
	if d.take(']') {
		return items, nil
	}
	for {
		value, err := d.value(depth + 1)
		if err != nil {
			return nil, err
		}
		if !d.syntaxOnly {
			items = append(items, value)
		}
		more, err := d.more(']')
		if err != nil || !more {
			return items, err
		}
	}
}

// more consumes the closing delimiter or the separator before the next item.
func (d *boundedJSON[B]) more(end byte) (bool, error) {
	if err := d.space(); err != nil {
		return false, err
	}
	if d.take(end) {
		return false, nil
	}
	if !d.take(',') {
		return false, ErrPayload
	}
	return true, d.space()
}

func (d *boundedJSON[B]) number() (json.Number, error) {
	start := d.pos
	d.take('-')
	if !d.take('0') {
		if err := d.digits(); err != nil {
			return "", err
		}
	}
	if d.take('.') {
		if err := d.digits(); err != nil {
			return "", err
		}
	}
	if d.take('e') || d.take('E') {
		if !d.take('+') {
			d.take('-')
		}
		if err := d.digits(); err != nil {
			return "", err
		}
	}
	if d.syntaxOnly {
		return "", nil
	}
	raw := d.body[start:d.pos]
	if len(raw) <= jsonReadSize {
		return json.Number(raw), nil
	}
	var value strings.Builder
	value.Grow(len(raw))
	for offset := 0; offset < len(raw); offset += jsonReadSize {
		if err := d.ctx.Err(); err != nil {
			return "", err
		}
		value.WriteString(string(raw[offset:min(len(raw), offset+jsonReadSize)]))
	}
	return json.Number(value.String()), d.ctx.Err()
}

func (d *boundedJSON[B]) digits() error {
	start := d.pos
	for c := d.peek(); c >= '0' && c <= '9'; c = d.peek() {
		if d.pos%jsonReadSize == 0 {
			if err := d.ctx.Err(); err != nil {
				return err
			}
		}
		d.pos++
	}
	if d.pos == start {
		return ErrPayload
	}
	return nil
}

type jsonStringPart struct {
	end     int
	escaped bool
}

func (d *boundedJSON[B]) quoted() (string, error) {
	d.pos++
	start := d.pos
	var parts []jsonStringPart
	for {
		if err := d.ctx.Err(); err != nil {
			return "", err
		}
		n, escaped, err := scanJSONStringPart(d.body[d.pos:], !d.syntaxOnly)
		if err != nil {
			return "", err
		}
		d.pos += n
		end := d.pos
		if d.take('"') {
			if d.syntaxOnly {
				return "", nil
			}
			if len(parts) == 0 {
				return decodeJSONStringPart(d.body[start:end], escaped)
			}
			parts = append(parts, jsonStringPart{end, escaped})
			break
		}
		if end == len(d.body) {
			return "", ErrPayload
		}
		if !d.syntaxOnly {
			parts = append(parts, jsonStringPart{end, escaped})
		}
	}

	// Reserve the raw length once so writing pieces never copies previous
	// pieces. Unquoting well-formed UTF-8 and JSON escapes cannot grow it.
	var value strings.Builder
	value.Grow(d.pos - 1 - start)
	for _, part := range parts {
		if err := d.ctx.Err(); err != nil {
			return "", err
		}
		raw := d.body[start:part.end]
		if part.escaped {
			decoded, err := decodeJSONStringPart(raw, true)
			if err != nil {
				return "", err
			}
			value.WriteString(decoded)
		} else {
			value.WriteString(string(raw))
		}
		start = part.end
	}
	return value.String(), d.ctx.Err()
}

// scanJSONStringPart stops at a closing quote or a piece boundary. It keeps
// UTF-8 runes, escapes and surrogate pairs within a piece.
func scanJSONStringPart[B jsonInput](body B, validateUTF8 bool) (int, bool, error) {
	limit := min(jsonReadSize, len(body))
	escaped := false
	pos := 0
	for pos < limit {
		switch b := body[pos]; {
		case b == '"':
			return pos, escaped, nil
		case b == '\\':
			escaped = true
			n := jsonEscapeWidth(body[pos:], limit-pos)
			if n == 0 {
				return 0, false, ErrPayload
			}
			pos += n
		case b < ' ':
			return 0, false, ErrPayload
		case b < utf8.RuneSelf:
			pos++
		default:
			r, n := utf8.DecodeRuneInString(string(body[pos:min(len(body), pos+utf8.UTFMax)]))
			if validateUTF8 && r == utf8.RuneError && n == 1 {
				return 0, false, ErrPayload
			}
			pos += n
		}
	}
	return pos, escaped, nil
}

func jsonEscapeWidth[B jsonInput](raw B, remaining int) int {
	if len(raw) < 2 {
		return 0
	}
	switch raw[1] {
	case '"', '\\', '/', 'b', 'f', 'n', 'r', 't':
		return 2
	case 'u':
	default:
		return 0
	}
	if len(raw) < 6 {
		return 0
	}
	high, err := strconv.ParseUint(string(raw[2:6]), 16, 16)
	if err != nil {
		return 0
	}
	if remaining <= 6 && high >= 0xd800 && high <= 0xdbff && len(raw) >= 12 && raw[6] == '\\' && raw[7] == 'u' {
		low, loErr := strconv.ParseUint(string(raw[8:12]), 16, 16)
		if loErr == nil && low >= 0xdc00 && low <= 0xdfff {
			return 12
		}
	}
	return 6
}

// Use the standard library to validate escapes and replace unpaired
// surrogates in one small piece. The scanner handles raw UTF-8 and controls.
func decodeJSONStringPart[B jsonInput](body B, escaped bool) (string, error) {
	if !escaped {
		return string(body), nil
	}
	quoted := make([]byte, 0, len(body)+2)
	quoted = append(quoted, '"')
	quoted = append(quoted, []byte(body)...)
	quoted = append(quoted, '"')
	var value string
	if err := json.Unmarshal(quoted, &value); err != nil {
		return "", ErrPayload
	}
	return value, nil
}
