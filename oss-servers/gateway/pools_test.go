// SPDX-License-Identifier: Apache-2.0

package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/delinoio/mono/oss-servers/gateway/catalog"
	"github.com/delinoio/mono/oss-servers/gateway/config"
	"github.com/delinoio/mono/oss-servers/gateway/hybrid"
	"github.com/delinoio/mono/oss-servers/gateway/identity"
	"github.com/delinoio/mono/oss-servers/gateway/keys"
	"github.com/delinoio/mono/oss-servers/gateway/ledger"
	"github.com/delinoio/mono/oss-servers/gateway/metering"
	"github.com/delinoio/mono/oss-servers/gateway/native"
	"github.com/delinoio/mono/oss-servers/gateway/plans"
	"github.com/delinoio/mono/oss-servers/gateway/routing"
	"github.com/delinoio/mono/oss-servers/gateway/schema"
)

const (
	chatOp      = "/v1/chat/completions"
	messagesOp  = "/v1/messages"
	planBase    = "https://plan.example.org/openai"
	planMessage = "https://plan.example.org/anthropic"
)

// people is a workspace of alice with a second administrator and a member. Its
// two providers belong to one vendor.
type people struct {
	t                 *testing.T
	g                 *gateway
	s                 *state
	ws, team          string
	alice, bob, carol string
	now               time.Time
}

func newPeople(t *testing.T) *people {
	t.Helper()
	p := &people{t: t, g: &gateway{key: make([]byte, 32)}, s: &state{}, now: time.Now().UTC()}
	for _, person := range []struct {
		name string
		id   *string
	}{{"alice", &p.alice}, {"bob", &p.bob}, {"carol", &p.carol}} {
		id, err := addTestTeam(&p.s.Identity, testMember(person.name), p.now)
		if err != nil {
			t.Fatal(err)
		}
		// The local workspace fixture needs owners who can grant the admin role.
		p.s.Identity.Bindings[id][testMember(person.name).Organization] = identity.Owner
		*person.id = id
	}
	for id, w := range p.s.Identity.Workspaces {
		if p.s.Identity.Authorize(p.alice, id, identity.Manage) {
			p.ws, p.team = id, w.Team
		}
	}
	p.role(p.bob, identity.Owner)
	p.role(p.carol, identity.Member)
	p.must(p.alice, "provider.set", provider{Name: "plan", BaseURL: planBase, RequiresKey: true, Operations: []string{chatOp, "/v1/models"}})
	p.must(p.alice, "provider.set", provider{Name: "plan-messages", BaseURL: planMessage, RequiresKey: true, Operations: []string{messagesOp}})
	p.must(p.alice, "provider.set", provider{Name: "paid", BaseURL: "https://paid.example.org", RequiresKey: true, Operations: []string{chatOp}})
	for name, id := range map[string]string{"plan": "m", "plan-messages": "m", "paid": "vendor/m"} {
		p.sync(name, id)
	}
	return p
}

func (p *people) sync(provider string, ids ...string) {
	p.t.Helper()
	var updates []catalog.Update
	for _, id := range ids {
		updates = append(updates, catalog.Update{ID: id, Context: 100000, InputUSD: "0.000001", OutputUSD: "0.000001"})
	}
	if err := p.s.Catalog.Sync(p.ws, provider, updates, p.now); err != nil {
		p.t.Fatal(err)
	}
}

func (p *people) role(person string, role identity.Role) {
	p.s.Identity.Bindings[person][p.team] = role
}

// call runs one action like Execute: a failure discards every change.
func (p *people) call(actor, action string, in any) (any, error) {
	p.t.Helper()
	raw, err := json.Marshal(in)
	if err != nil {
		p.t.Fatal(err)
	}
	before, err := json.Marshal(p.s)
	if err != nil {
		p.t.Fatal(err)
	}
	p.now = p.now.Add(time.Millisecond)
	var prepared preparation
	if action == "backup.create" || action == "backup.restore" {
		prepared.archive = inlineArchiveKey(action, raw)
	}
	out, err := p.g.dispatchManagement(p.s, actor, p.ws, action, raw, prepared, p.now)
	if err != nil {
		*p.s = state{}
		if e := json.Unmarshal(before, p.s); e != nil {
			p.t.Fatal(e)
		}
	}
	return out, err
}

func (p *people) must(actor, action string, in any) any {
	p.t.Helper()
	out, err := p.call(actor, action, in)
	if err != nil {
		p.t.Fatalf("%s: %v %+v", action, err, located(err))
	}
	return out
}

func located(err error) schema.Error {
	var e *schema.Error
	if errors.As(err, &e) {
		return *e
	}
	return schema.Error{}
}

func (p *people) account(actor, name string, endpoints ...string) {
	p.t.Helper()
	p.must(actor, "credential.set", map[string]any{"Name": name, "Provider": "plan", "Secret": "secret-" + name, "OwnAccount": true, "Endpoints": endpoints})
}

func (p *people) paid(actor, name string) {
	p.t.Helper()
	p.must(actor, "credential.set", map[string]any{"Name": name, "Provider": "paid", "Secret": "secret-" + name, "OwnAccount": true})
}

func (p *people) alias(routes ...route) {
	p.t.Helper()
	p.must(p.alice, "alias.set", alias{Name: "coding", Routes: routes})
}

func (p *people) issue(actor, owner string) keys.Issued {
	p.t.Helper()
	return p.must(actor, "key.issue", map[string]string{"Owner": owner}).(keys.Issued)
}

func (p *people) planToken(token, op string, headers http.Header, skip ...routing.Candidate) (decision, error) {
	p.t.Helper()
	a, err := p.s.Keys.Authenticate(token, "", p.now)
	if err != nil {
		p.t.Fatal(err)
	}
	q := native.Request{Model: "coding", Operation: op, Body: []byte(`{"messages":[]}`), MaxTokens: 10}
	return plan(p.s, a, q, headers, "192.0.2.1", newID(), "", skip, p.now)
}

func names(d decision) []string {
	out := []string{}
	for _, c := range d.Plan.Routes {
		out = append(out, c.Key)
	}
	return out
}

func reasons(d decision) []string {
	var out []string
	for _, denial := range d.Plan.Denied {
		out = append(out, denial.Key+":"+strings.Join(denial.Reasons, ","))
	}
	slices.Sort(out)
	return out
}

func members(names ...string) []poolMember {
	var out []poolMember
	for _, name := range names {
		out = append(out, poolMember{Key: name})
	}
	return out
}

