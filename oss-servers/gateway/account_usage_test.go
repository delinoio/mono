// SPDX-License-Identifier: Apache-2.0

package gateway

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/delinoio/mono/oss-servers/gateway/catalog"
	"github.com/delinoio/mono/oss-servers/gateway/hybrid"
	"github.com/delinoio/mono/oss-servers/gateway/identity"
	"github.com/delinoio/mono/oss-servers/gateway/metering"
	"github.com/delinoio/mono/oss-servers/gateway/monitor"
	"github.com/delinoio/mono/oss-servers/gateway/plans"
	"github.com/delinoio/mono/oss-servers/gateway/routing"
)

func (p *people) edit(name string, f func(*credential)) {
	c := p.s.space(p.ws).Credentials[name]
	f(&c)
	p.s.space(p.ws).Credentials[name] = c
}

func (p *people) overview(actor string) usageOverview {
	p.t.Helper()
	return p.must(actor, "account.usage", struct{}{}).(usageOverview)
}

// spend records use of an account at list prices.
func (p *people) spend(name, owner, usd string, at time.Time) {
	p.t.Helper()
	r := metering.Record{ID: newID(), Workspace: p.ws, User: owner, Provider: "plan", ProviderKey: name, Model: "m", At: at,
		Price: metering.Price{InputUSD: usd, OutputUSD: usd}, Usage: metering.Usage{Input: 1}}
	if err := p.s.Usage.Record(r); err != nil {
		p.t.Fatal(err)
	}
}

func reading(kind plans.Kind, percent float64, resets, now time.Time) plans.Reading {
	return plans.Reading{Kind: kind, PercentUsed: &percent, ResetsAt: &resets, Source: plans.Official, ObservedAt: now}
}

func TestResetSoonest(t *testing.T) {
	t.Parallel()
	p := newPeople(t)
	for _, name := range []string{"late", "soon", "spent", "unknown", "fresh"} {
		p.account(p.alice, name)
	}
	p.paid(p.alice, "paid")
	p.must(p.alice, "pool.set", pool{Name: "mine", Models: map[string][]string{"m": {"m", "vendor/m"}},
		Members: append([]poolMember{{Key: "paid", Tier: 1}}, members("spent", "unknown", "fresh", "late", "soon")...)})
	p.alias(route{Pool: "mine", Model: "m"})
	key := p.issue(p.alice, "").Token
	p.edit("late", func(c *credential) {
		c.Usage.Reports = []plans.Reading{reading(plans.Weekly, 1, p.now.Add(72*time.Hour), p.now)}
	})
	p.edit("soon", func(c *credential) {
		c.Usage.Reports = []plans.Reading{reading(plans.FiveHour, 100-1, p.now.Add(4*time.Hour), p.now), reading(plans.Weekly, 1, p.now.Add(2*time.Hour), p.now)}
	})
	p.edit("spent", func(c *credential) {
		spent := reading(plans.FiveHour, 100, p.now.Add(time.Hour), p.now)
		spent.Source = plans.Estimated
		c.Usage.Estimates = []plans.Reading{spent, reading(plans.Weekly, 50, p.now.Add(30*time.Minute), p.now)}
	})
	p.edit("unknown", func(c *credential) { c.LastUsed = p.now.Add(-time.Minute) })
	d, err := p.planToken(key, chatOp, nil)
	// An estimate orders the account last in its tier and does not exclude it.
	want := []string{"soon", "late", "fresh", "unknown", "spent", "paid"}
	if err != nil || !slices.Equal(names(d), want) {
		t.Fatal(err, names(d), reasons(d))
	}
	var why []choiceReason
	for _, a := range d.Choices[0].Accounts {
		why = append(why, a.Reason)
	}
	if !slices.Equal(why, []choiceReason{chosenReset, chosenReset, chosenRecent, chosenRecent, chosenSpent, chosenRecent}) {
		t.Fatal(why)
	}
	// A report about a finished window is no evidence about the next one.
	p.now = p.now.Add(3 * time.Hour)
	if d, err = p.planToken(key, chatOp, nil); err != nil || !slices.Equal(names(d)[:3], []string{"soon", "late", "spent"}) {
		t.Fatal(err, names(d))
	}
}

func TestResetSoonestIgnoresWindowsWithoutAllowance(t *testing.T) {
	t.Parallel()
	p := newPeople(t)
	for _, name := range []string{"mixed", "allowance", "unlimited"} {
		p.account(p.alice, name)
	}
	p.must(p.alice, "pool.set", pool{Name: "mine", Models: map[string][]string{"m": {"m", "vendor/m"}},
		Members: members("unlimited", "mixed", "allowance")})
	p.alias(route{Pool: "mine", Model: "m"})
	key := p.issue(p.alice, "").Token
	// An estimate of a window without allowance has a reset and no percentage.
	unbounded := func(kind plans.Kind, resets time.Time) plans.Reading {
		return plans.Reading{Kind: kind, ResetsAt: &resets, Source: plans.Estimated, ObservedAt: p.now}
	}
	estimated := func(kind plans.Kind, percent float64, resets time.Time) plans.Reading {
		r := reading(kind, percent, resets, p.now)
		r.Source = plans.Estimated
		return r
	}
	p.edit("mixed", func(c *credential) {
		c.Usage.Estimates = []plans.Reading{
			unbounded(plans.FiveHour, p.now.Add(time.Hour)),
			estimated(plans.Weekly, 10, p.now.Add(72*time.Hour)),
		}
	})
	p.edit("allowance", func(c *credential) {
		c.Usage.Estimates = []plans.Reading{estimated(plans.Weekly, 10, p.now.Add(48*time.Hour))}
	})
	p.edit("unlimited", func(c *credential) {
		c.Usage.Estimates = []plans.Reading{unbounded(plans.FiveHour, p.now.Add(30*time.Minute))}
	})
	d, err := p.planToken(key, chatOp, nil)
	// The 1h reset of "mixed" has no allowance, so its 72h window orders it. An
	// account with only windows without allowance has no usable reset.
	want := []string{"allowance", "mixed", "unlimited"}
	if err != nil || !slices.Equal(names(d), want) {
		t.Fatal(err, names(d), reasons(d))
	}
}

