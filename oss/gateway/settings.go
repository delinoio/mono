// SPDX-License-Identifier: Apache-2.0

package gateway

import (
	"encoding/json"
	"errors"
	"maps"
	"net"
	"net/url"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/delinoio/mono/oss/gateway/config"
	"github.com/delinoio/mono/oss/gateway/ledger"
	"github.com/delinoio/mono/oss/gateway/routing"
	"github.com/delinoio/mono/oss/gateway/secrets"
)

var errProviderExists = errors.New("provider already exists")

func settingName(name string) bool {
	return len(name) > 0 && len(name) <= 512 && strings.TrimSpace(name) == name && strings.IndexFunc(name, unicode.IsControl) < 0
}

func validProvider(p provider) bool {
	if !settingName(p.Name) || strings.Contains(p.Name, "/") || p.Limits.Validate() != nil || !p.Auth.Valid() || !p.SessionHeader.Valid() {
		return false
	}
	for _, operation := range p.Operations {
		if !strings.HasPrefix(operation, "/") || strings.ContainsAny(operation, "?# \t\r\n") {
			return false
		}
	}
	if p.Mock {
		for _, step := range p.Steps {
			if step.Status != 0 && (step.Status < 200 || step.Status > 599) || step.Delay < 0 || strings.ContainsAny(step.ContentType, "\r\n") {
				return false
			}
		}
		return p.BaseURL == "" && !p.RequiresKey
	}
	u, err := url.Parse(p.BaseURL)
	if err != nil || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || u.ForceQuery || len(p.Steps) > 0 {
		return false
	}
	return u.Scheme == "https" || u.Scheme == "http" && (u.Hostname() == "localhost" || net.ParseIP(u.Hostname()).IsLoopback())
}

func validPolicy(p policy, queue ledger.QueuePolicy) bool {
	if _, err := routing.Intersect(p.Access); err != nil || p.Guard.Validate() != nil || p.Limits.Validate() != nil {
		return false
	}
	for _, name := range p.Priorities {
		if _, ok := queue.Priorities[name]; !ok {
			return false
		}
	}
	return true
}

func validSeconds(value int) bool { return value >= 0 && int64(value) <= int64((1<<63-1)/time.Second) }

// Validate the complete configuration on every path, including Hybrid and rollback.
// A provider name with attached credentials must keep its registered endpoint.
func validateSettings(cfg settings, sp *space, ws string) error {
	if ws == "" || cfg.Queue.Validate() != nil || !validPolicy(cfg.Policy, cfg.Queue) || cfg.Policy.Key != "" || cfg.Policy.Customer != "" {
		return errInvalid
	}
	for _, n := range []int{cfg.TimeoutSeconds, cfg.FirstSeconds, cfg.IdleSeconds, cfg.CacheSeconds, cfg.ResourceSeconds} {
		if !validSeconds(n) {
			return errInvalid
		}
	}
	if cfg.StoreResults != (cfg.CacheSeconds > 0) || cfg.ShadowPercent < 0 || cfg.ShadowPercent > 100 || (cfg.ShadowPercent > 0) != (cfg.ShadowAlias != "") {
		return errInvalid
	}
	for _, name := range []string{cfg.DefaultAlias, cfg.ShadowAlias} {
		if _, ok := cfg.Aliases[name]; name != "" && !ok {
			return errInvalid
		}
	}
	h := cfg.Health
	if h.Failures < 0 || h.Recoveries < 0 || h.ProbeInterval < 0 || h.KeyCooldown < 0 {
		return errInvalid
	}
	for k, p := range cfg.Providers {
		if p.Name != k || !validProvider(p) {
			return errInvalid
		}
	}
	for _, c := range sp.Credentials {
		p, ok := cfg.Providers[c.Provider]
		if !ok || p.Mock || sp.Config.Providers[c.Provider].BaseURL != p.BaseURL {
			return errInvalid
		}
	}
	for k, p := range cfg.Keys {
		if !settingName(k) || p.Key != "" && p.Key != k || p.Customer != "" || !validPolicy(p, cfg.Queue) {
			return errInvalid
		}
	}
	for k, p := range cfg.Customers {
		if !settingName(k) || p.Customer != "" && p.Customer != k || p.Key != "" || !validPolicy(p, cfg.Queue) {
			return errInvalid
		}
	}
	for k, a := range cfg.Aliases {
		if k != a.Name || !settingName(k) {
			return errInvalid
		}
		check := routing.Alias{Workspace: ws, Name: k, Rules: a.Rules, Strategy: a.Strategy, LocalOnly: a.LocalOnly}
		for _, r := range a.Routes {
			p, ok := cfg.Providers[r.Provider]
			if !ok || !settingName(r.Model) || !validSeconds(r.TimeoutSeconds) || r.Price.Validate() != nil || p.RequiresKey && r.Key == "" || a.LocalOnly && !p.Local && !p.Mock {
				return errInvalid
			}
			if r.Key != "" && sp.Credentials[r.Key].Provider != p.Name {
				return errInvalid
			}
			check.Candidates = append(check.Candidates, routing.Candidate{Provider: p.Name, Mock: p.Mock, Key: r.Key, Model: r.Model, Version: r.Version, Priority: r.Priority, KeyPriority: r.KeyPriority, Weight: r.Weight, Context: r.Context, RetentionDays: r.RetentionDays})
		}
		if check.Validate() != nil {
			return errInvalid
		}
	}
	return nil
}