func TestOwnedAccountServesOnlyItsOwner(t *testing.T) {
	t.Parallel()
	p := newPeople(t)
	p.account(p.alice, "a")
	p.must(p.alice, "pool.set", pool{Name: "mine", Members: members("a")})
	service := func(person string) string {
		return p.must(person, "service.create", map[string]any{"Name": "agent", "Scope": p.ws, "Role": "admin", "Permissions": []string{"view", "use", "manage", "manage_keys"}}).(identity.IssuedService).ID
	}
	agent, stranger := service(p.alice), service(p.bob)
	rotated := p.issue(p.alice, "")
	rotated = p.must(p.bob, "key.rotate", map[string]string{"KeyID": rotated.KeyID}).(keys.Issued)
	parent := p.issue(p.alice, "")
	derive := func(actor string) keys.Issued {
		return p.must(actor, "key.derive", map[string]any{"KeyID": parent.KeyID, "ExpiresAt": p.now.Add(time.Hour)}).(keys.Issued)
	}
	legacy := p.issue(p.alice, "")
	p.s.Keys.Disclosed(legacy.KeyID, legacy.VersionID, "")
	for _, direct := range []bool{false, true} {
		r := route{Pool: "mine", Model: "m"}
		if direct {
			r = route{Provider: "plan", Key: "a", Model: "m"}
		}
		p.alias(r)
		for _, tc := range []struct {
			name  string
			key   keys.Issued
			allow bool
			// The pool answers another person without the name of an account.
			pooled, direct string
		}{
			{"owner", p.issue(p.alice, ""), true, "", ""},
			{"service of the owner", p.issue(agent, ""), true, "", ""},
			{"key that the owner's service issued", p.issue(agent, p.alice), true, "", ""},
			{"derived by the owner", derive(p.alice), true, "", ""},
			{"derived by the owner's service", derive(agent), true, "", ""},
			{"administrator", p.issue(p.bob, ""), false, reasonPoolOwner, reasonNotOwner},
			{"service of an administrator", p.issue(stranger, ""), false, reasonPoolOwner, reasonNotOwner},
			{"member", p.issue(p.alice, p.carol), false, reasonPoolOwner, reasonNotOwner},
			{"token of an administrator for the owner", p.issue(p.bob, p.alice), false, reasonKeyHolder, reasonKeyHolder},
			{"token of a strange service for the owner", p.issue(stranger, p.alice), false, reasonKeyHolder, reasonKeyHolder},
			{"rotated by an administrator", rotated, false, reasonKeyHolder, reasonKeyHolder},
			{"derived by an administrator", derive(p.bob), false, reasonKeyHolder, reasonKeyHolder},
			{"from an older release", legacy, false, reasonKeyHolder, reasonKeyHolder},
		} {
			d, err := p.planToken(tc.key.Token, chatOp, nil)
			if tc.allow {
				if err != nil || !slices.Equal(names(d), []string{"a"}) {
					t.Errorf("%s, direct %v: %v %v", tc.name, direct, err, reasons(d))
				}
				continue
			}
			want := "a:" + tc.pooled
			if tc.pooled == reasonPoolOwner {
				want = ":" + tc.pooled
			}
			if direct {
				want = "a:" + tc.direct
			}
			if !errors.Is(err, routing.ErrNoRoute) || !slices.Equal(reasons(d), []string{want}) {
				t.Errorf("%s, direct %v: %v %v", tc.name, direct, err, reasons(d))
			}
		}
	}
	// An administrator can still replace the token for the person, but the
	// person must take a new one before the account serves the key again.
	fresh := p.must(p.alice, "key.rotate", map[string]string{"KeyID": rotated.KeyID}).(keys.Issued)
	if _, err := p.planToken(fresh.Token, chatOp, nil); err != nil {
		t.Fatal(err)
	}
}

func TestOwnerLeavesOrRecovers(t *testing.T) {
	t.Parallel()
	p := newPeople(t)
	p.account(p.alice, "a")
	p.must(p.alice, "pool.set", pool{Name: "mine", Members: members("a")})
	p.alias(route{Pool: "mine", Model: "m"})
	key := p.issue(p.alice, "")
	k := p.s.space(p.ws).Credentials["a"]
	if !p.s.backgroundCredential(p.ws, k) || !p.s.canSync(p.ws, k, p.alice) || p.s.canSync(p.ws, k, p.bob) {
		t.Fatal("background use of an owned account")
	}
	org := p.s.Identity.Teams[p.team].Organization
	role := p.s.Identity.Bindings[p.alice][org]
	p.s.Identity.Bindings[p.alice][org] = identity.Viewer
	if d, err := p.planToken(key.Token, chatOp, nil); err == nil || !slices.Equal(reasons(d), []string{"a:" + reasonOwnerAbsent}) {
		t.Fatal("the account outlived the access of its owner", err, reasons(d))
	}
	if p.s.backgroundCredential(p.ws, k) || p.s.canSync(p.ws, k, p.alice) {
		t.Fatal("a scheduled request used the account of an absent owner")
	}
	p.s.Identity.Bindings[p.alice][org] = role

	// Somebody else started the recovery, so the account waits for the person.
	account := p.s.Identity.Accounts[p.alice]
	account.Recovered = p.now
	p.s.Identity.Accounts[p.alice] = account
	if d, err := p.planToken(key.Token, chatOp, nil); err == nil || !slices.Equal(reasons(d), []string{"a:" + reasonOwnerAbsent}) {
		t.Fatal("recovery kept the account in use", err, reasons(d))
	}
	in := map[string]any{"Name": "a", "Provider": "plan", "Secret": "other"}
	if _, err := p.call(p.alice, "credential.set", in); located(err).Field != "/OwnAccount" {
		t.Fatal("a rotation confirmed the account implicitly", err)
	}
	in["OwnAccount"] = true
	p.must(p.alice, "credential.set", in)
	if _, err := p.planToken(key.Token, chatOp, nil); err != nil {
		t.Fatal(err)
	}
}

func TestOwnedCredentialChanges(t *testing.T) {
	t.Parallel()
	p := newPeople(t)
	set := func(actor string, extra map[string]any) error {
		in := map[string]any{"Name": "a", "Provider": "plan", "Secret": "secret"}
		for k, v := range extra {
			in[k] = v
		}
		_, err := p.call(actor, "credential.set", in)
		return err
	}
	for _, tc := range []struct {
		extra map[string]any
		field string
	}{
		{map[string]any{"Owner": p.bob, "OwnAccount": true}, "/Owner"},
		{map[string]any{"Owner": p.alice}, "/OwnAccount"},
		{map[string]any{"Owner": p.alice, "OwnAccount": false}, "/OwnAccount"},
		{map[string]any{"OwnAccount": true, "Endpoints": []string{"paid"}}, "/Endpoints/0"},
		{map[string]any{"OwnAccount": true, "Endpoints": []string{"plan"}}, "/Endpoints/0"},
		{map[string]any{"OwnAccount": true, "Endpoints": []string{"absent"}}, "/Endpoints/0"},
	} {
		if err := set(p.alice, tc.extra); located(err).Field != tc.field {
			t.Errorf("%v: %v %+v", tc.extra, err, located(err))
		}
	}
	if err := set(p.alice, map[string]any{"Owner": p.alice, "OwnAccount": true}); err != nil {
		t.Fatal(err)
	}
	// Only the owner can replace the secret, also with a rotation.
	for _, extra := range []map[string]any{nil, {"OwnAccount": true}, {"OwnAccount": false}} {
		if err := set(p.bob, extra); !errors.Is(err, errDenied) {
			t.Fatal("another person changed the account", err)
		}
	}
	p.must(p.alice, "pool.set", pool{Name: "mine", Members: members("a")})
	if err := set(p.alice, map[string]any{"OwnAccount": false}); located(err).Field != "/Name" {
		t.Fatal("a pool kept a shared credential", err)
	}
	if err := set(p.alice, nil); err != nil {
		t.Fatal("rotation", err)
	}
	list := p.must(p.bob, "credential.list", struct{}{}).([]keyInfo)
	if len(list) != 1 || list[0].Owner != p.alice || list[0].AttestedAt == nil {
		t.Fatalf("%+v", list)
	}
	p.must(p.alice, "pool.set", pool{Name: "mine"})
	if err := set(p.alice, map[string]any{"OwnAccount": false}); err != nil {
		t.Fatal(err)
	}
	if c := p.s.space(p.ws).Credentials["a"]; c.Owner != "" || c.Attestation != nil {
		t.Fatalf("%+v", c)
	}
	if err := set(p.bob, map[string]any{"OwnAccount": true}); err != nil {
		t.Fatal("a shared credential with a new secret", err)
	}
	// An administrator can revoke the account of another person.
	p.must(p.alice, "credential.revoke", nameInput{"a"})
}

