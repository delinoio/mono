// SPDX-License-Identifier: Apache-2.0

package geminijson

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"
)

// Object retains raw values so usage checks can distinguish an omitted field.
type Object map[string]json.RawMessage

// Normalize stores selected fields at their canonical JSON names and removes
// unset values.
func (o Object) Normalize(fields ...string) error {
	for _, field := range fields {
		original := protoFieldName(field)
		raw, err := o.lookup(field, original)
		if err != nil {
			return err
		}
		if original != field {
			delete(o, original)
		}
		if raw == nil {
			delete(o, field)
		} else {
			o[field] = raw
		}
	}
	return nil
}

// Lookup accepts either ProtoJSON field spelling and treats a single null as
// unset. After decoding into a map, the relative order of the two spellings is
// unknown, so their joint presence is ambiguous even if one is null. Identical
// JSON keys use encoding/json's last-value behavior.
func (o Object) Lookup(field string) (json.RawMessage, error) {
	return o.lookup(field, protoFieldName(field))
}

func (o Object) lookup(field, original string) (json.RawMessage, error) {
	raw := o[field]
	if alias := o[original]; original != field && alias != nil {
		if raw != nil {
			return nil, fmt.Errorf("duplicate Gemini field %q", field)
		}
		raw = alias
	}
	if bytes.Equal(raw, []byte("null")) {
		return nil, nil
	}
	return raw, nil
}

// UnmarshalObject decodes selected fields, using their lowerCamelCase JSON names
// as keys and ignoring fields this caller does not inspect.
func UnmarshalObject(raw []byte, fields map[string]any) error {
	var object Object
	if err := json.Unmarshal(raw, &object); err != nil {
		return err
	}
	for name, destination := range fields {
		value, err := object.Lookup(name)
		if err != nil {
			return err
		}
		if value != nil {
			if err := json.Unmarshal(value, destination); err != nil {
				return err
			}
		}
	}
	return nil
}

// DecodeOneof decodes at most one non-null alternative. The original order of
// distinct members is unavailable after object decoding.
func (o Object) DecodeOneof(fields map[string]any) error {
	var selected json.RawMessage
	var destination any
	for name, member := range fields {
		value, err := o.Lookup(name)
		if err != nil {
			return err
		}
		if value == nil {
			continue
		}
		if selected != nil {
			return fmt.Errorf("multiple Gemini data alternatives")
		}
		selected, destination = value, member
	}
	if selected != nil {
		return json.Unmarshal(selected, destination)
	}
	return nil
}

// Messages decodes a repeated message field. A null field is unset, but a null
// element inside the array is invalid ProtoJSON.
type Messages[T any] []*T

func (m *Messages[T]) UnmarshalJSON(raw []byte) error {
	var messages []*T
	if err := json.Unmarshal(raw, &messages); err != nil {
		return err
	}
	for index, message := range messages {
		if message == nil {
			return fmt.Errorf("null Gemini message at index %d", index)
		}
	}
	*m = messages
	return nil
}

func protoFieldName(name string) string {
	if !strings.ContainsAny(name, "ABCDEFGHIJKLMNOPQRSTUVWXYZ") {
		return name
	}
	var original strings.Builder
	for _, char := range name {
		if char >= 'A' && char <= 'Z' {
			original.WriteByte('_')
			char += 'a' - 'A'
		}
		original.WriteRune(char)
	}
	return original.String()
}
