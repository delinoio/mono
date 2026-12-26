// SPDX-License-Identifier: Apache-2.0

// Package protoview turns protobuf messages into the values that the service
// commands of delino print. The commands of every service use it, so that JSON
// field names, integers, enum names and times look the same in all of them.
package protoview

import (
	"bytes"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"

	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/types/known/timestamppb"
)

// JSON is the protobuf JSON mapping of the command output.
var JSON = protojson.MarshalOptions{UseProtoNames: true}

// Value returns m as a generic JSON value. Numbers stay json.Number so that
// they keep the exact decimal text of the protobuf JSON mapping: a float64
// would print as an exponent (for example 1e+06) in text mode.
func Value(m proto.Message) (map[string]any, error) {
	b, err := JSON.Marshal(m)
	if err != nil {
		return nil, err
	}
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.UseNumber()
	out := map[string]any{}
	if err := dec.Decode(&out); err != nil {
		return nil, err
	}
	return out, nil
}

// Fields returns the key and value pairs of a value from Value, sorted by key.
// Nested keys join with a dot, a list of scalars is one comma-separated value,
// and the elements of any other list have indexed keys.
func Fields(v map[string]any) [][2]string {
	var out [][2]string
	flatten("", v, &out)
	sort.SliceStable(out, func(i, j int) bool { return out[i][0] < out[j][0] })
	return out
}

func flatten(prefix string, v any, out *[][2]string) {
	switch t := v.(type) {
	case map[string]any:
		for k, x := range t {
			key := k
			if prefix != "" {
				key = prefix + "." + k
			}
			flatten(key, x, out)
		}
	case []any:
		parts := make([]string, 0, len(t))
		simple := true
		for _, x := range t {
			switch x.(type) {
			case map[string]any, []any:
				simple = false
			}
			parts = append(parts, scalarText(x))
		}
		if simple {
			*out = append(*out, [2]string{prefix, strings.Join(parts, ", ")})
			return
		}
		for i, x := range t {
			flatten(fmt.Sprintf("%s[%d]", prefix, i), x, out)
		}
	default:
		*out = append(*out, [2]string{prefix, scalarText(t)})
	}
}

// scalarText formats a JSON scalar of Value for text mode. A json.Number
// prints its literal, so an integer never takes the exponent form.
func scalarText(v any) string {
	switch t := v.(type) {
	case string:
		return t
	case json.Number:
		return t.String()
	}
	return fmt.Sprint(v)
}

// EnumName returns the lowercase value name of an enum without its prefix.
func EnumName(e protoreflect.Enum) string {
	d := e.Descriptor().Values().ByNumber(e.Number())
	if d == nil {
		return fmt.Sprint(e.Number())
	}
	name := string(d.Name())
	prefix := strings.ToUpper(camelToSnake(string(e.Descriptor().Name()))) + "_"
	name = strings.TrimPrefix(name, prefix)
	return strings.ReplaceAll(strings.ToLower(name), "_", "-")
}

func camelToSnake(s string) string {
	var b strings.Builder
	for i, r := range s {
		if i > 0 && r >= 'A' && r <= 'Z' {
			b.WriteByte('_')
		}
		b.WriteRune(r)
	}
	return b.String()
}

// Time formats t in UTC as RFC 3339, or returns "" when t is nil.
func Time(t *timestamppb.Timestamp) string {
	if t == nil {
		return ""
	}
	return t.AsTime().UTC().Format(time.RFC3339)
}
