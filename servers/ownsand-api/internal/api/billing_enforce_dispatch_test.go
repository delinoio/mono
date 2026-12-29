// SPDX-License-Identifier: FSL-1.1-ALv2

package api_test

import (
	"context"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/servers/ownsand-api/internal/api"
	"github.com/delinoio/mono/servers/ownsand-api/internal/app"
	"github.com/delinoio/mono/servers/ownsand-api/internal/billing"
	"github.com/delinoio/mono/servers/ownsand-api/internal/db"
)

func TestBillingEnforcementDispatchesTargetsFromLaterPasses(t *testing.T) {
	t.Parallel()
	const interval = 5 * time.Second
	silent := newLateFixture(t, func(o *app.Options) {
		o.Timing.CommandWait = 30 * time.Second
		cfg := o.DB.Pool.Config()
		// The production default shared pool leaves two ordering slots.
		cfg.MaxConns = 4
		pool, err := pgxpool.NewWithConfig(t.Context(), cfg)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(pool.Close)
		o.DB = &db.DB{Pool: pool}
	})
	for range 10 {
		silent.create(t)
	}
	org := linkedOrg(t, silent.env, silent.fake, "bob", billingAccountB)
	dev, agent := setupAgent(t, silent.env, org, nil)
	responsive := &markerFixture{env: silent.env, org: org, dev: dev, agent: agent}
	id := responsive.create(t)

	enforcer := api.NewBillingEnforcer(silent.env.App.Service, interval)
	startFixtureLockWorker(t, "billing enforcement worker", func(ctx context.Context) struct{} {
		enforcer.Run(ctx)
		return struct{}{}
	})
	setOrgPhase(t, silent.env, silent.org, billing.PhaseSuspended)
	enforcer.Kick()
	silent.waitPauses(t, 1)

	setOrgPhase(t, silent.env, org, billing.PhaseSuspended)
	enforcer.Kick()
	if _, err := pollSandboxState(t.Context(), interval, org.OwnerClient.Sandbox, org.ID, id, ownsandv1.SandboxState_SANDBOX_STATE_PAUSED); err != nil {
		t.Fatalf("new suspension waited for the silent organization: %v", err)
	}
	setOrgPhase(t, silent.env, org, billing.PhaseAllowed)
	for range 5 {
		enforcer.Kick()
	}
	if _, err := pollSandboxState(t.Context(), interval, org.OwnerClient.Sandbox, org.ID, id, ownsandv1.SandboxState_SANDBOX_STATE_RUNNING); err != nil {
		t.Fatalf("new recovery waited for the silent organization: %v", err)
	}
	if pauses := pauseCommands(agent, id); pauses != 1 || resumeCommands(agent, id) != 1 {
		t.Fatalf("responsive sandbox got %d pauses and %d resumes, want one each", pauses, resumeCommands(agent, id))
	}
	if got := len(silent.waitPauses(t, 1)); got != 1 {
		t.Fatalf("silent organization got %d pauses, want one in flight with two ordering slots", got)
	}
}
