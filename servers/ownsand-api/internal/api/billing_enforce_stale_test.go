// SPDX-License-Identifier: FSL-1.1-ALv2

package api_test

import (
	"context"
	"slices"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/servers/ownsand-api/internal/app"
	"github.com/delinoio/mono/servers/ownsand-api/internal/billing"
	"github.com/delinoio/mono/servers/ownsand-api/internal/db"
	"github.com/delinoio/mono/servers/ownsand-api/internal/testenv"
)

// billingEnforceSlots is the worker limit for one enforcement pass
// (billingEnforceParallel in package api).
const billingEnforceSlots = 8

// billingEnforceOrgSlots is the limit of one organization within one pass
// (billingEnforceOrgParallel in package api).
const billingEnforceOrgSlots = 4

func resumeCommands(agent *testenv.FakeAgent, sandboxID string) int {
	n := 0
	for _, c := range agent.Commands() {
		if c.GetResumeSandbox().GetSandboxId() == sandboxID {
			n++
		}
	}
	return n
}

// slotHolder withholds the answers of the first n commands of one kind that
// a fake agent receives, so that the enforcement pass keeps its slots busy,
// and answers every later command as usual. Release answers the withheld
// commands.
type slotHolder struct {
	agent *testenv.FakeAgent
	n     int
	match func(*ownsandv1.AgentCommand) bool

	mu       sync.Mutex
	held     []*ownsandv1.AgentCommand
	released bool
}

func holdSlots(agent *testenv.FakeAgent, n int, match func(*ownsandv1.AgentCommand) bool) *slotHolder {
	h := &slotHolder{agent: agent, n: n, match: match}
	agent.SetOnCommand(func(a *testenv.FakeAgent, cmd *ownsandv1.AgentCommand) *ownsandv1.AgentCommandResult {
		if h.match(cmd) {
			h.mu.Lock()
			defer h.mu.Unlock()
			if !h.released && len(h.held) < h.n {
				h.held = append(h.held, cmd)
				return nil
			}
		}
		return a.DefaultAnswer(cmd)
	})
	return h
}

func (h *slotHolder) heldCount() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return len(h.held)
}

// Release answers every withheld command once and stops withholding new answers.
func (h *slotHolder) Release() {
	h.mu.Lock()
	held := h.held
	h.held = nil
	h.released = true
	h.mu.Unlock()
	for _, cmd := range held {
		res := h.agent.DefaultAnswer(cmd)
		res.CommandId = cmd.GetCommandId()
		h.agent.Send(&ownsandv1.AgentEnvelope{Message: &ownsandv1.AgentEnvelope_CommandResult{CommandResult: res}})
	}
}

// staleFixture holds the organizations of a stale-target test. The victim
// organization has one sandbox more than its per-organization limit, and a
// test withholds the answers of its first sandboxes, so the pass keeps all of
// the organization's slots busy and the last sandbox (victimSandbox) waits
// for a slot with its target selected earlier. The other organization is the
// control: its sandboxes run at once, because the unanswered commands of the
// victim organization do not take its slots.
type staleFixture struct {
	env                     *testenv.Env
	other, victim           *testenv.Org
	otherAgent, victimAgent *testenv.FakeAgent
	otherSandboxes          []string
	victimSandbox           string
	victimSandboxes         []string
	replyLimit              int
	passDone                chan error
}

func newStaleFixture(t *testing.T) *staleFixture {
	t.Helper()
	return newStaleFixtureWith(t, billingEnforceOrgSlots+1)
}

