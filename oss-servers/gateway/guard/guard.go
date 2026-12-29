// SPDX-License-Identifier: Apache-2.0

// Package guard applies workspace and key policies before dispatch and before
// release to a client. An allowed tool call still requires independent
// authorization by its executor. The gateway never runs tools.
package guard

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"iter"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode/utf16"
	"unicode/utf8"

	"github.com/delinoio/mono/oss-servers/gateway/schema"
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

// Tool identifiers are case-sensitive. Aliases of a built-in tool share one
// identity. An omitted allowlist imposes no additional restrictions. An
// explicitly empty allowlist denies all tools.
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
	re     *regexp.Regexp
	search *regexpSearch
}

type inspector struct {
	ctx          context.Context
	policies     []Policy
	rules        []pattern
	inspectTools bool
	inputItems   bool
	events       []Event
}

func compile(policies []Policy) (*inspector, error) {
	return compilePolicies(context.Background(), policies, false)
}

func compilePolicies(ctx context.Context, policies []Policy, cancellable bool) (*inspector, error) {
	g := &inspector{ctx: ctx, policies: policies}
	var searches map[string]*regexpSearch
	if cancellable {
		searches = make(map[string]*regexpSearch)
	}
	for _, p := range policies {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if len(p.Rules) > 128 {
			return nil, schema.New(ErrInvalid, "/Rules", "A policy can have at most 128 rules.", "")
		}
		g.inspectTools = g.inspectTools || p.tools()
		for _, list := range []struct {
			name  string
			items []string
		}{{"AllowNames", p.AllowNames}, {"DenyNames", p.DenyNames}, {"AllowTypes", p.AllowTypes}, {"DenyTypes", p.DenyTypes}} {
			for i, v := range list.items {
				if err := ctx.Err(); err != nil {
					return nil, err
				}
				if !identifier.MatchString(v) {
					return nil, schema.New(ErrInvalid, schema.Path(list.name, i), invalidIdentifier, "")
				}
			}
		}
		seen := make(map[string]bool)
		for i, r := range p.Rules {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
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
			compiled := pattern{Rule: r}
			var matchesEmpty bool
			var err error
			if cancellable {
				compiled.search = searches[r.Pattern]
				if compiled.search == nil {
					compiled.search, err = compileRegexpSearch(ctx, r.Pattern)
					if err == nil {
						_, matchesEmpty, err = compiled.search.find(ctx, "", 0, true)
					}
					searches[r.Pattern] = compiled.search
				}
			} else {
				compiled.re, err = regexp.Compile(r.Pattern)
				matchesEmpty = err == nil && compiled.re.MatchString("")
			}
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			if err != nil || matchesEmpty {
				return nil, schema.New(ErrInvalid, path+"/Pattern", "The pattern must be a Go (RE2) regular expression that does not match empty text.", "RE2 has no lookaround or backreferences.")
			}
			g.rules = append(g.rules, compiled)
		}
	}
	return g, nil
}

func (g *inspector) record(event Event) {
	if !slices.Contains(g.events, event) {
		g.events = append(g.events, event)
	}
}

func (g *inspector) filter(text string, protected bool) (string, error) {
	out, masked, err := g.redact(text, protected, func(yield func(view, error) bool) {
		yield(view{text: text}, nil)
	})
	if err != nil {
		return "", err
	}
	for _, id := range masked {
		g.record(Event{Rule: id, Outcome: "masked"})
	}
	return out, nil
}