func TestPlanSettings(t *testing.T) {
	t.Parallel()
	p := newPeople(t)
	p.g.reference.current = catalog.EmbeddedReference()
	connect := map[string]any{"Service": "opencode-go", "Name": "go", "Pool": "plans", "Secret": "s", "OwnAccount": true}
	p.must(p.alice, "account.connect", connect)
	plan := p.s.space(p.ws).Credentials["go"].Plan
	if plan == nil || len(plan.Windows) != 3 || plan.FeeUSD != "" {
		t.Fatalf("missing documented windows %+v", plan)
	}
	start := time.Date(2026, 1, 15, 0, 0, 0, 0, time.UTC)
	connect["Plan"] = plans.Plan{Name: "go plus", CycleStart: start}
	p.must(p.alice, "account.connect", connect)
	if plan = p.s.space(p.ws).Credentials["go"].Plan; plan.FeeUSD != "40" || !plan.CycleStart.Equal(start) {
		t.Fatalf("%+v", plan)
	}
	delete(connect, "Plan")
	p.must(p.alice, "account.connect", connect)
	if p.s.space(p.ws).Credentials["go"].Plan.FeeUSD != "40" {
		t.Fatal("a new key removed the plan")
	}
	// The preset of the plan can describe a further provider of the account.
	p.must(p.alice, "provider.set", provider{Name: "vendor", BaseURL: "https://opencode.ai/other", RequiresKey: true})
	p.must(p.alice, "credential.set", map[string]any{"Name": "wide", "Provider": "vendor", "Endpoints": []string{"opencode-go"}, "Secret": "s", "OwnAccount": true, "Plan": plans.Plan{Name: "Go"}})
	if wide := p.s.space(p.ws).Credentials["wide"].Plan; wide.FeeUSD != "10" || len(wide.Windows) != 3 {
		t.Fatalf("%+v", wide)
	}
	revision, epoch := p.s.space(p.ws).Credentials["go"].Revision, p.s.space(p.ws).Epoch
	set := func(actor string, extra map[string]any) error {
		in := map[string]any{"Name": "go", "Provider": "opencode-go"}
		for k, v := range extra {
			in[k] = v
		}
		_, err := p.call(actor, "credential.set", in)
		return err
	}
	// A person changes the plan without the key, and nobody else can.
	if err := set(p.alice, map[string]any{"Plan": plans.Plan{Name: "Go", CycleMonths: 12}, "ExpiresAt": p.now.Add(time.Hour)}); err != nil {
		t.Fatal(err)
	}
	c := p.s.space(p.ws).Credentials["go"]
	if c.Plan.FeeUSD != "" || len(c.Plan.Windows) != 3 || c.ExpiresAt.IsZero() || c.Revision != revision || p.s.space(p.ws).Epoch != epoch {
		t.Fatalf("%+v", c)
	}
	if err := set(p.bob, map[string]any{"Plan": plans.Plan{Name: "Go"}}); !errors.Is(err, errDenied) {
		t.Fatal(err)
	}
	// Nothing except the plan can change without a secret.
	for _, extra := range []map[string]any{{"OwnAccount": false}, {"Owner": p.alice}, {"Users": []string{}}, {"Limits": map[string]any{"RPM": 1}}, {"Endpoints": []string{}}} {
		extra["Plan"] = plans.Plan{Name: "Go"}
		if err := set(p.alice, extra); err == nil {
			t.Errorf("accepted %v without a secret", extra)
		}
	}
	if err := set(p.alice, map[string]any{"Secret": "next"}); err != nil {
		t.Fatal(err)
	}
	if c := p.s.space(p.ws).Credentials["go"]; !c.ExpiresAt.IsZero() || c.Plan == nil {
		t.Fatalf("the expiry of the old key stayed, or the plan did not: %+v", c)
	}
	if err := set(p.alice, map[string]any{"Plan": plans.Plan{FeeUSD: "x"}}); located(err).Field != "/Plan/FeeUSD" {
		t.Fatal(err, located(err))
	}
	// An update keeps the start of a window that both plans have.
	window := func(kind plans.Kind, limit string) plans.Window {
		return plans.Window{Kind: kind, Anchor: plans.FirstUse, LimitUSD: limit}
	}
	if err := set(p.alice, map[string]any{"Plan": plans.Plan{Name: "own", Windows: []plans.Window{window(plans.FiveHour, "1")}}}); err != nil {
		t.Fatal(err)
	}
	began := p.now
	p.edit("go", func(c *credential) { *c = c.use(began, began).use(began.Add(2*time.Hour), began.Add(2*time.Hour)) })
	p.now = p.now.Add(3 * time.Hour)
	if err := set(p.alice, map[string]any{"Plan": plans.Plan{Name: "own", FeeUSD: "9", Windows: []plans.Window{window(plans.FiveHour, "2"), window(plans.Weekly, "9")}}}); err != nil {
		t.Fatal(err)
	}
	if starts := p.s.space(p.ws).Credentials["go"].Starts; len(starts) != 2 || !starts[plans.FiveHour].Equal(began) || !starts[plans.Weekly].Equal(began.Add(2*time.Hour)) {
		t.Fatalf("%+v", starts)
	}
	if err := set(p.alice, map[string]any{"Plan": struct{}{}}); err != nil || p.s.space(p.ws).Credentials["go"].Plan != nil {
		t.Fatal(err)
	}
	if _, err := p.call(p.alice, "credential.set", map[string]any{"Name": "shared", "Provider": "plan", "Secret": "s", "Plan": plans.Plan{Name: "x"}}); located(err).Field != "/OwnAccount" {
		t.Fatal("a shared credential has a plan", err)
	}
}

