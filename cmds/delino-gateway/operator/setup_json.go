// SPDX-License-Identifier: Apache-2.0

package operator

import (
	"bytes"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"unicode/utf8"
)

var errJSONConfig = errors.New("the file is not a valid JSON object")

// jsonNode locates a value, so that an edit keeps every other byte.
type jsonNode struct {
	start, end int
	object     bool
	members    []jsonMember
	value      any
}

type jsonMember struct {
	key   string
	start int
	node  jsonNode
	// comma is the offset of the comma after the value, or -1.
	comma int
}

type jsonParser struct {
	data []byte
	pos  int
	// comments also accepts trailing commas, as JSONC readers do.
	comments bool
}

func parseJSONConfig(data []byte, comments bool) (jsonNode, error) {
	p := jsonParser{data: data, comments: comments}
	node, err := p.value(0)
	if err != nil {
		return node, err
	}
	if p.space() != nil || p.pos != len(data) || !node.object || !utf8.Valid(data) {
		return node, errJSONConfig
	}
	return node, nil
}

func (p *jsonParser) space() error {
	for p.pos < len(p.data) {
		rest := p.data[p.pos:]
		switch {
		case strings.IndexByte(" \t\r\n", rest[0]) >= 0:
			p.pos++
		case p.comments && bytes.HasPrefix(rest, []byte("//")):
			end := bytes.IndexByte(rest, '\n')
			if end < 0 {
				end = len(rest)
			}
			p.pos += end
		case p.comments && bytes.HasPrefix(rest, []byte("/*")):
			end := bytes.Index(rest[2:], []byte("*/"))
			if end < 0 {
				return errJSONConfig
			}
			p.pos += end + 4
		default:
			return nil
		}
	}
	return nil
}

// next skips space and returns the next byte, or 0 at the end.
func (p *jsonParser) next() byte {
	if p.space() != nil || p.pos == len(p.data) {
		return 0
	}
	return p.data[p.pos]
}

func (p *jsonParser) scalar() (any, error) {
	start := p.pos
	if p.data[p.pos] == '"' {
		for p.pos++; p.pos < len(p.data) && p.data[p.pos] != '"'; p.pos++ {
			if p.data[p.pos] == '\\' {
				p.pos++
			}
		}
		p.pos = min(p.pos+1, len(p.data))
	} else {
		for p.pos < len(p.data) && strings.IndexByte(" \t\r\n,:/{}[]\"", p.data[p.pos]) < 0 {
			p.pos++
		}
	}
	var value any
	decoder := json.NewDecoder(bytes.NewReader(p.data[start:p.pos]))
	decoder.UseNumber()
	if !json.Valid(p.data[start:p.pos]) || decoder.Decode(&value) != nil {
		return nil, errJSONConfig
	}
	return value, nil
}

func (p *jsonParser) value(depth int) (jsonNode, error) {
	open := p.next()
	node := jsonNode{start: p.pos, object: open == '{'}
	if open == 0 || depth > 256 {
		return node, errJSONConfig
	}
	if open != '{' && open != '[' {
		var err error
		node.value, err = p.scalar()
		node.end = p.pos
		return node, err
	}
	closing := byte('}')
	if open == '[' {
		closing = ']'
	}
	object, list := map[string]any{}, []any{}
	p.pos++
	for comma := false; ; {
		c := p.next()
		if c == closing && (!comma || p.comments) {
			p.pos++
			break
		}
		member := jsonMember{start: p.pos, comma: -1}
		if node.object {
			if c != '"' {
				return node, errJSONConfig
			}
			key, err := p.scalar()
			if err != nil || p.next() != ':' {
				return node, errJSONConfig
			}
			member.key = key.(string)
			// Readers disagree on the value of a repeated key.
			if _, repeated := object[member.key]; repeated {
				return node, errJSONConfig
			}
			p.pos++
		}
		var err error
		member.node, err = p.value(depth + 1)
		if err != nil {
			return node, err
		}
		if comma = p.next() == ','; comma {
			member.comma = p.pos
			p.pos++
		} else if p.next() != closing {
			return node, errJSONConfig
		}
		if node.object {
			object[member.key] = member.node.value
			node.members = append(node.members, member)
		} else {
			list = append(list, member.node.value)
		}
	}
	node.end = p.pos
	node.value = any(list)
	if node.object {
		node.value = object
	}
	return node, nil
}

func (n jsonNode) member(key string) int {
	return slices.IndexFunc(n.members, func(m jsonMember) bool { return m.key == key })
}

type jsonConfig struct{ comments bool }

func (c jsonConfig) decode(data []byte) (map[string]any, error) {
	if len(bytes.TrimSpace(data)) == 0 {
		return map[string]any{}, nil
	}
	root, err := parseJSONConfig(data, c.comments)
	if err != nil {
		return nil, err
	}
	return root.value.(map[string]any), nil
}

func (c jsonConfig) decodeRaw(_ []string, raw string) (any, error) {
	p := jsonParser{data: []byte(raw), comments: c.comments}
	node, err := p.value(0)
	if err != nil || p.next() != 0 {
		return nil, errJSONConfig
	}
	return node.value, nil
}

func (c jsonConfig) get(data []byte, path []string) (string, bool, error) {
	if len(bytes.TrimSpace(data)) == 0 {
		return "", false, nil
	}
	node, err := parseJSONConfig(data, c.comments)
	if err != nil {
		return "", false, err
	}
	for _, key := range path {
		if !node.object {
			return "", false, errors.New("the file has a value where an object is expected at " + key)
		}
		i := node.member(key)
		if i < 0 {
			return "", false, nil
		}
		node = node.members[i].node
	}
	return string(data[node.start:node.end]), true, nil
}

