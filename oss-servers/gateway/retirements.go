// SPDX-License-Identifier: Apache-2.0

package gateway

import (
	"slices"
	"time"

	"github.com/delinoio/mono/oss-servers/gateway/catalog"
	"github.com/delinoio/mono/oss-servers/gateway/identity"
	"github.com/delinoio/mono/oss-servers/gateway/metering"
	"github.com/delinoio/mono/oss-servers/gateway/routing"
)

type retirement struct {
	catalog.Model
	Workspace                          string
	Aliases, PotentialKeys, RecentKeys []string
	Since                              time.Time
	AttemptedRequests                  int64
	Usage                              metering.Totals
	Suggested                          *catalog.Model
}

// Keep historical use separate from current grants. A revoked key can still
// explain recent traffic. An idle fallback can affect a key with no history.
func (s *state) retirementImpact(ws string, models []catalog.Model, now time.Time) ([]retirement, error) {
	out := make([]retirement, len(models))
	byModel := map[catalog.Selection]*retirement{}
	since := now.AddDate(0, 0, -30)
	for i, m := range models {
		row := &out[i]
		row.Model = m
		row.Workspace, row.Since = ws, since
		if next, ok := s.Catalog.Lookup(ws, m.Provider, m.Replacement); ok {
			row.Suggested = &next
		}
		byModel[catalog.Selection{Provider: m.Provider, ID: m.ID}] = row
	}
	if len(models) == 0 {
		return out, nil
	}
	for _, tr := range s.Requests {
		if tr.Workspace != ws || tr.Mock || tr.Hit || tr.At.Before(since) || tr.At.After(now) || len(tr.Attempts) == 0 {
			continue
		}
		// Count a logical request only once per model, even across key retries.
		seen := map[*retirement]bool{}
		for _, a := range tr.Attempts {
			row := byModel[catalog.Selection{Provider: a.Provider, ID: a.Model}]
			if row == nil || seen[row] {
				continue
			}
			seen[row] = true
			row.AttemptedRequests++
			row.RecentKeys = append(row.RecentKeys, tr.Key)
		}
	}
	for _, r := range s.Usage.Records[ws] {
		if r.Mock || r.At.Before(since) || r.At.After(now) {
			continue
		}
		if row := byModel[catalog.Selection{Provider: r.Provider, ID: r.Model}]; row != nil {
			if err := row.Usage.Add(r); err != nil {
				return nil, err
			}
			row.RecentKeys = append(row.RecentKeys, r.Key)
		}
	}
	if sp := s.Spaces[ws]; sp != nil {
		grants := map[string]routing.Policy{}
		for id, k := range s.Keys.Keys {
			if k.Workspace != ws || k.ParentID != "" || !s.Identity.Authorize(k.Owner, ws, identity.Use) {
				continue
			}
			access, err := s.Keys.Inspect(ws, id, "", now)
			if err != nil {
				continue
			}
			policy, err := routing.Intersect(sp.Config.Policy.Access, sp.Config.Keys[id].Access, routing.Policy{Models: access.Models, Providers: access.Providers})
			if err == nil && (policy.CIDRs == nil || len(policy.CIDRs) > 0) {
				grants[id] = policy
			}
		}
		for _, a := range sp.Config.Aliases {
			for _, r := range s.resolvedRoutes(ws, sp, a.Routes, now) {
				row := byModel[catalog.Selection{Provider: r.Provider, ID: r.Model}]
				if row == nil || sp.Config.Providers[r.Provider].Mock {
					continue
				}
				row.Aliases = append(row.Aliases, a.Name)
				c := configuredCandidate(ws, sp, r)
				for id, policy := range grants {
					policy.LocalOnly = policy.LocalOnly || a.LocalOnly
					k := s.Keys.Keys[id]
					if c.WithinGrants(id, k.Owner, policy) && s.ownerCanUse(sp.Credentials[r.Key], k.Owner) {
						row.PotentialKeys = append(row.PotentialKeys, id)
					}
				}
			}
		}
	}
	for i := range out {
		row := &out[i]
		for _, ids := range []*[]string{&row.Aliases, &row.RecentKeys, &row.PotentialKeys} {
			slices.Sort(*ids)
			*ids = slices.DeleteFunc(slices.Compact(*ids), func(id string) bool { return id == "" })
		}
	}
	return out, nil
}