func TestAccountUsage(t *testing.T) {
	t.Parallel()
	p := newPeople(t)
	p.account(p.alice, "a")
	p.account(p.bob, "b")
	p.must(p.alice, "pool.set", pool{Name: "mine", Members: members("a")})
	p.must(p.bob, "pool.set", pool{Name: "his", Members: members("b")})
	registered := p.now
	p.must(p.alice, "credential.set", map[string]any{"Name": "a", "Provider": "plan", "Plan": plans.Plan{Name: "Pro", FeeUSD: "10", CycleStart: registered.AddDate(0, 0, -3), Windows: []plans.Window{
		{Kind: plans.FiveHour, Anchor: plans.FirstUse, LimitUSD: "4"}, {Kind: plans.Weekly, Anchor: plans.Rolling, LimitUSD: "100"}, {Kind: plans.Monthly, Anchor: plans.Cycle},
	}}})
	rows := p.overview(p.alice)
	if len(rows.Accounts) != 2 || rows.Accounts[0].Status != accountUnknown || rows.Accounts[0].Details == nil {
		t.Fatalf("%+v", rows)
	}
	p.now = p.now.Add(10 * time.Hour)
	p.edit("a", func(c *credential) { *c = c.use(p.now, p.now) })
	p.spend("a", p.alice, "2", registered.Add(time.Hour))
	p.spend("a", p.alice, "3", p.now)
	p.spend("a", p.alice, "0", p.now)
	// An earlier account with the same name belonged to another person.
	p.spend("a", p.bob, "50", registered.Add(-time.Hour))
	p.spend("b", p.bob, "7", p.now)
	p.now = p.now.Add(time.Hour)
	a := p.overview(p.alice).Accounts[0]
	d := a.Details
	if a.Status != accountActive || a.IdleDays != 0 || a.LastUsed == nil || !slices.Equal(a.Pools, []string{"mine"}) ||
		*d.ListValueUSD != "5" || d.UnpricedRequests != 1 || *d.Ratio != 0.5 || *d.FeeUSD != "10" || !d.RenewsAt.After(p.now) || len(d.Windows) != 3 {
		t.Fatalf("%+v %+v", a, d)
	}
	for _, r := range d.Windows {
		if r.Source != plans.Estimated {
			t.Fatalf("%+v", r)
		}
		switch r.Kind {
		case plans.FiveHour: // Only the use since the window began counts.
			if *r.PercentUsed != 75 || !r.ResetsAt.Equal(a.LastUsed.Add(5*time.Hour)) {
				t.Fatalf("%+v", r)
			}
		case plans.Weekly: // The oldest request leaves a rolling window first.
			if *r.PercentUsed != 5 || !r.ResetsAt.Equal(registered.Add(time.Hour).AddDate(0, 0, 7)) {
				t.Fatalf("%+v", r)
			}
		case plans.Monthly:
			if r.PercentUsed != nil || !r.ResetsAt.Equal(*d.RenewsAt) {
				t.Fatalf("%+v", r)
			}
		}
	}

	// An administrator sees the status of another person and nothing about money.
	seen := p.overview(p.bob)
	if len(seen.Accounts) != 2 || seen.Accounts[0].Details != nil || seen.Accounts[0].Status != accountActive || seen.Accounts[1].Details == nil || len(seen.Pools) != 2 {
		t.Fatalf("%+v", seen)
	}
	raw, _ := json.Marshal(seen.Accounts[0])
	if strings.Contains(string(raw), "USD") {
		t.Fatal(string(raw))
	}
	// A member sees only their own accounts, and a service acts for its person.
	if out := p.overview(p.carol); len(out.Accounts) != 0 || len(out.Pools) != 0 {
		t.Fatalf("%+v", out)
	}
	agent := p.must(p.alice, "service.create", map[string]any{"Name": "agent", "Scope": p.ws, "Role": "viewer", "Permissions": []string{"view"}}).(identity.IssuedService).ID
	if out := p.overview(agent); len(out.Accounts) != 1 || out.Accounts[0].Key != "a" || out.Accounts[0].Details == nil {
		t.Fatalf("%+v", out)
	}

	// The estimate reaches its limit and still does not block the account.
	p.spend("a", p.alice, "40", p.now)
	p.alias(route{Pool: "mine", Model: "m"})
	p.now = p.now.Add(2 * time.Minute)
	p.s.refreshEstimates(p.ws, p.s.space(p.ws), p.now)
	if _, spent := p.s.space(p.ws).Credentials["a"].nextReset(p.now); !spent {
		t.Fatal("the planner does not see the estimate")
	}
	if _, err := p.planToken(p.issue(p.alice, "").Token, chatOp, nil); err != nil {
		t.Fatal("an estimate blocked the account", err)
	}
	if a := p.overview(p.alice).Accounts[0]; a.Status != accountActive {
		t.Fatalf("%+v", a)
	}
}

func TestAccountUsagePoolPrivacy(t *testing.T) {
	t.Parallel()
	p := newPeople(t)
	p.role(p.bob, identity.Admin)
	p.account(p.alice, "alice-active")
	p.account(p.bob, "bob-active")
	p.account(p.bob, "bob-blocked")
	p.must(p.alice, "pool.set", pool{Name: "alice", Members: members("alice-active")})
	p.must(p.bob, "pool.set", pool{Name: "bob", Members: members("bob-active", "bob-blocked")})

	observed := p.now.Truncate(time.Second)
	aliceReset := observed.Add(4 * time.Hour)
	bobReset := observed.Add(3 * time.Hour)
	p.edit("alice-active", func(c *credential) {
		c.Usage.Reports = []plans.Reading{reading(plans.FiveHour, 80, aliceReset, observed)}
	})
	p.edit("bob-active", func(c *credential) {
		c.Usage.Reports = []plans.Reading{reading(plans.FiveHour, 80, bobReset, observed)}
	})
	recovery := observed.Add(5 * time.Hour)
	blocked := p.s.space(p.ws).Credentials["bob-blocked"]
	p.s.Routing.ApplyReport(blocked.candidate(p.ws), recovery, p.now, p.now)

	wantPools := []struct {
		name, owner     string
		total           int
		reset, depleted time.Time
	}{
		{"alice", p.alice, 1, aliceReset, observed.Add(15 * time.Minute)},
		{"bob", p.bob, 2, bobReset, observed.Add(30 * time.Minute)},
	}
	for _, viewer := range []string{p.alice, p.bob} {
		overview := p.overview(viewer)
		if len(overview.Pools) != 2 || len(overview.Accounts) != 3 {
			t.Fatalf("unexpected overview: %+v", overview)
		}
		for i, want := range wantPools {
			row := overview.Pools[i]
			if row.Name != want.name || row.Owner != want.owner || row.Strategy != resetSoonest ||
				row.Available != 1 || row.Total != want.total {
				t.Errorf("unexpected pool for viewer %s: %+v", viewer, row)
			}
			if want.owner == viewer {
				if row.NextReset == nil || !row.NextReset.Equal(want.reset) ||
					row.DepletedAt == nil || !row.DepletedAt.Equal(want.depleted) {
					t.Errorf("owner of %s should see reset %s and depletion %s: %+v", want.name, want.reset, want.depleted, row)
				}
			} else if row.NextReset != nil || row.DepletedAt != nil {
				t.Errorf("viewer %s can see private timing for pool %s: %+v", viewer, want.name, row)
			}
		}
		for _, row := range overview.Accounts[:2] {
			if row.Status != accountActive || row.Until != nil {
				t.Errorf("unexpected active account for viewer %s: %+v", viewer, row)
			}
		}
		if row := overview.Accounts[2]; row.Key != "bob-blocked" || row.Status != accountWaiting ||
			row.Until == nil || !row.Until.Equal(recovery) {
			t.Errorf("unexpected blocked account for viewer %s: %+v", viewer, row)
		}
	}
}

