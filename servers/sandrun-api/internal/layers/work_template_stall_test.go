// SPDX-License-Identifier: FSL-1.1-ALv2

package layers_test

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"connectrpc.com/connect"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/servers/sandrun-api/internal/api"
	"github.com/delinoio/mono/servers/sandrun-api/internal/layers"
	"github.com/delinoio/mono/servers/sandrun-api/internal/ownsandclient"
	"github.com/delinoio/mono/servers/sandrun-api/internal/ownsandclient/ownsandfake"
	"github.com/delinoio/mono/servers/sandrun-api/internal/testenv"
)

// stalledTemplateProvider blocks the template lookups of the listed templates
// until their context ends, like an OwnSand that does not answer.
type stalledTemplateProvider struct {
	*ownsandfake.Fake
	// armed is set when the lookups may stall. Profile creation also looks
	// the template up and must not stall.
	armed   atomic.Bool
	mu      sync.Mutex
	stalled map[string]bool
	lookups atomic.Int32
	// outerDeadline is the deadline of the fixture-owned context that the
	// test passes to the pass, in Unix nanoseconds. It bounds the fixture, so
	// a lookup that has no deadline of its own still ends.
	outerDeadline atomic.Int64
	// remaining and hasDeadline describe the context of the first stalled
	// lookup when it arrived, so the test can check the lookup budget.
	// hasDeadline is true only when the lookup context has a deadline that
	// differs from outerDeadline, that is, its own deadline.
	remaining   atomic.Int64
	hasDeadline atomic.Bool
}

func (p *stalledTemplateProvider) New(orgID, key string) (ownsandclient.Client, error) {
	client, err := p.Fake.New(orgID, key)
	if err != nil {
		return nil, err
	}
	return &stalledTemplateClient{Client: client, provider: p}, nil
}

type stalledTemplateClient struct {
	ownsandclient.Client
	provider *stalledTemplateProvider
}

func (c *stalledTemplateClient) TemplateGuestOS(ctx context.Context, templateID string) (ownsandv1.GuestOs, error) {
	p := c.provider
	p.mu.Lock()
	stalled := p.stalled[templateID]
	p.mu.Unlock()
	if p.armed.Load() && stalled {
		if p.lookups.Add(1) == 1 {
			deadline, ok := ctx.Deadline()
			// A lookup context that inherits the outer deadline unchanged
			// has no deadline of its own.
			p.hasDeadline.Store(ok && deadline.UnixNano() != p.outerDeadline.Load())
			p.remaining.Store(int64(time.Until(deadline)))
		}
		<-ctx.Done()
		return ownsandv1.GuestOs_GUEST_OS_UNSPECIFIED, connect.NewError(connect.CodeDeadlineExceeded, ctx.Err())
	}
	return c.Client.TemplateGuestOS(ctx, templateID)
}

// lookupBudgetTolerance is the scheduling delay that the test accepts between
// the engine creating the lookup context and the fake receiving the lookup.
const lookupBudgetTolerance = time.Second

// lookupBudgetWithinTolerance reports whether the remaining time of a lookup
// context matches the configured budget: at most the budget, and at least the
// budget less the scheduling tolerance.
func lookupBudgetWithinTolerance(remaining, budget time.Duration) bool {
	return remaining <= budget && remaining >= budget-lookupBudgetTolerance
}

// TestLookupBudgetToleranceRejectsLongerDeadline is the negative control of
// the lookup budget assertion: a lookup deadline of 3s must not pass for a 2s
// budget, so a lookup that outlives CreateTimeout fails the stall test.
func TestLookupBudgetToleranceRejectsLongerDeadline(t *testing.T) {
	t.Parallel()
	const budget = 2 * time.Second
	for _, tc := range []struct {
		name      string
		remaining time.Duration
		want      bool
	}{
		{"full budget", budget, true},
		{"small scheduling delay", budget - 50*time.Millisecond, true},
		{"three second deadline", 3 * time.Second, false},
		{"expired deadline", 0, false},
	} {
		if got := lookupBudgetWithinTolerance(tc.remaining, budget); got != tc.want {
			t.Errorf("%s: lookupBudgetWithinTolerance(%s, %s) = %t, want %t", tc.name, tc.remaining, budget, got, tc.want)
		}
	}
}

