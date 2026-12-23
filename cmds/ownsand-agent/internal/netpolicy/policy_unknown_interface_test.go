// SPDX-License-Identifier: FSL-1.1-ALv2

package netpolicy

import (
	"net/netip"
	"strings"
	"testing"
)

// `ip route show` prints no `dev` for a route that refers to a nexthop
// object only by `nhid`, so the interfaces of such a /1 pair are unknown and
// the pair must not count as a default route.
func TestBlockedKeepsHalfDefaultsWithoutDev(t *testing.T) {
	t.Parallel()
	dump := `default via 192.0.2.254 dev eth0
0.0.0.0/1 nhid 11 proto static metric 20
128.0.0.0/1 nhid 12 proto static metric 20
`
	routes, err := ParseIPRouteShow(strings.NewReader(dump))
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range routes {
		if r.Prefix.Bits() == 1 && r.Interface != "" {
			t.Fatalf("route %v: want an unknown interface", r)
		}
	}
	v4, v6 := Blocked(routes, nil)
	for _, p := range []string{"0.0.0.0/1", "128.0.0.0/1", "10.0.0.0/8"} {
		if !has(v4, p) {
			t.Errorf("blocked4 lacks %s", p)
		}
	}
	for _, p := range []string{"::ffff:0.0.0.0/97", "::ffff:128.0.0.0/97", "64:ff9b::/97", "64:ff9b::8000:0/97"} {
		if !has(v6, p) {
			t.Errorf("blocked6 lacks %s", p)
		}
	}
}

// A known same-interface pair keeps its default treatment next to a route
// with an unknown interface in the same table.
func TestBlockedKeepsKnownHalfDefaultBesideUnknownInterface(t *testing.T) {
	t.Parallel()
	dump := `0.0.0.0/1 dev wg0 table 100 scope link
128.0.0.0/1 dev wg0 table 100 scope link
198.51.100.0/24 nhid 11 table 100
`
	routes, err := ParseIPRouteShow(strings.NewReader(dump))
	if err != nil {
		t.Fatal(err)
	}
	v4, _ := Blocked(routes, nil)
	if has(v4, "0.0.0.0/1") || has(v4, "128.0.0.0/1") {
		t.Errorf("the /1 pair through wg0 was blocked: %v", v4)
	}
	if !has(v4, "198.51.100.0/24") {
		t.Errorf("blocked4 lacks the nexthop object route: %v", v4)
	}
}

// Only the pair with a known common interface in one table is a default
// route; the fixed private and on-link blocks apply in every case.
func TestBlockedHalfDefaultInterfaceIdentity(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name                string
		lowIface, highIface string
		lowTable, highTable string
		wantDefault         bool
	}{
		{name: "verified same interface", lowIface: "wg0", highIface: "wg0", wantDefault: true},
		{name: "both unknown"},
		{name: "low unknown", highIface: "wg0"},
		{name: "high unknown", lowIface: "wg0"},
		{name: "differing interfaces", lowIface: "wg0", highIface: "eth0"},
		{name: "differing tables", lowIface: "wg0", highIface: "wg0", lowTable: "100", highTable: "200"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			for _, halves := range [][2]string{{"0.0.0.0/1", "128.0.0.0/1"}, {"::/1", "8000::/1"}} {
				v4, v6 := Blocked([]Route{
					{Prefix: pfx(halves[0]), Interface: tc.lowIface, Table: tc.lowTable},
					{Prefix: pfx(halves[1]), Interface: tc.highIface, Table: tc.highTable},
				}, []netip.Prefix{pfx("203.0.113.0/24")})
				set := v4
				if pfx(halves[0]).Addr().Is6() {
					set = v6
				}
				for _, p := range halves {
					if got := has(set, p); got == tc.wantDefault {
						t.Errorf("blocked(%s) = %t, want %t", p, got, !tc.wantDefault)
					}
				}
				if !has(v4, "10.0.0.0/8") || !has(v4, "203.0.113.0/24") || !has(v6, "fc00::/7") {
					t.Errorf("fixed or on-link block is missing: %v %v", v4, v6)
				}
			}
		})
	}
}