func TestAccountStatuses(t *testing.T) {
	t.Parallel()
	p := newPeople(t)
	p.account(p.alice, "a")
	status := func() (accountStatus, *time.Time) {
		a := p.overview(p.alice).Accounts[0]
		// The list of credentials must not call an account active that needs its
		// owner.
		if listed := p.must(p.alice, "credential.list", struct{}{}).([]keyInfo)[0].AccountStatus; listed != a.Status {
			t.Errorf("credential.list reports %s, account.usage reports %s", listed, a.Status)
		}
		return a.Status, a.Until
	}
	c := p.s.space(p.ws).Credentials["a"].candidate(p.ws)
	for _, tc := range []struct {
		outcome routing.Outcome
		header  http.Header
		want    accountStatus
		until   bool
	}{
		{routing.Throttled, http.Header{"Retry-After": {"60"}}, accountWaiting, true},
		{routing.Throttled, nil, accountWaiting, true},
		{routing.Exhausted, http.Header{"Retry-After": {"60"}}, accountWaiting, true},
		{routing.Exhausted, nil, accountExhausted, true},
		{routing.Unauthorized, nil, accountReconnect, false},
	} {
		p.s.Routing = routing.State{}
		p.s.Routing.ObserveResponse(c, tc.outcome, tc.header, 0, p.now, routing.HealthConfig{})
		if got, until := status(); got != tc.want || (until != nil) != tc.until {
			t.Errorf("%s %v: %s %v", tc.outcome, tc.header, got, until)
		}
	}
	p.s.Routing = routing.State{}
	for name, f := range map[string]func(*credential){
		"rejected report": func(c *credential) { c.Usage.Poll = usagePoll{Revision: c.Revision, Rejected: true} },
		"expired key":     func(c *credential) { c.ExpiresAt = p.now.Add(-time.Hour) },
		"failed secret":   func(c *credential) { c.Status.Verified, c.Status.LastAttempt = false, p.now.Add(-time.Hour) },
	} {
		before := p.s.space(p.ws).Credentials["a"]
		p.edit("a", f)
		if got, _ := status(); got != accountReconnect {
			t.Errorf("%s: %s", name, got)
		}
		p.edit("a", func(c *credential) { *c = before })
	}
	p.edit("a", func(c *credential) { c.Owner, c.Attestation = "", nil })
	if raw, err := json.Marshal(p.must(p.alice, "credential.list", struct{}{})); err != nil || strings.Contains(string(raw), "AccountStatus") {
		t.Fatalf("a shared credential has an account status: %v %s", err, raw)
	}
}

func TestVendorReportBlocks(t *testing.T) {
	t.Parallel()
	now := time.Now()
	c := routing.Candidate{Namespace: "w", Provider: "p", Account: "p/a", Key: "a"}
	end := now.Add(48 * time.Hour)
	for _, tc := range []struct {
		name    string
		outcome routing.Outcome
		header  http.Header
		until   time.Time
		started time.Duration
		want    time.Duration // The end of the block after the report.
	}{
		{"new limit", "", nil, end, 0, 48 * time.Hour},
		{"guess with a known reset", routing.Exhausted, nil, now.Add(2 * time.Minute), time.Second, 2 * time.Minute},
		{"recovered guess", routing.Exhausted, nil, time.Time{}, time.Second, 0},
		{"report from before the refusal", routing.Exhausted, nil, time.Time{}, -time.Second, 10 * time.Minute},
		{"time from the provider", routing.Exhausted, http.Header{"Retry-After": {"3600"}}, time.Time{}, time.Second, time.Hour},
		{"later window", routing.Exhausted, http.Header{"Retry-After": {"3600"}}, end, time.Second, 48 * time.Hour},
		{"request rate", routing.Throttled, nil, time.Time{}, time.Second, time.Minute},
		{"rejected key", routing.Unauthorized, nil, end, time.Second, time.Minute},
	} {
		var s routing.State
		if tc.outcome != "" {
			s.ObserveResponse(c, tc.outcome, tc.header, 0, now, routing.HealthConfig{})
		}
		later := now.Add(tc.started)
		s.ApplyReport(c, tc.until, later, now.Add(2*time.Second))
		b := s.Block(c, now.Add(2*time.Second))
		if (b == nil) != (tc.want == 0) || b != nil && b.Until.Sub(now).Round(time.Second) != tc.want {
			t.Errorf("%s: %+v", tc.name, b)
		}
	}
	// A report never ends a refusal beneath its block, in either order.
	hour := http.Header{"Retry-After": {"3600"}}
	for name, establish := range map[string]func(*routing.State){
		"throttle before the report": func(s *routing.State) {
			s.ObserveResponse(c, routing.Throttled, hour, 0, now, routing.HealthConfig{})
			s.ApplyReport(c, now.Add(2*time.Hour), now.Add(time.Second), now.Add(time.Second))
		},
		"exhausted until a named time": func(s *routing.State) {
			s.ObserveResponse(c, routing.Exhausted, hour, 0, now, routing.HealthConfig{})
			s.ApplyReport(c, now.Add(2*time.Hour), now.Add(time.Second), now.Add(time.Second))
		},
		"response that started before the report": func(s *routing.State) {
			s.ApplyReport(c, now.Add(2*time.Hour), now.Add(-time.Second), now.Add(-time.Second))
			s.ObserveResponse(c, routing.Throttled, hour, 10*time.Second, now, routing.HealthConfig{})
		},
		"two reports": func(s *routing.State) {
			s.ObserveResponse(c, routing.Throttled, hour, 0, now, routing.HealthConfig{})
			s.ApplyReport(c, now.Add(2*time.Hour), now.Add(time.Second), now.Add(time.Second))
			s.ApplyReport(c, now.Add(3*time.Hour), now.Add(2*time.Second), now.Add(2*time.Second))
		},
		"guess after a throttle": func(s *routing.State) {
			s.ObserveResponse(c, routing.Throttled, http.Header{"Retry-After": {"3600"}}, 0, now, routing.HealthConfig{})
			s.ObserveResponse(c, routing.Exhausted, nil, 10*time.Second, now, routing.HealthConfig{KeyCooldown: 2 * time.Hour})
		},
	} {
		for _, until := range []time.Time{{}, now.Add(10 * time.Minute)} {
			var s routing.State
			establish(&s)
			if b := s.Block(c, now.Add(2*time.Second)); b == nil || !b.Until.After(now.Add(90*time.Minute)) {
				t.Fatalf("%s: %+v", name, b)
			}
			at := now.Add(5 * time.Minute)
			s.ApplyReport(c, until, at, at)
			if b := s.Block(c, at); b == nil || !b.Until.Equal(now.Add(time.Hour)) {
				t.Errorf("%s: a report ended the refusal: %+v", name, b)
			}
			at = now.Add(time.Hour)
			s.ApplyReport(c, time.Time{}, at, at)
			if b := s.Block(c, at); b != nil {
				t.Errorf("%s: the refusal outlived its time: %+v", name, b)
			}
		}
	}
	// A later report ends the block of an earlier one before its time.
	var s routing.State
	s.ApplyReport(c, end, now, now)
	s.ApplyReport(c, time.Time{}, now.Add(time.Minute), now.Add(time.Minute))
	if s.Block(c, now.Add(time.Minute)) != nil {
		t.Fatal("a recovered plan stayed blocked")
	}
}

