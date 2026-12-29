// SPDX-License-Identifier: FSL-1.1-ALv2

package netpolicy

import (
	"bufio"
	"fmt"
	"io"
	"net/netip"
	"strconv"
	"strings"
)

type ipRuleLookup struct {
	prefix netip.Prefix
	table  string
}

// parseIPRuleShow reads the destination selectors of positive table lookups
// from ip -4 -o rule show. A malformed line fails the whole inventory.
func parseIPRuleShow(r io.Reader) ([]ipRuleLookup, error) {
	var lookups []ipRuleLookup
	sc := bufio.NewScanner(r)
	for sc.Scan() {
		fields := strings.Fields(sc.Text())
		if len(fields) == 0 {
			continue
		}
		lookup, err := parseIPRuleLine(fields)
		if err != nil {
			return nil, fmt.Errorf("netpolicy: ip rule line %q: %w", sc.Text(), err)
		}
		if lookup.prefix.Bits() > 0 && lookup.table != "" {
			lookups = append(lookups, lookup)
		}
	}
	if err := sc.Err(); err != nil {
		return nil, fmt.Errorf("netpolicy: read ip rule dump: %w", err)
	}
	return lookups, nil
}

func parseIPRuleLine(fields []string) (ipRuleLookup, error) {
	var lookup ipRuleLookup
	priority, ok := strings.CutSuffix(fields[0], ":")
	if _, err := strconv.ParseUint(priority, 10, 32); !ok || err != nil {
		return lookup, fmt.Errorf("invalid priority")
	}
	fields = fields[1:]
	inverted := len(fields) > 0 && fields[0] == "not"
	if inverted {
		fields = fields[1:]
	}
	if len(fields) < 3 || fields[0] != "from" {
		return lookup, fmt.Errorf("missing source or action")
	}
	if _, err := ipRulePrefix(fields[1]); err != nil {
		return lookup, err
	}
	fields = fields[2:]
	if fields[0] == "to" {
		if len(fields) < 3 {
			return lookup, fmt.Errorf("missing destination or action")
		}
		prefix, err := ipRulePrefix(fields[1])
		if err != nil {
			return lookup, err
		}
		lookup.prefix = prefix
		fields = fields[2:]
	}
	// Consume the values of the other printed attributes so interface and
	// protocol names such as "lookup" cannot be mistaken for an action.
	var otherAction bool
	for len(fields) > 0 {
		key := fields[0]
		fields = fields[1:]
		switch key {
		case "[detached]", "[unresolved]":
			continue
		case "goto", "map-to":
			otherAction = true
		case "masquerade", "nop":
			otherAction = true
			continue
		case "lookup", "tos", "fwmark", "iif", "oif", "uidrange", "ipproto",
			"sport", "dport", "tun_id", "suppress_prefixlength", "suppress_ifgroup",
			"realms", "proto", "dscp", "flowlabel":
		default:
			if !ipRouteType(key).isKnown() {
				return lookup, fmt.Errorf("unexpected field %q", key)
			}
			otherAction = true
			continue
		}
		if len(fields) == 0 {
			return lookup, fmt.Errorf("missing value for %q", key)
		}
		if key == "lookup" {
			if lookup.table != "" {
				return lookup, fmt.Errorf("multiple lookup tables")
			}
			lookup.table = fields[0]
		}
		fields = fields[1:]
	}
	if lookup.table == "" && !otherAction {
		return lookup, fmt.Errorf("missing action")
	}
	if inverted || otherAction {
		return ipRuleLookup{}, nil
	}
	return lookup, nil
}

func ipRulePrefix(s string) (netip.Prefix, error) {
	if s == "all" {
		return netip.PrefixFrom(netip.IPv4Unspecified(), 0), nil
	}
	// iproute2 can print "0/<length>" for an unspecified address.
	if length, ok := strings.CutPrefix(s, "0/"); ok {
		s = "0.0.0.0/" + length
	}
	if addr, err := netip.ParseAddr(s); err == nil && addr.Is4() {
		return netip.PrefixFrom(addr, 32), nil
	}
	if p, err := netip.ParsePrefix(s); err == nil && p.Addr().Is4() {
		return p.Masked(), nil
	}
	return netip.Prefix{}, fmt.Errorf("invalid IPv4 selector %q", s)
}

// policyRoutePrefixes returns explicit IPv4 destinations that would be
// missed by collecting routes alone. A pair of /1 selectors for one table
// covers the whole internet and adds neither half to the block set.
func policyRoutePrefixes(routes []Route, lookups []ipRuleLookup) []netip.Prefix {
	if len(lookups) == 0 {
		return nil
	}
	defaultTables := make(map[string]bool)
	halfRoutes := halfDefaults(routes)
	for _, route := range routes {
		if route.Prefix.Addr().Is4() && (isDefault(route) || halfRoutes[route]) {
			defaultTables[route.Table] = true
		}
	}
	selected := make(map[ipRuleLookup]bool)
	for _, lookup := range lookups {
		switch lookup.table {
		case mainRouteTable, "254", "default", "253":
			continue
		}
		if defaultTables[lookup.table] {
			selected[lookup] = true
		}
	}
	var prefixes []netip.Prefix
	for lookup := range selected {
		if lookup.prefix.Bits() == 1 {
			addr := lookup.prefix.Addr().As4()
			addr[0] ^= 128
			other := ipRuleLookup{prefix: netip.PrefixFrom(netip.AddrFrom4(addr), 1), table: lookup.table}
			if selected[other] {
				continue
			}
		}
		prefixes = append(prefixes, lookup.prefix)
	}
	return prefixes
}
