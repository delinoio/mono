// SPDX-License-Identifier: FSL-1.1-ALv2

package netpolicy

import (
	"slices"
	"strings"
	"testing"
)

func TestParseIPRuleShow(t *testing.T) {
	t.Parallel()
	const dump = `
0: from all lookup local
10: from 10.0.0.0/8 to 198.51.100.51 iif lookup [detached] fwmark 0x42/0xff lookup tunnel proto not
11: from all to 0/1 lookup tunnel
12: not from all to 198.51.100.0/24 lookup tunnel
13: from all to 198.51.100.0/24 blackhole
14: from all to 198.51.100.0/24 goto 20 [unresolved]
15: from all to 198.51.100.0/24 lookup [l3mdev-table]
16: from all to 0.0.0.0/0 lookup tunnel
32766: from all lookup main suppress_prefixlength 0
32767: from all lookup default
`
	got, err := parseIPRuleShow(strings.NewReader(dump))
	if err != nil {
		t.Fatal(err)
	}
	want := []ipRuleLookup{
		{prefix: pfx("198.51.100.51/32"), table: "tunnel"},
		{prefix: pfx("0.0.0.0/1"), table: "tunnel"},
		{prefix: pfx("198.51.100.0/24"), table: "[l3mdev-table]"},
	}
	if !slices.Equal(got, want) {
		t.Fatalf("lookups = %v, want %v", got, want)
	}
}

func TestParseIPRuleShowRejectsMalformedRecords(t *testing.T) {
	t.Parallel()
	for _, line := range []string{
		"invalid: from all lookup 100",
		"100: from all to",
		"100: from all to 198.51.100.0/33 lookup 100",
		"100: from all to 2001:db8::/32 lookup 100",
		"100: from all to 198.51.100.0/24 lookup",
		"100: from all to 198.51.100.0/24",
	} {
		t.Run(line, func(t *testing.T) {
			got, err := parseIPRuleShow(strings.NewReader("90: from all to 192.0.2.0/24 lookup 100\n" + line))
			if err == nil || got != nil {
				t.Fatalf("parseIPRuleShow = %v, %v, want no result and a parse error", got, err)
			}
		})
	}
}

func TestPolicyRoutePrefixes(t *testing.T) {
	t.Parallel()
	const defaultRoutes = `
default dev eth0
default dev tunnel0 table 100
default dev tunnel1 table tunnel
default dev eth1 table default
`
	const destination = "198.51.100.0/24"
	tests := []struct {
		name   string
		routes string
		rules  string
		want   []string
	}{
		{"selected default", defaultRoutes, "10: from all to 198.51.100.0/24 lookup 100", []string{destination}},
		{"full tunnel", defaultRoutes, "10: from all fwmark 0x42 lookup 100", nil},
		{"inverted selector", defaultRoutes, "10: not from all to 198.51.100.0/24 lookup 100", nil},
		{"main lookup", defaultRoutes, "10: from all to 198.51.100.0/24 lookup main", nil},
		{"default lookup", defaultRoutes, "10: from all to 198.51.100.0/24 lookup default", nil},
		{"no default in selected table", defaultRoutes, "10: from all to 198.51.100.0/24 lookup 200", nil},
		{"single selector half", defaultRoutes, "10: from all to 128.0.0.0/1 lookup 100", []string{"128.0.0.0/1"}},
		{"selector pair in one table", defaultRoutes, "10: from all to 0/1 lookup 100\n11: from all to 128.0.0.0/1 lookup 100", nil},
		{"selector pair in distinct tables", defaultRoutes, "10: from all to 0/1 lookup 100\n11: from all to 128.0.0.0/1 lookup tunnel", []string{"0.0.0.0/1", "128.0.0.0/1"}},
		{"route pair in one table", "0.0.0.0/1 dev tunnel0 table tunnel\n128.0.0.0/1 dev tunnel0 table tunnel", "10: from all to 198.51.100.0/24 lookup tunnel", []string{destination}},
		{"route pair in distinct tables", "0.0.0.0/1 dev tunnel0 table 100\n128.0.0.0/1 dev tunnel0 table 200", "10: from all to 198.51.100.0/24 lookup 100", nil},
		{"non-forwarding default", "blackhole default table 100", "10: from all to 198.51.100.0/24 lookup 100", nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			routes, err := ParseIPRouteShow(strings.NewReader(tt.routes))
			if err != nil {
				t.Fatal(err)
			}
			rules, err := parseIPRuleShow(strings.NewReader(tt.rules))
			if err != nil {
				t.Fatal(err)
			}
			var got []string
			for _, prefix := range policyRoutePrefixes(routes, rules) {
				got = append(got, prefix.String())
			}
			slices.Sort(got)
			if !slices.Equal(got, tt.want) {
				t.Fatalf("policy prefixes = %v, want %v", got, tt.want)
			}
		})
	}
}