func TestPoolReset(t *testing.T) {
	t.Parallel()
	p := newPeople(t)
	p.account(p.alice, "a")
	p.account(p.alice, "a2")
	p.must(p.alice, "pool.set", pool{Name: "mine", Members: members("a", "a2")})
	p.edit("a", func(c *credential) {
		c.Usage.Reports = []plans.Reading{reading(plans.FiveHour, 10, p.now.Add(time.Hour), p.now)}
		p.s.Routing.ApplyReport(c.candidate(p.ws), p.now.Add(48*time.Hour), p.now, p.now)
	})
	p.edit("a2", func(c *credential) {
		c.Usage.Reports = []plans.Reading{reading(plans.FiveHour, 10, p.now.Add(3*time.Hour), p.now)}
	})
	want := *p.s.space(p.ws).Credentials["a2"].Usage.Reports[0].ResetsAt
	if u := p.overview(p.alice).Pools[0]; u.Available != 1 || u.NextReset == nil || !u.NextReset.Equal(want) {
		t.Fatalf("the reset of a blocked account's short window counts: %+v", u)
	}
	// An account without a block can serve beyond a used-up window.
	p.edit("a2", func(c *credential) {
		c.Usage.Reports = []plans.Reading{reading(plans.FiveHour, 100, want, p.now), reading(plans.Weekly, 10, want.Add(48*time.Hour), p.now)}
	})
	if u := p.overview(p.alice).Pools[0]; u.Available != 1 || u.NextReset == nil || !u.NextReset.Equal(want) {
		t.Fatalf("the reset of a used-up window is missing: %+v", u)
	}
}

// The usage record has the arrival of a request. A queue delays its admission.
func TestOpeningRequestCounts(t *testing.T) {
	t.Parallel()
	p := newPeople(t)
	p.account(p.alice, "a")
	p.must(p.alice, "credential.set", map[string]any{"Name": "a", "Provider": "plan", "Plan": plans.Plan{Name: "Pro", Windows: []plans.Window{{Kind: plans.FiveHour, Anchor: plans.FirstUse, LimitUSD: "4"}}}})
	check := func(percent float64, start time.Time) {
		t.Helper()
		p.s.refreshEstimates(p.ws, p.s.space(p.ws), p.now)
		w := p.overview(p.alice).Accounts[0].Details.Windows
		if len(w) != 1 || *w[0].PercentUsed != percent || !w[0].ResetsAt.Equal(start.Add(5*time.Hour)) {
			t.Fatalf("%+v", w)
		}
	}
	request := func(arrived, admitted time.Time) {
		p.now = admitted
		p.edit("a", func(c *credential) { *c = c.use(arrived, admitted) })
		p.spend("a", p.alice, "1", arrived)
	}
	first := p.now.Add(time.Hour)
	request(first, first.Add(time.Minute))
	check(25, first)
	// An earlier request can leave the queue later.
	request(first.Add(-time.Second), first.Add(2*time.Minute))
	check(50, first.Add(-time.Second))
	request(first.Add(time.Hour), first.Add(time.Hour))
	check(75, first.Add(-time.Second))
	// The next window opens while the request waits.
	next := first.Add(5*time.Hour - 10*time.Second)
	request(next, next.Add(time.Minute))
	check(25, next)
}

func TestRecoveryOfABlockAndAQuota(t *testing.T) {
	t.Parallel()
	p := newPeople(t)
	p.account(p.alice, "a")
	p.account(p.alice, "a2")
	p.must(p.alice, "pool.set", pool{Name: "mine", Members: members("a", "a2")})
	// The available account runs out after 12 hours.
	p.edit("a", func(c *credential) {
		c.Usage.Reports = []plans.Reading{reading(plans.Weekly, 80, p.now.Add(5*24*time.Hour), p.now)}
	})
	c := p.s.space(p.ws).Credentials["a2"].candidate(p.ws)
	p.s.Routing.ObserveResponse(c, routing.Throttled, http.Header{"Retry-After": {"600"}}, 0, p.now, routing.HealthConfig{})
	p.s.Routing.UpdateQuota(c, http.Header{"X-Ratelimit-Remaining-Tokens": {"0"}, "X-Ratelimit-Reset-Tokens": {"20h"}}, p.now)
	want := p.now.Add(20 * time.Hour)
	out := p.overview(p.alice)
	if a := out.Accounts[1]; a.Status != accountWaiting || a.Until == nil || !a.Until.Equal(want) {
		t.Fatalf("%+v", a)
	}
	if out.Pools[0].DepletedAt == nil {
		t.Fatalf("the end of the block hid the depletion: %+v", out.Pools[0])
	}
}

// A report stays in use until its window ends. Its age must not change the rate.
func TestDepletionOfAnOldReport(t *testing.T) {
	t.Parallel()
	start := time.Date(2026, 5, 4, 11, 0, 0, 0, time.UTC)
	at := func(hours float64) time.Time { return start.Add(time.Duration(hours * float64(time.Hour))) }
	account := func(percent, observed float64) credential {
		return credential{
			Plan:  &plans.Plan{Windows: []plans.Window{{Kind: plans.FiveHour, Anchor: plans.FirstUse, LimitUSD: "10"}}},
			Usage: planUsage{Reports: []plans.Reading{reading(plans.FiveHour, percent, at(5), at(observed))}},
		}
	}
	for _, tc := range []struct {
		name     string
		accounts []credential
		now      float64
		want     float64 // Zero is no projection.
	}{
		{"new report", []credential{account(80, 1)}, 1, 1.25},
		{"the same report later", []credential{account(80, 1)}, 1.2, 1.25},
		{"a slow rate during a long outage", []credential{account(40, 1)}, 2.4, 2.5},
		{"a passed end before the next report", []credential{account(80, 1)}, 1.5, 1.25},
		{"a passed end that the accounts disproved", []credential{account(80, 1)}, 2.1, 0},
		{"a measured end", []credential{account(100, 1)}, 4, 1},
		{"measured in the first minutes", []credential{account(10, 0.25)}, 2, 0},
		// The first account has 40 of 100 left after two hours at its rate.
		{"reports of different ages", []credential{account(30, 1), account(50, 2)}, 2.1, 2 + 90/55.0},
		{"an account that ended before the other report", []credential{account(80, 1), account(20, 2)}, 2, 2 + 80/90.0},
	} {
		got := depletion(tc.accounts, at(tc.now))
		if want := at(tc.want).Truncate(time.Second); got.IsZero() != (tc.want == 0) || !got.IsZero() && got.Sub(want).Abs() > time.Second {
			t.Errorf("%s: %v, want %v", tc.name, got, want)
		}
	}
}

// Months do not have 30 days.
func TestDepletionInAShortMonth(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 2, 3, 0, 0, 0, 0, time.UTC)
	reset := time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC)
	for name, w := range map[string]plans.Window{
		"calendar":             {Kind: plans.Monthly, Anchor: plans.Calendar},
		"cycle":                {Kind: plans.Monthly, Anchor: plans.Cycle},
		"cycle without a date": {Kind: plans.Monthly, Anchor: plans.Cycle},
	} {
		plan := plans.Plan{Windows: []plans.Window{w}}
		if name == "cycle" {
			plan.CycleStart = reset
		}
		c := credential{Plan: &plan, Usage: planUsage{Reports: []plans.Reading{reading(plans.Monthly, 80, reset, now)}}}
		if got := depletion([]credential{c}, now).Sub(now); got != 12*time.Hour {
			t.Errorf("%s: %v", name, got)
		}
	}
}