func TestPoolOwnershipOnEveryConfigurationPath(t *testing.T) {
	t.Parallel()
	p := newPeople(t)
	p.account(p.alice, "a")
	p.account(p.alice, "a2")
	p.account(p.bob, "b")
	p.must(p.alice, "credential.set", map[string]any{"Name": "shared", "Provider": "plan", "Secret": "secret"})
	for _, name := range []string{"b", "shared", "absent"} {
		if _, err := p.call(p.alice, "pool.set", pool{Name: "mine", Members: members("a", name)}); located(err).Field != "/Members/1/Key" {
			t.Errorf("%s: %v %+v", name, err, located(err))
		}
	}
	p.must(p.alice, "pool.set", pool{Name: "mine", Members: members("a", "a2")})
	p.alias(route{Pool: "mine", Model: "m"})
	for _, in := range []pool{{Name: "mine"}, {Name: "new", Owner: p.alice}} {
		if _, err := p.call(p.bob, "pool.set", in); !errors.Is(err, errDenied) {
			t.Error("another person changed a pool", err)
		}
	}

	apply := func(actor string, change func(*settings)) error {
		cfg := p.must(actor, "config.get", struct{}{}).(settings)
		raw, _ := json.Marshal(cfg)
		var next settings
		if err := json.Unmarshal(raw, &next); err != nil {
			t.Fatal(err)
		}
		change(&next)
		doc, _ := json.Marshal(next)
		preview, err := p.call(actor, "config.preview", map[string]string{"YAML": string(doc)})
		if err != nil {
			return err
		}
		_, err = p.call(actor, "config.apply", map[string]string{"YAML": string(doc), "Confirmation": preview.(config.Preview).Confirmation})
		return err
	}
	edit := func(f func(*pool)) func(*settings) {
		return func(cfg *settings) {
			v := cfg.Pools["mine"]
			f(&v)
			cfg.Pools["mine"] = v
		}
	}
	if err := apply(p.bob, func(cfg *settings) { cfg.TimeoutSeconds = 30 }); err != nil {
		t.Fatal("an unrelated change needs no pool owner", err)
	}
	if err := apply(p.bob, edit(func(v *pool) { v.Members = v.Members[:1] })); located(err).Field != "/YAML/Pools/mine" {
		t.Error("an administrator changed a pool", err, located(err))
	}
	if err := apply(p.bob, func(cfg *settings) {
		cfg.Pools["his"] = pool{Name: "his", Owner: p.bob, Members: members("a")}
	}); located(err).Field != "/YAML/Pools/his/Members/0/Key" {
		t.Error("an administrator took an account", err, located(err))
	}
	if err := apply(p.bob, edit(func(v *pool) { v.Owner, v.Members = p.bob, nil })); located(err).Field != "/YAML/Pools/mine" {
		t.Error("an administrator replaced a pool", err, located(err))
	}
	if err := apply(p.alice, edit(func(v *pool) { v.Members = append(v.Members, poolMember{Key: "b"}) })); located(err).Field != "/YAML/Pools/mine/Members/2/Key" {
		t.Error("a document added a strange account", err, located(err))
	}
	if err := apply(p.alice, edit(func(v *pool) { v.Strategy = ordered })); err != nil {
		t.Fatal(err)
	}

	// The first revision has the previous strategy, which only alice can restore.
	if _, err := p.call(p.bob, "config.rollback", map[string]any{"Version": 1}); located(err).Field != "/Version" {
		t.Error("an administrator rolled a pool back", err)
	}
	p.must(p.alice, "config.rollback", map[string]any{"Version": 1})

	const password = "example-password"
	archive := p.must(p.alice, "backup.create", map[string]string{"Password": password}).(map[string][]byte)["Archive"]
	p.must(p.bob, "credential.revoke", nameInput{"a2"})
	in := map[string]any{"Password": password, "Archive": archive}
	in["Confirmation"] = p.must(p.alice, "backup.restore", in).(config.Preview).Confirmation
	p.must(p.alice, "backup.restore", in)
	cfg := p.s.space(p.ws).Config
	if !slices.Equal(cfg.Pools["mine"].Members, members("a")) || len(cfg.Aliases["coding"].Routes) != 1 {
		t.Fatalf("restore kept a revoked account: %+v", cfg)
	}

	// An administrator restores the settings, but not the pool of another person.
	p.must(p.alice, "pool.set", pool{Name: "gone", Members: members("a")})
	a := p.s.space(p.ws).Config.Aliases["coding"]
	p.alias(append(slices.Clone(a.Routes), route{Pool: "gone", Model: "m"})...)
	p.must(p.bob, "pool.set", pool{Name: "reused", Members: members("b")})
	in["Archive"] = p.must(p.alice, "backup.create", map[string]string{"Password": password}).(map[string][]byte)["Archive"]
	p.must(p.alice, "pool.set", pool{Name: "mine", Strategy: balanced, Members: []poolMember{{Key: "a", Tier: 3}}})
	p.alias(route{Pool: "mine", Model: "m", Priority: 7})
	p.must(p.alice, "pool.delete", nameInput{"gone"})
	p.must(p.bob, "pool.delete", nameInput{"reused"})
	p.must(p.alice, "pool.set", pool{Name: "reused", Members: members("a")})
	p.must(p.alice, "pool.set", pool{Name: "later", Members: members("a")})
	current := p.s.space(p.ws).Config.Pools
	delete(in, "Confirmation")
	in["Confirmation"] = p.must(p.bob, "backup.restore", in).(config.Preview).Confirmation
	p.must(p.bob, "backup.restore", in)
	cfg = p.s.space(p.ws).Config
	if !reflect.DeepEqual(cfg.Pools, current) || len(cfg.Aliases["coding"].Routes) != 1 || cfg.Aliases["coding"].Routes[0].Priority != 0 {
		t.Fatalf("restore changed the pool of another person: %+v", cfg)
	}
	// The owner can restore the previous state.
	delete(in, "Confirmation")
	in["Confirmation"] = p.must(p.alice, "backup.restore", in).(config.Preview).Confirmation
	p.must(p.alice, "backup.restore", in)
	cfg = p.s.space(p.ws).Config
	if len(cfg.Pools) != 3 || cfg.Pools["reused"].Owner != p.alice || cfg.Pools["mine"].Members[0].Tier != 0 || len(cfg.Pools["gone"].Members) != 1 || len(cfg.Aliases["coding"].Routes) != 2 {
		t.Fatalf("%+v", cfg)
	}
	p.alias(cfg.Aliases["coding"].Routes[0])
	p.must(p.alice, "pool.delete", nameInput{"gone"})
	p.must(p.alice, "pool.delete", nameInput{"reused"})

	// Another workspace has neither the accounts nor, for bob, access to it.
	other := p.must(p.alice, "workspace.create", map[string]string{"Team": p.team, "Name": "Other"}).(identity.Workspace).ID
	home := p.ws
	delete(p.s.Identity.Bindings[p.bob], p.team)
	p.must(p.alice, "pool.list", struct{}{})
	bobs := pool{Name: "his", Owner: p.bob, Members: members("b")}
	p.s.space(home).Config.Pools["his"] = bobs
	a = p.s.space(home).Config.Aliases["coding"]
	a.Routes = append(a.Routes, route{Pool: "his", Model: "m"})
	p.s.space(home).Config.Aliases["coding"] = a
	in["Archive"] = p.must(p.alice, "backup.create", map[string]string{"Password": password}).(map[string][]byte)["Archive"]
	in["SourceWorkspace"], in["Confirmation"] = home, ""
	p.ws = other
	in["Confirmation"] = p.must(p.alice, "backup.restore", in).(config.Preview).Confirmation
	p.must(p.alice, "backup.restore", in)
	cfg = p.s.space(other).Config
	if len(cfg.Pools) != 1 || len(cfg.Pools["mine"].Members) != 0 || len(cfg.Aliases["coding"].Routes) != 1 {
		t.Fatalf("%+v", cfg)
	}
}

func TestHybridPools(t *testing.T) {
	t.Parallel()
	p := newPeople(t)
	p.account(p.alice, "a", "plan-messages")
	p.account(p.bob, "b")
	cfg := p.s.space(p.ws).Config
	publish := func(change func(*settings)) error {
		raw, _ := json.Marshal(map[string]settings{p.ws: cfg})
		var doc map[string]settings
		if err := json.Unmarshal(raw, &doc); err != nil {
			t.Fatal(err)
		}
		next := doc[p.ws]
		next.Aliases = map[string]alias{"coding": {Name: "coding", Routes: []route{{Pool: "mine", Model: "m"}, {Provider: "plan-messages", Key: "a", Model: "x"}, {Provider: "plan", Key: "a", Model: "x"}}}}
		next.Pools = map[string]pool{"mine": {Name: "mine", Owner: p.alice, Members: members("a")}}
		if change != nil {
			change(&next)
		}
		doc[p.ws] = next
		raw, _ = json.Marshal(doc)
		if err := ValidateHybridConfiguration(raw); err != nil {
			return err
		}
		p.s.Hybrid = hybrid.State{}
		_, err := applyPolicy(p.s, hybrid.Revision{InstallationID: "i", Configuration: raw, Version: 1, Expires: p.now.Add(time.Minute)}, p.now)
		return err
	}
	if err := publish(nil); err != nil {
		t.Fatal(err)
	}
	for name, change := range map[string]func(*settings){
		"account of another person": func(s *settings) { s.Pools["mine"] = pool{Name: "mine", Owner: p.alice, Members: members("a", "b")} },
		"two owners of one account": func(s *settings) { s.Pools["his"] = pool{Name: "his", Owner: p.bob, Members: members("a")} },
		"no owner":                  func(s *settings) { s.Pools["mine"] = pool{Name: "mine", Members: members("a")} },
		"absent pool":               func(s *settings) { s.Pools = nil },
	} {
		if err := publish(change); err == nil {
			t.Errorf("accepted %s", name)
		}
	}
}