// TestStalledTemplateLookupEndsOrganizationPass verifies that a template
// lookup that reaches CreateTimeout ends the organization's pass, so two
// stalled templates delay the next organization by one budget, not two.
func TestStalledTemplateLookupEndsOrganizationPass(t *testing.T) {
	t.Parallel()
	const budget = 2 * time.Second
	timing := testenv.FastWorkTiming()
	timing.CreateTimeout = budget
	provider := &stalledTemplateProvider{Fake: ownsandfake.New(), stalled: map[string]bool{}}
	w := newWorkWorldWithOptions(t, provider.Fake, layers.Options{OwnSand: provider, WorkTiming: &timing})
	w.env.StopBackground()
	ctx := t.Context()

	// Two distinct stalled templates, each used by a warm profile.
	var warmIDs []string
	for _, name := range []string{"stalled-a", "stalled-b"} {
		template := api.NewID()
		w.fake.SetTemplate(w.osOrg, template, ownsandv1.GuestOs_GUEST_OS_LINUX)
		p := devProfileProto(name, 1, 0)
		p.Source = &sandrunv1.RunnerProfile_OwnsandTemplateId{OwnsandTemplateId: template}
		warmIDs = append(warmIDs, w.createProfile(t, p))
		provider.stalled[template] = true
	}

	// A healthy second organization with a warm profile.
	other := &workWorld{world: &world{env: w.env, fake: w.fake, l: w.l, org: w.env.NewOrg("bob")}, osOrg: api.NewID()}
	w.fake.AddOrg(other.osOrg, ownsandKey('b'))
	if _, err := other.setLink(other.org.Admin, other.osOrg, ownsandKey('b')); err != nil {
		t.Fatal(err)
	}
	healthyID := other.createProfile(t, devProfileProto("healthy", 1, 0))

	// Run the stalled pass under a fixture-owned context with a deadline
	// beyond the 2*budget upper bound of the stalled pass. If the lookup has
	// no deadline of its own, the fake ends at the outer deadline and the
	// test reports the missing deadline, not the Go package timeout.
	stalledCtx, cancelStalled := context.WithTimeout(ctx, 3*budget)
	defer cancelStalled()
	outerDeadline, _ := stalledCtx.Deadline()
	provider.outerDeadline.Store(outerDeadline.UnixNano())
	provider.armed.Store(true)
	start := time.Now()
	w.l.Engine.Pass(stalledCtx, w.org.ID)
	stalledPass := time.Since(start)
	if n := provider.lookups.Load(); n != 1 {
		t.Fatalf("stalled template lookups in one pass = %d, want 1 (the pass ends after the first stalled lookup)", n)
	}
	if !provider.hasDeadline.Load() {
		t.Fatal("stalled template lookup context has no deadline, want CreateTimeout")
	}
	if remaining := time.Duration(provider.remaining.Load()); !lookupBudgetWithinTolerance(remaining, budget) {
		t.Fatalf("template lookup deadline had %s remaining on arrival, want within %s of the %s CreateTimeout", remaining, lookupBudgetTolerance, budget)
	}
	if stalledPass < budget || stalledPass >= 2*budget {
		t.Fatalf("stalled pass took %s, want at least one and less than two budgets (%s)", stalledPass, budget)
	}
	w.l.Engine.Pass(ctx, other.org.ID)
	if got := time.Since(start); got >= 2*budget+budget/2 {
		t.Fatalf("healthy organization dispatched after %s, want within one stalled budget (%s)", got, budget)
	}
	if n := w.fake.Calls("CreateSandbox"); n != 1 {
		t.Fatalf("CreateSandbox calls = %d, want 1 for the healthy organization", n)
	}
	runnersOf := func(profileID string) int {
		t.Helper()
		var n int
		if err := w.env.DB.Pool.QueryRow(ctx, "SELECT count(*) FROM runners WHERE runner_profile_id = $1", profileID).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	if n := runnersOf(healthyID); n != 1 {
		t.Fatalf("healthy organization runners = %d, want 1", n)
	}
	for _, id := range warmIDs {
		if n := runnersOf(id); n != 0 {
			t.Fatalf("runners of stalled profile %s = %d, want 0", id, n)
		}
	}
}