func TestDepletionWithBlockedAccounts(t *testing.T) {
	t.Parallel()
	const day = 24 * time.Hour
	for _, tc := range []struct {
		name     string
		outcome  routing.Outcome
		header   http.Header
		depleted bool
	}{
		{"it recovers first", routing.Throttled, http.Header{"Retry-After": {"300"}}, false},
		{"it recovers later", routing.Exhausted, http.Header{"Retry-After": {"72000"}}, true},
		{"its recovery is a guess", routing.Exhausted, nil, true},
		{"it needs a new key", routing.Unauthorized, nil, true},
	} {
		p := newPeople(t)
		p.account(p.alice, "a")
		p.account(p.alice, "a2")
		p.must(p.alice, "pool.set", pool{Name: "mine", Members: members("a", "a2")})
		// The rate of the available account ends its allowance after 12 hours.
		p.edit("a", func(c *credential) {
			c.Usage.Reports = []plans.Reading{reading(plans.Weekly, 80, p.now.Add(5*day), p.now)}
		})
		p.s.Routing.ObserveResponse(p.s.space(p.ws).Credentials["a2"].candidate(p.ws), tc.outcome, tc.header, 0, p.now, routing.HealthConfig{})
		if u := p.overview(p.alice).Pools[0]; u.Available != 1 || (u.DepletedAt != nil) != tc.depleted {
			t.Errorf("%s: %+v", tc.name, u)
		}
	}
}

func TestDepletion(t *testing.T) {
	t.Parallel()
	now := time.Now().UTC()
	account := func(list ...plans.Reading) credential { return credential{Usage: planUsage{Reports: list}} }
	limited := func(limit string, r plans.Reading) credential {
		c := account(r)
		c.Plan = &plans.Plan{Windows: []plans.Window{{Kind: r.Kind, Anchor: plans.FirstUse, LimitUSD: limit}}}
		return c
	}
	weekly := func(percent float64, left time.Duration) plans.Reading {
		return reading(plans.Weekly, percent, now.Add(left), now)
	}
	const day = 24 * time.Hour
	for _, tc := range []struct {
		name     string
		accounts []credential
		want     time.Duration
	}{
		{"one account", []credential{account(weekly(80, 5*day))}, 12 * time.Hour},
		{"a second account shares the work", []credential{limited("10", weekly(80, 5*day)), limited("10", weekly(0, 5*day))}, 3 * day},
		{"a small account does not decide", []credential{limited("10", weekly(90, 5*day)), limited("1000", weekly(10, 5*day))}, 0},
		{"a large account decides", []credential{limited("10", weekly(0, 5*day)), limited("30", weekly(75, 5*day))}, 37*time.Hour + 20*time.Minute},
		{"unknown allowances", []credential{account(weekly(80, 5*day)), account(weekly(80, 5*day))}, 0},
		{"one unknown allowance", []credential{limited("10", weekly(80, 5*day)), account(weekly(80, 5*day))}, 0},
		{"the window resets first", []credential{account(weekly(20, 5*day))}, 0},
		{"no data for one account", []credential{limited("10", weekly(80, 5*day)), account()}, 0},
		{"no use", []credential{account(weekly(0, 5*day))}, 0},
		{"first minutes", []credential{account(weekly(50, 7*day-time.Minute))}, 0},
		{"no accounts", nil, 0},
		{"another window resets first", []credential{account(weekly(80, 5*day), reading(plans.FiveHour, 0, now.Add(5*time.Minute), now))}, 0},
		{"an unmeasured window resets first", []credential{account(weekly(80, 5*day), plans.Reading{Kind: plans.FiveHour, ResetsAt: new(now.Add(time.Hour))})}, 0},
		{"another window ended", []credential{account(weekly(80, 5*day), reading(plans.Daily, 100, now.Add(-time.Minute), now))}, 12 * time.Hour},
		{"another window resets later", []credential{account(weekly(80, 5*day), reading(plans.Daily, 0, now.Add(13*time.Hour), now))}, 12 * time.Hour},
		{"another account resets first", []credential{
			{Plan: limited("10", weekly(80, 5*day)).Plan, Usage: planUsage{Reports: []plans.Reading{weekly(80, 5*day)}}},
			{Plan: limited("10", weekly(80, 5*day)).Plan, Usage: planUsage{Reports: []plans.Reading{weekly(80, 5*day), reading(plans.FiveHour, 0, now.Add(time.Hour), now)}}},
		}, 0},
		{"the shorter window ends first", []credential{account(weekly(80, 5*day), reading(plans.FiveHour, 90, now.Add(2*time.Hour), now))}, 20 * time.Minute},
	} {
		got := depletion(tc.accounts, now)
		if got.IsZero() != (tc.want == 0) || !got.IsZero() && got.Sub(now).Round(time.Minute) != tc.want {
			t.Errorf("%s: %v", tc.name, got.Sub(now))
		}
	}
}