// newStaleFixtureWith creates a fixture whose victim organization has
// victimCount sandboxes.
func newStaleFixtureWith(t *testing.T, victimCount int, extra ...testenv.Option) *staleFixture {
	t.Helper()
	env, fake := billingEnvWith(t, append([]testenv.Option{func(o *app.Options) {
		// Keep replies pending through the 10-second Eventually window
		// and the database update that changes the victim's phase.
		o.Timing.CommandWait = 30 * time.Second
		// Each sandbox ordering lock holds one connection, and at most
		// half of the pool can hold one. Make room for the held commands
		// of one organization and a caller, whatever pool size the test
		// database URL sets.
		pool := newSandboxOrderTestPool(t, o.DB.Pool.Config(), 2*(billingEnforceOrgSlots+1))
		t.Cleanup(pool.Close)
		o.DB = &db.DB{Pool: pool}
	}}, extra...)...)
	ctx := context.Background()
	// Link through the fake delino-accounts, not with env.AllowBilling. The
	// link presence scan of a control plane that holds the lease asks
	// delino-accounts for every cached link and removes a link that it does
	// not know. A link that exists only in the database is removed when a
	// scan runs after the organizations exist, and setPhase then cannot
	// write a phase that needs a link.
	a := linkedOrg(t, env, fake, "alice", billingAccountA)
	b := linkedOrg(t, env, fake, "bob", billingAccountB)
	f := &staleFixture{env: env, victim: a, other: b, replyLimit: billingEnforceOrgSlots}
	f.requirePendingSetupKick(t)
	big := &ownsandv1.DeviceLimits{VcpuCount: 64, MemoryMib: 65536, DiskGib: 1000, VcpuOvercommitPercent: 100}
	_, f.otherAgent = setupAgent(t, env, f.other, big)
	_, f.victimAgent = setupAgent(t, env, f.victim, big)
	create := func(org *testenv.Org) string {
		created, err := org.OwnerClient.Sandbox.CreateSandbox(ctx, connect.NewRequest(createReq(org.ID)))
		if err != nil {
			t.Fatal(err)
		}
		id := created.Msg.GetSandbox().GetSandboxId()
		waitState(t, org.OwnerClient, org.ID, id, ownsandv1.SandboxState_SANDBOX_STATE_RUNNING)
		return id
	}
	// Fill all slots of the victim organization. The sandboxes are time
	// ordered and the pass starts them in ID order, so the last one waits.
	for i := 0; i < victimCount; i++ {
		f.victimSandboxes = append(f.victimSandboxes, create(f.victim))
	}
	f.victimSandbox = f.victimSandboxes[len(f.victimSandboxes)-1]
	for i := 0; i < 2; i++ {
		f.otherSandboxes = append(f.otherSandboxes, create(f.other))
	}
	return f
}

// The link RPCs queue a kick during setup. Manual enforcement keeps it queued
// through phase staging and the explicit passes.
func (f *staleFixture) requirePendingSetupKick(t *testing.T) {
	t.Helper()
	if !f.env.App.Enforcer.HasPendingKickForTest() {
		t.Fatal("the setup link kick is no longer pending")
	}
}

// setPhase commits the billing phase of an organization the way the status
// worker stores it: SUSPENDED (non-payment for 4 days) or ALLOWED. The test
// writes the cache row directly so it can change phase during the pass
// without polling delino-accounts.
func (f *staleFixture) setPhase(t *testing.T, org *testenv.Org, phase ownsandv1.BillingPhase) {
	t.Helper()
	var err error
	switch phase {
	case billing.PhaseSuspended:
		since := f.env.Clock.Now().Add(-4 * 24 * time.Hour)
		_, err = f.env.DB.Pool.Exec(context.Background(), `UPDATE organization_billing SET phase = $2, reason = $3, blocked_since = $4, suspend_time = $5
			WHERE organization_id = $1`, org.ID, int16(phase), int16(ownsandv1.BillingReason_BILLING_REASON_SUSPENDED), since, since.Add(billing.SuspendAfter))
	default:
		_, err = f.env.DB.Pool.Exec(context.Background(), `UPDATE organization_billing SET phase = $2, reason = $3, blocked_since = NULL, suspend_time = NULL
			WHERE organization_id = $1`, org.ID, int16(phase), int16(ownsandv1.BillingReason_BILLING_REASON_UNSPECIFIED))
	}
	if err != nil {
		t.Fatalf("set billing phase: %v", err)
	}
}

