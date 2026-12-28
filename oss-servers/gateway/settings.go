// SPDX-License-Identifier: Apache-2.0

package gateway

import (
	"encoding/json"
	"errors"
	"maps"
	"net"
	"net/url"
	"reflect"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/delinoio/mono/oss-servers/gateway/config"
	"github.com/delinoio/mono/oss-servers/gateway/identity"
	"github.com/delinoio/mono/oss-servers/gateway/ledger"
	"github.com/delinoio/mono/oss-servers/gateway/plans"
	"github.com/delinoio/mono/oss-servers/gateway/routing"
	"github.com/delinoio/mono/oss-servers/gateway/schema"
	"github.com/delinoio/mono/oss-servers/gateway/secrets"
)

var errProviderExists = errors.New("provider already exists")

func settingName(name string) bool {
	return len(name) > 0 && len(name) <= 512 && strings.TrimSpace(name) == name && strings.IndexFunc(name, unicode.IsControl) < 0
}

const invalidName = "Use 1 to 512 bytes without surrounding spaces or control characters."

func invalid(field, message, hint string) error { return schema.New(errInvalid, field, message, hint) }

// validProvider locates a problem inside the provider settings.
func validProvider(p provider) error {
	if !settingName(p.Name) {
		return invalid("/Name", invalidName, "")
	}
	if strings.Contains(p.Name, "/") {
		return invalid("/Name", "A provider name must not contain a slash.", "")
	}
	if err := p.Limits.Validate(); err != nil {
		return schema.At(errInvalid, "/Limits", err)
	}
	if !p.Auth.Valid() {
		return schema.OneOf(errInvalid, "/Auth", p.Auth)
	}
	if !p.SessionHeader.Valid() {
		return schema.OneOf(errInvalid, "/SessionHeader", p.SessionHeader)
	}
	for i, operation := range p.Operations {
		if !strings.HasPrefix(operation, "/") || strings.ContainsAny(operation, "?# \t\r\n") {
			return invalid(schema.Path("Operations", i), "An operation must be an absolute path without a query.", "Use a path such as /v1/chat/completions.")
		}
	}
	if p.Mock {
		for i, step := range p.Steps {
			path := schema.Path("Steps", i)
			switch {
			case step.Status != 0 && (step.Status < 200 || step.Status > 599):
				return invalid(path+"/Status", "The status must be from 200 to 599.", "")
			case step.Delay < 0:
				return invalid(path+"/Delay", "The delay must not be negative.", "")
			case strings.ContainsAny(step.ContentType, "\r\n"):
				return invalid(path+"/ContentType", "The content type must not contain a line break.", "")
			}
		}
		if p.BaseURL != "" {
			return invalid("/BaseURL", "A Mock provider has no base URL.", "")
		}
		if p.RequiresKey {
			return invalid("/RequiresKey", "A Mock provider does not use credentials.", "")
		}
		return nil
	}
	if len(p.Steps) > 0 {
		return invalid("/Steps", "Only a Mock provider has steps.", "Set Mock to true to script responses.")
	}
	u, err := url.Parse(p.BaseURL)
	switch {
	case p.BaseURL == "":
		return invalid("/BaseURL", "A real provider needs a base URL.", "Call catalog.search for provider defaults, or set Mock to true.")
	case err != nil || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || u.ForceQuery:
		return invalid("/BaseURL", "The base URL must have a host and must not contain credentials, a query or a fragment.", "")
	case u.Scheme != "https" && (u.Scheme != "http" || u.Hostname() != "localhost" && !net.ParseIP(u.Hostname()).IsLoopback()):
		return invalid("/BaseURL", "The base URL must use HTTPS. Plain HTTP is valid only for localhost or a loopback address.", "")
	}
	return nil
}

func validPolicy(p policy, queue ledger.QueuePolicy) error {
	if _, err := routing.Intersect(p.Access); err != nil {
		return schema.At(errInvalid, "/Access", err)
	}
	if err := p.Guard.Validate(); err != nil {
		return schema.At(errInvalid, "/Guard", err)
	}
	if err := p.Limits.Validate(); err != nil {
		return schema.At(errInvalid, "/Limits", err)
	}
	for i, name := range p.Priorities {
		if _, ok := queue.Priorities[name]; !ok {
			return invalid(schema.Path("Priorities", i), "The workspace queue does not define this priority.", "Add the priority to Queue.Priorities with config.apply first.")
		}
	}
	return nil
}