// A key with several providers needs no pool. The publication cannot see the
// real providers and owners of the keys, so the installation checks them.
func TestHybridKeyWithSeveralProviders(t *testing.T) {
	t.Parallel()
	p := newPeople(t)
	p.must(p.alice, "credential.set", map[string]any{"Name": "shared", "Provider": "plan", "Secret": "s", "Endpoints": []string{"plan-messages"}})
	p.must(p.alice, "credential.set", map[string]any{"Name": "single", "Provider": "plan", "Secret": "s"})
	p.account(p.alice, "own", "plan-messages")
	base := p.s.space(p.ws).Config
	for name, tc := range map[string]struct {
		key, other      string
		published, used bool
	}{
		"shared key":           {"shared", "plan-messages", true, true},
		"own account":          {"own", "plan-messages", true, true},
		"key of one provider":  {"single", "plan-messages", true, false},
		"absent key":           {"absent", "plan-messages", true, false},
		"key for two vendors":  {"shared", "paid", false, false},
		"key without provider": {"shared", "absent", false, false},
	} {
		cfg := base
		cfg.Aliases = map[string]alias{"coding": {Name: "coding", Routes: []route{{Provider: tc.other, Key: tc.key, Model: "m"}, {Provider: "plan", Key: tc.key, Model: "m"}}}}
		raw, _ := json.Marshal(map[string]settings{p.ws: cfg})
		if err := ValidateHybridConfiguration(raw); (err == nil) != tc.published {
			t.Errorf("%s: publication: %v", name, err)
		}
		p.s.Hybrid = hybrid.State{}
		_, err := applyPolicy(p.s, hybrid.Revision{InstallationID: "i", Configuration: raw, Version: 1, Expires: p.now.Add(time.Minute)}, p.now)
		if (err == nil) != tc.used {
			t.Errorf("%s: installation: %v", name, err)
		}
		if name != "own account" {
			continue
		}
		// The published route does not open the account to another person.
		if d, err := p.planToken(p.issue(p.alice, "").Token, messagesOp, nil); err != nil || !slices.Equal(names(d), []string{"own"}) {
			t.Error(err, reasons(d))
		}
		if d, err := p.planToken(p.issue(p.bob, "").Token, messagesOp, nil); err == nil || !slices.Contains(reasons(d), "own:"+reasonNotOwner) {
			t.Error("another person used the account", names(d), reasons(d))
		}
	}
}

func TestPoolRouteValidation(t *testing.T) {
	t.Parallel()
	p := newPeople(t)
	p.account(p.alice, "a")
	p.must(p.alice, "pool.set", pool{Name: "mine", Members: members("a")})
	days := 1
	for field, r := range map[string]route{
		"/Routes/0/Pool":          {Pool: "absent", Model: "m"},
		"/Routes/0/Provider":      {Pool: "mine", Provider: "plan", Model: "m"},
		"/Routes/0/Key":           {Pool: "mine", Key: "a", Model: "m"},
		"/Routes/0/Weight":        {Pool: "mine", Weight: 1, Model: "m"},
		"/Routes/0/KeyPriority":   {Pool: "mine", KeyPriority: 1, Model: "m"},
		"/Routes/0/Region":        {Pool: "mine", Region: "eu", Model: "m"},
		"/Routes/0/Version":       {Pool: "mine", Version: "1", Model: "m"},
		"/Routes/0/RetentionDays": {Pool: "mine", RetentionDays: &days, Model: "m"},
		"/Routes/0/Model":         {Pool: "mine"},
	} {
		if _, err := p.call(p.alice, "alias.set", alias{Name: "x", Routes: []route{r}}); located(err).Field != field {
			t.Errorf("%s: %v %+v", field, err, located(err))
		}
	}
	for field, a := range map[string]alias{
		"/Routes/0/Pool":     {Name: "x", LocalOnly: true, Routes: []route{{Pool: "mine", Model: "m"}}},
		"/Routes/1":          {Name: "x", Routes: []route{{Pool: "mine", Model: "m"}, {Pool: "mine", Model: "m"}}},
		"/Routes/1/Provider": {Name: "x", Routes: []route{{Pool: "mine", Model: "m"}, {Provider: "absent", Model: "m"}}},
	} {
		if _, err := p.call(p.alice, "alias.set", a); located(err).Field != field {
			t.Errorf("%s: %v %+v", field, err, located(err))
		}
	}
	for field, v := range map[string]pool{
		"/Name":            {Name: " "},
		"/Strategy":        {Name: "x", Strategy: "random"},
		"/Members/1/Key":   {Name: "x", Members: members("a", "a")},
		"/Members/0/Tier":  {Name: "x", Members: []poolMember{{Key: "a", Tier: -1}}},
		"/Models/glm":      {Name: "x", Models: map[string][]string{"glm": {}}},
		"/Models/glm/1":    {Name: "x", Models: map[string][]string{"glm": {"a", "a"}}},
		"/Models/token/0":  {Name: "x", Models: map[string][]string{"token": {" "}}},
		"/Members/0/Extra": {},
	} {
		in := any(v)
		if v.Name == "" {
			in = json.RawMessage(`{"Name":"x","Members":[{"Key":"a","Extra":1}]}`)
		}
		if _, err := p.call(p.alice, "pool.set", in); located(err).Field != field {
			t.Errorf("%s: %v %+v", field, err, located(err))
		}
	}
	p.alias(route{Pool: "mine", Model: "m"})
	if _, err := p.call(p.alice, "pool.delete", nameInput{"mine"}); located(err).Field != "/Name" {
		t.Fatal("deleted a pool in use", err)
	}
	p.must(p.bob, "credential.revoke", nameInput{"a"})
	if v, ok := p.s.space(p.ws).Config.Pools["mine"]; !ok || len(v.Members) != 0 {
		t.Fatal("revocation removed the pool", v)
	}
	if d, err := p.planToken(p.issue(p.alice, "").Token, chatOp, nil); err == nil || !slices.Equal(reasons(d), []string{":" + reasonPoolEmpty}) {
		t.Fatal(err, reasons(d))
	}
	p.must(p.alice, "alias.delete", nameInput{"coding"})
	p.must(p.bob, "pool.delete", nameInput{"mine"})
}

// A new account serves every alias of the pool without a route of its own, also
// when its vendor names the model differently.
func TestPoolExpansion(t *testing.T) {
	t.Parallel()
	p := newPeople(t)
	p.account(p.alice, "a", "plan-messages")
	p.must(p.alice, "pool.set", pool{Name: "mine", Strategy: ordered, Members: members("a"), Models: map[string][]string{"m": {"m", "vendor/m"}}})
	p.must(p.alice, "alias.set", alias{Name: "coding", Routes: []route{{Pool: "mine", Model: "m", Context: 5000}}, Rules: []routing.Rule{{Name: "r", Task: "t", Model: "m"}}})
	key := p.issue(p.alice, "").Token
	plan := func(op string, headers http.Header, skip ...routing.Candidate) decision {
		t.Helper()
		d, err := p.planToken(key, op, headers, skip...)
		if err != nil {
			t.Fatal(err, reasons(d))
		}
		return d
	}
	if c := plan(chatOp, nil).Plan.Routes[0]; c.Provider != "plan" || c.Context != 5000 || c.Pool != "mine" {
		t.Fatalf("%+v", c)
	}
	if c := plan(messagesOp, nil).Plan.Routes[0]; c.Provider != "plan-messages" || c.Account != "plan/a" {
		t.Fatalf("%+v", c)
	}
	p.paid(p.alice, "paid")
	p.must(p.alice, "pool.set", pool{Name: "mine", Strategy: ordered, Members: []poolMember{{Key: "paid", Tier: 1}, {Key: "a"}}, Models: map[string][]string{"m": {"m", "vendor/m"}}})
	header := http.Header{"X-Delino-Gateway-Task": {"t"}}
	d := plan(chatOp, header)
	if !slices.Equal(names(d), []string{"a", "paid"}) || d.Plan.Routes[1].Model != "vendor/m" || d.Plan.Rule != "r" || len(d.Choices) != 1 || d.Choices[0].Accounts[1].Tier != 1 {
		t.Fatalf("%+v", d.Plan)
	}
	if d := plan(messagesOp, nil); !slices.Equal(names(d), []string{"a"}) || !slices.Equal(reasons(d), []string{"paid:unsupported:" + messagesOp}) {
		t.Fatal(names(d), reasons(d))
	}
	// A refused key excludes all providers of the account in the same request.
	if d := plan(chatOp, nil, routing.Candidate{Provider: "plan-messages", Key: "a"}); !slices.Equal(names(d), []string{"paid"}) {
		t.Fatal(names(d))
	}
	// A model that no provider offers never reaches a provider.
	p.must(p.alice, "alias.set", alias{Name: "coding", Routes: []route{{Pool: "mine", Model: "unknown", Context: 5000}}})
	if d, err := p.planToken(key, chatOp, nil); err == nil || !slices.Equal(reasons(d), []string{"a:" + reasonNotOffered, "paid:" + reasonNotOffered}) {
		t.Fatal(err, reasons(d))
	}
	// A manual entry does not make a missing upstream model available.
	p.must(p.alice, "model.set", map[string]any{"Provider": "plan", "ID": "unknown", "Context": 5000})
	if d, err := p.planToken(key, chatOp, nil); err == nil {
		t.Fatal("a manual entry overruled the provider's index", names(d))
	}
}

