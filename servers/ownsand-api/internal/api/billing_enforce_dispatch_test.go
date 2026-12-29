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
	"github.com/delinoio/mono/servers/ownsand-api/internal/testenv"
)

func withTwoBillingOrderSlots(t *testing.T) testenv.Option {
	t.Helper()
	return func(o *app.Options) {
		cfg := o.DB.Pool.Config()
		// The production default shared pool leaves two ordering slots.
		cfg.MaxConns = 4
		pool, err := pgxpool.NewWithConfig(t.Context(), cfg)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(pool.Close)
		o.DB = &db.DB{Pool: pool}
	}
}

func TestBillingEnforcementDispatchesTargetsFromLaterPasses(t *testing.T) {
	t.Parallel()
	const interval = 5 * time.Second
	silent := newLateFixture(t, withTwoBillingOrderSlots(t), func(o *app.Options) {
		o.Timing.CommandWait = 30 * time.Second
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

func TestBillingEnforcementReselectsRecoveryAfterPauseCompletes(t *testing.T) {
	t.Parallel()
	silent := newLateFixture(t, func(o *app.Options) {
		o.Timing.CommandWait = 30 * time.Second
	})
	id := silent.create(t)
	org := linkedOrg(t, silent.env, silent.fake, "bob", billingAccountB)
	dev, agent := setupAgent(t, silent.env, org, nil)
	responsive := &markerFixture{env: silent.env, org: org, dev: dev, agent: agent}
	otherID := responsive.create(t)
	responsive.suspendAll(t, otherID)

	// Disable periodic selection so recovery must come from this kick.
	enforcer := api.NewBillingEnforcer(silent.env.App.Service, time.Hour)
	startFixtureLockWorker(t, "billing enforcement worker", func(ctx context.Context) struct{} {
		enforcer.Run(ctx)
		return struct{}{}
	})
	setOrgPhase(t, silent.env, silent.org, billing.PhaseSuspended)
	enforcer.Kick()
	pauseID := silent.waitPauses(t, 1)[0]
	silent.agent.SendUpdate(silent.agent.SetSandbox(id, ownsandv1.SandboxState_SANDBOX_STATE_PAUSED, 0))
	waitState(t, silent.org.OwnerClient, silent.org.ID, id, ownsandv1.SandboxState_SANDBOX_STATE_PAUSED)

	setOrgPhase(t, silent.env, silent.org, billing.PhaseAllowed)
	setOrgPhase(t, silent.env, org, billing.PhaseAllowed)
	enforcer.Kick()
	// The other resume proves that the dispatcher processed the recovery
	// selection while the first pause still held its ordering lock.
	waitState(t, org.OwnerClient, org.ID, otherID, ownsandv1.SandboxState_SANDBOX_STATE_RUNNING)
	if got := resumeCommands(silent.agent, id); got != 0 {
		t.Fatalf("sent %d resumes before the pause result", got)
	}
	sendPauseResult(silent.agent, pauseID, id)
	waitState(t, silent.org.OwnerClient, silent.org.ID, id, ownsandv1.SandboxState_SANDBOX_STATE_RUNNING)
	if pauses, resumes := pauseCommands(silent.agent, id), resumeCommands(silent.agent, id); pauses != 1 || resumes != 1 {
		t.Fatalf("sandbox got %d pauses and %d resumes, want one each", pauses, resumes)
	}
}
