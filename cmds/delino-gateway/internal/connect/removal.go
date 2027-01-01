// SPDX-License-Identifier: Apache-2.0

package connect

import (
	"context"
	"errors"
	"maps"
	"slices"
)

// Removal is an account with what its removal does to the aliases.
type Removal struct {
	Name             string
	Providers, Pools []string
	// Mine is false for the account of another person.
	Mine bool
	// SettingsUnknown is true when the settings cannot be read. All the fields
	// below are then empty.
	SettingsUnknown bool
	// Deleted aliases have only direct routes to the account. Kept aliases reach
	// it too, but have another route or a route to a pool.
	Deleted, Kept []string
	// DefaultAlias and ShadowAlias name a deleted alias that the removal clears.
	DefaultAlias, ShadowAlias string
	// ReadError is the code of the failed settings read, for the log. It holds
	// no message of the gateway.
	ReadError string
}

// Removal reads one account and predicts what credential.revoke does to the
// aliases. The rules are those of the gateway: it removes the direct routes and
// the pool memberships, deletes an alias without routes and clears the default
// and shadow alias that name it.
//
// When the settings cannot be read, the removal only marks its effects as
// unknown, so that the person learns what the preview cannot show. alias.list is
// no substitute: together with the pools of an earlier read it could miss an
// alias of a pool that the account joined between the two.
func (k *Connector) Removal(ctx context.Context, name string) (Removal, error) {
	accounts, err := k.usage(ctx)
	if err != nil {
		return Removal{}, err
	}
	i := slices.IndexFunc(accounts, func(row usageRow) bool { return row.Key == name })
	if i < 0 {
		return Removal{}, noAccount()
	}
	row := accounts[i]
	out := Removal{Name: row.Key, Providers: row.Providers, Pools: row.Pools, Mine: row.Details != nil}

	// config.get is one snapshot of the routes, the pools and the default and
	// shadow alias. Facts of separate reads could mix two states and match an
	// approval that the present state does not.
	var settings struct {
		DefaultAlias, ShadowAlias string
		Aliases                   map[string]struct{ Routes []aliasRoute }
		Pools                     map[string]struct{ Members []struct{ Key string } }
	}
	if err := k.Caller.Call(ctx, "config.get", struct{}{}, &settings); err != nil {
		// A canceled call has no preview.
		if ctx.Err() != nil {
			return Removal{}, ctx.Err()
		}
		out.SettingsUnknown, out.ReadError = true, "unknown"
		var p *Problem
		if errors.As(err, &p) {
			out.ReadError = p.Code
		}
		return out, nil
	}
	out.Pools = []string{}
	for _, pool := range slices.Sorted(maps.Keys(settings.Pools)) {
		if slices.ContainsFunc(settings.Pools[pool].Members, func(m struct{ Key string }) bool { return m.Key == name }) {
			out.Pools = append(out.Pools, pool)
		}
	}

	for _, alias := range slices.Sorted(maps.Keys(settings.Aliases)) {
		routes := settings.Aliases[alias].Routes
		if !reaches(routes, name, out.Pools) {
			continue
		}
		if slices.ContainsFunc(routes, func(r aliasRoute) bool { return r.Key != name }) {
			out.Kept = append(out.Kept, alias)
		} else {
			out.Deleted = append(out.Deleted, alias)
		}
	}
	if slices.Contains(out.Deleted, settings.DefaultAlias) {
		out.DefaultAlias = settings.DefaultAlias
	}
	if slices.Contains(out.Deleted, settings.ShadowAlias) {
		out.ShadowAlias = settings.ShadowAlias
	}
	return out, nil
}