// One provider of an account can be excluded while another serves the request.
func TestPoolSelectsAnEligibleProvider(t *testing.T) {
	t.Parallel()
	p := newPeople(t)
	p.must(p.alice, "provider.set", provider{Name: "plan-2", BaseURL: planBase + "/2", RequiresKey: true, Operations: []string{chatOp}})
	p.sync("plan-2", "m")
	p.account(p.alice, "a", "plan-2")
	p.must(p.alice, "pool.set", pool{Name: "mine", Members: members("a")})
	p.alias(route{Pool: "mine", Model: "m"})
	key := p.issue(p.alice, "")
	providers := func() []string {
		t.Helper()
		d, err := p.planToken(key.Token, chatOp, nil)
		if err != nil {
			t.Fatal(err, reasons(d))
		}
		var out []string
		for _, c := range d.Plan.Routes {
			out = append(out, c.Provider)
		}
		if d.Choices[0].Accounts[0].Provider != out[0] {
			t.Fatalf("%+v", d.Choices)
		}
		return out
	}
	if got := providers(); !slices.Equal(got, []string{"plan", "plan-2"}) {
		t.Fatal(got)
	}
	// A failed provider excludes itself, and a refused key all of them.
	first := routing.Candidate{Provider: "plan", Key: "a", Model: "m"}
	if d, err := p.planToken(key.Token, chatOp, nil, first); err != nil || d.Plan.Routes[0].Provider != "plan-2" {
		t.Fatal("no fallback to the other provider", err, reasons(d))
	}
	first.Model = ""
	if d, err := p.planToken(key.Token, chatOp, nil, first); err == nil {
		t.Fatal("selected a refused key again", names(d))
	}
	grant := func(names ...string) {
		p.must(p.alice, "policy.set", policy{Key: key.KeyID, Access: routing.Policy{Providers: names}})
	}
	grant("plan-2")
	if got := providers(); !slices.Equal(got, []string{"plan-2"}) {
		t.Fatal(got)
	}
	grant("paid")
	if d, err := p.planToken(key.Token, chatOp, nil); err == nil || !slices.Equal(reasons(d), []string{"a:provider_denied", "a:provider_denied"}) {
		t.Fatal(err, reasons(d))
	}
	grant()
	c := p.s.space(p.ws).Credentials["a"].candidate(p.ws)
	c.Model = "m"
	p.s.Routing.Observe(c, routing.Failure, 0, p.now, routing.HealthConfig{Failures: 1})
	if got := providers(); !slices.Equal(got, []string{"plan-2"}) {
		t.Fatal("an unhealthy provider kept the account", got)
	}
}

// The providers of an account have their own budgets and limits. The admission
// uses the next provider of the same account before another account.
func TestPoolAdmitsAnotherProviderOfAnAccount(t *testing.T) {
	t.Parallel()
	for name, limits := range map[string]ledger.Limits{
		"budget":      {Budget: 1},
		"window":      {Windows: []ledger.Window{{Period: ledger.Daily, Reset: "00:00", TimeZone: "UTC", Action: ledger.Block}}},
		"RPM":         {RPM: 1},
		"requests":    {Requests: 1},
		"concurrency": {Concurrency: 1},
	} {
		p := newPeople(t)
		p.must(p.alice, "provider.set", provider{Name: "plan", BaseURL: planBase, RequiresKey: true, Operations: []string{chatOp}, Limits: limits})
		p.must(p.alice, "provider.set", provider{Name: "plan-2", BaseURL: planBase + "/2", RequiresKey: true, Operations: []string{chatOp}})
		p.sync("plan-2", "m")
		p.account(p.alice, "a", "plan-2")
		p.account(p.alice, "b", "plan-2")
		p.must(p.alice, "pool.set", pool{Name: "mine", Strategy: ordered, Members: members("a", "b")})
		p.alias(route{Pool: "mine", Model: "m"})
		key := p.issue(p.alice, "").Token
		admit := func() string {
			t.Helper()
			d, err := p.planToken(key, chatOp, nil)
			if err != nil {
				t.Fatal(err, reasons(d))
			}
			d.Admission.Queue = ledger.QueuePolicy{Enabled: true, Depth: 1, MaxWaitSeconds: 60}
			i, err := p.s.Ledger.Admit(d.Admission, p.now)
			if err != nil {
				t.Fatalf("%s: the first provider hid the second one: %v", name, err)
			}
			if d.Plan.Routes[i].Provider != d.Choices[0].Accounts[0].Provider {
				t.Fatalf("%s: the choice names a provider that cannot serve: %+v", name, d.Choices)
			}
			return d.Plan.Routes[i].Provider + "/" + d.Plan.Routes[i].Key
		}
		if limits.Budget == 0 && limits.Windows == nil {
			if got := admit(); got != "plan/a" {
				t.Fatal(name, got)
			}
		}
		if got := admit(); got != "plan-2/a" {
			t.Fatal(name, got)
		}
	}
}

