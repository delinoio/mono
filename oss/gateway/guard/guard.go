// SPDX-License-Identifier: Apache-2.0

// Package guard applies workspace and key policies before dispatch and before
// release to a client. An allowed tool call still requires independent
// authorization by its executor. The gateway never runs tools.
package guard

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/delinoio/mono/oss/gateway/schema"
)

type Action string

const (
	Mask  Action = "mask"
	Block Action = "block"
)

func (Action) EnumValues() []string { return schema.Names(Mask, Block) }

type Rule struct {
	ID, Pattern string
	Action      Action
}

// Tool identifiers are exact and case-sensitive. An omitted allowlist
// imposes no additional restrictions. An explicitly empty allowlist denies all tools.
type Policy struct {
	Rules                 []Rule
	AllowNames, DenyNames []string
	AllowTypes, DenyTypes []string
}

// Event is safe to attach to the request trace. Never store matching text,
// regular expressions, arguments or tool outputs here.
type Event struct {
	Rule, Tool, Outcome string
}

var (
	ErrBlocked = errors.New("guard policy denied content or tool")
	ErrInvalid = errors.New("invalid guard policy")
	ErrPayload = errors.New("guard could not verify payload")
	identifier = regexp.MustCompile(`^[a-zA-Z0-9_.:-]{1,128}$`)
)

const invalidIdentifier = "Use 1 to 128 letters, digits, dots, colons, underscores or hyphens."

func (p Policy) tools() bool {
	return p.AllowNames != nil || p.AllowTypes != nil || len(p.DenyNames)+len(p.DenyTypes) > 0
}

func (p Policy) Enabled() bool { return len(p.Rules) > 0 || p.tools() }

func (p Policy) Validate() error {
	_, err := compile([]Policy{p})
	return err
}

type pattern struct {
	Rule
	re *regexp.Regexp
}

type inspector struct {
	policies     []Policy
	rules        []pattern
	inspectTools bool
	events       []Event
}

func compile(policies []Policy) (*inspector, error) {
	g := &inspector{policies: policies}
	for _, p := range policies {
		if len(p.Rules) > 128 {
			return nil, schema.New(ErrInvalid, "/Rules", "A policy can have at most 128 rules.", "")
		}
		g.inspectTools = g.inspectTools || p.tools()
		for _, list := range []struct {
			name  string
			items []string
		}{{"AllowNames", p.AllowNames}, {"DenyNames", p.DenyNames}, {"AllowTypes", p.AllowTypes}, {"DenyTypes", p.DenyTypes}} {
			for i, v := range list.items {
				if !identifier.MatchString(v) {
					return nil, schema.New(ErrInvalid, schema.Path(list.name, i), invalidIdentifier, "")
				}
			}
		}
		seen := make(map[string]bool)
		for i, r := range p.Rules {
			path := schema.Path("Rules", i)
			switch {
			case !identifier.MatchString(r.ID):
				return nil, schema.New(ErrInvalid, path+"/ID", invalidIdentifier, "")
			case seen[r.ID]:
				return nil, schema.New(ErrInvalid, path+"/ID", "Each rule needs a different ID.", "")
			case r.Action != Mask && r.Action != Block:
				return nil, schema.OneOf(ErrInvalid, path+"/Action", r.Action)
			case len(r.Pattern) > 4096:
				return nil, schema.New(ErrInvalid, path+"/Pattern", "The pattern can have at most 4096 bytes.", "")
			}
			seen[r.ID] = true
			re, err := regexp.Compile(r.Pattern)
			if err != nil || re.MatchString("") {
				return nil, schema.New(ErrInvalid, path+"/Pattern", "The pattern must be a Go (RE2) regular expression that does not match empty text.", "RE2 has no lookaround or backreferences.")
			}
			g.rules = append(g.rules, pattern{r, re})
		}
	}
	return g, nil
}

func (g *inspector) record(event Event) {
	if !slices.Contains(g.events, event) {
		g.events = append(g.events, event)
	}
}

// deny blocks text that matches a blocking rule, or any rule when the text is
// protected from rewriting.
func (g *inspector) deny(text string, protected bool) error {
	for _, rule := range g.rules {
		if (protected || rule.Action == Block) && rule.re.MatchString(text) {
			g.record(Event{Rule: rule.ID, Outcome: "blocked"})
			return ErrBlocked
		}
	}
	return nil
}

