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
	otherResume := holdResume(agent, otherID)
	enforcer.Kick()
	// The other resume proves that the dispatcher processed the recovery
	// selection while the first pause still held its ordering lock.
	awaitBillingResume(t, otherResume)
	unexpected := make(chan string, 1)
	watchBillingResumes(agent, unexpected)
	rejectResume(otherResume)
	waitLog(t, silent.env, `"msg":"billing_sandbox_resume_failed"`)
	if got := resumeCommands(silent.agent, id); got != 0 {
		t.Fatalf("sent %d resumes before the pause result", got)
	}
	sendPauseResult(silent.agent, pauseID, id)
	waitState(t, silent.org.OwnerClient, silent.org.ID, id, ownsandv1.SandboxState_SANDBOX_STATE_RUNNING)
	if pauses, resumes := pauseCommands(silent.agent, id), resumeCommands(silent.agent, id); pauses != 1 || resumes != 1 {
		t.Fatalf("sandbox got %d pauses and %d resumes, want one each", pauses, resumes)
	}
	assertNoBillingRetry(t, unexpected)
}

func TestBillingEnforcementReselectsSuspensionAfterResumeCompletes(t *testing.T) {
	t.Parallel()
	f := newMarkerFixtureWith(t, func(o *app.Options) {
		o.Timing.CommandWait = 30 * time.Second
	})
	id := f.create(t)
	f.suspendAll(t, id)
	resume := holdResume(f.agent, id)
	probeOrg := linkedOrg(t, f.env, f.fake, "bob", billingAccountB)
	dev, agent := setupAgent(t, f.env, probeOrg, nil)
	probe := &markerFixture{env: f.env, org: probeOrg, dev: dev, agent: agent}
	probeID := probe.create(t)

	// Disable periodic selection so the new suspension depends on its kick.
	enforcer := api.NewBillingEnforcer(f.env.App.Service, time.Hour)
	startFixtureLockWorker(t, "billing enforcement worker", func(ctx context.Context) struct{} {
		enforcer.Run(ctx)
		return struct{}{}
	})
	setOrgPhase(t, f.env, f.org, billing.PhaseAllowed)
	enforcer.Kick()
	awaitBillingResume(t, resume)

	setOrgPhase(t, f.env, f.org, billing.PhaseSuspended)
	setOrgPhase(t, f.env, probeOrg, billing.PhaseSuspended)
	enforcer.Kick()
	// The probe proves that the new pass finished selecting targets while
	// the first sandbox was still PAUSED with its pending resume marker.
	waitState(t, probeOrg.OwnerClient, probeOrg.ID, probeID, ownsandv1.SandboxState_SANDBOX_STATE_PAUSED)
	if got := pauseCommands(f.agent, id); got != 1 {
		t.Fatalf("sent %d pauses before the resume result, want only the original pause", got)
	}
	resume.Release()
	testenv.Eventually(t, "billing pauses the sandbox again without another kick", func() bool {
		return pauseCommands(f.agent, id) == 2
	})
	waitState(t, f.org.OwnerClient, f.org.ID, id, ownsandv1.SandboxState_SANDBOX_STATE_PAUSED)
	if got := resumeCommands(f.agent, id); got != 1 {
		t.Fatalf("sent %d resumes, want one", got)
	}
}

func TestBillingEnforcementResumeRejectionsWaitForAnotherPass(t *testing.T) {
	t.Parallel()
	f := newMarkerFixtureWith(t, func(o *app.Options) {
		o.Timing.CommandWait = 30 * time.Second
	})
	ids := []string{f.create(t), f.create(t)}
	f.suspendAll(t, ids...)
	probeOrg := linkedOrg(t, f.env, f.fake, "bob", billingAccountB)
	dev, agent := setupAgent(t, f.env, probeOrg, nil)
	probe := &markerFixture{env: f.env, org: probeOrg, dev: dev, agent: agent}
	probeID := probe.create(t)

	resumes := make(chan *ownsandv1.AgentCommand, len(ids))
	f.agent.SetOnCommand(func(a *testenv.FakeAgent, cmd *ownsandv1.AgentCommand) *ownsandv1.AgentCommandResult {
		if cmd.GetResumeSandbox() == nil {
			return a.DefaultAnswer(cmd)
		}
		resumes <- cmd
		return nil
	})
	enforcer := api.NewBillingEnforcer(f.env.App.Service, time.Hour)
	startFixtureLockWorker(t, "billing enforcement worker", func(ctx context.Context) struct{} {
		enforcer.Run(ctx)
		return struct{}{}
	})
	setOrgPhase(t, f.env, f.org, billing.PhaseAllowed)
	enforcer.Kick()
	// Hold both results until a later pass has seen both resume markers.
	holds := make(map[string]*resumeHold, len(ids))
	for range ids {
		select {
		case cmd := <-resumes:
			id := cmd.GetResumeSandbox().GetSandboxId()
			holds[id] = &resumeHold{agent: f.agent, held: cmd}
		case <-time.After(fixtureLockTimeout):
			t.Fatal("the first pass did not send both resumes")
		}
	}
	setOrgPhase(t, f.env, probeOrg, billing.PhaseSuspended)
	enforcer.Kick()
	waitState(t, probeOrg.OwnerClient, probeOrg.ID, probeID, ownsandv1.SandboxState_SANDBOX_STATE_PAUSED)

	unexpected := make(chan string, len(ids))
	watchBillingResumes(f.agent, unexpected)
	for _, id := range ids {
		hold := holds[id]
		if hold == nil {
			t.Fatalf("the first pass did not send a resume for sandbox %s", id)
		}
		rejectResume(hold)
	}
	testenv.Eventually(t, "both resumes are rejected", func() bool {
		return countLogs(f.env, `"msg":"billing_sandbox_resume_failed"`) == len(ids)
	})
	assertNoBillingRetry(t, unexpected)

	enforcer.Kick()
	for _, id := range ids {
		waitState(t, f.org.OwnerClient, f.org.ID, id, ownsandv1.SandboxState_SANDBOX_STATE_RUNNING)
		if got := resumeCommands(f.agent, id); got != 2 {
			t.Fatalf("sandbox %s got %d resumes, want one rejected attempt and one retry after the kick", id, got)
		}
	}
}

func awaitBillingResume(t *testing.T, hold *resumeHold) {
	t.Helper()
	select {
	case <-hold.received:
	case <-time.After(fixtureLockTimeout):
		t.Fatal("the billing resume did not reach the agent")
	}
}

func watchBillingResumes(agent *testenv.FakeAgent, observed chan<- string) {
	agent.SetOnCommand(func(a *testenv.FakeAgent, cmd *ownsandv1.AgentCommand) *ownsandv1.AgentCommandResult {
		if resume := cmd.GetResumeSandbox(); resume != nil {
			select {
			case observed <- resume.GetSandboxId():
			default:
			}
		}
		return a.DefaultAnswer(cmd)
	})
}

func assertNoBillingRetry(t *testing.T, observed <-chan string) {
	t.Helper()
	select {
	case id := <-observed:
		t.Fatalf("retried resume of sandbox %s without a new pass", id)
	case <-time.After(time.Second):
	}
}
