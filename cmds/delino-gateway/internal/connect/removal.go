// SPDX-License-Identifier: Apache-2.0

package connect

import (
	"context"
	"slices"
)

// Removal is an account with what its removal does to the aliases.
type Removal struct {
	Overview
	// AliasesUnknown is true when the caller cannot list the aliases. All the
	// fields below are then empty.
	AliasesUnknown bool
	// Deleted aliases have only direct routes to the account. Kept aliases reach
	// it too, but have another route or a route to a pool.
	Deleted, Kept []string
	// SettingsUnknown is true when an alias is deleted and the caller cannot
	// read whether it is the default or shadow alias.
	SettingsUnknown bool
	// DefaultAlias and ShadowAlias name a deleted alias that the removal clears.
	DefaultAlias, ShadowAlias string
}

// Removal reads one account and predicts what credential.revoke does to the
// aliases. The rules are those of the gateway: it removes the direct routes and
// the pool memberships, deletes an alias without routes and clears the default
// and shadow alias that name it.
func (k *Connector) Removal(ctx context.Context, name string) (Removal, error) {
	w, err := k.load(ctx)
	if err != nil {
		return Removal{}, err
	}
	account := w.find(name)
	if account == nil {
		return Removal{}, noAccount()
	}
	out := Removal{Overview: *account, AliasesUnknown: !w.knowsAliases}
	for _, alias := range account.Aliases {
		if slices.ContainsFunc(w.aliases[alias], func(r aliasRoute) bool { return r.Key != name }) {
			out.Kept = append(out.Kept, alias)
		} else {
			out.Deleted = append(out.Deleted, alias)
		}
	}
	if len(out.Deleted) == 0 {
		return out, nil
	}
	var settings struct{ DefaultAlias, ShadowAlias string }
	known, err := optional(k.Caller.Call(ctx, "config.get", struct{}{}, &settings))
	if err != nil {
		return Removal{}, err
	}
	out.SettingsUnknown = !known
	if slices.Contains(out.Deleted, settings.DefaultAlias) {
		out.DefaultAlias = settings.DefaultAlias
	}
	if slices.Contains(out.Deleted, settings.ShadowAlias) {
		out.ShadowAlias = settings.ShadowAlias
	}
	return out, nil
}