func (g *inspector) filter(text string, protected bool) (string, error) {
	// Check all blocking rules on the original so an earlier mask cannot hide
	// content that a more restrictive policy would have denied.
	if err := g.deny(text, protected); err != nil {
		return "", err
	}
	// Compute the union of redactions on the original string. A partial
	// redaction must never prevent a second policy from covering a longer match.
	var hide []bool
	for _, rule := range g.rules {
		if rule.Action != Mask {
			continue
		}
		// Bound the number of offsets allocated for dense matches.
		matches := rule.re.FindAllStringIndex(text, 65537)
		if len(matches) > 65536 {
			return "", ErrPayload
		}
		for _, match := range matches {
			if match[0] == match[1] {
				continue
			}
			if hide == nil {
				hide = make([]bool, len(text))
			}
			for pos := match[0]; pos < match[1]; pos++ {
				hide[pos] = true
			}
			g.record(Event{Rule: rule.ID, Outcome: "masked"})
		}
	}
	if hide == nil {
		return text, nil
	}
	var out strings.Builder
	for pos, masked := range hide {
		if !masked {
			out.WriteByte(text[pos])
		} else if pos == 0 || !hide[pos-1] {
			out.WriteString("[REDACTED]")
		}
	}
	return out.String(), nil
}

// filterJSON filters one tool call argument document. A protocol encodes it
// as a string that holds JSON or as a structured value, and both reach this
// function, so that they get the same decision. Rules apply to the document
// text and to every decoded key, string and scalar. Only string values can be
// masked. A mask over a key, an identifier, another scalar or the structure of
// the document would release a call that the SDK or tool executor cannot
// decode or that addresses something else, so it blocks. Text that is not a
// JSON document keeps plain text masking.
func (g *inspector) filterJSON(text string) (string, error) {
	if len(g.rules) == 0 {
		return text, nil
	}
	document, err := decode([]byte(text))
	if err != nil {
		// A valid document that decode rejects has duplicate keys or too much
		// nesting. A structured value with either is not released.
		if json.Valid([]byte(text)) {
			return "", ErrPayload
		}
		return g.filter(text, false)
	}
	// An earlier mask must not hide text from a blocking rule.
	if err := g.deny(text, false); err != nil {
		return "", err
	}
	recorded := len(g.events)
	document, changed, err := g.filterValue(document, false)
	if err != nil {
		return "", err
	}
	source := text
	if changed {
		if source, err = encode(document); err != nil {
			return "", err
		}
	}
	// Rules can also span keys, values and punctuation.
	value, err := g.filter(source, false)
	if err != nil || value == source {
		return value, err
	}
	if _, err := decode([]byte(value)); err == nil {
		return value, nil
	}
	g.events = g.events[:recorded]
	for _, rule := range g.rules {
		if rule.Action == Mask && rule.re.MatchString(source) {
			g.record(Event{Rule: rule.ID, Outcome: "blocked"})
		}
	}
	return "", ErrBlocked
}

// filterValue applies the content rules to a decoded argument document and
// reports whether it masked a string.
func (g *inspector) filterValue(v any, protected bool) (any, bool, error) {
	changed := false
	switch x := v.(type) {
	case map[string]any:
		for key, child := range x {
			if _, err := g.filter(key, true); err != nil {
				return nil, false, err
			}
			value, masked, err := g.filterValue(child, identifierKey(key))
			if err != nil {
				return nil, false, err
			}
			x[key], changed = value, changed || masked
		}
	case []any:
		for i, child := range x {
			value, masked, err := g.filterValue(child, false)
			if err != nil {
				return nil, false, err
			}
			x[i], changed = value, changed || masked
		}
	case string:
		value, err := g.filter(x, protected)
		return value, value != x, err
	default:
		// Numbers, booleans and null cannot hold a mask and keep their type.
		literal, err := encode(x)
		if err == nil {
			_, err = g.filter(literal, true)
		}
		return x, false, err
	}
	return v, changed, nil
}

// filterArguments filters a structured argument value. It returns the value
// itself when no rule changed it.
func (g *inspector) filterArguments(v any) (any, error) {
	if len(g.rules) == 0 || v == nil {
		return v, nil
	}
	text, err := encode(v)
	if err != nil {
		return nil, err
	}
	filtered, err := g.filterJSON(text)
	if err != nil || filtered == text {
		return v, err
	}
	return decode([]byte(filtered))
}

// encode writes compact JSON without HTML escaping, so that rules see the
// characters of the value.
func encode(v any) (string, error) {
	var b strings.Builder
	e := json.NewEncoder(&b)
	e.SetEscapeHTML(false)
	if e.Encode(v) != nil {
		return "", ErrPayload
	}
	return strings.TrimSuffix(b.String(), "\n"), nil
}