func validSeconds(value int) bool { return value >= 0 && int64(value) <= int64((1<<63-1)/time.Second) }

// Validate the complete configuration on every path, including Hybrid and rollback.
// A provider name with attached credentials must keep its registered endpoint.
// An error locates the first problem inside the settings document. It never
// names a credential that the document does not name.
func validateSettings(cfg settings, sp *space, ws string) error {
	if ws == "" {
		return errInvalid
	}
	if err := cfg.Queue.Validate(); err != nil {
		return schema.At(errInvalid, "/Queue", err)
	}
	if err := validPolicy(cfg.Policy, cfg.Queue); err != nil {
		return schema.At(errInvalid, "/Policy", err)
	}
	if cfg.Policy.Key != "" || cfg.Policy.Customer != "" {
		return invalid("/Policy", "The workspace policy cannot select a key or a customer.", "Put this policy in Keys or Customers.")
	}
	for _, item := range []struct {
		name  string
		value int
	}{{"TimeoutSeconds", cfg.TimeoutSeconds}, {"FirstSeconds", cfg.FirstSeconds}, {"IdleSeconds", cfg.IdleSeconds}, {"CacheSeconds", cfg.CacheSeconds}, {"ResourceSeconds", cfg.ResourceSeconds}} {
		if !validSeconds(item.value) {
			return invalid(schema.Path(item.name), "This value must be zero or a positive number of seconds.", "")
		}
	}
	switch {
	case cfg.StoreResults != (cfg.CacheSeconds > 0):
		return invalid("/StoreResults", "StoreResults and a positive CacheSeconds must be set together.", "")
	case cfg.ShadowPercent < 0 || cfg.ShadowPercent > 100:
		return invalid("/ShadowPercent", "This number must be from 0 to 100.", "")
	case (cfg.ShadowPercent > 0) != (cfg.ShadowAlias != ""):
		return invalid("/ShadowPercent", "ShadowAlias and a positive ShadowPercent must be set together.", "")
	}
	for _, item := range []struct{ field, alias string }{{"/DefaultAlias", cfg.DefaultAlias}, {"/ShadowAlias", cfg.ShadowAlias}} {
		if _, ok := cfg.Aliases[item.alias]; item.alias != "" && !ok {
			return invalid(item.field, "This alias does not exist in the settings.", "")
		}
	}
	h := cfg.Health
	for _, item := range []struct {
		name  string
		value int64
	}{{"Failures", int64(h.Failures)}, {"Recoveries", int64(h.Recoveries)}, {"ProbeInterval", int64(h.ProbeInterval)}, {"KeyCooldown", int64(h.KeyCooldown)}} {
		if item.value < 0 {
			return invalid("/Health"+schema.Path(item.name), "This number must not be negative.", "")
		}
	}
	for _, k := range slices.Sorted(maps.Keys(cfg.Providers)) {
		p, path := cfg.Providers[k], schema.Path("Providers", k)
		if err := validProvider(p); err != nil {
			return schema.At(errInvalid, path, err)
		}
		if p.Name != k {
			return invalid(path+"/Name", mismatchedName, "")
		}
	}
	for _, name := range slices.Sorted(maps.Keys(sp.Credentials)) {
		c := sp.Credentials[name]
		for _, provider := range c.providers() {
			if provider == "" {
				continue // Hybrid validation infers an account without its provider.
			}
			p, ok := cfg.Providers[provider]
			if !ok || p.Mock {
				return invalid("/Providers", "A saved credential needs a provider that these settings remove or change to Mock.", "Keep the provider, or revoke its credentials with credential.revoke first.")
			}
			if sp.Config.Providers[provider].BaseURL != p.BaseURL {
				return invalid(schema.Path("Providers", provider, "BaseURL"), "The base URL cannot change while credentials use this provider.", "Revoke its credentials with credential.revoke first, or add a provider with a new name.")
			}
		}
	}
	if err := validPools(cfg, sp); err != nil {
		return err
	}
	for _, k := range slices.Sorted(maps.Keys(cfg.Keys)) {
		p, path := cfg.Keys[k], schema.Path("Keys", k)
		switch {
		case !settingName(k):
			return invalid(path, invalidName, "")
		case p.Key != "" && p.Key != k:
			return invalid(path+"/Key", mismatchedName, "")
		case p.Customer != "":
			return invalid(path+"/Customer", "A key policy cannot select a customer.", "")
		}
		if err := validPolicy(p, cfg.Queue); err != nil {
			return schema.At(errInvalid, path, err)
		}
	}
	for _, k := range slices.Sorted(maps.Keys(cfg.Customers)) {
		p, path := cfg.Customers[k], schema.Path("Customers", k)
		switch {
		case !settingName(k):
			return invalid(path, invalidName, "")
		case p.Customer != "" && p.Customer != k:
			return invalid(path+"/Customer", mismatchedName, "")
		case p.Key != "":
			return invalid(path+"/Key", "A customer policy cannot select a key.", "")
		}
		if err := validPolicy(p, cfg.Queue); err != nil {
			return schema.At(errInvalid, path, err)
		}
	}
	for _, k := range slices.Sorted(maps.Keys(cfg.Aliases)) {
		if err := validAlias(cfg, sp, ws, k); err != nil {
			return schema.At(errInvalid, schema.Path("Aliases", k), err)
		}
	}
	return nil
}

