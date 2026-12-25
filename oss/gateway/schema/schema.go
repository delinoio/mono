// SPDX-License-Identifier: Apache-2.0

package schema

import (
	"bytes"
	"encoding/json"
	"io"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"time"
)

// Enum lists the accepted values of a string type.
type Enum interface{ EnumValues() []string }

// Object selects the input fields of one action.
type Object struct {
	Type reflect.Type
	// Fields limits a decoder type that serves several actions. Nil selects all.
	Fields []string
	// Required fields must be present and must not be empty.
	Required []string
}

// Notes adds the facts that a Go type cannot express.
type Notes struct {
	// Required lists the required fields of nested types.
	Required map[reflect.Type][]string
	// Help describes a field by its declaring type and name, such as
	// "keys.Caps.Tokens", or by its name alone.
	Help map[string]string
}

var (
	timeType     = reflect.TypeFor[time.Time]()
	durationType = reflect.TypeFor[time.Duration]()
	rawType      = reflect.TypeFor[json.RawMessage]()
	bytesType    = reflect.TypeFor[[]byte]()
	enumType     = reflect.TypeFor[Enum]()
)

type field struct {
	name  string
	typ   reflect.Type
	owner reflect.Type
}

// fields lists the names that encoding/json accepts for a struct.
func fields(t reflect.Type) []field {
	var out []field
	for _, f := range reflect.VisibleFields(t) {
		name, _, _ := strings.Cut(f.Tag.Get("json"), ",")
		if name == "-" || f.PkgPath != "" || f.Anonymous && name == "" {
			continue
		}
		if name == "" {
			name = f.Name
		}
		owner := t
		if len(f.Index) > 1 {
			owner = t.FieldByIndex(f.Index[:len(f.Index)-1]).Type
		}
		for owner.Kind() == reflect.Pointer {
			owner = owner.Elem()
		}
		out = append(out, field{name, f.Type, owner})
	}
	return out
}

func (o Object) fields() []field {
	return slices.DeleteFunc(fields(o.Type), func(f field) bool {
		return o.Fields != nil && !slices.Contains(o.Fields, f.name)
	})
}

func enum(t reflect.Type) []string {
	if t.Implements(enumType) {
		return reflect.Zero(t).Interface().(Enum).EnumValues()
	}
	return nil
}

func isInteger(k reflect.Kind) bool { return k >= reflect.Int && k <= reflect.Uint64 }

// JSON returns the JSON Schema (draft 2020-12) of an object.
func (n Notes) JSON(o Object) map[string]any {
	properties := map[string]any{}
	for _, f := range o.fields() {
		var s map[string]any
		if slices.Contains(o.Required, f.name) {
			s = n.property(f.typ)
			switch s["type"] {
			case "string":
				s["minLength"] = 1
			case "array":
				s["minItems"] = 1
			}
		} else {
			s = n.value(f.typ)
			// An empty string is the same as an omitted field.
			if values, ok := s["enum"].([]string); ok {
				s["enum"] = append([]string{""}, values...)
			}
		}
		if help := n.Help[f.owner.String()+"."+f.name]; help != "" {
			s["description"] = help
		} else if help := n.Help[f.name]; help != "" {
			s["description"] = help
		}
		properties[f.name] = s
	}
	out := map[string]any{"type": "object", "properties": properties, "additionalProperties": false}
	if len(o.Required) > 0 {
		out["required"] = o.Required
	}
	return out
}

// value also accepts null for a type with a nil value. A nil collection can
// differ from an empty one: a policy list without a value restricts nothing.
func (n Notes) value(t reflect.Type) map[string]any {
	s := n.property(t)
	switch t.Kind() {
	case reflect.Pointer, reflect.Slice, reflect.Map:
		if kind, ok := s["type"].(string); ok {
			s["type"] = []string{kind, "null"}
		}
	}
	return s
}