func Request(body []byte, policies ...Policy) ([]byte, []Event, error) {
	g, err := compile(policies)
	if err != nil {
		return nil, nil, err
	}
	if len(body) == 0 || (!g.inspectTools && len(g.rules) == 0) {
		return body, nil, nil
	}
	obj, err := decode(body)
	if err != nil {
		return nil, nil, err
	}
	if value, ok := obj.(string); ok {
		obj, err = g.filter(value, false)
	} else {
		err = g.walk(obj)
	}
	if err != nil {
		return nil, g.events, err
	}
	if len(g.events) > 0 {
		body, err = json.Marshal(obj)
	}
	return body, g.events, err
}

// Response accepts one JSON payload or a complete event stream. Use NewStream
// when the transport delivers individual SSE events.
func Response(body []byte, policies ...Policy) ([]byte, []Event, error) {
	b := bytes.TrimSpace(bytes.TrimPrefix(body, []byte("\uFEFF")))
	switch field, _, _ := bytes.Cut(b, []byte(":")); string(field) {
	case "data", "event", "", "id", "retry":
		s := NewStream(policies...)
		if _, events, err := s.Push(body); err != nil {
			return nil, events, err
		}
		if !s.enabled {
			return body, nil, nil
		}
		return s.Finish()
	}
	return Request(body, policies...)
}

// Reject duplicate keys before filtering. Consumers that interpret the first
// value of a duplicate field must not observe an unchecked tool or text.
func decode(body []byte) (any, error) {
	if !utf8.Valid(body) {
		return nil, ErrPayload
	}
	d := json.NewDecoder(bytes.NewReader(body))
	d.UseNumber()
	obj, err := readValue(d, 0)
	if err != nil {
		return nil, ErrPayload
	}
	if _, err = d.Token(); err != io.EOF {
		return nil, ErrPayload
	}
	return obj, nil
}

func readValue(d *json.Decoder, depth int) (any, error) {
	if depth > 128 {
		return nil, ErrPayload
	}
	token, err := d.Token()
	if err != nil {
		return nil, err
	}
	switch token {
	case json.Delim('{'):
		obj := make(map[string]any)
		for d.More() {
			k, err := d.Token()
			key, ok := k.(string)
			if err != nil || !ok {
				return nil, ErrPayload
			}
			if _, exists := obj[key]; exists {
				return nil, ErrPayload
			}
			obj[key], err = readValue(d, depth+1)
			if err != nil {
				return nil, err
			}
		}
		_, err = d.Token()
		return obj, err
	case json.Delim('['):
		list := make([]any, 0)
		for d.More() {
			v, err := readValue(d, depth+1)
			if err != nil {
				return nil, err
			}
			list = append(list, v)
		}
		_, err = d.Token()
		return list, err
	default:
		return token, nil
	}
}

func (g *inspector) walk(v any) error {
	return g.walkValue(v, g.inspectTools)
}

// Redacting an identifier can change the action or resource being addressed.
// Block instead of rewriting those fields.
func identifierKey(k string) bool {
	return k == "model" || k == "name" || k == "type" || k == "role" || k == "id" || strings.HasSuffix(k, "_id")
}

// structuredArguments reports whether a non-string field holds the arguments of
// a tool call: Anthropic `input`, Gemini `args`, or `arguments` that a provider
// sends as a value instead of an encoded string.
func structuredArguments(parent map[string]any, key string) bool {
	switch key {
	case "input":
		kind, _ := parent["type"].(string)
		return kind == "tool_use" || kind == "server_tool_use" || kind == "mcp_tool_use"
	case "args", "arguments":
		_, named := parent["name"].(string)
		return named
	}
	return false
}

// Only follow protocol envelopes for tool checks. Application data, including
// schemas and argument objects, still passes through every content rule.
func (g *inspector) walkValue(v any, inspectTools bool) error {
	switch obj := v.(type) {
	case map[string]any:
		if inspectTools {
			if err := g.checkTools(obj); err != nil {
				return err
			}
		}
		for k, child := range obj {
			if str, ok := child.(string); ok {
				var value string
				var err error
				if k == "arguments" || k == "partial_json" {
					value, err = g.filterJSON(str)
				} else {
					value, err = g.filter(str, identifierKey(k))
				}
				if err != nil {
					return err
				}
				obj[k] = value
			} else if structuredArguments(obj, k) {
				value, err := g.filterArguments(child)
				if err != nil {
					return err
				}
				obj[k] = value
			} else if err := g.walkValue(child, inspectTools && toolEnvelope(obj, k)); err != nil {
				return err
			}
		}
	case []any:
		for i, child := range obj {
			if str, ok := child.(string); ok {
				value, err := g.filter(str, false)
				if err != nil {
					return err
				}
				obj[i] = value
			} else if err := g.walkValue(child, inspectTools); err != nil {
				return err
			}
		}
	}
	return nil
}