func TestPoolAndOrdinaryRoutesKeepTheirOrder(t *testing.T) {
	t.Parallel()
	p := newPeople(t)
	p.must(p.alice, "credential.set", map[string]any{"Name": "shared", "Provider": "paid", "Secret": "s"})
	p.account(p.alice, "a")
	p.account(p.alice, "a2")
	p.must(p.alice, "pool.set", pool{Name: "mine", Strategy: ordered, Members: members("a2", "a")})
	key := p.issue(p.alice, "").Token
	shared := route{Provider: "paid", Key: "shared", Model: "vendor/m"}
	pooled := route{Pool: "mine", Model: "m"}
	urgent := shared
	urgent.Priority = -0
	late := pooled
	late.Priority = 1
	for _, tc := range []struct {
		routes []route
		want   []string
	}{
		{[]route{pooled, shared}, []string{"a2", "a", "shared"}},
		{[]route{shared, pooled}, []string{"shared", "a2", "a"}},
		{[]route{late, urgent}, []string{"shared", "a2", "a"}},
		{[]route{{Provider: "plan", Key: "a", Model: "m"}, pooled}, []string{"a", "a2"}},
		{[]route{pooled, {Provider: "plan", Key: "a", Model: "m"}}, []string{"a2", "a"}},
	} {
		p.alias(tc.routes...)
		d, err := p.planToken(key, chatOp, nil)
		if err != nil || !slices.Equal(names(d), tc.want) {
			t.Errorf("%v: %v, want %v", err, names(d), tc.want)
		}
	}
	// A direct route that cannot serve the request leaves the account to the
	// pool.
	small := route{Provider: "plan", Key: "a", Model: "m", Context: 5}
	plain := small // Its features are known and incomplete.
	plain.Context, plain.Features = 0, []string{"reasoning"}
	streaming := pooled
	streaming.Features = []string{"streaming"}
	for _, tc := range []struct {
		routes []route
		denied string
	}{
		{[]route{small, pooled}, "a:context_limit"},
		{[]route{pooled, small}, "a:context_limit"},
		{[]route{plain, streaming}, "a:unsupported:streaming"},
	} {
		p.alias(tc.routes...)
		a, err := p.s.Keys.Authenticate(key, "", p.now)
		if err != nil {
			t.Fatal(err)
		}
		q := native.Request{Model: "coding", Operation: chatOp, Stream: tc.routes[1].Features != nil, Body: []byte(`{"messages":[]}`), MaxTokens: 10}
		d, err := plan(p.s, a, q, nil, "192.0.2.1", newID(), "", nil, p.now)
		if err != nil || !slices.Equal(names(d), []string{"a2", "a"}) || strings.Join(reasons(d), " ") != tc.denied {
			t.Errorf("%v: %v %v, want %s", err, names(d), reasons(d), tc.denied)
		}
	}
	// A route without a price, or above a budget, leaves the account to the other
	// route.
	if err := p.s.Catalog.Sync(p.ws, "plan", []catalog.Update{{ID: "m", Context: 100000}}, p.now); err != nil {
		t.Fatal(err)
	}
	p.must(p.alice, "policy.set", policy{Limits: ledger.Limits{Budget: 1000}})
	bare := route{Provider: "plan", Key: "a", Model: "m"}
	direct := func(usd string) route {
		r := bare
		r.Price = metering.Price{InputUSD: usd, OutputUSD: usd}
		return r
	}
	priced := pooled
	priced.Price = metering.Price{InputUSD: "0.000001", OutputUSD: "0.000001"}
	for name, routes := range map[string][]route{
		"pool without a price":  {pooled, direct("0.000001")},
		"route without a price": {bare, priced},
		"route above a budget":  {direct("0.1"), priced},
	} {
		p.alias(routes...)
		d, err := p.planToken(key, chatOp, nil)
		if err != nil {
			t.Fatal(name, err, reasons(d))
		}
		i := slices.Index(names(d), "a")
		if n := len(d.Plan.Routes); n != 2 || p.s.Ledger.Preview(d.Admission, p.now)[i] != nil {
			t.Errorf("%s: the refused route hid the other one: %+v", name, d.Admission.Candidates)
		}
	}
	p.sync("plan", "m")
	// A rule names the model as the route to the pool does, also for an account
	// that a direct route supplies.
	p.must(p.alice, "pool.set", pool{Name: "mine", Strategy: ordered, Members: members("a2", "a"), Models: map[string][]string{"logical": {"m"}}})
	p.must(p.alice, "alias.set", alias{Name: "coding", Routes: []route{bare, {Pool: "mine", Model: "logical"}, shared}, Rules: []routing.Rule{{Name: "r", Task: "t", Model: "logical"}}})
	if d, err := p.planToken(key, chatOp, http.Header{"X-Delino-Gateway-Task": {"t"}}); err != nil || !slices.Equal(names(d), []string{"a", "a2", "shared"}) {
		t.Fatal(err, names(d))
	}
	p.must(p.alice, "pool.set", pool{Name: "mine", Strategy: ordered, Members: members("a2", "a")})
	// Another member uses the ordinary route of the same alias.
	p.alias(pooled, shared)
	d, err := p.planToken(p.issue(p.alice, p.carol).Token, chatOp, nil)
	if err != nil || !slices.Equal(names(d), []string{"shared"}) || !slices.Equal(reasons(d), []string{":" + reasonPoolOwner}) {
		t.Fatal(err, names(d), reasons(d))
	}
}

// A lower tier ends the affinity to a higher one only if it can take the
// request.
func TestSessionKeepsAHigherTierBehindALimit(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		limits  ledger.Limits
		direct  bool
		running bool
		later   time.Duration
		returns bool
	}{
		"no limit":           {returns: true},
		"budget":             {limits: ledger.Limits{Budget: 1}},
		"RPM":                {limits: ledger.Limits{RPM: 1}, running: true},
		"next minute":        {limits: ledger.Limits{RPM: 1}, running: true, later: time.Minute, returns: true},
		"full slots":         {limits: ledger.Limits{Concurrency: 1}, running: true},
		"free slot":          {limits: ledger.Limits{Concurrency: 1}, returns: true},
		"direct route":       {direct: true, returns: true},
		"direct with budget": {direct: true, limits: ledger.Limits{Budget: 1}},
		"direct full slots":  {direct: true, limits: ledger.Limits{Concurrency: 1}, running: true},
	} {
		p := newPeople(t)
		p.must(p.alice, "provider.set", provider{Name: "plan", BaseURL: planBase, RequiresKey: true, Operations: []string{chatOp}, Limits: tc.limits})
		p.account(p.alice, "a")
		p.paid(p.alice, "paid-1")
		p.paid(p.alice, "paid-2")
		p.must(p.alice, "pool.set", pool{Name: "mine", Strategy: ordered, Members: []poolMember{{Key: "a"}, {Key: "paid-1", Tier: 1}, {Key: "paid-2", Tier: 1}}, Models: map[string][]string{"m": {"m", "vendor/m"}}})
		pooled := route{Pool: "mine", Model: "m"}
		if tc.direct {
			p.alias(route{Provider: "plan", Key: "a", Model: "m"}, pooled)
		} else {
			p.alias(pooled)
		}
		key := p.issue(p.alice, "")
		admit := func(session string) string {
			t.Helper()
			d, err := p.planToken(key.Token, chatOp, http.Header{"X-Delino-Gateway-Session": {session}})
			if err != nil {
				t.Fatal(name, err, reasons(d))
			}
			i, err := p.s.Ledger.Admit(d.Admission, p.now)
			if err != nil {
				t.Fatal(name, err)
			}
			return d.Plan.Routes[i].Key
		}
		d, err := p.planToken(key.Token, chatOp, nil)
		if err != nil {
			t.Fatal(err)
		}
		request := routing.Request{Workspace: p.ws, Key: key.KeyID, Session: "s", Model: "coding"}
		p.s.Routing.Success(request, d.Plan.Routes[slices.Index(names(d), "paid-2")], p.now)
		if tc.running {
			if got := admit("other"); got != "a" {
				t.Fatal(name, got)
			}
		}
		p.now = p.now.Add(tc.later)
		want := "paid-2"
		if tc.returns {
			want = "a"
		}
		if got := admit("s"); got != want {
			t.Errorf("%s: the session moved to %s, want %s", name, got, want)
		}
	}
}

func TestSessionReleasesHigherTiersAcrossSharedPools(t *testing.T) {
	t.Parallel()
	p := newPeople(t)
	p.must(p.alice, "provider.set", provider{Name: "plan", BaseURL: planBase, RequiresKey: true, Operations: []string{chatOp}, Limits: ledger.Limits{Budget: 1000}})
	p.account(p.alice, "a")
	models := map[string][]string{"m": {"m", "vendor/m"}}
	p.paid(p.alice, "paid-1")
	p.paid(p.alice, "paid-2")
	p.must(p.alice, "pool.set", pool{Name: "first", Strategy: ordered, Members: []poolMember{{Key: "a"}, {Key: "paid-1", Tier: 1}}, Models: models})
	p.must(p.alice, "pool.set", pool{Name: "second", Strategy: ordered, Members: []poolMember{{Key: "a"}, {Key: "paid-2", Tier: 1}}, Models: models})
	key := p.issue(p.alice, "").Token
	first, second := route{Pool: "first", Model: "m"}, route{Pool: "second", Model: "m"}
	direct := route{Provider: "plan", Key: "a", Model: "m"}
	// A cheaper direct route can replace the shared account from both pools.
	expensive := metering.Price{InputUSD: "1", OutputUSD: "1"}
	expensiveFirst, expensiveSecond := first, second
	expensiveFirst.Price, expensiveSecond.Price = expensive, expensive
	for _, tc := range []struct {
		name   string
		routes []route
		want   []string
	}{
		{"shared pool account", []route{first, second}, []string{"a", "paid-1", "paid-2"}},
		{"direct route replaces pool account", []route{expensiveFirst, expensiveSecond, direct}, []string{"paid-1", "paid-2", "a"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p.alias(tc.routes...)
			for _, paid := range []string{"paid-1", "paid-2"} {
				session := tc.name + "/" + paid
				headers := http.Header{"X-Delino-Gateway-Session": {session}}
				d, err := p.planToken(key, chatOp, headers)
				if err != nil || !slices.Equal(names(d), tc.want) {
					t.Fatalf("without affinity: %v, routes %v, want %v", err, names(d), tc.want)
				}
				p.s.Routing.Success(d.Request, d.Plan.Routes[slices.Index(names(d), paid)], p.now)
				d, err = p.planToken(key, chatOp, headers)
				if err != nil || d.Plan.Affinity || !slices.Equal(names(d), tc.want) {
					t.Errorf("session on %s: %v, affinity %v, routes %v, want %v", paid, err, d.Plan.Affinity, names(d), tc.want)
				}
			}
		})
	}
}