type stalePassTargets struct {
	pause, resume []string
}

// startPass starts an enforcement pass and waits for its target lists.
func (f *staleFixture) startPass(t *testing.T, targetList string) stalePassTargets {
	t.Helper()
	f.requirePendingSetupKick(t)
	selected := make(chan stalePassTargets, 1)
	f.passDone = make(chan error, 1)
	go func() {
		defer close(selected)
		f.passDone <- f.env.App.Enforcer.PassWithTargetsForTest(t.Context(), func(pause, resume []string) {
			selected <- stalePassTargets{pause: pause, resume: resume}
		})
	}()
	var targets stalePassTargets
	select {
	case lists, ok := <-selected:
		if !ok {
			t.Fatalf("did not observe the %s target list for sandbox %s: enforcement pass returned %v", targetList, f.victimSandbox, <-f.passDone)
		}
		targets = lists
	case <-time.After(10 * time.Second):
		t.Fatalf("timed out waiting for the %s target list for sandbox %s", targetList, f.victimSandbox)
	}
	return targets
}

func (f *staleFixture) waitForHeldReplies(t *testing.T, hold *slotHolder) {
	t.Helper()
	testenv.Eventually(t, "the reply barrier to fill", func() bool { return hold.heldCount() == f.replyLimit })
	t.Logf("reply barrier reached (held=%d)", f.replyLimit)
}

func (f *staleFixture) finishPass(t *testing.T) {
	t.Helper()
	select {
	case err := <-f.passDone:
		if err != nil {
			t.Fatalf("billing enforcement pass: %v", err)
		}
	case <-time.After(30 * time.Second):
		t.Fatal("the enforcement pass did not finish")
	}
	f.requirePendingSetupKick(t)
}

// TestBillingPauseDroppedAfterRecoveryWhileQueued selects the pause targets
// of two suspended organizations, keeps every slot of one organization busy,
// commits the recovery of that organization while its last sandbox waits for
// a slot and
// checks that the pass neither marks nor pauses that sandbox, while the
// sandboxes of the organization that stays suspended are enforced.
func TestBillingPauseDroppedAfterRecoveryWhileQueued(t *testing.T) {
	t.Parallel()
	f := newStaleFixture(t)
	c := f.victim.OwnerClient
	hold := holdSlots(f.victimAgent, f.replyLimit, func(cmd *ownsandv1.AgentCommand) bool { return cmd.GetPauseSandbox() != nil })
	f.setPhase(t, f.other, billing.PhaseSuspended)
	f.setPhase(t, f.victim, billing.PhaseSuspended)

	targets := f.startPass(t, "pause")
	if !slices.Contains(targets.pause, f.victimSandbox) {
		t.Fatalf("pause target list %v is missing sandbox %s", targets.pause, f.victimSandbox)
	}
	f.waitForHeldReplies(t, hold)
	// The victim's target was selected while it was suspended; its recovery
	// commits before the sandbox reaches a slot.
	f.setPhase(t, f.victim, billing.PhaseAllowed)
	hold.Release()
	f.finishPass(t)

	if got := pauseCommands(f.victimAgent, f.victimSandbox); got != 0 {
		t.Fatalf("pause commands for the recovered organization's sandbox = %d, want 0", got)
	}
	if pausedByBilling(t, f.env, f.victimSandbox) {
		t.Fatal("the recovered organization's sandbox carries a stale billing mark")
	}
	if s := getSandbox(t, c, f.victim.ID, f.victimSandbox); s.GetState() != ownsandv1.SandboxState_SANDBOX_STATE_RUNNING {
		t.Fatalf("the recovered organization's sandbox is %v, want RUNNING", s.GetState())
	}
	// Stable status: every sandbox of the organization that stays suspended
	// is paused and marked.
	for _, id := range f.otherSandboxes {
		waitState(t, f.other.OwnerClient, f.other.ID, id, ownsandv1.SandboxState_SANDBOX_STATE_PAUSED)
		if !pausedByBilling(t, f.env, id) {
			t.Fatalf("sandbox %s of the suspended organization has no billing mark", id)
		}
		if got := pauseCommands(f.otherAgent, id); got != 1 {
			t.Fatalf("pause commands for the suspended organization's sandbox %s = %d, want 1", id, got)
		}
	}
}

