// SPDX-License-Identifier: Apache-2.0

package guard

import "strings"

// A Gemini stream can arrive as one JSON array. Inspect the response objects
// as stream frames, then walk the whole payload for tool calls and other fields.
func (g *inspector) walkResponseArray(frames []any) error {
	parts := fragments{fields: make(map[string][]field)}
	for _, frame := range frames {
		obj, _ := frame.(map[string]any)
		if err := parts.addGemini(obj, len(g.rules) > 0); err != nil {
			return err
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

func (p fragments) addGemini(obj map[string]any, inspectContent bool) error {
	candidates, _ := obj["candidates"].([]any)
	for i, v := range candidates {
		candidate, _ := v.(map[string]any)
		n, err := index(candidate, "index", i)
		if err != nil {
			return err
		}
		if !inspectContent {
			continue
		}
		group := "gemini/" + n
		content, _ := candidate["content"].(map[string]any)
		parts, _ := content["parts"].([]any)
		for _, v := range parts {
			part, _ := v.(map[string]any)
			if thought, _ := part["thought"].(bool); thought {
				p.collect(group+"/thought", part, "text")
			} else {
				p.collect(group+"/answer", part, "text")
			}
		}
	}
	return nil
}

// Match each original part and the assembled text in one pass. Hide the text
// during the ordinary walk so it cannot match an inserted redaction marker.
func (g *inspector) checkGeminiText(fields []field) (func(), error) {
	var assembled strings.Builder
	values := make([]string, len(fields))
	for i, f := range fields {
		values[i] = text(f.obj, f.key)
		assembled.WriteString(values[i])
	}
	release := assembled.String()
	views := func(yield func(view) bool) {
		if !yield(view{text: release}) || len(values) == 1 {
			return
		}
		offset := 0
		for _, value := range values {
			if !yield(view{text: value, offset: offset}) {
				return
			}
			offset += len(value)
		}
	}
	hide, masked, err := g.matchRules(len(release), false, views)
	if err != nil {
		return nil, err
	}
	offset := 0
	for i, f := range fields {
		end := offset + len(values[i])
		if hide != nil {
			value, err := g.renderMask(release, hide, offset, end)
			if err != nil {
				return nil, err
			}
			values[i] = value
		}
		offset = end
		delete(f.obj, f.key)
	}
	for _, id := range masked {
		g.record(Event{Rule: id, Outcome: "masked"})
	}
	return func() {
		for i, f := range fields {
			f.obj[f.key] = values[i]
		}
	}, nil
}