// redact matches the rules against the views of release and returns release
// with the matches of the mask rules hidden, and the IDs of those rules. A
// block rule, or any rule over protected text, denies release and records that
// event.
func (g *inspector) redact(release string, protected bool, views iter.Seq2[view, error]) (string, []string, error) {
	// Check all blocking rules on the original so an earlier mask cannot hide
	// content that a more restrictive policy would have denied. Compute the
	// union of redactions on the original too. A partial redaction must never
	// prevent a second policy from covering a longer match, and no rule reads
	// an inserted marker.
	blocker, tooDense := len(g.rules), false
	matched := make([]bool, len(g.rules))
	var hide []bool
	for v, err := range views {
		if err != nil {
			return "", nil, err
		}
		for i := range g.rules {
			rule := &g.rules[i]
			if err := g.ctx.Err(); err != nil {
				return "", nil, err
			}
			if protected || rule.Action == Block {
				if i < blocker {
					matches, err := rule.matches(g.ctx, v.text)
					if err != nil {
						return "", nil, err
					}
					if matches {
						blocker = i
					}
				}
				continue
			}
			if blocker < len(g.rules) || tooDense {
				continue
			}
			// Bound the number of offsets allocated for dense matches.
			matches, err := rule.maskMatches(g.ctx, v.text)
			if err != nil {
				return "", nil, err
			}
			if len(matches) > maxMaskMatches {
				tooDense = true
				continue
			}
			for _, match := range matches {
				if match[0] == match[1] {
					continue
				}
				if hide == nil {
					hide = make([]bool, len(release))
				}
				from, to := v.cover(match[0], match[1])
				for base := from; base < to; base += 4096 {
					if err := g.ctx.Err(); err != nil {
						return "", nil, err
					}
					for pos := base; pos < min(base+4096, to); pos++ {
						hide[pos] = true
					}
				}
				matched[i] = true
			}
		}
	}
	if err := g.ctx.Err(); err != nil {
		return "", nil, err
	}
	if blocker < len(g.rules) {
		g.record(Event{Rule: g.rules[blocker].ID, Outcome: "blocked"})
		return "", nil, ErrBlocked
	}
	if tooDense {
		return "", nil, ErrPayload
	}
	if hide == nil {
		return release, nil, nil
	}
	var masked []string
	for i, rule := range g.rules {
		if matched[i] {
			masked = append(masked, rule.ID)
		}
	}
	var out strings.Builder
	if g.ctx.Done() != nil {
		// Reserve the masked length so the checked writes do not copy earlier
		// output while growing the buffer.
		size := len(release)
		for pos, hidden := range hide {
			if pos%jsonReadSize == 0 {
				if err := g.ctx.Err(); err != nil {
					return "", nil, err
				}
			}
			if hidden {
				size--
				if pos == 0 || !hide[pos-1] {
					size += len("[REDACTED]")
				}
			}
		}
		out.Grow(size)
	}
	for pos, hidden := range hide {
		if pos%4096 == 0 {
			if err := g.ctx.Err(); err != nil {
				return "", nil, err
			}
		}
		if !hidden {
			out.WriteByte(release[pos])
		} else if pos == 0 || !hide[pos-1] {
			out.WriteString("[REDACTED]")
		}
	}
	return out.String(), masked, nil
}

// filterJSON filters tool call arguments, which protocols encode as a JSON
// document inside a string. The rules match a JSON document with its \u and \/
// escapes replaced by their characters, so that another spelling of the same
// content cannot skip them, and also each key and value in it. A text mask over
// a number, a key or a structural character would release a call that the SDK
// or tool executor cannot decode. Keep masks that leave a JSON document
// decodable and block the others. The decoder also refuses some JSON documents,
// for example one with duplicate keys, so block every mask over such a
// document. Text that is not a JSON document keeps plain text masking.
func (g *inspector) filterJSON(text string) (string, error) {
	valid, err := validJSONContext(g.ctx, text)
	if err != nil {
		return "", err
	}
	if !valid {
		return g.filter(text, false)
	}
	literal, err := literalJSON(g.ctx, text)
	if err != nil {
		return "", err
	}
	value, masked, err := g.redact(literal, false, documentViews(g.ctx, literal))
	if err != nil {
		return "", err
	}
	outcome := "masked"
	changed := false
	if len(masked) > 0 {
		order, err := compareJSONText(g.ctx, value, literal)
		if err != nil {
			return "", err
		}
		changed = order != 0
	}
	if changed {
		if _, err := decodeJSONText(g.ctx, value); err != nil {
			if err := g.ctx.Err(); err != nil {
				return "", err
			}
			outcome = "blocked"
		}
	}
	for _, id := range masked {
		g.record(Event{Rule: id, Outcome: outcome})
	}
	switch {
	case outcome == "blocked":
		return "", ErrBlocked
	case !changed:
		return text, nil
	}
	return value, nil
}