const mismatchedName = "This value must match the name of the entry that contains it."

// validAlias locates a problem inside the alias settings.
func validAlias(cfg settings, sp *space, ws, name string) error {
	a := cfg.Aliases[name]
	if !settingName(a.Name) {
		return invalid("/Name", invalidName, "")
	}
	if name != a.Name {
		return invalid("/Name", mismatchedName, "")
	}
	check := routing.Alias{Workspace: ws, Name: name, Rules: a.Rules, Strategy: a.Strategy, LocalOnly: a.LocalOnly}
	for i, r := range a.Routes {
		path := schema.Path("Routes", i)
		if r.Pool != "" {
			if err := validPoolRoute(cfg, a, r); err != nil {
				return schema.At(errInvalid, path, err)
			}
		}
		p, ok := cfg.Providers[r.Provider]
		switch {
		case r.Pool == "" && r.Provider == "":
			return invalid(path+"/Provider", "A route needs a provider.", "Call provider.list to see the configured providers.")
		case r.Pool == "" && !ok:
			return invalid(path+"/Provider", "This provider does not exist in the workspace.", "Call provider.list to see the configured providers, or add one with provider.set.")
		case !settingName(r.Model):
			return invalid(path+"/Model", invalidName, "Use the exact model ID of the provider.")
		case !validSeconds(r.TimeoutSeconds):
			return invalid(path+"/TimeoutSeconds", "This value must be zero or a positive number of seconds.", "")
		case p.RequiresKey && r.Key == "":
			return invalid(path+"/Key", "This provider needs a credential.", "Call credential.list to see the registered credentials, or add one with credential.set.")
		case a.LocalOnly && !p.Local && !p.Mock:
			return invalid(path+"/Provider", "A LocalOnly alias accepts only self-hosted (Local) or Mock providers.", "")
		case r.Key != "" && !sp.Credentials[r.Key].serves(p.Name):
			return invalid(path+"/Key", "This credential does not exist for the provider of the route.", "Call credential.list to see the registered credentials, or add one with credential.set.")
		}
		if err := r.Price.Validate(); err != nil {
			return schema.At(errInvalid, path, err)
		}
		if r.Pool != "" {
			check.Candidates = append(check.Candidates, r.placeholder())
			continue
		}
		check.Candidates = append(check.Candidates, routing.Candidate{Provider: p.Name, Mock: p.Mock, Key: r.Key, Model: r.Model, Version: r.Version, Priority: r.Priority, KeyPriority: r.KeyPriority, Weight: r.Weight, Context: r.Context, RetentionDays: r.RetentionDays})
	}
	return check.Validate()
}

// settingsProblem translates a problem in the complete settings to the input
// of an action that changes one entry. base is the path of that entry.
func settingsProblem(action, base string, visible bool, err error) error {
	var e *schema.Error
	if !errors.As(err, &e) {
		return err
	}
	if field, ok := strings.CutPrefix(e.Field, base); ok && base != "" && (field == "" || field[0] == '/') {
		return invalid(field, e.Message, e.Hint)
	}
	if action == "provider.delete" {
		return invalid("/Name", "A credential or an alias still uses this provider.", "Revoke its credentials with credential.revoke, and change or delete its aliases first.")
	}
	if action == "pool.delete" {
		return invalid("/Name", "An alias still uses this pool.", "Change or delete the aliases with a route to it first.")
	}
	hint := "Check the credentials, aliases and policies that use this entry."
	if visible {
		hint = "Check " + e.Field + " in the result of config.get. " + e.Message
	}
	return invalid("", "This change conflicts with another setting of the workspace.", hint)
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
	Endpoints                           []string `json:",omitempty"`
	// Owner is the person whose account this is. Only their keys can use it.
	Owner      string     `json:",omitempty"`
	AttestedAt *time.Time `json:",omitempty"`
}

