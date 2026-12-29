// SPDX-License-Identifier: Apache-2.0

package gateway

import (
	"cmp"
	"encoding/json"
	"maps"
	"reflect"
	"slices"
	"time"

	"github.com/delinoio/mono/oss-servers/gateway/identity"
	"github.com/delinoio/mono/oss-servers/gateway/keys"
	"github.com/delinoio/mono/oss-servers/gateway/routing"
	"github.com/delinoio/mono/oss-servers/gateway/schema"
)

// poolStrategy selects the account that serves a new session.
type poolStrategy string

const (
	// resetSoonest prefers the account whose plan window with remaining
	// allowance resets first. Without plan data it is the same as balanced.
	resetSoonest poolStrategy = "reset_soonest"
	balanced     poolStrategy = "balanced"
	ordered      poolStrategy = "ordered"
)

func (poolStrategy) EnumValues() []string { return schema.Names(resetSoonest, balanced, ordered) }

// pool joins the accounts of one person. A route that names a pool reaches
// every account in it, so a new account needs no route of its own.
type pool struct {
	Name     string
	Owner    string
	Strategy poolStrategy `json:",omitempty"`
	Members  []poolMember
	// Models lists the upstream IDs of a model when vendors name it differently.
	// An account serves the first ID that its provider offers.
	Models map[string][]string `json:",omitempty"`
}

type poolMember struct {
	Key  string // The name of the credential.
	Tier int    `json:",omitempty"`
}

const (
	// MaxPoolMembers is the largest number of accounts in a pool.
	MaxPoolMembers = 64
	maxPoolModels  = 256
	maxModelIDs    = 16
	maxPoolTier    = 100
)

const (
	reasonPoolOwner  = "pool_owner_denied"
	reasonPoolEmpty  = "pool_without_accounts"
	reasonNotOffered = "model_not_offered"
)

func (p pool) ids(model string) []string {
	if ids := p.Models[model]; len(ids) > 0 {
		return ids
	}
	return []string{model}
}

func validTier(path string, tier int) error {
	if tier < 0 || tier > maxPoolTier {
		return invalid(path, "The tier must be from 0 to 100.", "")
	}
	return nil
}

// validPool locates a problem inside the pool settings. The same check runs for
// pool.set, a complete document, a restore and a Hybrid publication.
func validPool(sp *space, p pool) error {
	switch {
	case !settingName(p.Name):
		return invalid("/Name", invalidName, "")
	case !settingName(p.Owner):
		return invalid("/Owner", "A pool needs the ID of the person who owns its accounts.", "Create the pool with pool.set. The owner is then the caller.")
	case p.Strategy != "" && !slices.Contains(p.Strategy.EnumValues(), string(p.Strategy)):
		return schema.OneOf(errInvalid, "/Strategy", p.Strategy)
	case len(p.Members) > MaxPoolMembers:
		return invalid("/Members", "A pool can have at most 64 accounts.", "")
	case len(p.Models) > maxPoolModels:
		return invalid("/Models", "A pool can map at most 256 models.", "")
	}
	for i, m := range p.Members {
		path := schema.Path("Members", i)
		c, ok := sp.Credentials[m.Key]
		switch {
		case !ok || c.Owner != p.Owner:
			// Do not state whether the name belongs to another person.
			return invalid(path+"/Key", "This is not an account of the pool's owner.", "Register your own account with account.connect, or with credential.set and OwnAccount set to true.")
		case slices.ContainsFunc(p.Members[:i], func(other poolMember) bool { return other.Key == m.Key }):
			return invalid(path+"/Key", "A pool can contain an account only once.", "")
		}
		if err := validTier(path+"/Tier", m.Tier); err != nil {
			return err
		}
	}
	for _, model := range slices.Sorted(maps.Keys(p.Models)) {
		path, ids := schema.Path("Models", model), p.Models[model]
		if !settingName(model) || len(ids) == 0 || len(ids) > maxModelIDs {
			return invalid(path, "Map each model name to 1 to 16 upstream model IDs.", "")
		}
		for i, id := range ids {
			if !settingName(id) || slices.Contains(ids[:i], id) {
				return invalid(path+schema.Path(i), "Each upstream model ID must be different and must have 1 to 512 bytes.", "")
			}
		}
	}
	return nil
}

