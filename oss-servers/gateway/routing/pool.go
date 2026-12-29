// SPDX-License-Identifier: Apache-2.0

package routing

import "cmp"

// Pooled places a candidate that a pool supplied. An ordinary route has no
// Pool, and its Slot is zero unless its alias also uses a pool.
type Pooled struct {
	Pool string `json:",omitempty"`
	// Tier orders the accounts of a pool. A higher tier serves only when no
	// account of a lower tier can.
	Tier int `json:",omitempty"`
	// Requested is the model that the route names. Accounts of the pool can
	// know it under a different upstream ID.
	Requested string `json:",omitempty"`
	// Slot keeps the listed order of the routes around a pool. Order is the
	// position that the strategy of the pool selected.
	Slot  int `json:"-"`
	Order int `json:"-"`
}

type poolMembership struct{ slot, tier int }

// IncludePoolMemberships lets this candidate serve the pool tiers of a
// duplicate route. The retained route keeps its own position in the alias.
func (c *Candidate) IncludePoolMemberships(other Candidate) {
	if other.Pool != "" {
		c.mergedPoolMemberships = append(c.mergedPoolMemberships, poolMembership{slot: other.Slot, tier: other.Tier})
	}
	c.mergedPoolMemberships = append(c.mergedPoolMemberships, other.mergedPoolMemberships...)
}

// home is the scope of the shared state of a credential. A key that works at
// two endpoints of one vendor has one quota and one cooldown.
func (c Candidate) home() string { return cmp.Or(c.Home, c.Provider) }

// ResourceAccount identifies where an upstream resource of the candidate is.
// Another API base of the same account can have different files and responses.
func (c Candidate) ResourceAccount() string { return cmp.Or(c.Binding, c.Account) }

// named reports whether a route selected this model by its upstream ID or by the
// name that a pool resolved. No route selects an empty name.
func (c Candidate) named(model string) bool {
	return model != "" && (c.Model == model || c.Requested == model)
}

func (p Pooled) compare(other Pooled) int {
	return cmp.Or(cmp.Compare(p.Slot, other.Slot), cmp.Compare(p.Tier, other.Tier), cmp.Compare(p.Order, other.Order))
}

// releaseHigherTiers ends the affinity of a session to an account while an
// account of a lower tier in the same pool can serve it. Otherwise a session
// that moved to a metered account would stay there after a plan recovers.
//
// An account that the admission refuses now cannot serve, also when it only has
// no free execution slot. A higher tier then serves this request in any case, so
// the session keeps the account with its cache. Each request decides again, so
// the first one that a lower tier can take ends the affinity.
func releaseHigherTiers(options []rank) {
	lowest := map[int]int{}
	include := func(slot, tier int) {
		if current, seen := lowest[slot]; !seen || tier < current {
			lowest[slot] = tier
		}
	}
	for _, o := range options {
		if o.c.Refused {
			continue
		}
		if o.c.Pool != "" {
			include(o.c.Slot, o.c.Tier)
		}
		for _, membership := range o.c.mergedPoolMemberships {
			include(membership.slot, membership.tier)
		}
	}
	for i, o := range options {
		if tier, seen := lowest[o.c.Slot]; seen && o.c.Pool != "" && o.c.Tier > tier {
			options[i].affinity = noAffinity
		}
	}
}