func namedSettings[T any](items map[string]T) []T {
	out := make([]T, 0, len(items))
	for _, name := range slices.Sorted(maps.Keys(items)) {
		out = append(out, items[name])
	}
	return out
}

func copySettings[T any](items map[string]T) map[string]T {
	if items == nil {
		return map[string]T{}
	}
	return maps.Clone(items)
}

type credentialInfo struct {
	Name, Provider, Account, QuotaGroup string
	Users, Keys, Models                 []string
	Limits                              ledger.Limits
	Status                              secrets.Status
}

func masked(c credential) credentialInfo {
	return credentialInfo{c.Name, c.Provider, c.Account, c.QuotaGroup, c.Users, c.Keys, c.Models, c.Limits, c.Status}
}

func (g *gateway) register(sp *space, ws string, raw json.RawMessage, now time.Time) (*credentialInfo, error) {
	var in struct {
		Name, Provider, Secret, Ref string
		Account, QuotaGroup         *string
		Users, Keys, Models         *[]string
		Limits                      *ledger.Limits
	}
	if decode(raw, &in) != nil || !settingName(in.Name) {
		return nil, errInvalid
	}
	p, ok := sp.Config.Providers[in.Provider]
	if !ok || p.Mock {
		return nil, errInvalid
	}
	c, exists := sp.Credentials[in.Name]
	if exists && c.Provider != in.Provider {
		return nil, errInvalid
	}
	c.Name, c.Provider = in.Name, in.Provider
	// A rotation that supplies just a new secret retains all previous restrictions.
	if in.Account != nil {
		if !settingName(*in.Account) || exists && c.Account != *in.Account {
			return nil, errInvalid
		}
		c.Account = *in.Account
	}
	if in.QuotaGroup != nil {
		c.QuotaGroup = *in.QuotaGroup
	}
	if in.Users != nil {
		c.Users = *in.Users
	}
	if in.Keys != nil {
		c.Keys = *in.Keys
	}
	if in.Models != nil {
		c.Models = *in.Models
	}
	if in.Limits != nil {
		c.Limits = *in.Limits
	}
	if c.Limits.Validate() != nil {
		return nil, errInvalid
	}
	value, err := secrets.Seal(g.key, ws, in.Name, in.Secret, in.Ref)
	if err != nil {
		return nil, err
	}
	c.Value, c.Revision, c.Status = value, newID(), secrets.Status{Mask: "********"}
	if in.Secret != "" {
		c.Status.Record(now, nil)
	}
	if sp.Credentials == nil {
		sp.Credentials = map[string]credential{}
	}
	sp.Credentials[in.Name] = c
	info := masked(c)
	return &info, nil
}

func disableAlias(cfg *settings, name string) {
	delete(cfg.Aliases, name)
	if cfg.DefaultAlias == name {
		cfg.DefaultAlias = ""
	}
	if cfg.ShadowAlias == name {
		cfg.ShadowAlias = ""
		cfg.ShadowPercent = 0
	}
}

// Revoke immediately even when the credential backs an active alias. Remove
// dependent routes so later reuse of the name cannot re-enable those routes.
func revokeRoutes(cfg *settings, key string) {
	for name, a := range cfg.Aliases {
		routes := slices.DeleteFunc(slices.Clone(a.Routes), func(r route) bool { return r.Key == key })
		if len(routes) == len(a.Routes) {
			continue
		}
		if len(routes) == 0 {
			disableAlias(cfg, name)
			continue
		}
		a.Routes = routes
		a.Rules = slices.DeleteFunc(slices.Clone(a.Rules), func(rule routing.Rule) bool {
			return !slices.ContainsFunc(routes, func(r route) bool { return r.Model == rule.Model })
		})
		cfg.Aliases[name] = a
	}
}

func effectivePolicy(s *state, cfg settings, ws string, raw json.RawMessage) (any, error) {
	var in struct{ Key, Customer string }
	if decode(raw, &in) != nil {
		return nil, errInvalid
	}
	inherited := []policy{cfg.Policy}
	direct := policy{}
	if in.Key != "" {
		k := s.Keys.Keys[in.Key]
		if k == nil || k.Workspace != ws {
			return nil, errDenied
		}
		direct = cfg.Keys[in.Key]
		for k != nil {
			inherited = append(inherited, policy{Key: k.ID, Access: routing.Policy{Models: k.Models, Providers: k.Providers}, Limits: ledger.Limits{Requests: k.Requests, Tokens: k.Tokens, Budget: k.MicroUSD}})
			if k.ParentID == "" {
				break
			}
			k = s.Keys.Keys[k.ParentID]
			if k == nil || k.Workspace != ws {
				return nil, errDenied
			}
			inherited = append(inherited, cfg.Keys[k.ID])
		}
	}
	if in.Customer != "" {
		inherited = append(inherited, cfg.Customers[in.Customer])
	}
	var access []routing.Policy
	var limits []ledger.Limits
	for _, p := range append(inherited, direct) {
		access = append(access, p.Access)
		limits = append(limits, p.Limits)
	}
	effective, err := routing.Intersect(access...)
	if err != nil {
		return nil, err
	}
	return map[string]any{"Inherited": inherited, "Direct": direct, "Effective": effective, "Limits": limits, "Queue": cfg.Queue}, nil
}