func TestAccountAlerts(t *testing.T) {
	t.Parallel()
	p := newPeople(t)
	p.account(p.alice, "a")
	p.account(p.alice, "a2")
	p.must(p.alice, "pool.set", pool{Name: "mine", Members: members("a", "a2")})
	p.must(p.alice, "monitor.configure", monitor.Config{Rules: []monitor.Rule{
		{Name: "half", Kind: monitor.PoolCapacity, Threshold: 50},
		{Name: "runout", Kind: monitor.PoolCapacity, Metric: monitor.Depletion, Threshold: 24},
		{Name: "key", Kind: monitor.CredentialState, Threshold: 3},
		{Name: "bill", Kind: monitor.Renewal, Threshold: 3},
	}})
	for _, invalid := range []monitor.Rule{
		{Name: "x", Kind: monitor.PoolCapacity, Threshold: 101}, {Name: "x", Kind: monitor.PoolCapacity, Metric: monitor.Tokens, Threshold: 1},
		{Name: "x", Kind: monitor.Renewal, Threshold: 1.5}, {Name: "x", Kind: monitor.Anomaly, Dimension: monitor.ByKey, Metric: monitor.Depletion, Threshold: 2},
	} {
		if _, err := p.call(p.alice, "monitor.configure", monitor.Config{Rules: []monitor.Rule{invalid}}); err == nil {
			t.Errorf("accepted %+v", invalid)
		}
	}
	alerts := func() []string {
		t.Helper()
		p.s.notifyAccounts(p.ws, p.s.space(p.ws), p.now)
		raw, _ := json.Marshal(p.must(p.alice, "monitor.get", struct{}{}))
		var out struct{ Alerts []monitor.Alert }
		if err := json.Unmarshal(raw, &out); err != nil {
			t.Fatal(err)
		}
		list := []string{}
		for _, a := range out.Alerts {
			list = append(list, a.Event.Rule.Name+" "+a.Event.Scope)
		}
		return list
	}
	if got := alerts(); len(got) != 0 {
		t.Fatal(got)
	}
	c := p.s.space(p.ws).Credentials["a"].candidate(p.ws)
	p.s.Routing.ObserveResponse(c, routing.Unauthorized, nil, 0, p.now, routing.HealthConfig{KeyCooldown: 24 * time.Hour})
	want := []string{"half mine", "key a/rejected"}
	if got := alerts(); !slices.Equal(got, want) {
		t.Fatal(got)
	}
	// The same problem raises no second alert.
	p.now = p.now.Add(time.Minute)
	if got := alerts(); !slices.Equal(got, want) {
		t.Fatal(got)
	}
	renews := p.now.AddDate(0, 0, 2)
	expires := p.now.AddDate(0, 0, 3)
	p.must(p.alice, "credential.set", map[string]any{"Name": "a2", "Provider": "plan", "ExpiresAt": expires, "Plan": plans.Plan{CycleStart: renews}})
	p.edit("a2", func(c *credential) {
		c.Usage.Reports = []plans.Reading{reading(plans.Weekly, 90, p.now.AddDate(0, 0, 5), p.now)}
	})
	// Another window that resets first ends the projection.
	quiet := p.s.space(p.ws).Credentials["a2"].Usage.Reports
	p.edit("a2", func(c *credential) {
		c.Usage.Reports = append(slices.Clone(quiet), reading(plans.FiveHour, 0, p.now.Add(time.Hour), p.now))
	})
	if u := p.overview(p.alice).Pools[0]; u.DepletedAt != nil {
		t.Fatalf("%+v", u)
	}
	want = append(want, "key a2/"+expires.Format(time.DateOnly), "bill a2/"+renews.Format(time.DateOnly))
	if got := alerts(); !slices.Equal(got, want) {
		t.Fatal(got)
	}
	p.edit("a2", func(c *credential) { c.Usage.Reports = quiet })
	want = append(want, "runout mine")
	if got := alerts(); !slices.Equal(got, want) {
		t.Fatal(got)
	}
	// Each cycle raises its own alert.
	p.now = p.now.AddDate(0, 1, 0)
	if got := alerts(); !slices.Contains(got, "bill a2/"+renews.AddDate(0, 1, 0).Format(time.DateOnly)) {
		t.Fatal(got)
	}
}

// usageVendor answers the usage API without network access.
type usageVendor struct {
	calls  atomic.Int32
	mu     sync.Mutex
	status int
	body   string
	during func()
}

func (v *usageVendor) RoundTrip(r *http.Request) (*http.Response, error) {
	v.calls.Add(1)
	v.mu.Lock()
	status, body, during := v.status, v.body, v.during
	v.mu.Unlock()
	if during != nil {
		during()
	}
	if r.URL.Host != "opencode.ai" || r.Header.Get("Authorization") != "Bearer s" {
		return nil, fmt.Errorf("unexpected request to %s", r.URL)
	}
	return &http.Response{StatusCode: status, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(body))}, nil
}

func (v *usageVendor) set(status int, body string) {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.status, v.body = status, body
}

func goUsage(weekly string, resets time.Time) string {
	at := resets.UTC().Format(time.RFC3339)
	return fmt.Sprintf(`{"usage":{"rolling":{"status":"ok","percent":10,"resetsAt":%q},"weekly":{"status":%q,"percent":40,"resetsAt":%q},"monthly":{"status":"ok","percent":20,"resetsAt":%q}}}`, at, weekly, at, at)
}

func TestPlanUsageReplicas(t *testing.T) {
	t.Parallel()
	g, person, _ := operationTestDB(t)
	vendor := &usageVendor{}
	resets := time.Now().Add(50 * time.Hour).Truncate(time.Second)
	vendor.set(200, goUsage("rate-limited", resets))
	g.client = &http.Client{Transport: vendor}
	other := &gateway{db: g.db, key: g.key, client: g.client}
	p := &accountPool{g: g, person: person}
	p.configure(t, "account.connect", map[string]any{"Service": "opencode-go", "Name": "go", "Pool": "plans", "Secret": "s", "OwnAccount": true})
	read := func() (c credential, block *routing.Block) {
		t.Helper()
		p.update(t, func(s *state) error {
			c = s.space(person.Workspace).Credentials["go"]
			block = s.Routing.Block(c.candidate(person.Workspace), time.Now())
			return nil
		})
		return c, block
	}
	// Both replicas see the due account, and one of them asks the vendor.
	poll := func() {
		t.Helper()
		var wg sync.WaitGroup
		for _, replica := range []*gateway{g, other, g, other} {
			wg.Go(func() {
				if _, err := replica.syncPlanUsage(t.Context()); err != nil {
					t.Error(err)
				}
			})
		}
		wg.Wait()
	}
	poll()
	c, block := read()
	if vendor.calls.Load() != 1 || len(c.Usage.Reports) != 3 || c.Usage.Poll.Failures != 0 || block == nil || !block.Until.Equal(resets) {
		t.Fatalf("%d %+v %+v", vendor.calls.Load(), c.Usage, block)
	}
	poll()
	if vendor.calls.Load() != 1 {
		t.Fatal("asked again within the interval")
	}
	rewind := func(d time.Duration) {
		p.update(t, func(s *state) error {
			c := s.space(person.Workspace).Credentials["go"]
			c.Usage.Poll.LastAttempt = c.Usage.Poll.LastAttempt.Add(-d)
			s.space(person.Workspace).Credentials["go"] = c
			return nil
		})
	}
	// A bad answer keeps the last report and the block, and slows the requests.
	vendor.set(200, `{"usage":{}}`)
	rewind(time.Hour)
	poll()
	if c, block = read(); vendor.calls.Load() != 2 || len(c.Usage.Reports) != 3 || c.Usage.Poll.Failures != 1 || block == nil {
		t.Fatalf("%+v %+v", c.Usage, block)
	}
	// The vendor restores the allowance before the reported time.
	vendor.set(200, goUsage("ok", resets))
	rewind(time.Hour)
	poll()
	if c, block = read(); block != nil || c.Usage.Poll.Failures != 0 {
		t.Fatalf("%+v %+v", c.Usage, block)
	}
	// A refusal makes the next report due after one minute.
	p.update(t, func(s *state) error {
		s.Routing.ObserveResponse(c.candidate(person.Workspace), routing.Exhausted, nil, 0, time.Now(), routing.HealthConfig{})
		return nil
	})
	poll()
	if vendor.calls.Load() != 3 {
		t.Fatal("asked at once after the refusal")
	}
	rewind(blockUsageDelay)
	time.Sleep(5 * time.Millisecond)
	poll()
	if _, block = read(); vendor.calls.Load() != 4 || block != nil {
		t.Fatalf("%d %+v", vendor.calls.Load(), block)
	}
	vendor.set(401, "{}")
	rewind(time.Hour)
	poll()
	if c, _ = read(); !c.Usage.Poll.Rejected {
		t.Fatalf("%+v", c.Usage)
	}
	// A failure without an answer keeps the last answer to the key.
	for _, tc := range []struct {
		status               int
		rejected, notCovered bool
	}{{503, true, false}, {403, false, true}, {500, false, true}, {401, true, false}} {
		vendor.set(tc.status, "{}")
		rewind(48 * time.Hour)
		poll()
		if c, _ = read(); c.Usage.Poll.Rejected != tc.rejected || c.Usage.Poll.NotCovered != tc.notCovered {
			t.Fatalf("%d: %+v", tc.status, c.Usage.Poll)
		}
	}
	// The owner replaces the key during the request. Its answer has no effect.
	vendor.set(200, goUsage("rate-limited", resets))
	vendor.mu.Lock()
	vendor.during = func() {
		p.update(t, func(s *state) error {
			c := s.space(person.Workspace).Credentials["go"]
			c.Revision, c.Usage = newID(), planUsage{}
			s.space(person.Workspace).Credentials["go"] = c
			return nil
		})
	}
	vendor.mu.Unlock()
	rewind(24 * time.Hour)
	if _, err := g.syncPlanUsage(t.Context()); err != nil {
		t.Fatal(err)
	}
	if c, block = read(); len(c.Usage.Reports) != 0 || block != nil {
		t.Fatalf("applied the report of a replaced key: %+v %+v", c.Usage, block)
	}
}

