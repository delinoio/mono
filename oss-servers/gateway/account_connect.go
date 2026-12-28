// SPDX-License-Identifier: Apache-2.0

package gateway

import (
	"encoding/json"
	"maps"
	"slices"
	"time"

	"github.com/delinoio/mono/oss-servers/gateway/catalog"
	"github.com/delinoio/mono/oss-servers/gateway/plans"
	"github.com/delinoio/mono/oss-servers/gateway/schema"
)

type connectInput struct {
	Service, Name, Pool, Secret, Ref string
	OwnAccount                       bool
	Tier                             *int
	Plan                             *plans.Plan
	ExpiresAt                        *time.Time
}

type connectedProvider struct {
	Name string
	// Created is false when the workspace already had a provider for the base.
	Created bool
}

type connectResult struct {
	Account   credentialInfo
	Providers []connectedProvider
	Pool      pool
	// Replaced is true when the call gave an existing account a new secret.
	Replaced bool
}

// ValidateAccount checks the parts of an account.connect input that do not
// depend on the workspace. The gateway and its command run the same check, so
// the command can refuse a wrong input before its first call. The error is a
// schema.Error, which contains no part of the input.
func ValidateAccount(name, pool string, tier *int, plan *plans.Plan) error {
	if !settingName(name) {
		return invalid("/Name", invalidName, "")
	}
	if !settingName(pool) {
		return invalid("/Pool", invalidName, "")
	}
	if tier != nil {
		if err := validTier("/Tier", *tier); err != nil {
			return err
		}
	}
	if plan != nil {
		return schema.At(errInvalid, "/Plan", plan.Validate())
	}
	return nil
}

// connectAccount registers the providers of a service, one credential for all
// of them and its place in a pool. The caller saves the returned settings. Any
// error discards the complete transaction, so no partial setup remains.
func (g *gateway) connectAccount(s *state, actor, ws string, raw json.RawMessage, now time.Time) (settings, connectResult, error) {
	sp := s.space(ws)
	cfg := sp.Config
	var in connectInput
	var out connectResult
	if err := decode(raw, &in); err != nil {
		return cfg, out, err
	}
	person := s.Identity.Person(actor)
	if err := ownPool(cfg, in.Pool, "", person); err != nil {
		return cfg, out, schema.New(errDenied, "/Pool", "This pool belongs to another person.", "Use a new pool name.")
	}
	presets := catalog.ServicePresets(in.Service)
	switch {
	case len(presets) == 0:
		return cfg, out, invalid("/Service", "This service has no setup defaults.", "Call catalog.search, and use the Service or the ID of a result with a KeyURL. For another provider, use provider.set, credential.set and pool.set.")
	case !in.OwnAccount:
		return cfg, out, invalid("/OwnAccount", "Confirm that this is your own account.", "Set OwnAccount to true if the account belongs to you and the provider's terms allow this use.")
	}
	if err := ValidateAccount(in.Name, in.Pool, in.Tier, in.Plan); err != nil {
		return cfg, out, err
	}
	cfg.Providers, cfg.Pools = copySettings(cfg.Providers), copySettings(cfg.Pools)
	old, replaced := sp.Credentials[in.Name]
	if replaced && old.Owner != person {
		return cfg, out, schema.New(errDenied, "/Name", "This name belongs to a credential that is not your account.", "Use a new name.")
	}
	names := make([]string, len(presets))
	for i, preset := range presets {
		name, created, err := g.presetProvider(cfg, preset, old.providers())
		if err != nil {
			return cfg, out, err
		}
		names[i] = name
		out.Providers = append(out.Providers, connectedProvider{name, created})
	}
	home, endpoints := names[0], names[1:]
	if replaced {
		if !slices.Contains(names, old.Provider) {
			return cfg, out, invalid("/Name", "This account belongs to a different service.", "Use a new name.")
		}
		// The first provider cannot change, because it identifies the quota. The
		// account also keeps the further providers that a person gave it.
		home, out.Replaced = old.Provider, true
		endpoints = slices.Clone(old.Endpoints)
		for _, name := range names {
			if !old.serves(name) {
				endpoints = append(endpoints, name)
			}
		}
	}
	// Let register validate against the candidate providers. The caller keeps
	// the original registry for the catalog reset when it commits the settings.
	sp.Config = cfg
	own, plan := true, in.Plan
	if old := sp.Credentials[in.Name].Plan; plan == nil && old == nil {
		// The windows of a documented plan need no input.
		if known := catalog.CompletePlan(cfg.Providers[home].BaseURL, plans.Plan{}); !known.Empty() {
			plan = &known
		}
	}
	request, err := json.Marshal(credentialInput{Name: in.Name, Provider: home, Secret: in.Secret, Ref: in.Ref, Endpoints: &endpoints, OwnAccount: &own, Plan: plan, ExpiresAt: in.ExpiresAt})
	if err != nil {
		return cfg, out, errInvalid
	}
	account, err := g.register(s, sp, actor, ws, request, now)
	if err != nil {
		return cfg, out, err
	}
	out.Account = *account
	p := cfg.Pools[in.Pool]
	p.Name, p.Owner = in.Pool, person
	tier := 0
	if presets[0].Kind == catalog.Metered {
		tier = 1 // Pay for tokens only when no plan can serve.
	}
	if in.Tier != nil {
		tier = *in.Tier
	}
	p.Members = slices.Clone(p.Members)
	if i := slices.IndexFunc(p.Members, func(m poolMember) bool { return m.Key == in.Name }); i < 0 {
		p.Members = append(p.Members, poolMember{in.Name, tier})
	} else if in.Tier != nil {
		p.Members[i].Tier = tier
	}
	if err := validPool(sp, p); err != nil {
		return cfg, out, schema.At(errInvalid, "/Pool", err)
	}
	cfg.Pools[in.Pool] = p
	out.Pool = p
	return cfg, out, nil
}

// presetProvider reuses the provider with the base URL of a preset. A name that
// a person chose for the provider therefore stays in use. More than one provider
// can have that base URL: prefer one that the account already uses, and then the
// one with the name of the preset.
func (g *gateway) presetProvider(cfg settings, preset catalog.ServicePreset, used []string) (string, bool, error) {
	for _, name := range slices.Concat(used, []string{preset.ID}, slices.Sorted(maps.Keys(cfg.Providers))) {
		if p := cfg.Providers[name]; !p.Mock && catalog.SameBase(p.BaseURL, preset.BaseURL) {
			return name, false, nil
		}
	}
	if _, taken := cfg.Providers[preset.ID]; taken {
		return "", false, schema.New(errProviderExists, "/Service", "A provider with the name of this preset has a different base URL.", "Rename that provider. Call provider.list to see it.")
	}
	p := provider{Name: preset.ID, BaseURL: preset.BaseURL, RequiresKey: preset.RequiresKey, Operations: preset.Operations, Auth: preset.Auth, SessionHeader: preset.SessionHeader, ForwardUserAgent: preset.ForwardUserAgent}
	if g.approved != nil && !approvedProvider(p, g.approved) {
		return "", false, schema.New(errDenied, "/Service", "This deployment does not accept the provider of this service.", "Use a service whose base URL is public.")
	}
	cfg.Providers[p.Name] = p
	return p.Name, true, nil
}
