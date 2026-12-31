// SPDX-License-Identifier: Apache-2.0

package protoview

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"google.golang.org/protobuf/types/known/timestamppb"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

// TestFieldsKeepsTextFormats checks scalar formatting, nested keys, repeated
// fields and the key order.
func TestFieldsKeepsTextFormats(t *testing.T) {
	t.Parallel()
	v := map[string]any{}
	dec := json.NewDecoder(strings.NewReader(`{"b":"text","a":{"y":true,"x":1000000},"list":[1000000,2,"s"],"objs":[{"k":1},{"k":2}]}`))
	dec.UseNumber()
	if err := dec.Decode(&v); err != nil {
		t.Fatal(err)
	}
	got := Fields(v)
	want := [][2]string{
		{"a.x", "1000000"},
		{"a.y", "true"},
		{"b", "text"},
		{"list", "1000000, 2, s"},
		{"objs[0].k", "1"},
		{"objs[1].k", "2"},
	}
	if !slices.Equal(got, want) {
		t.Fatalf("Fields() = %q, want %q", got, want)
	}
}

func TestEnumName(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		got, want string
	}{
		{EnumName(ownsandv1.PrincipalKind_PRINCIPAL_KIND_API_KEY), "api-key"},
		{EnumName(ownsandv1.PrincipalKind(1000)), "1000"},
	} {
		if tc.got != tc.want {
			t.Errorf("EnumName() = %q, want %q", tc.got, tc.want)
		}
	}
}

func TestTime(t *testing.T) {
	t.Parallel()
	if got := Time(nil); got != "" {
		t.Errorf("Time(nil) = %q, want empty", got)
	}
	got := Time(&timestamppb.Timestamp{Seconds: 1, Nanos: 5})
	if want := "1970-01-01T00:00:01Z"; got != want {
		t.Errorf("Time() = %q, want %q", got, want)
	}
}