// property returns the schema of a value that is not null.
func (n Notes) property(t reflect.Type) map[string]any {
	for t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	switch t {
	case timeType:
		return map[string]any{"type": "string", "format": "date-time"}
	case durationType:
		return map[string]any{"type": "integer", "minimum": 0, "description": "Duration in nanoseconds."}
	case rawType:
		return map[string]any{}
	case bytesType:
		return map[string]any{"type": "string", "contentEncoding": "base64"}
	}
	switch kind := t.Kind(); {
	case kind == reflect.Struct:
		return n.JSON(Object{Type: t, Required: n.Required[t]})
	case kind == reflect.Map:
		values := n.value(t.Elem())
		// A named entry, such as a queue priority, can be negative.
		delete(values, "minimum")
		return map[string]any{"type": "object", "additionalProperties": values}
	case kind == reflect.Slice:
		return map[string]any{"type": "array", "items": n.value(t.Elem())}
	case kind == reflect.Bool:
		return map[string]any{"type": "boolean"}
	case isInteger(kind):
		// No management input has a negative count, limit or amount.
		return map[string]any{"type": "integer", "minimum": 0}
	case kind == reflect.Float64:
		return map[string]any{"type": "number"}
	}
	out := map[string]any{"type": "string"}
	if values := enum(t); values != nil {
		out["enum"] = values
	}
	return out
}

// Decode rejects unknown fields and trailing data. It returns an Error that
// wraps cause.
func Decode(raw json.RawMessage, dst any, cause error) error { return decode(raw, dst, cause, true) }

// DecodeLoose ignores unknown fields, for actions that always accepted them.
func DecodeLoose(raw json.RawMessage, dst any, cause error) error {
	return decode(raw, dst, cause, false)
}