// A change during the secret lookup stops the request that the lookup prepared.
func TestPlanUsageRecheck(t *testing.T) { //nolint:paralleltest // Not parallel: changes the process environment.
	const installation = "installation"
	cloud, err := hybrid.New(hybrid.Config{Endpoint: "https://cloud.example.org", InstallationID: installation, Token: "token", SigningKey: make([]byte, 32), Validity: time.Hour, MaxAttempts: 1})
	if err != nil {
		t.Fatal(err)
	}
	for name, test := range map[string]struct {
		change func(*state, *space)
		sent   int32
	}{
		"unchanged":     {func(*state, *space) {}, 1},
		"expired lease": {func(s *state, _ *space) { s.Hybrid.Expires = time.Now().Add(-time.Second) }, 0},
		"replaced key":  {func(_ *state, sp *space) { c := sp.Credentials["go"]; c.Revision = newID(); sp.Credentials["go"] = c }, 0},
		"shared key":    {func(_ *state, sp *space) { c := sp.Credentials["go"]; c.Owner = ""; sp.Credentials["go"] = c }, 0},
		"revoked key":   {func(_ *state, sp *space) { delete(sp.Credentials, "go") }, 0},
	} {
		t.Run(name, func(t *testing.T) {
			g, person, _ := operationTestDB(t)
			g.cloud = cloud
			ws := person.Workspace
			vendor := &usageVendor{}
			vendor.set(200, goUsage("ok", time.Now().Add(50*time.Hour)))
			g.client = &http.Client{Transport: vendor}
			var lookups atomic.Int32
			secretStore := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				lookups.Add(1)
				if err := g.db.Update(r.Context(), func(s *state) error { test.change(s, s.space(ws)); return nil }); err != nil {
					t.Error(err)
				}
				io.WriteString(w, `{"data":{"data":{"key":"s"}}}`)
			}))
			defer secretStore.Close()
			t.Setenv("STORE_TEST_TOKEN", "store")
			t.Setenv("SECRET_STORES", fmt.Sprintf(`[{"Workspace":%q,"Ref":"read","Purpose":"provider","Origin":"https://opencode.ai","Backend":"vault","Secret":"source","TokenEnv":"STORE_TEST_TOKEN","Endpoint":%q,"Mount":"kv","Field":"key"}]`, ws, secretStore.URL))
			// The secret client has no transport of its own.
			old := http.DefaultTransport
			http.DefaultTransport = secretStore.Client().Transport
			defer func() { http.DefaultTransport = old }()
			g.must(t, func(s *state) {
				now := time.Now().UTC()
				s.Hybrid = hybrid.State{InstallationID: installation, Version: 1, LastSync: now, Expires: now.Add(time.Hour)}
				if _, err := g.configure(s, person.Actor, ws, "account.connect", json.RawMessage(`{"Service":"opencode-go","Name":"go","Pool":"plans","Ref":"read","OwnAccount":true}`), now); err != nil {
					t.Fatal(err)
				}
			})
			if _, err := g.syncPlanUsage(t.Context()); err != nil {
				t.Fatal(err)
			}
			if lookups.Load() != 1 || vendor.calls.Load() != test.sent {
				t.Fatalf("%d secret lookups, %d usage requests", lookups.Load(), vendor.calls.Load())
			}
		})
	}
}

func TestPlanUsageNeedsTheOwner(t *testing.T) {
	t.Parallel()
	p := newPeople(t)
	p.g.reference.current = catalog.EmbeddedReference()
	p.must(p.alice, "account.connect", map[string]any{"Service": "opencode-go", "Name": "go", "Pool": "plans", "Secret": "s", "OwnAccount": true})
	p.account(p.alice, "a")
	job, due := p.g.dueUsageSync(p.s, p.now)
	if !due || job.key != "go" || job.reporter.URL != plans.OpenCodeGo.URL {
		t.Fatalf("%v %+v", due, job)
	}
	org := p.s.Identity.Teams[p.team].Organization
	p.s.Identity.Bindings[p.alice][org] = identity.Viewer
	if _, due := p.g.dueUsageSync(p.s, p.now); due {
		t.Fatal("asked with the key of an absent owner")
	}
	if _, ok := job.current(p.s); ok {
		t.Fatal("a claimed request outlived the access of the owner")
	}
	p.s.Identity.Bindings[p.alice][org] = identity.Owner
	// A shared key serves everybody, so its plan is nobody's own.
	p.edit("go", func(c *credential) { c.Owner = "" })
	if _, due := p.g.dueUsageSync(p.s, p.now); due {
		t.Fatal("asked with a shared credential")
	}
}

func TestUsagePollSchedule(t *testing.T) {
	t.Parallel()
	last := time.Now()
	for _, tc := range []struct {
		name          string
		poll          usagePoll
		used, blocked time.Duration
		want          time.Duration
	}{
		{"idle", usagePoll{}, -time.Hour, 0, idleUsageInterval},
		{"in use", usagePoll{}, time.Second, 0, usageInterval},
		{"refused", usagePoll{}, time.Second, time.Second, blockUsageDelay},
		{"first failure", usagePoll{Failures: 1}, time.Second, time.Second, usageInterval},
		{"more failures", usagePoll{Failures: 3}, 0, 0, 4 * usageInterval},
		{"many failures", usagePoll{Failures: 1000}, 0, 0, maxUsageInterval},
		{"no plan", usagePoll{NotCovered: true, Failures: 1}, time.Second, 0, uncoveredDelay},
	} {
		tc.poll.LastAttempt = last
		if got := tc.poll.next(last.Add(tc.used), last.Add(tc.blocked)).Sub(last); got != tc.want {
			t.Errorf("%s: %v", tc.name, got)
		}
	}
}