func (g *gateway) configure(s *state, actor, ws, action string, raw json.RawMessage, now time.Time) (any, error) {
	if ws == "" || actor == "" {
		return nil, errDenied
	}
	sp := s.space(ws)
	cfg := sp.Config
	var target struct{ Name string }
	var result any
	switch action {
	case "config.get":
		return cfg, nil
	case "provider.list":
		return s.providerInfo(ws, cfg, now), nil
	case "alias.list":
		return namedSettings(cfg.Aliases), nil
	case "credential.list":
		out := []keyInfo{}
		for _, c := range namedSettings(sp.Credentials) {
			out = append(out, s.keyInfo(ws, c, now))
		}
		return out, nil
	case "policy.get":
		return effectivePolicy(s, cfg, ws, raw)
	case "cache.invalidate":
		s.Privacy.Invalidate(ws)
		sp.Epoch++
		return true, nil
	case "credential.set":
		v, err := g.register(sp, ws, raw, now)
		if err != nil {
			return nil, err
		}
		s.Routing.ReplaceCredential(sp.Credentials[v.Name].candidate(ws), now)
		sp.Epoch++
		s.Privacy.Invalidate(ws)
		return *v, nil
	case "credential.revoke":
		if decode(raw, &target) != nil || sp.Credentials[target.Name].Name == "" {
			return nil, errInvalid
		}
		cfg.Aliases = copySettings(cfg.Aliases)
		revokeRoutes(&cfg, target.Name)
	case "provider.set":
		var input struct {
			provider
			CreateOnly bool
		}
		if decode(raw, &input) != nil {
			return nil, errInvalid
		}
		p := input.provider
		if _, exists := cfg.Providers[p.Name]; exists && input.CreateOnly {
			return nil, errProviderExists
		}
		cfg.Providers = copySettings(cfg.Providers)
		cfg.Providers[p.Name] = p
		result = p
	case "provider.delete":
		if decode(raw, &target) != nil || cfg.Providers[target.Name].Name == "" {
			return nil, errInvalid
		}
		cfg.Providers = maps.Clone(cfg.Providers)
		delete(cfg.Providers, target.Name)
	case "alias.set":
		var a alias
		if decode(raw, &a) != nil {
			return nil, errInvalid
		}
		cfg.Aliases = copySettings(cfg.Aliases)
		cfg.Aliases[a.Name] = a
		result = a
	case "alias.delete":
		if decode(raw, &target) != nil || cfg.Aliases[target.Name].Name == "" {
			return nil, errInvalid
		}
		cfg.Aliases = maps.Clone(cfg.Aliases)
		disableAlias(&cfg, target.Name)
	case "policy.set":
		var p policy
		if decode(raw, &p) != nil {
			return nil, errInvalid
		}
		switch {
		case p.Key != "":
			if k := s.Keys.Keys[p.Key]; k == nil || k.Workspace != ws {
				return nil, errDenied
			}
			cfg.Keys = copySettings(cfg.Keys)
			cfg.Keys[p.Key] = p
		case p.Customer != "":
			cfg.Customers = copySettings(cfg.Customers)
			cfg.Customers[p.Customer] = p
		default:
			cfg.Policy = p
		}
		result = p
	case "backup.create", "backup.restore":
		return restoreSettings(s, actor, ws, action, raw, now)
	default:
		current, err := json.Marshal(cfg)
		if err != nil {
			return nil, errInvalid
		}
		var next settings
		denied := false
		check := func(doc json.RawMessage) error {
			if decode(doc, &next) != nil {
				return config.ErrInvalid
			}
			if !g.approvedSettings(next) {
				denied = true
				return config.ErrInvalid
			}
			return validateSettings(next, sp, ws)
		}
		preview, doc, err := sp.Revisions.Execute(ws, action, raw, now, current, check)
		if denied {
			return nil, errDenied
		}
		if report, ok := preview.(config.ImportReport); ok && g.approved != nil {
			report.Restrict(g.approved)
			preview = report
		}
		if err != nil || doc == nil {
			return preview, err
		}
		cfg, result = next, preview
	}
	if err := validateSettings(cfg, sp, ws); err != nil {
		return nil, err
	}
	if action == "credential.revoke" {
		delete(sp.Credentials, target.Name)
	}
	sp.Config = cfg
	sp.Epoch++
	s.Privacy.Invalidate(ws)
	g.adoptModels(s, ws)
	if action == "provider.set" {
		delete(sp.Cursors, result.(provider).Name)
	}
	if result == nil {
		result = true
	}
	return result, nil
}