func TestPoolStrategiesTiersAndSessions(t *testing.T) {
	t.Parallel()
	p := newPeople(t)
	for _, name := range []string{"a", "b", "c"} {
		p.account(p.alice, name)
	}
	p.paid(p.alice, "paid")
	models := map[string][]string{"m": {"m", "vendor/m"}}
	list := []poolMember{{Key: "a"}, {Key: "b"}, {Key: "c"}, {Key: "paid", Tier: 1}}
	p.must(p.alice, "pool.set", pool{Name: "mine", Members: list, Models: models})
	p.alias(route{Pool: "mine", Model: "m"})
	key := p.issue(p.alice, "").Token
	used := func(name string, ago time.Duration) {
		c := p.s.space(p.ws).Credentials[name]
		c.LastUsed = p.now.Add(-ago)
		p.s.space(p.ws).Credentials[name] = c
	}
	order := func(session string) []string {
		t.Helper()
		h := http.Header{}
		if session != "" {
			h.Set("X-Delino-Gateway-Session", session)
		}
		d, err := p.planToken(key, chatOp, h)
		if err != nil {
			t.Fatal(err, reasons(d))
		}
		return names(d)
	}
	used("a", time.Minute)
	used("b", time.Hour)
	used("c", 2*time.Hour)
	if got := order(""); !slices.Equal(got, []string{"c", "b", "a", "paid"}) {
		t.Fatal("balanced by recent use", got)
	}
	p.must(p.alice, "pool.set", pool{Name: "mine", Strategy: ordered, Members: list, Models: models})
	if got := order(""); !slices.Equal(got, []string{"a", "b", "c", "paid"}) {
		t.Fatal("listed order", got)
	}
	request := routing.Request{Workspace: p.ws, Session: "s", Model: "coding"}
	for _, k := range p.s.Keys.Keys {
		request.Key = k.ID
	}
	settled := func(name string) {
		d, err := p.planToken(key, chatOp, http.Header{"X-Delino-Gateway-Session": {"s"}})
		if err != nil {
			t.Fatal(err)
		}
		i := slices.Index(names(d), name)
		p.s.Routing.Success(request, d.Plan.Routes[i], p.now)
	}
	settled("c")
	if got := order("s"); got[0] != "c" {
		t.Fatal("the session left its account", got)
	}
	block := func(name string, header http.Header) {
		c := p.s.space(p.ws).Credentials[name].candidate(p.ws)
		p.s.Routing.ObserveResponse(c, routing.Throttled, header, 0, p.now, routing.HealthConfig{})
	}
	wait := http.Header{"Retry-After": {"60"}}
	block("c", wait)
	if got := order("s"); !slices.Equal(got, []string{"a", "b", "paid"}) {
		t.Fatal("a blocked account stayed in selection", got)
	}
	block("a", wait)
	block("b", wait)
	if got := order("s"); !slices.Equal(got, []string{"paid"}) {
		t.Fatal(got)
	}
	settled("paid")
	info := p.must(p.alice, "pool.list", struct{}{}).([]poolInfo)[0]
	if info.Available != 1 || info.Total != 4 || info.Accounts[0].Reason != "throttled" || info.Accounts[0].RetryAt == nil || info.RetryAt != nil {
		t.Fatalf("%+v", info)
	}
	block("paid", http.Header{"Retry-After": {"30"}})
	d, err := p.planToken(key, chatOp, nil)
	if err == nil || !d.Plan.RetryAt().Equal(p.now.Add(30*time.Second)) {
		t.Fatal("soonest recovery", err, d.Plan.RetryAt())
	}
	info = p.must(p.alice, "pool.list", struct{}{}).([]poolInfo)[0]
	if info.Available != 0 || info.RetryAt == nil || !info.RetryAt.Equal(d.Plan.RetryAt()) {
		t.Fatalf("%+v", info)
	}
	// The session must not stay on the metered account after a plan recovers.
	p.now = p.now.Add(2 * time.Minute)
	if got := order("s"); !slices.Equal(got, []string{"a", "b", "c", "paid"}) {
		t.Fatal("the session kept a metered account", got)
	}
}

// Two providers of one account share the cooldown and the quota counters.
func TestAccountStateSpansProviders(t *testing.T) {
	t.Parallel()
	p := newPeople(t)
	p.account(p.alice, "a", "plan-messages")
	p.account(p.bob, "b")
	c := configuredCandidate(p.ws, p.s.space(p.ws), route{Provider: "plan-messages", Key: "a", Model: "m"})
	p.s.Routing.UpdateQuota(c, http.Header{"X-Ratelimit-Remaining-Requests": {"0"}, "X-Ratelimit-Reset-Requests": {"30"}}, p.now)
	openAI := configuredCandidate(p.ws, p.s.space(p.ws), route{Provider: "plan", Key: "a", Model: "m"})
	if q := p.s.Routing.Quota(openAI, p.now); q.Requests == nil || *q.Requests != 0 {
		t.Fatalf("%+v", q)
	}
	p.s.Routing.ObserveResponse(c, routing.Exhausted, nil, 0, p.now, routing.HealthConfig{})
	if p.s.Routing.Block(openAI, p.now) == nil {
		t.Fatal("the other provider ignored the exhausted plan")
	}
	// A quota group of another person never joins the counters.
	for _, name := range []string{"a", "b"} {
		k := p.s.space(p.ws).Credentials[name]
		k.QuotaGroup = "team"
		p.s.space(p.ws).Credentials[name] = k
	}
	group := configuredCandidate(p.ws, p.s.space(p.ws), route{Provider: "plan", Key: "b", Model: "m"})
	p.s.Routing.UpdateQuota(group, http.Header{"X-Ratelimit-Remaining-Requests": {"0"}}, p.now)
	mine := configuredCandidate(p.ws, p.s.space(p.ws), route{Provider: "plan", Key: "a", Model: "m"})
	if q := p.s.Routing.Quota(mine, p.now); q.Requests != nil {
		t.Fatal("two people share one counter")
	}
	// A new secret ends the block at every provider.
	p.account(p.alice, "a", "plan-messages")
	if p.s.Routing.Block(openAI, p.now) != nil || p.s.Routing.Block(c, p.now) != nil {
		t.Fatal("a new secret kept the block")
	}
}

func TestOwnedAccountsInBackgroundWork(t *testing.T) {
	t.Parallel()
	p := newPeople(t)
	p.account(p.alice, "a", "plan-messages")
	k := p.s.space(p.ws).Credentials["a"]
	k.Users = []string{p.alice}
	p.s.space(p.ws).Credentials["a"] = k
	p.must(p.alice, "pool.set", pool{Name: "mine", Members: members("a")})
	p.alias(route{Pool: "mine", Model: "m"})
	p.s.space(p.ws).Config.Health.ProbeInterval = time.Minute
	probe, due := p.g.claimProbe(p.s, p.now)
	if !due || probe.candidate.Key != "a" || probe.candidate.Provider != "plan" || !probe.current(p.s) {
		t.Fatalf("%v %+v", due, probe.candidate)
	}
	if job, due := p.g.dueModelSync(p.s, p.now); !due || job.key != "a" || !job.current(p.s) {
		t.Fatalf("%v %+v", due, job)
	}
	infos := p.must(p.alice, "provider.list", struct{}{}).([]providerInfo)
	if i := slices.IndexFunc(infos, func(i providerInfo) bool { return i.Name == "plan" }); len(infos[i].Models) != 1 {
		t.Fatalf("%+v", infos)
	}
	org := p.s.Identity.Teams[p.team].Organization
	p.s.Identity.Bindings[p.alice][org] = identity.Viewer
	if probe.current(p.s) {
		t.Fatal("a probe outlived the access of the owner")
	}
	p.now = p.now.Add(time.Hour)
	if _, due := p.g.claimProbe(p.s, p.now); due {
		t.Fatal("probed the account of an absent owner")
	}
	if job, due := p.g.dueModelSync(p.s, p.now); due && job.key == "a" {
		t.Fatal("synced with the account of an absent owner")
	}
}