// indentation returns the white space before offset when nothing else
// precedes it on the line.
func indentation(data []byte, offset int) (string, bool) {
	line := data[bytes.LastIndexByte(data[:offset], '\n')+1 : offset]
	return string(line), len(bytes.TrimLeft(line, " \t")) == 0
}

// leadingSpace returns the white space that starts the line of offset. It is
// the prefix for json.Indent, which writes the prefix after every newline, so
// the other text of a line must not be part of it.
func leadingSpace(data []byte, offset int) string {
	line := data[bytes.LastIndexByte(data[:offset], '\n')+1:]
	return string(line[:len(line)-len(bytes.TrimLeft(line, " \t"))])
}

func splice(data []byte, start, end int, text string) []byte {
	return slices.Concat(data[:start], []byte(text), data[end:])
}

func (c jsonConfig) set(data []byte, path []string, raw string) ([]byte, error) {
	if len(bytes.TrimSpace(data)) == 0 {
		data = []byte("{}\n")
	}
	node, err := parseJSONConfig(data, c.comments)
	if err != nil {
		return nil, err
	}
	unit := "  "
	if len(node.members) > 0 {
		if s, ok := indentation(data, node.members[0].start); ok && s != "" {
			unit = s
		}
	}
	// layout keeps a raw value that has comments as it is.
	layout := func(raw, prefix string) string {
		var b bytes.Buffer
		if json.Indent(&b, []byte(raw), prefix, unit) != nil {
			return raw
		}
		return b.String()
	}
	for depth, key := range path {
		if !node.object {
			return nil, errors.New("the file has a value where an object is expected at " + key)
		}
		if i := node.member(key); i >= 0 {
			if depth == len(path)-1 {
				old := node.members[i].node
				return splice(data, old.start, old.end, layout(raw, leadingSpace(data, node.members[i].start))), nil
			}
			node = node.members[i].node
			continue
		}
		for _, name := range slices.Backward(path[depth+1:]) {
			raw = "{" + jsonText(name) + ":" + raw + "}"
		}
		return insertMember(data, node, unit, func(prefix string) string {
			return jsonText(key) + ": " + layout(raw, prefix)
		}), nil
	}
	return nil, errJSONConfig
}

func insertMember(data []byte, node jsonNode, unit string, text func(string) string) []byte {
	if len(node.members) == 0 {
		outer := leadingSpace(data, node.start)
		inner := "\n" + outer + unit + text(outer+unit)
		end := node.start + 1
		if len(bytes.TrimSpace(data[end:node.end-1])) == 0 {
			end = node.end - 1
			inner += "\n" + outer
		}
		return splice(data, node.start+1, end, inner)
	}
	last := node.members[len(node.members)-1]
	at, trailing := last.node.end, last.comma >= 0
	if trailing {
		at = last.comma + 1
	}
	prefix, lines := indentation(data, last.start)
	if !lines {
		if trailing {
			return splice(data, at, at, " "+text("")+",")
		}
		return splice(data, at, at, ", "+text(""))
	}
	added := "\n" + prefix + text(prefix)
	if trailing {
		added += ","
	}
	// Keep a comment on the line of the value that it describes.
	rest := data[at:node.end]
	if end := bytes.IndexByte(rest, '\n'); end >= 0 {
		note := bytes.TrimSpace(rest[:end])
		if bytes.HasPrefix(note, []byte("//")) || bytes.HasPrefix(note, []byte("/*")) && bytes.Index(note, []byte("*/")) == len(note)-2 {
			data = splice(data, at+end, at+end, added)
			if !trailing {
				data = splice(data, at, at, ",")
			}
			return data
		}
	}
	if !trailing {
		added = "," + added
	}
	return splice(data, at, at, added)
}

func (c jsonConfig) remove(data []byte, path []string) ([]byte, error) {
	node, err := parseJSONConfig(data, c.comments)
	if err != nil {
		return nil, err
	}
	for depth, key := range path {
		i := node.member(key)
		if i < 0 {
			return data, nil
		}
		if depth < len(path)-1 {
			node = node.members[i].node
			continue
		}
		member := node.members[i]
		start, end := member.start, member.node.end
		if member.comma >= 0 {
			end = member.comma + 1
		}
		line := bytes.LastIndexByte(data[:start], '\n')
		next := bytes.IndexByte(data[end:], '\n')
		if line >= 0 && next >= 0 && len(bytes.TrimSpace(data[line:start])) == 0 && len(bytes.TrimSpace(data[end:end+next])) == 0 {
			start, end = line, end+next
		} else if member.comma >= 0 {
			for end < len(data) && data[end] == ' ' {
				end++
			}
		}
		data = splice(data, start, end, "")
		if i > 0 && member.comma < 0 && i == len(node.members)-1 {
			comma := node.members[i-1].comma
			data = splice(data, comma, comma+1, "")
		}
		return data, nil
	}
	return data, nil
}

func jsonText(value any) string {
	var b bytes.Buffer
	encoder := json.NewEncoder(&b)
	encoder.SetEscapeHTML(false)
	// The callers pass only strings, integers and maps of them.
	_ = encoder.Encode(value)
	return strings.TrimSpace(b.String())
}
