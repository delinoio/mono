// SPDX-License-Identifier: Apache-2.0

package operator

import (
	"bytes"
	"errors"
	"slices"
	"strings"

	"github.com/pelletier/go-toml/v2"
	"github.com/pelletier/go-toml/v2/unstable"
)

var errTOMLConfig = errors.New("the file is not valid TOML")

// tomlConfig edits top-level values and whole tables. A path with one key is a
// top-level value. A longer path is a table with its subtables, and its raw
// text includes the table headers.
type tomlConfig struct{}

type tomlSpan struct{ start, end int }

func (tomlConfig) decode(data []byte) (map[string]any, error) {
	tree := map[string]any{}
	if toml.Unmarshal(data, &tree) != nil {
		return nil, errTOMLConfig
	}
	return tree, nil
}

func (c tomlConfig) decodeRaw(path []string, raw string) (any, error) {
	if len(path) == 1 {
		raw = "value = " + raw
		path = []string{"value"}
	}
	tree, err := c.decode([]byte(raw))
	if err != nil {
		return nil, err
	}
	value, _ := lookup(tree, path)
	return value, nil
}

// spans locates the raw text of path. A table can have more than one span.
func (c tomlConfig) spans(data []byte, path []string) ([]tomlSpan, error) {
	var parser unstable.Parser
	parser.Reset(data)
	var spans []tomlSpan
	open, root := false, true
	valueEnd := 0 // where the last parsed value ends
	finish := func(end int) {
		if !open {
			return
		}
		// Blank lines and comments before the next header describe that header.
		// A line that starts before the last value ends is part of a multi-line
		// string, also when it starts with #.
		start := spans[len(spans)-1].start
		text := string(data[start:end])
		for {
			trimmed := strings.TrimRight(text, " \t\r\n")
			line := strings.LastIndexByte(trimmed, '\n') + 1
			if start+line < valueEnd || !strings.HasPrefix(strings.TrimSpace(trimmed[line:]), "#") {
				text = trimmed
				break
			}
			text = trimmed[:line]
		}
		spans[len(spans)-1].end = start + len(text)
		open = false
	}
	for parser.NextExpression() {
		node := parser.Expression()
		var keys []string
		start := -1
		for it := node.Key(); it.Next(); {
			if start < 0 {
				start = int(it.Node().Raw.Offset)
			}
			keys = append(keys, string(it.Node().Data))
		}
		switch node.Kind {
		case unstable.KeyValue:
			valueEnd = int(node.Raw.Offset + node.Raw.Length)
			if root && len(path) == 1 && slices.Equal(keys, path) {
				value := node.Value()
				if value.Kind != unstable.String && value.Kind != unstable.Integer {
					return nil, errors.New("the value of " + path[0] + " is not a string or an integer")
				}
				spans = append(spans, tomlSpan{int(value.Raw.Offset), int(value.Raw.Offset + value.Raw.Length)})
			}
		case unstable.Table, unstable.ArrayTable:
			root = false
			line := bytes.LastIndexByte(data[:start], '\n') + 1
			finish(line)
			if len(path) > 1 && len(keys) >= len(path) && slices.Equal(keys[:len(path)], path) {
				spans = append(spans, tomlSpan{start: line})
				open = true
			}
		}
	}
	if parser.Error() != nil {
		return nil, errTOMLConfig
	}
	finish(len(data))
	return spans, nil
}

func (c tomlConfig) get(data []byte, path []string) (string, bool, error) {
	tree, err := c.decode(data)
	if err != nil {
		return "", false, err
	}
	spans, err := c.spans(data, path)
	if err != nil {
		return "", false, err
	}
	if _, exists := lookup(tree, path); exists && len(spans) == 0 {
		return "", false, errors.New("the file defines " + strings.Join(path, ".") + " in a form that this command cannot edit")
	}
	parts := make([]string, len(spans))
	for i, span := range spans {
		parts[i] = string(data[span.start:span.end])
	}
	return strings.Join(parts, "\n"), len(spans) > 0, nil
}

func (c tomlConfig) set(data []byte, path []string, raw string) ([]byte, error) {
	if len(path) > 1 {
		data, err := c.remove(data, path)
		if err != nil {
			return nil, err
		}
		text := raw + "\n"
		if len(data) > 0 {
			text = "\n" + text
			if data[len(data)-1] != '\n' {
				text = "\n" + text
			}
		}
		return append(slices.Clone(data), text...), nil
	}
	spans, err := c.spans(data, path)
	if err != nil {
		return nil, err
	}
	if len(spans) == 0 {
		// A key after the first table header would belong to that table.
		return splice(data, 0, 0, path[0]+" = "+raw+"\n"), nil
	}
	return splice(data, spans[0].start, spans[0].end, raw), nil
}

func (c tomlConfig) remove(data []byte, path []string) ([]byte, error) {
	spans, err := c.spans(data, path)
	if err != nil {
		return nil, err
	}
	for _, span := range slices.Backward(spans) {
		start, end := bytes.LastIndexByte(data[:span.start], '\n')+1, len(data)
		if i := bytes.IndexByte(data[span.end:], '\n'); i >= 0 {
			end = span.end + i + 1
		}
		if len(path) > 1 && bytes.HasSuffix(data[:start], []byte("\n\n")) {
			start--
		}
		data = splice(data, start, end, "")
	}
	return data, nil
}