// A retired ID must not hide the ID that replaces it at the same provider.
func TestPoolSkipsARetiredModelID(t *testing.T) {
	t.Parallel()
	p := newPeople(t)
	p.sync("plan", "m-1", "m-2")
	p.account(p.alice, "a")
	p.must(p.alice, "pool.set", pool{Name: "mine", Members: members("a"), Models: map[string][]string{"m": {"m-1", "m-2"}}})
	p.alias(route{Pool: "mine", Model: "m"})
	p.must(p.alice, "model.set", map[string]any{"Provider": "plan", "ID": "m-1", "RetiresAt": p.now.Add(time.Hour)})
	key := p.issue(p.alice, "").Token
	for _, want := range []string{"m-1", "m-2"} {
		if d, err := p.planToken(key, chatOp, nil); err != nil || len(d.Plan.Routes) != 1 || d.Plan.Routes[0].Model != want {
			t.Fatal(want, err, reasons(d), d.Plan.Routes)
		}
		p.now = p.now.Add(2 * time.Hour)
	}
	p.must(p.alice, "pool.set", pool{Name: "mine", Members: members("a"), Models: map[string][]string{"m": {"m-1"}}})
	if d, err := p.planToken(key, chatOp, nil); err == nil || !slices.Equal(reasons(d), []string{"a:retired_model"}) {
		t.Fatal(err, reasons(d))
	}
}

func TestRetirementImpactOfPools(t *testing.T) {
	t.Parallel()
	p := newPeople(t)
	p.account(p.alice, "a")
	p.must(p.alice, "pool.set", pool{Name: "mine", Members: members("a")})
	p.alias(route{Pool: "mine", Model: "m"})
	mine, his := p.issue(p.alice, ""), p.issue(p.bob, "")
	m, _ := p.s.Catalog.Lookup(p.ws, "plan", "m")
	rows, err := p.s.retirementImpact(p.ws, []catalog.Model{m}, p.now)
	if err != nil || !slices.Equal(rows[0].Aliases, []string{"coding"}) || !slices.Contains(rows[0].PotentialKeys, mine.KeyID) || slices.Contains(rows[0].PotentialKeys, his.KeyID) {
		t.Fatalf("%v %+v", err, rows)
	}
}

func TestSimulateExplainsThePool(t *testing.T) {
	t.Parallel()
	p := newPeople(t)
	p.account(p.alice, "a")
	p.account(p.alice, "b")
	p.must(p.alice, "pool.set", pool{Name: "mine", Members: members("a", "b")})
	p.alias(route{Pool: "mine", Model: "m"})
	mine, his := p.issue(p.alice, ""), p.issue(p.bob, "")
	run := func(key string) routePreview {
		return p.must(p.bob, "simulate", map[string]any{"Key": key, "Model": "coding", "Text": "hi"}).(routePreview)
	}
	if out := run(mine.KeyID); out.Selected != 0 || len(out.Choices) != 1 || out.Choices[0].Strategy != resetSoonest || out.Choices[0].Accounts[0].Reason != chosenRecent {
		t.Fatalf("%+v", out)
	}
	raw, _ := json.Marshal(run(his.KeyID))
	if strings.Contains(string(raw), `"a"`) || !strings.Contains(string(raw), reasonPoolOwner) {
		t.Fatal("the simulation disclosed the accounts of another person", string(raw))
	}
}

func TestRoutePreviewHidesAnotherPersonsPlanWindows(t *testing.T) {
	t.Parallel()
	p := newPeople(t)
	for _, name := range []string{"spent", "unknown", "available"} {
		p.account(p.alice, name)
	}
	p.must(p.alice, "pool.set", pool{Name: "mine", Members: members("spent", "unknown", "available")})
	p.alias(route{Pool: "mine", Model: "m"})
	key := p.issue(p.alice, "")
	service := p.must(p.alice, "service.create", map[string]any{
		"Name": "agent", "Scope": p.ws, "Role": "admin", "Permissions": []string{"use"},
	}).(identity.IssuedService).ID
	reset := p.now.Add(time.Hour)
	p.edit("available", func(c *credential) {
		c.Usage.Reports = []plans.Reading{reading(plans.FiveHour, 25, reset, p.now)}
	})
	p.edit("spent", func(c *credential) {
		used := reading(plans.FiveHour, 100, reset, p.now)
		used.Source = plans.Estimated
		c.Usage.Estimates = []plans.Reading{used}
	})
	wantOrder := []string{"available", "unknown", "spent"}
	input := map[string]string{"Key": key.KeyID, "Model": "coding", "Text": "hi"}
	for _, action := range []string{"simulate", "estimate"} {
		for _, tc := range []struct {
			name, actor string
			owner       bool
		}{
			{"administrator", p.bob, false},
			{"member", p.carol, false},
			{"owner", p.alice, true},
			{"owner's service", service, true},
		} {
			out := p.must(tc.actor, action, input).(routePreview)
			if out.Selected != 0 || len(out.Routes) != len(wantOrder) || len(out.Choices) != 1 {
				t.Fatalf("%s as %s: unexpected plan: %+v", action, tc.name, out)
			}
			c := out.Choices[0]
			if c.Pool != "mine" || c.Strategy != resetSoonest || len(c.Accounts) != len(wantOrder) {
				t.Fatalf("%s as %s: unexpected choices: %+v", action, tc.name, c)
			}
			for i, key := range wantOrder {
				if c.Accounts[i].Key != key || out.Routes[i].Key != key {
					t.Fatalf("%s as %s: unexpected account order: %+v", action, tc.name, out)
				}
			}
			available, unknown, spent := c.Accounts[0], c.Accounts[1], c.Accounts[2]
			if unknown.Reason != chosenRecent {
				t.Fatalf("%s as %s: missing non-window reason: %+v", action, tc.name, unknown)
			}
			if tc.owner {
				if available.ResetsAt == nil || !available.ResetsAt.Equal(reset) || available.Reason != chosenReset ||
					!spent.Spent || spent.Reason != chosenSpent {
					t.Fatalf("%s as %s: missing window details: %+v", action, tc.name, c)
				}
				continue
			}
			for _, account := range []accountChoice{available, spent} {
				raw, err := json.Marshal(account)
				if err != nil {
					t.Fatal(err)
				}
				for _, field := range []string{`"ResetsAt"`, `"Spent"`, `"Reason"`} {
					if strings.Contains(string(raw), field) {
						t.Errorf("%s as %s: response exposes %s: %s", action, tc.name, field, raw)
					}
				}
			}
		}
	}
}

func TestPoolShadow(t *testing.T) {
	t.Parallel()
	p := newPeople(t)
	p.account(p.alice, "a")
	p.must(p.alice, "pool.set", pool{Name: "mine", Members: members("a")})
	p.alias(route{Pool: "mine", Model: "m"})
	p.must(p.alice, "alias.set", alias{Name: "next", Routes: []route{{Pool: "mine", Model: "m"}}})
	cfg := p.s.space(p.ws).Config
	cfg.ShadowAlias, cfg.ShadowPercent = "next", 100
	a := keys.Access{Workspace: p.ws, KeyID: "k"}
	ctx := t.Context()
	sample := shadowSample{workspace: p.ws, key: "k", source: "coding", target: "next"}
	if !shadowAllowed(contextWithShadow(ctx, sample), cfg, a, "next") {
		t.Fatal("a pool blocked the shadow of its owner")
	}
	sample.mock = true
	if shadowAllowed(contextWithShadow(ctx, sample), cfg, a, "next") {
		t.Fatal("a Mock request reached a pool")
	}
}

func contextWithShadow(ctx context.Context, sample shadowSample) context.Context {
	return context.WithValue(ctx, shadowKey{}, sample)
}