func masked(c credential) credentialInfo {
	info := credentialInfo{Name: c.Name, Provider: c.Provider, Account: c.Account, QuotaGroup: c.QuotaGroup, Users: c.Users, Keys: c.Keys, Models: c.Models, Limits: c.Limits, Status: c.Status, Endpoints: c.Endpoints, Owner: c.Owner}
	if c.Attestation != nil {
		info.AttestedAt = &c.Attestation.At
	}
	return info
}

type credentialInput struct {
	Name, Provider, Secret, Ref string
	Account, QuotaGroup         *string
	Users, Keys, Models         *[]string
	Limits                      *ledger.Limits
	Endpoints                   *[]string
	Owner                       string
	OwnAccount                  *bool
	Plan                        *plans.Plan
	ExpiresAt                   *time.Time
}

// planOnly reports an input that changes only the plan data of an account. It
// needs no secret, because it grants nothing.
func (in credentialInput) planOnly() bool {
	name, provider := in.Name, in.Provider
	return in.Secret == "" && in.Ref == "" && (in.Plan != nil || in.ExpiresAt != nil) &&
		reflect.DeepEqual(in, credentialInput{Name: name, Provider: provider, Plan: in.Plan, ExpiresAt: in.ExpiresAt})
}

func (g *gateway) register(s *state, sp *space, actor, ws string, raw json.RawMessage, now time.Time) (*credentialInfo, error) {
	var in credentialInput
	if err := decode(raw, &in); err != nil {
		return nil, err
	}
	if !settingName(in.Name) {
		return nil, invalid("/Name", invalidName, "")
	}
	p, ok := sp.Config.Providers[in.Provider]
	if !ok {
		return nil, invalid("/Provider", "This provider does not exist in the workspace.", "Call provider.list to see the configured providers, or add one with provider.set.")
	}
	if p.Mock {
		return nil, invalid("/Provider", "A Mock provider does not use credentials.", "")
	}
	c, exists := sp.Credentials[in.Name]
	if exists && c.Provider == in.Provider && in.planOnly() {
		if c.Owner == "" || c.Owner != s.Identity.Person(actor) {
			return nil, schema.New(errDenied, "/Name", "Only the owner of this account can change its plan.", "")
		}
		if err := c.setPlan(sp.Config, in.Plan, in.ExpiresAt, now); err != nil {
			return nil, err
		}
		sp.Credentials[in.Name] = c
		info := masked(c)
		return &info, nil
	}
	before := c.Owner
	previous := c.candidate(ws)
	if err := s.claimOwner(&c, exists, actor, in.Owner, in.OwnAccount, now); err != nil {
		return nil, err
	}
	if exists && c.Provider != in.Provider {
		return nil, invalid("/Provider", "This credential name belongs to a different provider.", "Use a new name, or the provider of the existing credential.")
	}
	c.Name, c.Provider = in.Name, in.Provider
	// A rotation that supplies just a new secret retains all previous restrictions.
	if in.Account != nil {
		if !settingName(*in.Account) {
			return nil, invalid("/Account", invalidName, "")
		}
		if exists && c.Account != *in.Account {
			return nil, invalid("/Account", "The account of an existing credential cannot change.", "Omit Account, or use a new credential name.")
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
	if err := c.Limits.Validate(); err != nil {
		return nil, schema.At(errInvalid, "/Limits", err)
	}
	if in.Endpoints != nil {
		c.Endpoints = *in.Endpoints
	}
	if err := validEndpoints(sp.Config, c); err != nil {
		return nil, err
	}
	if !exists || c.Owner != before {
		c.Registered, c.LastUsed, c.Starts, c.Plan = now, time.Time{}, nil, nil
	}
	// The expiry and the last vendor report belong to the replaced secret.
	c.ExpiresAt, c.Usage = time.Time{}, planUsage{}
	if err := c.setPlan(sp.Config, in.Plan, in.ExpiresAt, now); err != nil {
		return nil, err
	}
	// validEndpoints keeps every other provider of the credential on this origin.
	value, err := secrets.Seal(g.key, ws, in.Name, p.BaseURL, in.Secret, in.Ref)
	switch {
	case err == nil:
	case errors.Is(err, secrets.ErrOriginMissing):
		return nil, schema.New(err, "/Ref", "This secret reference has no approved origin.", "Ask the operator to add Origin, the origin of the provider's base URL, to the SECRET_STORES entry on the gateway host.")
	case errors.Is(err, secrets.ErrOriginMismatch):
		return nil, schema.New(err, "/Ref", "This secret reference is not approved for the origin of this provider.", "Use a provider on the Origin of the SECRET_STORES entry, or ask the operator for an entry that approves this origin.")
	case (in.Secret == "") == (in.Ref == ""):
		return nil, schema.New(err, "/Secret", "Set exactly one of Secret and Ref.", "Secret holds the provider key. Ref names an entry of SECRET_STORES on the gateway host.")
	case in.Ref != "":
		return nil, schema.New(err, "/Ref", "This secret reference is not configured for the workspace.", "Use the Ref of a SECRET_STORES entry for this workspace with the purpose provider.")
	default:
		return nil, schema.New(err, "/Secret", "The secret must be one line of 1 to 65536 bytes without surrounding spaces.", "")
	}
	c.Value, c.Revision, c.Status = value, newID(), secrets.Status{Mask: "********"}
	if in.Secret != "" {
		c.Status.Record(now, nil)
	}
	if sp.Credentials == nil {
		sp.Credentials = map[string]credential{}
	}
	sp.Credentials[in.Name] = c
	sp.Epoch++
	s.Privacy.Invalidate(ws)
	if !usesFit(sp.Config, c) {
		return nil, invalid("/Name", "A route or a pool uses this credential, and the new settings do not permit that.", "Keep OwnAccount and Endpoints, or change the pool and the aliases first.")
	}
	if exists {
		s.Routing.ReplaceCredential(previous, now)
	}
	s.Routing.ReplaceCredential(c.candidate(ws), now)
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
// A pool keeps its other accounts and its routes, also when it becomes empty.
func revokeRoutes(cfg *settings, key string) {
	removeRoutes(cfg, func(r route) bool { return r.Key == key })
	removePoolMember(cfg, key)
}

func removeRoutes(cfg *settings, remove func(route) bool) {
	for name, a := range cfg.Aliases {
		routes := slices.DeleteFunc(slices.Clone(a.Routes), remove)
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

type policyQuery struct{ Key, Customer string }

func effectivePolicy(s *state, cfg settings, ws string, raw json.RawMessage) (any, error) {
	var in policyQuery
	if err := decode(raw, &in); err != nil {
		return nil, err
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

type nameInput struct{ Name string }

type providerInput struct {
	provider
	CreateOnly bool
}

func (g *gateway) configure(s *state, actor, ws, action string, raw json.RawMessage, now time.Time) (any, error) {
	if ws == "" || actor == "" {
		return nil, errDenied
	}
	sp := s.space(ws)
	before := sp.Config
	cfg := before
	var target nameInput
	var result any
	// The path of the entry that the action changes, inside the settings.
	var base string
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
		v, err := g.register(s, sp, actor, ws, raw, now)
		if err != nil {
			return nil, err
		}
		return *v, nil
	case "credential.revoke":
		if err := decode(raw, &target); err != nil {
			return nil, err
		}
		if sp.Credentials[target.Name].Name == "" {
			return nil, invalid("/Name", "This credential does not exist in the workspace.", "Call credential.list to see the registered credentials.")
		}
		cfg.Aliases, cfg.Pools = copySettings(cfg.Aliases), maps.Clone(cfg.Pools)
		revokeRoutes(&cfg, target.Name)
	case "provider.set":
		var input providerInput
		if err := decode(raw, &input); err != nil {
			return nil, err
		}
		p := input.provider
		if _, exists := cfg.Providers[p.Name]; exists && input.CreateOnly {
			return nil, schema.New(errProviderExists, "/Name", "A provider with this name already exists.", "Use a new name, or omit CreateOnly to replace the provider.")
		}
		base = schema.Path("Providers", p.Name)
		cfg.Providers = copySettings(cfg.Providers)
		cfg.Providers[p.Name] = p
		result = p
	case "provider.delete":
		if err := decode(raw, &target); err != nil {
			return nil, err
		}
		if cfg.Providers[target.Name].Name == "" {
			return nil, invalid("/Name", "This provider does not exist in the workspace.", "Call provider.list to see the configured providers.")
		}
		cfg.Providers = maps.Clone(cfg.Providers)
		delete(cfg.Providers, target.Name)
	case "alias.set":
		var a alias
		if err := decode(raw, &a); err != nil {
			return nil, err
		}
		base = schema.Path("Aliases", a.Name)
		cfg.Aliases = copySettings(cfg.Aliases)
		cfg.Aliases[a.Name] = a
		result = a
	case "alias.delete":
		if err := decode(raw, &target); err != nil {
			return nil, err
		}
		if cfg.Aliases[target.Name].Name == "" {
			return nil, invalid("/Name", "This alias does not exist in the workspace.", "Call alias.list to see the configured aliases.")
		}
		cfg.Aliases = maps.Clone(cfg.Aliases)
		disableAlias(&cfg, target.Name)
	case "pool.list":
		return s.poolList(ws, now), nil
	case "pool.set":
		next, p, err := s.setPool(cfg, actor, raw)
		if err != nil {
			return nil, err
		}
		cfg, result, base = next, p, schema.Path("Pools", p.Name)
	case "pool.delete":
		if err := decode(raw, &target); err != nil {
			return nil, err
		}
		if _, exists := cfg.Pools[target.Name]; !exists {
			return nil, invalid("/Name", "This pool does not exist in the workspace.", "Call pool.list to see the pools.")
		}
		cfg.Pools = maps.Clone(cfg.Pools)
		delete(cfg.Pools, target.Name)
	case "account.connect":
		next, connected, err := g.connectAccount(s, actor, ws, raw, now)
		if err != nil {
			return nil, err
		}
		cfg, result = next, connected
	case "policy.set":
		var p policy
		if err := decode(raw, &p); err != nil {
			return nil, err
		}
		switch {
		case p.Key != "":
			if k := s.Keys.Keys[p.Key]; k == nil || k.Workspace != ws {
				return nil, errDenied
			}
			cfg.Keys = copySettings(cfg.Keys)
			cfg.Keys[p.Key] = p
			base = schema.Path("Keys", p.Key)
		case p.Customer != "":
			cfg.Customers = copySettings(cfg.Customers)
			cfg.Customers[p.Customer] = p
			base = schema.Path("Customers", p.Customer)
		default:
			cfg.Policy = p
			base = "/Policy"
		}
		result = p
	default:
		current, err := json.Marshal(cfg)
		if err != nil {
			return nil, errInvalid
		}
		var next settings
		var denied error
		check := func(doc json.RawMessage) error {
			if err := decode(doc, &next); err != nil {
				return schema.At(config.ErrInvalid, "", err)
			}
			if denied = g.approvedSettings(next); denied != nil {
				return denied
			}
			if err := foreignPool(cfg, next, s.Identity.Person(actor)); err != nil {
				return err
			}
			return validateSettings(next, sp, ws)
		}
		preview, doc, err := sp.Revisions.Execute(ws, actor, action, raw, now, current, check)
		if denied != nil {
			// Revisions report each refused document as an invalid input. Keep the
			// location and restore the denial.
			if action == "config.rollback" {
				return nil, schema.New(errDenied, "/Version", "This deployment does not accept a provider or the probe interval of this revision.", "Apply a corrected document with config.apply.")
			}
			return nil, schema.At(errDenied, "", err)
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
		return nil, settingsProblem(action, base, s.Identity.Authorize(actor, ws, identity.View), err)
	}
	if action == "credential.revoke" {
		delete(sp.Credentials, target.Name)
	}
	s.commitSettings(ws, before, cfg)
	g.adoptModels(s, ws)
	if action == "provider.set" {
		delete(sp.Cursors, result.(provider).Name)
	}
	if result == nil {
		result = true
	}
	return result, nil
}

// commitSettings keeps the catalog and the provider registry in the same
// transaction. Call it after validating the whole settings change.
func (s *state) commitSettings(ws string, before, cfg settings) {
	for name, old := range before.Providers {
		if next, ok := cfg.Providers[name]; !ok || next.BaseURL != old.BaseURL {
			s.Catalog.ResetProvider(ws, name)
		}
	}
	for name := range cfg.Providers {
		if _, ok := before.Providers[name]; !ok {
			s.Catalog.ResetProvider(ws, name)
		}
	}
	sp := s.space(ws)
	sp.Config = cfg
	sp.Epoch++
	s.Privacy.Invalidate(ws)
}
