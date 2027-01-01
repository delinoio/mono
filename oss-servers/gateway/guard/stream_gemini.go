// SPDX-License-Identifier: Apache-2.0

package guard

import "strings"

type geminiCandidate struct {
	frames          []map[string]any
	answer, thought []field
}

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

func (p *fragments) addGemini(obj map[string]any, inspectContent bool) error {
	candidates, _ := obj["candidates"].([]any)
	for i, v := range candidates {
		candidate, _ := v.(map[string]any)
		n, err := index(candidate, "index", i)
		if err != nil {
			return err
		}
		if !inspectContent || candidate == nil {
			continue
		}
		if p.gemini == nil {
			p.gemini = make(map[string]*geminiCandidate)
		}
		group := p.gemini[n]
		if group == nil {
			group = &geminiCandidate{}
			p.gemini[n] = group
		}
		group.frames = append(group.frames, candidate)
		content, _ := candidate["content"].(map[string]any)
		parts, _ := content["parts"].([]any)
		for _, v := range parts {
			part, _ := v.(map[string]any)
			if _, ok := part["text"].(string); !ok {
				continue
			}
			if thought, _ := part["thought"].(bool); thought {
				group.thought = append(group.thought, field{part, "text"})
			} else {
				group.answer = append(group.answer, field{part, "text"})
			}
		}
	}
	return nil
}

func (c *geminiCandidate) check(g *inspector) (func(), error) {
	var undo []func()
	masked := false
	for _, fields := range [][]field{c.answer, c.thought} {
		if len(fields) == 0 {
			continue
		}
		restore, changed, err := g.checkGeminiText(fields)
		if err != nil {
			return nil, err
		}
		undo = append(undo, restore)
		masked = masked || changed
	}
	return func() {
		for _, restore := range undo {
			restore()
		}
		if masked {
			// These fields can contain the original text or offsets into it.
			// Drop them from every frame after the ordinary policy walk.
			for _, frame := range c.frames {
				delete(frame, "logprobsResult")
				delete(frame, "logprobs_result")
				delete(frame, "groundingMetadata")
				delete(frame, "grounding_metadata")
				delete(frame, "citationMetadata")
				delete(frame, "citation_metadata")
			}
		}
	}, nil
}

// Match each original part and the assembled text in one pass. Hide the text
// during the ordinary walk so it cannot match an inserted redaction marker.
func (g *inspector) checkGeminiText(fields []field) (restore func(), masked bool, err error) {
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
	hide, ruleIDs, err := g.matchRules(len(release), false, views)
	if err != nil {
		return nil, false, err
	}
	offset := 0
	for i, f := range fields {
		end := offset + len(values[i])
		if hide != nil {
			value, err := g.renderMask(release, hide, offset, end)
			if err != nil {
				return nil, false, err
			}
			values[i] = value
		}
		offset = end
		delete(f.obj, f.key)
	}
	for _, id := range ruleIDs {
		g.record(Event{Rule: id, Outcome: "masked"})
	}
	return func() {
		for i, f := range fields {
			f.obj[f.key] = values[i]
		}
	}, hide != nil, nil
}