func validPools(cfg settings, sp *space) error {
	for _, name := range slices.Sorted(maps.Keys(cfg.Pools)) {
		p, path := cfg.Pools[name], schema.Path("Pools", name)
		if p.Name != name {
			return invalid(path+"/Name", mismatchedName, "")
		}
		if err := validPool(sp, p); err != nil {
			return schema.At(errInvalid, path, err)
		}
	}
	return nil
}

// validPoolRoute checks a route that names a pool. Facts and preferences that
// belong to one provider or key cannot apply to accounts that join later.
func validPoolRoute(cfg settings, a alias, r route) error {
	if _, ok := cfg.Pools[r.Pool]; !ok {
		return invalid("/Pool", "This pool does not exist in the workspace.", "Call pool.list to see the pools, or create one with pool.set.")
	}
	if a.LocalOnly {
		return invalid("/Pool", "A LocalOnly alias cannot use a pool.", "Name the self-hosted provider in the route.")
	}
	for _, item := range []struct {
		name string
		set  bool
	}{
		{"Provider", r.Provider != ""}, {"Key", r.Key != ""}, {"Version", r.Version != ""}, {"Region", r.Region != ""},
		{"RetentionDays", r.RetentionDays != nil}, {"KeyPriority", r.KeyPriority != 0}, {"Weight", r.Weight != 0},
	} {
		if item.set {
			return invalid(schema.Path(item.name), "A route to a pool cannot set this field.", "The pool selects the account. Use the Strategy and the Tier of the pool to order its accounts.")
		}
	}
	return nil
}

// placeholder stands for a pool route in the alias validation. A provider name
// never contains a slash.
func (r route) placeholder() routing.Candidate {
	return routing.Candidate{Provider: "/" + r.Pool, Model: r.Model, Priority: r.Priority, Context: r.Context}
}

// foreignPool finds a pool that a document adds, changes or replaces for another
// person. Removing one is not a change of its accounts, so an administrator can
// do it.
func foreignPool(current, next settings, person string) error {
	for _, name := range slices.Sorted(maps.Keys(next.Pools)) {
		p := next.Pools[name]
		previous, exists := current.Pools[name]
		if (p.Owner != person || exists && previous.Owner != person) && !reflect.DeepEqual(p, previous) {
			return invalid(schema.Path("Pools", name), "Only the owner of a pool can create or change it.", "Copy the current pool from config.get, or remove it.")
		}
	}
	return nil
}

// keepForeignPools gives the pools of other people their current state, because
// nobody can correct an archive. A pool that its owner or an administrator
// removed after the capture does not return, and its routes go with it.
func keepForeignPools(current settings, next *settings, person string) {
	for name, p := range next.Pools {
		if _, exists := current.Pools[name]; p.Owner != person && !exists {
			delete(next.Pools, name)
			removeRoutes(next, func(r route) bool { return r.Pool == name })
		}
	}
	for name, p := range current.Pools {
		if archived, exists := next.Pools[name]; p.Owner != person || exists && archived.Owner != person {
			if next.Pools == nil {
				next.Pools = map[string]pool{}
			}
			next.Pools[name] = p
		}
	}
}

func removePoolMember(cfg *settings, key string) {
	for name, p := range cfg.Pools {
		members := slices.DeleteFunc(slices.Clone(p.Members), func(m poolMember) bool { return m.Key == key })
		if len(members) != len(p.Members) {
			p.Members = members
			cfg.Pools[name] = p
		}
	}
}

// dropStrangePools removes the pools of people without access to a workspace and
// the routes to them. An archive of a different workspace can contain them.
func (s *state) dropStrangePools(cfg *settings, ws string) {
	for name, p := range cfg.Pools {
		if !s.Identity.Authorize(p.Owner, ws, identity.Use) {
			delete(cfg.Pools, name)
			removeRoutes(cfg, func(r route) bool { return r.Pool == name })
		}
	}
}

// target is one account of a pool with the provider and the upstream model that
// serve a route.
type target struct {
	member poolMember
	route  route
}

