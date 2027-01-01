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
	// AliasesUnknown is true when the aliases cannot be read. All the fields
	// below are then empty.
	AliasesUnknown bool
	// Deleted aliases have only direct routes to the account. Kept aliases reach
	// it too, but have another route or a route to a pool.
	Deleted, Kept []string
	// SettingsUnknown is true when an alias is deleted and the settings cannot
	// say whether it is the default or shadow alias.
	SettingsUnknown bool
	// DefaultAlias and ShadowAlias name a deleted alias that the removal clears.
	DefaultAlias, ShadowAlias string
	// Failures are the reads that failed, for the log.
	Failures []ReadFailure
}

// ReadFailure names a failed action. It holds no message of the gateway.
type ReadFailure struct{ Action, Code string }

func (r *Removal) failed(action string, err error) {
	code := "unknown"
	var p *Problem
	if errors.As(err, &p) {
		code = p.Code
	}
	r.Failures = append(r.Failures, ReadFailure{action, code})
}

// Removal reads one account and predicts what credential.revoke does to the
// aliases. The rules are those of the gateway: it removes the direct routes and
// the pool memberships, deletes an alias without routes and clears the default
// and shadow alias that name it.
//
// A read that fails only makes its facts unknown, so that the person learns
// what the preview cannot show.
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
	aliases := map[string][]aliasRoute{}
	settingsErr := k.Caller.Call(ctx, "config.get", struct{}{}, &settings)
	if settingsErr == nil {
		for alias, a := range settings.Aliases {
			aliases[alias] = a.Routes
		}
		out.Pools = []string{}
		for _, pool := range slices.Sorted(maps.Keys(settings.Pools)) {
			if slices.ContainsFunc(settings.Pools[pool].Members, func(m struct{ Key string }) bool { return m.Key == name }) {
				out.Pools = append(out.Pools, pool)
			}
		}
	} else {
		out.failed("config.get", settingsErr)
		var list []struct {
			Name   string
			Routes []aliasRoute
		}
		if err := k.Caller.Call(ctx, "alias.list", struct{}{}, &list); err != nil {
			out.failed("alias.list", err)
			out.AliasesUnknown = true
		}
		for _, a := range list {
			aliases[a.Name] = a.Routes
		}
	}
	// A canceled call has no preview.
	if err := ctx.Err(); err != nil {
		return Removal{}, err
	}
	if out.AliasesUnknown {
		return out, nil
	}

	for _, alias := range slices.Sorted(maps.Keys(aliases)) {
		routes := aliases[alias]
		if !reaches(routes, name, out.Pools) {
			continue
		}
		if slices.ContainsFunc(routes, func(r aliasRoute) bool { return r.Key != name }) {
			out.Kept = append(out.Kept, alias)
		} else {
			out.Deleted = append(out.Deleted, alias)
		}
	}
	if settingsErr != nil {
		out.SettingsUnknown = len(out.Deleted) > 0
		return out, nil
	}
	if slices.Contains(out.Deleted, settings.DefaultAlias) {
		out.DefaultAlias = settings.DefaultAlias
	}
	if slices.Contains(out.Deleted, settings.ShadowAlias) {
		out.ShadowAlias = settings.ShadowAlias
	}
	return out, nil
}