// literalJSON writes each character of a valid JSON document literally where
// JSON permits it. Quotes, backslashes and control characters keep their short
// escapes and unpaired surrogates keep their \u escapes, so the document
// decodes to the same value.
func literalJSON(ctx context.Context, text string) (string, error) {
	var out strings.Builder
	start := 0
	// A valid document has a backslash only at the start of a complete escape
	// inside a string.
	for i := 0; i < len(text); {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		end := min(len(text), i+jsonReadSize)
		offset := strings.IndexByte(text[i:end], '\\')
		if offset < 0 {
			i = end
			continue
		}
		i += offset
		if text[i+1] != '/' && text[i+1] != 'u' {
			i += 2
			continue
		}
		if out.Cap() == 0 {
			out.Grow(len(text))
		}
		if err := writeJSONText(ctx, &out, text[start:i]); err != nil {
			return "", err
		}
		switch text[i+1] {
		case '/':
			out.WriteByte('/')
			i += 2
		case 'u':
			r, size := escapedRune(text[i:]), 6
			if utf16.IsSurrogate(r) && strings.HasPrefix(text[i+6:], `\u`) {
				if pair := utf16.DecodeRune(r, escapedRune(text[i+6:])); pair != utf8.RuneError {
					r, size = pair, 12
				}
			}
			switch {
			case utf16.IsSurrogate(r):
				out.WriteString(text[i : i+size])
			case r == '"' || r == '\\':
				out.WriteByte('\\')
				out.WriteRune(r)
			case r == '\b':
				out.WriteString(`\b`)
			case r == '\f':
				out.WriteString(`\f`)
			case r == '\n':
				out.WriteString(`\n`)
			case r == '\r':
				out.WriteString(`\r`)
			case r == '\t':
				out.WriteString(`\t`)
			case r < ' ':
				fmt.Fprintf(&out, `\u%04x`, r)
			default:
				out.WriteRune(r)
			}
			i += size
		}
		start = i
	}
	if start == 0 {
		return text, ctx.Err()
	}
	if err := writeJSONText(ctx, &out, text[start:]); err != nil {
		return "", err
	}
	return out.String(), ctx.Err()
}

func writeJSONText(ctx context.Context, out *strings.Builder, text string) error {
	for i := 0; i < len(text); i += jsonReadSize {
		if err := ctx.Err(); err != nil {
			return err
		}
		out.WriteString(text[i:min(len(text), i+jsonReadSize)])
	}
	return nil
}

// escapedRune reads the \uXXXX escape at the start of a valid JSON string part.
func escapedRune(escape string) rune {
	n, _ := strconv.ParseUint(escape[2:6], 16, 32)
	return rune(n)
}

type payloadKind uint8

const (
	requestPayload payloadKind = iota
	responsePayload
	inputItemsPayload
)

func Request(body []byte, policies ...Policy) ([]byte, []Event, error) {
	return RequestContext(context.Background(), body, policies...)
}

// RequestContext inspects a request and checks ctx during decoding and rule
// matching. A cancelled inspection releases no body or events.
func RequestContext(ctx context.Context, body []byte, policies ...Policy) ([]byte, []Event, error) {
	if ctx.Done() == nil {
		return payload(body, requestPayload, policies)
	}
	prepared, err := PrepareRequest(ctx, policies...)
	if err != nil {
		return nil, nil, err
	}
	return prepared.Inspect(ctx, body, false)
}

// payload filters one JSON document. Provider output can carry audio that no
// rule reads.
func payload(body []byte, kind payloadKind, policies []Policy) ([]byte, []Event, error) {
	g, err := compile(policies)
	if err != nil {
		return nil, nil, err
	}
	return g.payload(context.Background(), body, kind, false)
}