// targets resolves a pool route from the current accounts and model catalog.
// Each account appears once for each of its providers that offers the model.
// It does not check who can use the accounts.
func (s *state) targets(ws string, sp *space, r route, now time.Time) []target {
	p := sp.Config.Pools[r.Pool]
	var out []target
	for _, m := range p.Members {
		c, ok := sp.Credentials[m.Key]
		if !ok || c.Owner == "" || c.Owner != p.Owner {
			continue
		}
		for _, name := range c.providers() {
			if id := s.offered(ws, name, p.ids(r.Model), now); id != "" {
				resolved := r
				resolved.Provider, resolved.Key, resolved.Model = name, m.Key, id
				out = append(out, target{m, resolved})
			}
		}
	}
	return out
}

// adoptPoolModel stores the models.dev facts of every model that a pool route
// can resolve to. It reports whether the catalog changed.
func (s *state) adoptPoolModel(ws string, sp *space, r route) bool {
	p, changed := sp.Config.Pools[r.Pool], false
	for _, m := range p.Members {
		if c, ok := sp.Credentials[m.Key]; ok {
			for _, name := range c.providers() {
				for _, id := range p.ids(r.Model) {
					changed = s.Catalog.Adopt(ws, name, id) || changed
				}
			}
		}
	}
	return changed
}

// offered returns the first ID that the provider's catalog lists. A current
// entry wins over one that the provider retired or removed from its index.
func (s *state) offered(ws, provider string, ids []string, now time.Time) string {
	gone := ""
	for _, id := range ids {
		if !s.Catalog.Offers(ws, provider, id) {
			continue
		}
		if m, _ := s.Catalog.Lookup(ws, provider, id); !m.Stale && (m.RetiresAt == nil || now.Before(*m.RetiresAt)) {
			return id
		}
		gone = cmp.Or(gone, id)
	}
	return gone
}

// resolvedRoutes replaces each pool route with the routes to its accounts, for
// health probes and reports. Only plan authorizes a request.
func (s *state) resolvedRoutes(ws string, sp *space, routes []route, now time.Time) []route {
	if !slices.ContainsFunc(routes, func(r route) bool { return r.Pool != "" }) {
		return routes
	}
	var out []route
	for _, r := range routes {
		if r.Pool == "" {
			out = append(out, r)
			continue
		}
		for _, t := range s.targets(ws, sp, r, now) {
			out = append(out, t.route)
		}
	}
	return out
}

// choice explains the order of the accounts that a pool offers to a request.
type choice struct {
	Pool, Model string
	Strategy    poolStrategy
	Accounts    []accountChoice
	owner       string
}

type choiceReason string

const (
	chosenListed choiceReason = "listed_order"
	chosenRecent choiceReason = "least_recently_used"
	chosenReset  choiceReason = "reset_soonest"
	chosenSpent  choiceReason = "allowance_used"
)

type accountChoice struct {
	Key, Provider, Model string
	Tier                 int
	Reason               choiceReason `json:",omitempty"`
	LastUsed             time.Time    `json:",omitzero"`
	// ResetsAt is the soonest reset of a window with allowance.
	ResetsAt *time.Time `json:",omitempty"`
	Spent    bool       `json:",omitempty"`
}

// planned is a route with its place in the alias. An ordinary route keeps its
// zero place unless a pool comes before it.
type planned struct {
	route
	routing.Pooled
}

// planRoutes resolves the routes of an alias for one request. Each pool route
// has its own slot, so routes before and after it keep their listed order.
func (s *state) planRoutes(ws string, sp *space, a alias, access keys.Access, op string, now time.Time) ([]planned, []choice, []routing.Denial) {
	var out []planned
	var choices []choice
	var denied []routing.Denial
	slot := 0
	for _, r := range a.Routes {
		if r.Pool == "" {
			out = append(out, planned{r, routing.Pooled{Slot: slot}})
			continue
		}
		slot++
		routes, c, d := s.planPool(ws, sp, r, access, op, now)
		for i := range routes {
			routes[i].Slot = slot
		}
		out, denied = append(out, routes...), append(denied, d...)
		if len(c.Accounts) > 0 {
			choices = append(choices, c)
		}
		slot++
	}
	return out, choices, denied
}