func decode(raw json.RawMessage, dst any, cause error, strict bool) error {
	if len(raw) == 0 {
		raw = json.RawMessage("{}")
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	if strict {
		d.DisallowUnknownFields()
	}
	if bytes.HasPrefix(bytes.TrimSpace(raw), []byte("{")) && d.Decode(dst) == nil && d.Decode(new(any)) == io.EOF {
		return nil
	}
	// Parser diagnostics can quote the input. Find the location separately.
	if err := (walker{cause: cause, strict: strict}).root(raw, Object{Type: reflect.TypeOf(dst).Elem()}); err != nil {
		return err
	}
	return New(cause, "", "The input is not valid.", "")
}

// Check explains why a handler refused an input. It also reports unknown
// fields, values outside a published enum, negative integers and missing
// fields. It reads only the input, so it cannot disclose any state. The result
// wraps cause. It is nil when Check finds no problem.
func (n Notes) Check(raw json.RawMessage, o Object, cause error) error {
	return walker{cause: cause, notes: n, strict: true, values: true}.root(raw, o)
}

type walker struct {
	cause          error
	notes          Notes
	strict, values bool
}

func (w walker) root(raw json.RawMessage, o Object) error {
	if !json.Valid(raw) {
		return New(w.cause, "", "The input is not valid JSON.", "")
	}
	if o.Type.Kind() != reflect.Struct {
		return w.value(raw, o.Type, "")
	}
	return w.object(raw, o, "")
}

type member struct {
	name  string
	value json.RawMessage
}

// members preserves the order of the input, to report its first problem.
func members(raw json.RawMessage) ([]member, bool) {
	d := json.NewDecoder(bytes.NewReader(raw))
	if t, err := d.Token(); err != nil || t != json.Delim('{') {
		return nil, false
	}
	var out []member
	for d.More() {
		var m member
		name, err := d.Token()
		if err != nil || d.Decode(&m.value) != nil {
			return nil, false
		}
		m.name, _ = name.(string)
		out = append(out, m)
	}
	return out, true
}

func isNull(raw json.RawMessage) bool { return bytes.Equal(bytes.TrimSpace(raw), []byte("null")) }

// A field name can be a misplaced value. Repeat only a short plain word.
var plainName = regexp.MustCompile(`^[A-Za-z][A-Za-z_-]{0,31}$`)

func (w walker) object(raw json.RawMessage, o Object, path string) error {
	list, ok := members(raw)
	if !ok {
		return w.expected(path, "an object")
	}
	known := o.fields()
	present := map[string]bool{}
	for _, m := range list {
		// encoding/json also ignores the case of field names.
		i := slices.IndexFunc(known, func(f field) bool { return strings.EqualFold(f.name, m.name) })
		if i < 0 {
			if w.strict {
				return w.unknown(path, m.name, known)
			}
			continue
		}
		f := known[i]
		if e := w.value(m.value, f.typ, path+Path(f.name)); e != nil {
			return e
		}
		switch string(bytes.TrimSpace(m.value)) {
		case "null", `""`, "[]":
		default:
			present[f.name] = true
		}
	}
	if w.values {
		for _, name := range o.Required {
			if !present[name] {
				return New(w.cause, path+Path(name), "This field is required and must not be empty.", "")
			}
		}
	}
	return nil
}

func (w walker) unknown(path, name string, known []field) error {
	names := make([]string, len(known))
	for i, f := range known {
		names[i] = f.name
	}
	e := &Error{Field: path, Message: "This object contains an unknown field.", cause: w.cause}
	if plainName.MatchString(name) {
		e.Field, e.Message = path+Path(name), "This field is unknown."
	}
	slices.Sort(names)
	switch closest := Closest(name, names); {
	case closest != "":
		e.Hint = "Did you mean " + closest + "?"
	case len(names) == 0:
		e.Hint = "This input takes no fields."
	default:
		e.Hint = "Valid fields: " + strings.Join(names, ", ") + "."
	}
	return e
}

func (w walker) expected(path, kind string) error {
	return New(w.cause, path, "Expected "+kind+".", "")
}

func (w walker) value(raw json.RawMessage, t reflect.Type, path string) error {
	// encoding/json leaves the zero value for null.
	if isNull(raw) || t == rawType {
		return nil
	}
	for t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	valid := func() bool { return json.Unmarshal(raw, reflect.New(t).Interface()) == nil }
	switch t {
	case timeType:
		if !valid() {
			return w.expected(path, "a date and time in RFC 3339 format, such as 2026-01-31T09:00:00Z")
		}
		return nil
	case bytesType:
		if !valid() {
			return w.expected(path, "a base64 string")
		}
		return nil
	}
	switch kind := t.Kind(); {
	case kind == reflect.Struct:
		return w.object(raw, Object{Type: t, Required: w.notes.Required[t]}, path)
	case kind == reflect.Map:
		list, ok := members(raw)
		if !ok {
			return w.expected(path, "an object")
		}
		// A named entry, such as a queue priority, can be negative.
		w := w
		w.values = w.values && t.Elem().Kind() == reflect.Struct
		for _, m := range list {
			if e := w.value(m.value, t.Elem(), path+Path(m.name)); e != nil {
				return e
			}
		}
	case kind == reflect.Slice:
		var items []json.RawMessage
		if json.Unmarshal(raw, &items) != nil {
			return w.expected(path, "an array")
		}
		for i, item := range items {
			if e := w.value(item, t.Elem(), path+Path(i)); e != nil {
				return e
			}
		}
	case kind == reflect.Bool:
		if !valid() {
			return w.expected(path, "true or false")
		}
	case isInteger(kind) || kind == reflect.Float64:
		text := string(bytes.TrimSpace(raw))
		switch number := strings.ContainsAny(text[:1], "-0123456789"); {
		case valid():
			if w.values && isInteger(kind) && strings.HasPrefix(text, "-") && text != "-0" {
				return New(w.cause, path, "This number must not be negative.", "")
			}
		case number && (kind == reflect.Float64 || !strings.ContainsAny(text, ".eE")):
			return New(w.cause, path, "This number is out of range.", "")
		case kind == reflect.Float64:
			return w.expected(path, "a number")
		default:
			return w.expected(path, "a whole number")
		}
	case kind == reflect.String:
		if !valid() {
			return w.expected(path, "a string")
		}
		var text string
		_ = json.Unmarshal(raw, &text)
		if values := enum(t); w.values && text != "" && values != nil && !slices.Contains(values, text) {
			return New(w.cause, path, oneOf(values), "")
		}
	}
	return nil
}

func oneOf(values []string) string {
	return "This value must be one of: " + strings.Join(values, ", ") + "."
}

// OneOf reports a value outside a published enum.
func OneOf(cause error, path string, value Enum) error {
	return New(cause, path, oneOf(value.EnumValues()), "")
}

// Names converts typed constants for EnumValues.
func Names[T ~string](values ...T) []string {
	out := make([]string, len(values))
	for i, v := range values {
		out[i] = string(v)
	}
	return out
}