func (g *inspector) payload(ctx context.Context, body []byte, kind payloadKind, audioOutput bool) ([]byte, []Event, error) {
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	g.ctx = ctx
	if audioOutput {
		if err := g.audio(); err != nil {
			return nil, g.events, err
		}
	}
	if len(body) == 0 || (!g.inspectTools && len(g.rules) == 0) {
		return body, nil, nil
	}
	obj, err := decodeContext(ctx, body)
	if err != nil {
		return nil, nil, err
	}
	if kind == inputItemsPayload && g.inspectTools {
		page, _ := obj.(map[string]any)
		if _, ok := page["data"].([]any); !ok {
			return nil, nil, ErrPayload
		}
		g.inputItems = true
	}
	if kind != requestPayload && carriesAudio(obj) {
		if err := g.audio(); err != nil {
			return nil, g.events, err
		}
	}
	if value, ok := obj.(string); ok {
		obj, err = g.filter(value, false)
	} else {
		err = g.walk(obj)
	}
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	if err != nil {
		return nil, g.events, err
	}
	if len(g.events) > 0 {
		if ctx.Done() != nil && len(body) > jsonReadSize {
			output, encodeErr := encodeJSONContext(ctx, obj, true)
			if encodeErr != nil {
				return nil, nil, encodeErr
			}
			body, err = output.bytes()
		} else {
			body, err = json.Marshal(obj)
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, nil, err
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
	return payload(body, responsePayload, policies)
}

// ResponseInputItems filters a JSON page from the Responses input-items
// operation, whose top-level data array contains tool call items.
func ResponseInputItems(body []byte, policies ...Policy) ([]byte, []Event, error) {
	return payload(body, inputItemsPayload, policies)
}

// Reject duplicate keys before filtering. Consumers that interpret the first
// value of a duplicate field must not observe an unchecked tool or text.
func decode(body []byte) (any, error) {
	return decodeContext(context.Background(), body)
}

func decodeJSONText(ctx context.Context, text string) (any, error) {
	if ctx.Done() != nil && len(text) > jsonReadSize {
		return decodeBoundedJSON(ctx, text)
	}
	return decodeContext(ctx, []byte(text))
}

func decodeContext(ctx context.Context, body []byte) (any, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if ctx.Done() != nil && len(body) > jsonReadSize {
		return decodeBoundedJSON(ctx, body)
	}
	if !utf8.Valid(body) {
		return nil, ErrPayload
	}
	d := json.NewDecoder(bytes.NewReader(body))
	d.UseNumber()
	obj, err := readValue(ctx, d, 0)
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err != nil {
		return nil, ErrPayload
	}
	if _, err = d.Token(); err != io.EOF {
		return nil, ErrPayload
	}
	return obj, nil
}

func readValue(ctx context.Context, d *json.Decoder, depth int) (any, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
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
			obj[key], err = readValue(ctx, d, depth+1)
			if err != nil {
				return nil, err
			}
		}
		_, err = d.Token()
		return obj, err
	case json.Delim('['):
		list := make([]any, 0)
		for d.More() {
			v, err := readValue(ctx, d, depth+1)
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
	return g.walkValue(v, "", "", g.inspectTools, false)
}

// Tool checks follow protocol envelopes. Content rules also check keys and
// literals inside application JSON. Arrays keep the field names of their
// containing value so protocol lookups work in both objects and array items.
func (g *inspector) walkValue(v any, parent, envelope string, inspectTools, application bool) error {
	if err := g.ctx.Err(); err != nil {
		return err
	}
	switch obj := v.(type) {
	case map[string]any:
		if inspectTools {
			if err := g.checkTools(obj); err != nil {
				return err
			}
		}
		for k, child := range obj {
			if application {
				if _, err := g.filter(k, true); err != nil {
					return err
				}
			}
			if str, ok := child.(string); ok {
				// Redacting an identifier can change the action or resource being
				// addressed. Block instead of rewriting those fields.
				protected := k == "model" || k == "name" || k == "type" || k == "role" || k == "id" || strings.HasSuffix(k, "_id")
				var value string
				var err error
				if k == "arguments" || k == "partial_json" {
					value, err = g.filterJSON(str)
				} else {
					value, err = g.filter(str, protected)
				}
				if err != nil {
					return err
				}
				obj[k] = value
			} else if !application && child != nil && len(g.rules) > 0 && holdsArguments(envelope, obj, k) {
				value, err := g.filterArguments(child)
				if err != nil {
					return err
				}
				obj[k] = value
			} else {
				inspectApplication := application || (len(g.rules) > 0 && applicationField(parent, envelope, k))
				inputItemList := g.inputItems && parent == "" && envelope == "" && k == "data"
				if err := g.walkValue(child, envelope, k, inspectTools && (toolEnvelope(obj, k) || inputItemList), inspectApplication); err != nil {
					return err
				}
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
			} else if err := g.walkValue(child, parent, envelope, inspectTools, application); err != nil {
				return err
			}
		}
	case json.Number, bool, nil:
		if application {
			literal := "null"
			if obj != nil {
				literal = fmt.Sprint(obj)
			}
			_, err := g.filter(literal, true)
			return err
		}
	}
	return nil
}

// applicationField reports where the protocol gives way to application JSON.
// The field that introduces it is still part of the protocol.
func applicationField(parent, envelope, key string) bool {
	switch key {
	case "metadata", "parameters", "input_schema", "inputSchema",
		"parametersJsonSchema", "parameters_json_schema",
		"responseSchema", "response_schema", "responseJsonSchema", "response_json_schema":
		return true
	case "response":
		return envelope == "functionResponse" || envelope == "function_response"
	case "schema":
		switch envelope {
		case "json_schema", "jsonSchema":
			return parent == "response_format" || parent == "responseFormat"
		case "format":
			return parent == "text" || parent == "output_config" || parent == "outputConfig"
		}
	}
	return false
}