// planPool returns the routes to the accounts of a pool in the order of its
// strategy. Each account has one route for each of its providers, next to each
// other. A grant, a limit, the health or the admission can exclude one provider
// and permit another, and only the later steps know all of these.
func (s *state) planPool(ws string, sp *space, r route, access keys.Access, op string, now time.Time) ([]planned, choice, []routing.Denial) {
	p := sp.Config.Pools[r.Pool]
	refuse := func(key, reason string) routing.Denial {
		return routing.Denial{Pool: r.Pool, Key: key, Model: r.Model, Reasons: []string{reason}}
	}
	if p.Owner == "" || s.Identity.Person(access.Owner) != p.Owner {
		// Another person learns only that the pool is not theirs.
		return nil, choice{}, []routing.Denial{refuse("", reasonPoolOwner)}
	}
	if len(p.Members) == 0 {
		return nil, choice{}, []routing.Denial{refuse("", reasonPoolEmpty)}
	}
	var denied []routing.Denial
	var usable []target
	endpoints := map[string][]target{}
	all := s.targets(ws, sp, r, now)
	for _, m := range p.Members {
		reason := reasonNotOffered
		for _, t := range all {
			if t.member.Key != m.Key {
				continue
			}
			if refused := operationDenial(sp.Config.Providers[t.route.Provider], op); refused != "" {
				reason = refused
				continue
			}
			endpoints[m.Key] = append(endpoints[m.Key], t)
		}
		if len(endpoints[m.Key]) == 0 {
			denied = append(denied, refuse(m.Key, reason))
			continue
		}
		usable = append(usable, endpoints[m.Key][0])
	}
	explained := choice{Pool: p.Name, Model: r.Model, Strategy: cmp.Or(p.Strategy, resetSoonest), owner: p.Owner}
	explained.Accounts = s.arrange(sp, explained.Strategy, usable, now)
	var out []planned
	for _, a := range explained.Accounts {
		for _, t := range endpoints[a.Key] {
			out = append(out, planned{t.route, routing.Pooled{Pool: p.Name, Tier: a.Tier, Requested: r.Model, Order: len(out)}})
		}
	}
	return out, explained, denied
}

// reaches reports whether a caller may use the account of an upstream resource
// through an alias. A pool can prefer another account now, and the own account
// can wait for a limit. Neither changes who may read the resource.
func (s *state) reaches(sp *space, access keys.Access, a alias, op, account string, p routing.Policy, now time.Time) bool {
	routes, _, _ := s.planRoutes(access.Workspace, sp, a, access, op, now)
	return slices.ContainsFunc(routes, func(r planned) bool {
		c := configuredCandidate(access.Workspace, sp, r.route)
		return c.ResourceAccount() == account && s.ownerDenial(access.Workspace, sp.Credentials[r.Key], access) == "" && c.WithinGrants(access.KeyID, access.Owner, p)
	})
}

// nameServing names the provider of each account that serves first. An account
// that cannot serve now keeps its first provider in the plan or in the pool.
func nameServing(choices []choice, routes []routing.Candidate) {
	for _, c := range choices {
		for i := range c.Accounts {
			a := &c.Accounts[i]
			of := func(r routing.Candidate) bool { return r.Pool == c.Pool && r.Requested == c.Model && r.Key == a.Key }
			at := slices.IndexFunc(routes, func(r routing.Candidate) bool { return of(r) && !r.Refused })
			if at < 0 {
				at = slices.IndexFunc(routes, of)
			}
			if at >= 0 {
				a.Provider, a.Model = routes[at].Provider, routes[at].Model
			}
		}
	}
}

// arrange orders the accounts for a request without a session. The router keeps
// a session on its account and skips the accounts that cannot serve.
func (s *state) arrange(sp *space, strategy poolStrategy, usable []target, now time.Time) []accountChoice {
	out := make([]accountChoice, len(usable))
	for i, t := range usable {
		out[i] = accountChoice{Key: t.member.Key, Provider: t.route.Provider, Model: t.route.Model, Tier: t.member.Tier, Reason: chosenRecent, LastUsed: sp.Credentials[t.member.Key].LastUsed}
		switch strategy {
		case ordered:
			out[i].Reason = chosenListed
		case resetSoonest:
			at, spent := sp.Credentials[t.member.Key].nextReset(now)
			out[i].ResetsAt, out[i].Spent = timeOrNil(at), spent
			if spent {
				out[i].Reason = chosenSpent
			} else if !at.IsZero() {
				out[i].Reason = chosenReset
			}
		}
	}
	slices.SortStableFunc(out, func(a, b accountChoice) int {
		if v := cmp.Compare(a.Tier, b.Tier); v != 0 || strategy == ordered {
			return v
		}
		return cmp.Or(compareResets(a, b), a.LastUsed.Compare(b.LastUsed))
	})
	return out
}

