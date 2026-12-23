// SPDX-License-Identifier: Apache-2.0

package eventlog

import (
	"fmt"
	"strings"
	"unicode/utf8"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
)

// BoundCaps are the string size caps (in bytes) that BoundedClone tries, from
// the largest to the smallest. A cap shrinks every free-form string field
// of an event; a smaller cap helps an event that holds many large fields, or
// text that grows when it is escaped in JSON.
var BoundCaps = []int{1 << 20, 256 << 10, 64 << 10, 16 << 10, 4 << 10, 1 << 10}

// truncatedMarkerKey is the only key of the JSON object that replaces an
// oversize JSON text field. The object holds the original byte count and
// nothing else, so it carries no agent data.
const truncatedMarkerKey = "sandcrew_truncated"

// jsonTextFields are the fields that hold the original JSON of agent data.
// Cutting such a field would leave invalid JSON, so Bound replaces an
// oversize value with a small valid JSON object.
var jsonTextFields = map[protoreflect.FullName]struct{}{
	"delino.sandcrew.v1.ToolCall.raw_input":        {},
	"delino.sandcrew.v1.ToolCall.raw_output":       {},
	"delino.sandcrew.v1.ToolCallUpdate.raw_input":  {},
	"delino.sandcrew.v1.ToolCallUpdate.raw_output": {},
	"delino.sandcrew.v1.ContentBlock.unsupported":  {},
	"delino.sandcrew.v1.UnknownUpdate.raw_json":    {},
}

// BoundedClone returns a copy of event in which every free-form string field
// longer than maxBytes is replaced by a bounded value, and reports whether it
// replaced anything. The original event is unchanged, so the caller can try
// a smaller cap on the same event.
//
//   - A JSON text field (raw_input, raw_output, unsupported, raw_json) becomes
//     the JSON object {"sandcrew_truncated":{"original_bytes":N}}. The field
//     stays valid JSON and carries no agent data.
//   - Any other string field keeps its first maxBytes bytes (cut at a UTF-8
//     boundary) and ends with the marker "[sandcrew-bridge: N bytes omitted]".
//   - Identifier fields (names that end in "_id") and enum values stay as
//     they are: a cut identifier would break the correlation of events.
//
// The bridge never persists the omitted content anywhere.
func BoundedClone(event proto.Message, maxBytes int) (proto.Message, bool) {
	clone := proto.Clone(event)
	changed := boundMessage(clone.ProtoReflect(), maxBytes)
	return clone, changed
}

func boundMessage(m protoreflect.Message, maxBytes int) bool {
	type replacement struct {
		field protoreflect.FieldDescriptor
		value protoreflect.Value
	}
	var (
		changed      bool
		replacements []replacement
		children     []protoreflect.Message
	)
	m.Range(func(fd protoreflect.FieldDescriptor, v protoreflect.Value) bool {
		switch {
		case fd.IsMap():
			// The bridge schema has no map field.
		case fd.IsList():
			list := v.List()
			for i := 0; i < list.Len(); i++ {
				switch fd.Kind() {
				case protoreflect.MessageKind, protoreflect.GroupKind:
					children = append(children, list.Get(i).Message())
				case protoreflect.StringKind:
					if bounded, ok := boundString(fd, list.Get(i).String(), maxBytes); ok {
						list.Set(i, protoreflect.ValueOfString(bounded))
						changed = true
					}
				}
			}
		case fd.Kind() == protoreflect.MessageKind || fd.Kind() == protoreflect.GroupKind:
			children = append(children, v.Message())
		case fd.Kind() == protoreflect.StringKind:
			if bounded, ok := boundString(fd, v.String(), maxBytes); ok {
				replacements = append(replacements, replacement{fd, protoreflect.ValueOfString(bounded)})
			}
		}
		return true
	})
	// Message fields are changed after the walk: Range forbids changes of m
	// while it runs. Lists and child messages are shared references.
	for _, r := range replacements {
		m.Set(r.field, r.value)
		changed = true
	}
	for _, child := range children {
		if boundMessage(child, maxBytes) {
			changed = true
		}
	}
	return changed
}

func boundString(fd protoreflect.FieldDescriptor, s string, maxBytes int) (string, bool) {
	if len(s) <= maxBytes || strings.HasSuffix(string(fd.Name()), "_id") {
		return s, false
	}
	if _, ok := jsonTextFields[fd.FullName()]; ok {
		return fmt.Sprintf(`{%q:{"original_bytes":%d}}`, truncatedMarkerKey, len(s)), true
	}
	cut := maxBytes
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return fmt.Sprintf("%s[sandcrew-bridge: %d bytes omitted]", s[:cut], len(s)-cut), true
}
