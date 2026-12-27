// SPDX-License-Identifier: Apache-2.0

package gateway

import (
	"strings"
	"testing"
)

// The limit of setting names counts bytes, so a rejection must state bytes.
func TestNameLimitCountsBytes(t *testing.T) {
	t.Parallel()
	for _, boundary := range []struct {
		field string
		path  string
		check func(value string) error
	}{
		{"provider name", "/Name", func(v string) error { return validProvider(provider{Name: v, Mock: true}) }},
		{"account name", "/Name", func(v string) error { return ValidateAccount(v, "pool", nil, nil) }},
		{"account pool", "/Pool", func(v string) error { return ValidateAccount("account", v, nil, nil) }},
		{"pool name", "/Name", func(v string) error { return validPool(&space{}, pool{Name: v, Owner: "owner"}) }},
		{"upstream model ID", "/Models/m/0", func(v string) error {
			return validPool(&space{}, pool{Name: "pool", Owner: "owner", Models: map[string][]string{"m": {v}}})
		}},
		{"route model ID", "/Routes/0/Model", func(v string) error {
			cfg := settings{
				Providers: map[string]provider{"p": {Name: "p", Mock: true}},
				Aliases:   map[string]alias{"a": {Name: "a", Routes: []route{{Provider: "p", Model: v}}}},
			}
			return validAlias(cfg, &space{}, "workspace", "a")
		}},
	} {
		for _, value := range []struct {
			name     string
			value    string
			accepted bool
		}{
			{"512 ASCII characters", strings.Repeat("a", 512), true},
			{"513 ASCII characters", strings.Repeat("a", 513), false},
			// A Hangul syllable has 3 bytes in UTF-8.
			{"170 Hangul syllables", strings.Repeat("가", 170), true},
			{"171 Hangul syllables", strings.Repeat("가", 171), false},
		} {
			t.Run(boundary.field+"/"+value.name, func(t *testing.T) {
				t.Parallel()
				err := boundary.check(value.value)
				if value.accepted {
					if err != nil {
						t.Fatalf("rejected: %v %+v", err, located(err))
					}
					return
				}
				problem := located(err)
				if problem.Field != boundary.path || !strings.Contains(problem.Message, "1 to 512 bytes") {
					t.Fatalf("error %v at %q: %q", err, problem.Field, problem.Message)
				}
			})
		}
	}
}
