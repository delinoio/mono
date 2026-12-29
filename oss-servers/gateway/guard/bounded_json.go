// SPDX-License-Identifier: Apache-2.0

package guard

import (
	"bytes"
	"context"
	"encoding/json"
	"strconv"
	"strings"
	"unicode/utf8"
)

const jsonReadSize = 4096

// boundedJSON decodes request payloads in bounded pieces. A Decoder can check
// cancellation between reads, but it normalizes an entire string token after
// reading it. This cursor bounds both the scan and the normalization, and
// delegates escape decoding to encoding/json on each complete string piece.
// Use Decoder directly once it can cancel during token normalization.
type boundedJSON struct {
	ctx  context.Context
	body []byte
	pos  int
}

func decodeBoundedJSON(ctx context.Context, body []byte) (any, error) {
	d := boundedJSON{ctx: ctx, body: body}
	value, err := d.value(0)
	if err != nil {
		return nil, err
	}
	if err := d.space(); err != nil {
		return nil, err
	}
	if d.pos != len(body) {
		return nil, ErrPayload
	}
	return value, nil
}

func (d *boundedJSON) peek() byte {
	if d.pos == len(d.body) {
		return 0
	}
	return d.body[d.pos]
}

func (d *boundedJSON) take(b byte) bool {
	if d.peek() != b {
		return false
	}
	d.pos++
	return true
}

func (d *boundedJSON) space() error {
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

func (d *boundedJSON) value(depth int) (any, error) {
	if err := d.space(); err != nil {
		return nil, err
	}
	if depth > 128 {
		return nil, ErrPayload
	}
	switch d.peek() {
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

func (d *boundedJSON) literal(word string, value any) (any, error) {
	if !bytes.HasPrefix(d.body[d.pos:], []byte(word)) {
		return nil, ErrPayload
	}
	d.pos += len(word)
	return value, nil
}

func (d *boundedJSON) object(depth int) (map[string]any, error) {
	d.pos++
	obj := make(map[string]any)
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
		obj[key] = value
		more, err := d.more('}')
		if err != nil || !more {
			return obj, err
		}
	}
}

func (d *boundedJSON) array(depth int) ([]any, error) {
	d.pos++
	items := make([]any, 0)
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
		items = append(items, value)
		more, err := d.more(']')
		if err != nil || !more {
			return items, err
		}
	}
}

// more consumes the closing delimiter or the separator before the next item.
func (d *boundedJSON) more(end byte) (bool, error) {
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

func (d *boundedJSON) number() (json.Number, error) {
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
		value.Write(raw[offset:min(len(raw), offset+jsonReadSize)])
	}
	return json.Number(value.String()), d.ctx.Err()
}

func (d *boundedJSON) digits() error {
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

func (d *boundedJSON) quoted() (string, error) {
	d.pos++
	start := d.pos
	var parts []jsonStringPart
	for {
		if err := d.ctx.Err(); err != nil {
			return "", err
		}
		n, escaped, err := scanJSONStringPart(d.body[d.pos:])
		if err != nil {
			return "", err
		}
		d.pos += n
		end := d.pos
		if d.take('"') {
			if len(parts) == 0 {
				return decodeJSONStringPart(d.body[start:end], escaped)
			}
			parts = append(parts, jsonStringPart{end, escaped})
			break
		}
		if end == len(d.body) {
			return "", ErrPayload
		}
		parts = append(parts, jsonStringPart{end, escaped})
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
			value.Write(raw)
		}
		start = part.end
	}
	return value.String(), d.ctx.Err()
}

// scanJSONStringPart stops at a closing quote or a piece boundary. It keeps
// UTF-8 runes, escapes and surrogate pairs within a piece.
func scanJSONStringPart(body []byte) (int, bool, error) {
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
			r, n := utf8.DecodeRune(body[pos:])
			if r == utf8.RuneError && n == 1 {
				return 0, false, ErrPayload
			}
			pos += n
		}
	}
	return pos, escaped, nil
}

func jsonEscapeWidth(raw []byte, remaining int) int {
	if len(raw) < 2 {
		return 0
	}
	if raw[1] != 'u' {
		return 2
	}
	if len(raw) < 6 {
		return 0
	}
	if remaining <= 6 && len(raw) >= 12 && raw[6] == '\\' && raw[7] == 'u' {
		high, hiErr := strconv.ParseUint(string(raw[2:6]), 16, 16)
		low, loErr := strconv.ParseUint(string(raw[8:12]), 16, 16)
		if hiErr == nil && loErr == nil && high >= 0xd800 && high <= 0xdbff && low >= 0xdc00 && low <= 0xdfff {
			return 12
		}
	}
	return 6
}

// Use the standard library to validate escapes and replace unpaired
// surrogates in one small piece. The scanner handles raw UTF-8 and controls.
func decodeJSONStringPart(body []byte, escaped bool) (string, error) {
	if !escaped {
		return string(body), nil
	}
	quoted := make([]byte, 0, len(body)+2)
	quoted = append(quoted, '"')
	quoted = append(quoted, body...)
	quoted = append(quoted, '"')
	var value string
	if err := json.Unmarshal(quoted, &value); err != nil {
		return "", ErrPayload
	}
	return value, nil
}
