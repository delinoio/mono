// SPDX-License-Identifier: Apache-2.0

// Package routing selects policy-compliant candidates without dispatching work.
// Callers synchronize state mutations and check capacity and funds separately.
package routing

import (
	"errors"
	"net/netip"
	"slices"
	"strings"
)

// A nil list imposes no constraint. An explicit empty list denies everything.
// Preserve this distinction when serializing the policy. Models are resolved IDs.
type Policy struct {
	Providers, Models, Regions, CIDRs []string
	MaxRetentionDays                  *int
	LocalOnly                         bool
}

func allows(list []string, value string) bool {
	return list == nil || (value != "" && slices.Contains(list, value))
}

func intersectIDs(a, b []string) []string {
	if a == nil {
		return slices.Clone(b)
	}
	if b == nil {
		return a
	}
	both := []string{}
	for _, value := range a {
		if allows(b, value) && !slices.Contains(both, value) {
			both = append(both, value)
		}
	}
	return both
}

func prefix(value string) (netip.Prefix, error) {
	if addr, err := netip.ParseAddr(value); err == nil && addr.Zone() == "" {
		addr = addr.Unmap()
		return netip.PrefixFrom(addr, addr.BitLen()), nil
	}
	p, err := netip.ParsePrefix(value)
	if err != nil || p.Addr().Is4In6() {
		return netip.Prefix{}, errors.New("invalid IP network")
	}
	return p.Masked(), nil
}

// CIDRs overlap only when one contains the other. Keep the narrower network
// for every overlapping pair across the two sets of alternatives.
func intersectNetworks(a, b []string) ([]string, error) {
	if b == nil {
		return a, nil
	}
	result := []string{}
	for _, raw := range b {
		right, err := prefix(raw)
		if err != nil {
			return nil, err
		}
		if a == nil {
			result = append(result, right.String())
			continue
		}
		for _, s := range a {
			left := netip.MustParsePrefix(s) // Previous iteration canonicalized these.
			if !left.Overlaps(right) {
				continue
			}
			narrow := right
			if left.Bits() > right.Bits() {
				narrow = left
			}
			if !slices.Contains(result, narrow.String()) {
				result = append(result, narrow.String())
			}
		}
	}
	return result, nil
}

// Intersect combines direct and inherited policies. Invalid input never
// yields a permissive policy, even if the caller drops the error.
func Intersect(policies ...Policy) (Policy, error) {
	var out Policy
	deny := Policy{Providers: []string{}}
	for _, p := range policies {
		if p.MaxRetentionDays != nil {
			days := *p.MaxRetentionDays
			if days < 0 {
				return deny, errors.New("invalid retention limit")
			}
			if out.MaxRetentionDays == nil || days < *out.MaxRetentionDays {
				out.MaxRetentionDays = &days
			}
		}
		for _, list := range [][]string{p.Providers, p.Models, p.Regions} {
			for _, id := range list {
				if strings.TrimSpace(id) == "" {
					return deny, errors.New("invalid policy identifier")
				}
			}
		}
		out.Providers = intersectIDs(out.Providers, p.Providers)
		out.Models = intersectIDs(out.Models, p.Models)
		out.Regions = intersectIDs(out.Regions, p.Regions)
		out.LocalOnly = out.LocalOnly || p.LocalOnly
		networks, err := intersectNetworks(out.CIDRs, p.CIDRs)
		if err != nil {
			return deny, err
		}
		out.CIDRs = networks
	}
	return out, nil
}

func (p Policy) permitsIP(ip string) bool {
	if p.CIDRs == nil {
		return true
	}
	addr, err := netip.ParseAddr(ip)
	if err != nil || addr.Zone() != "" {
		return false
	}
	for _, network := range p.CIDRs {
		if netip.MustParsePrefix(network).Contains(addr.Unmap()) {
			return true
		}
	}
	return false
}