func operationDenial(p provider, op string) string {
	if p.Operations == nil && !p.Mock && op != "/v1/chat/completions" || p.Operations != nil && !slices.Contains(p.Operations, op) {
		return "unsupported:" + op
	}
	return ""
}

// poolAccount is the state of one account in pool.list.
type poolAccount struct {
	Key       string
	Tier      int
	Providers []string
	Available bool
	// Reason explains why an account is not available.
	Reason   string     `json:",omitempty"`
	RetryAt  *time.Time `json:",omitempty"`
	LastUsed *time.Time `json:",omitempty"`
}

type poolInfo struct {
	pool
	Accounts []poolAccount
	// Available counts the accounts that can serve a request now. RetryAt is the
	// soonest recovery while there is none.
	Available, Total int
	RetryAt          *time.Time `json:",omitempty"`
}

func timeOrNil(t time.Time) *time.Time {
	if t.IsZero() {
		return nil
	}
	return &t
}

// accountDenial explains why no request can use an account now. The time is
// zero when waiting does not help.
func (s *state) accountDenial(ws string, c credential, now time.Time) (string, time.Time) {
	candidate := c.candidate(ws)
	switch {
	case c.Owner != "" && !s.ownerActive(ws, c):
		return reasonOwnerAbsent, time.Time{}
	case c.unresolved(now):
		return "credential_unavailable", time.Time{}
	case s.Routing.Cooldown(candidate, now) != nil:
		reason := "cooldown"
		if b := s.Routing.Block(candidate, now); b != nil {
			reason = string(b.Reason)
		}
		return reason, s.Routing.Recovery(candidate, 0, now)
	}
	if at := s.Routing.Recovery(candidate, 0, now); !at.IsZero() {
		return "quota_exhausted", at
	}
	return "", time.Time{}
}

func (s *state) poolInfo(ws string, p pool, now time.Time) poolInfo {
	sp := s.space(ws)
	p.Strategy = cmp.Or(p.Strategy, resetSoonest)
	out := poolInfo{pool: p, Accounts: []poolAccount{}, Total: len(p.Members)}
	var soonest time.Time
	for _, m := range p.Members {
		c := sp.Credentials[m.Key]
		reason, at := s.accountDenial(ws, c, now)
		out.Accounts = append(out.Accounts, poolAccount{Key: m.Key, Tier: m.Tier, Providers: c.providers(), Available: reason == "", Reason: reason, RetryAt: timeOrNil(at), LastUsed: timeOrNil(c.LastUsed)})
		if reason == "" {
			out.Available++
		}
		soonest = routing.Sooner(soonest, at)
	}
	if out.Available == 0 {
		out.RetryAt = timeOrNil(soonest)
	}
	return out
}

func (s *state) poolList(ws string, now time.Time) []poolInfo {
	out := []poolInfo{}
	for _, p := range namedSettings(s.space(ws).Config.Pools) {
		out = append(out, s.poolInfo(ws, p, now))
	}
	return out
}

// setPool returns the settings with one pool of the caller.
func (s *state) setPool(cfg settings, actor string, raw json.RawMessage) (settings, pool, error) {
	var p pool
	if err := decode(raw, &p); err != nil {
		return cfg, p, err
	}
	person := s.Identity.Person(actor)
	if err := ownPool(cfg, p.Name, p.Owner, person); err != nil {
		return cfg, p, err
	}
	p.Owner = person
	cfg.Pools = copySettings(cfg.Pools)
	cfg.Pools[p.Name] = p
	return cfg, p, nil
}

func ownPool(cfg settings, name, owner, person string) error {
	if person == "" {
		return errDenied
	}
	if owner != "" && owner != person {
		return schema.New(errDenied, "/Owner", "You can create a pool only for your own accounts.", "Omit Owner. The pool then belongs to you.")
	}
	if current, exists := cfg.Pools[name]; exists && current.Owner != person {
		return schema.New(errDenied, "/Name", "This pool belongs to another person.", "Use a new name.")
	}
	return nil
}
