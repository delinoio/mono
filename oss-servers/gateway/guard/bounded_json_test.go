// SPDX-License-Identifier: Apache-2.0

package guard

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"
)

func TestBoundedJSONMatchesGuardDecoder(t *testing.T) {
	t.Parallel()
	long := strings.Repeat("a", jsonReadSize-1)
	inputs := []string{
		`true`, `null`, `-12.230e-4`, `[]`, `{}`, `{"a":["b",null,12e+5],"n":-0,"b":false}`,
		`{"a":1,"\u0061":2}`, `{"a":[1,]}`, `{"a":1,}`, `{"a":1} null`, `{"n":-01}`,
		`{"n":+7}`, `{"n":2e+}`, `{"n":2.}`, `"\u123g"`, `"\'"`, "\"\x00\"", "\"\xff\"",
		strings.Repeat("[", 129) + strings.Repeat("]", 129),
		strings.Repeat("[", 130) + strings.Repeat("]", 130),
		`{"x":"` + long + `\uD83C\uDF31🌱\f\uD800\uD83C\uDF31\/\"\\"}`,
		`{"x":"` + long + `🌱","n":` + strings.Repeat("9", jsonReadSize+9) + `}`,
		`{"x":"` + long + `\uD835\uDD18","` + long + `🌱":null}`,
		`{"` + long + `\uD83C\uDF31":1,"` + long + `🌱":2}`,
		`"` + long + `\uD800\uD835\uDD18"`,
		`"` + long + `\uD800\uD835\uXYZ0"`,
		strings.Repeat(" ", jsonReadSize+17) + `[]` + strings.Repeat(" ", jsonReadSize+9),
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	for i, input := range inputs {
		want, wantErr := decode([]byte(input))
		got, err := decodeBoundedJSON(ctx, []byte(input))
		if !errors.Is(err, wantErr) || !reflect.DeepEqual(got, want) {
			t.Errorf("case %d (%d bytes): bounded value %T, error %v, standard value %T, error %v", i, len(input), got, err, want, wantErr)
		}
	}
}

func TestNestedJSONValidationMatchesStandardLibrary(t *testing.T) {
	t.Parallel()
	padding := strings.Repeat(" ", jsonReadSize)
	cases := []string{
		`{"a":1,"a":2}`, `{"a":"\uD800\uDD00"}`, "[\"\xff\"]", `[-1e+5,false,null]`,
		`{"a":"\u+001"}`, `{"a":1,}`, `01`, `-4E-`, `[]false`, `"\'"`,
		strings.Repeat("[", 10000) + "null" + strings.Repeat("]", 10000),
		strings.Repeat("[", 10001) + strings.Repeat("]", 10001),
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	for i, text := range cases {
		text = padding + text
		valid, err := validJSONContext(ctx, text)
		if err != nil || valid != json.Valid([]byte(text)) {
			t.Errorf("case %d: syntax validity %t, error %v", i, valid, err)
		}
	}
}