// TestBillingResumeDroppedAfterSuspensionWhileQueued is the opposite
// direction: both organizations recovered, their billing-paused sandboxes
// are selected for a resume, and one organization is suspended again while
// its sandbox waits for a slot. The pass must not resume that sandbox, and
// it keeps its mark so the next recovery resumes it; the other sandboxes
// resume and keep theirs.
func TestBillingResumeDroppedAfterSuspensionWhileQueued(t *testing.T) {
	t.Parallel()
	f := newStaleFixture(t)
	c := f.victim.OwnerClient
	// First suspension: every sandbox is paused and marked.
	f.setPhase(t, f.other, billing.PhaseSuspended)
	f.setPhase(t, f.victim, billing.PhaseSuspended)
	f.requirePendingSetupKick(t)
	enforceBilling(t, f.env)
	f.requirePendingSetupKick(t)
	for _, id := range append(slices.Clone(f.victimSandboxes), f.otherSandboxes...) {
		org := f.other
		if slices.Contains(f.victimSandboxes, id) {
			org = f.victim
		}
		waitState(t, org.OwnerClient, org.ID, id, ownsandv1.SandboxState_SANDBOX_STATE_PAUSED)
		if !pausedByBilling(t, f.env, id) {
			t.Fatalf("sandbox %s was not marked", id)
		}
	}
	// The resumes of the victim organization's first sandboxes use all of its
	// slots and keep its last sandbox queued.
	hold := holdSlots(f.victimAgent, f.replyLimit, func(cmd *ownsandv1.AgentCommand) bool { return cmd.GetResumeSandbox() != nil })
	f.setPhase(t, f.other, billing.PhaseAllowed)
	f.setPhase(t, f.victim, billing.PhaseAllowed)

	targets := f.startPass(t, "resume")
	if !slices.Contains(targets.resume, f.victimSandbox) {
		t.Fatalf("resume target list %v is missing sandbox %s", targets.resume, f.victimSandbox)
	}
	f.waitForHeldReplies(t, hold)
	f.setPhase(t, f.victim, billing.PhaseSuspended)
	hold.Release()
	f.finishPass(t)

	if got := resumeCommands(f.victimAgent, f.victimSandbox); got != 0 {
		t.Fatalf("resume commands for the re-suspended organization's sandbox = %d, want 0", got)
	}
	if s := getSandbox(t, c, f.victim.ID, f.victimSandbox); s.GetState() != ownsandv1.SandboxState_SANDBOX_STATE_PAUSED {
		t.Fatalf("the re-suspended organization's sandbox is %v, want PAUSED", s.GetState())
	}
	if !pausedByBilling(t, f.env, f.victimSandbox) {
		t.Fatal("the re-suspended organization's sandbox lost its billing mark")
	}
	// Stable status: the organization that stayed recovered resumes every
	// sandbox, and billing keeps its mark (durable pause ownership).
	for _, id := range f.otherSandboxes {
		waitState(t, f.other.OwnerClient, f.other.ID, id, ownsandv1.SandboxState_SANDBOX_STATE_RUNNING)
		if !pausedByBilling(t, f.env, id) {
			t.Fatalf("the resumed sandbox %s lost its billing mark", id)
		}
		if got := resumeCommands(f.otherAgent, id); got != 1 {
			t.Fatalf("resume commands for the recovered organization's sandbox %s = %d, want 1", id, got)
		}
	}
	// The next pass does not resume the still-suspended organization's
	// sandbox either.
	enforceBilling(t, f.env)
	f.requirePendingSetupKick(t)
	if got := resumeCommands(f.victimAgent, f.victimSandbox); got != 0 {
		t.Fatalf("resume commands after the next pass = %d, want 0", got)
	}
}

