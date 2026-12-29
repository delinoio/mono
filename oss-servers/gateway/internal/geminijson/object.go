// SPDX-License-Identifier: Apache-2.0

package geminijson

import (
	"encoding/json"
	"fmt"
	"strings"
)

// Object retains raw values so usage checks can distinguish an omitted field.
type Object map[string]json.RawMessage

// Normalize accepts the original protobuf spellings of the selected JSON
// fields. After decoding into a map, their relative order is unknown, so a
// second spelling is ambiguous. Identical JSON keys use encoding/json's
// last-value behavior.
func (o Object) Normalize(fields ...string) error {
	for _, field := range fields {
		original := protoFieldName(field)
		if original == field || o[original] == nil {
			continue
		}
		if o[field] != nil {
			return fmt.Errorf("duplicate Gemini field %q", field)
		}
		o[field] = o[original]
		delete(o, original)
	}
	return nil
}

// UnmarshalObject decodes selected fields, using their lowerCamelCase JSON names
// as keys and ignoring fields this caller does not inspect.
func UnmarshalObject(raw []byte, fields map[string]any) error {
	var object Object
	if err := json.Unmarshal(raw, &object); err != nil {
		return err
	}
	for name, destination := range fields {
		if err := object.Normalize(name); err != nil {
			return err
		}
		if value := object[name]; value != nil {
			if err := json.Unmarshal(value, destination); err != nil {
				return err
			}
		}
	}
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