// TestBillingResumeNotDelayedByUnresponsivePausesOfAnotherOrganization keeps
// the pause commands of a suspended organization unanswered, more of them
// than the global limit of the pass, and checks that the pass still resumes
// the sandboxes of an organization that just recovered: the unanswered pauses
// hold at most the per-organization limit of slots, so the resumes of the
// other organization do not wait for them. The pause targets are older than
// the resume targets in the order of the old pass (all pauses, then all
// resumes), so the test fails when one organization can take every slot.
func TestBillingResumeNotDelayedByUnresponsivePausesOfAnotherOrganization(t *testing.T) {
	t.Parallel()
	f := newStaleFixtureWith(t, billingEnforceSlots+2, func(o *app.Options) {
		// The ordering locks of the held commands use half of the pool; leave
		// room for the resume of the other organization.
		pool := newSandboxOrderTestPool(t, o.DB.Pool.Config(), 2*(billingEnforceSlots+2))
		t.Cleanup(pool.Close)
		o.DB = &db.DB{Pool: pool}
	})
	// The other organization is suspended first, so its sandboxes are paused
	// and marked and wait for the confirmed recovery.
	f.setPhase(t, f.other, billing.PhaseSuspended)
	f.requirePendingSetupKick(t)
	enforceBilling(t, f.env)
	f.requirePendingSetupKick(t)
	for _, id := range f.otherSandboxes {
		waitState(t, f.other.OwnerClient, f.other.ID, id, ownsandv1.SandboxState_SANDBOX_STATE_PAUSED)
		if !pausedByBilling(t, f.env, id) {
			t.Fatalf("sandbox %s was not marked", id)
		}
	}
	// The victim agent withholds as many pause answers as the global limit.
	hold := holdSlots(f.victimAgent, billingEnforceSlots, func(cmd *ownsandv1.AgentCommand) bool { return cmd.GetPauseSandbox() != nil })
	f.setPhase(t, f.other, billing.PhaseAllowed)
	f.setPhase(t, f.victim, billing.PhaseSuspended)

	targets := f.startPass(t, "pause")
	if len(targets.pause) != len(f.victimSandboxes) {
		t.Fatalf("pause targets = %v, want the %d sandboxes of the suspended organization", targets.pause, len(f.victimSandboxes))
	}
	for _, id := range f.otherSandboxes {
		if !slices.Contains(targets.resume, id) {
			t.Fatalf("resume target list %v is missing sandbox %s", targets.resume, id)
		}
	}
	testenv.Eventually(t, "the suspended organization to hold its slots", func() bool { return hold.heldCount() == billingEnforceOrgSlots })
	// The recovered organization resumes while the pauses are unanswered.
	for _, id := range f.otherSandboxes {
		waitState(t, f.other.OwnerClient, f.other.ID, id, ownsandv1.SandboxState_SANDBOX_STATE_RUNNING)
		if got := resumeCommands(f.otherAgent, id); got != 1 {
			t.Fatalf("resume commands for the recovered organization's sandbox %s = %d, want 1", id, got)
		}
	}
	if got := hold.heldCount(); got != billingEnforceOrgSlots {
		t.Fatalf("unanswered pauses of one organization = %d, want the per-organization limit %d", got, billingEnforceOrgSlots)
	}
	select {
	case err := <-f.passDone:
		t.Fatalf("the pass finished while the pauses were unanswered: %v", err)
	default:
	}
	hold.Release()
	f.finishPass(t)
	// The pass still enforces every sandbox of the suspended organization.
	for _, id := range f.victimSandboxes {
		waitState(t, f.victim.OwnerClient, f.victim.ID, id, ownsandv1.SandboxState_SANDBOX_STATE_PAUSED)
		if !pausedByBilling(t, f.env, id) {
			t.Fatalf("sandbox %s of the suspended organization has no billing mark", id)
		}
	}
}
