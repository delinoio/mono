// SPDX-License-Identifier: FSL-1.1-ALv2

package api_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"connectrpc.com/connect"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/servers/ownsand-api/internal/billing"
	"github.com/delinoio/mono/servers/ownsand-api/internal/testenv"
)

// The tests in this file cover a caller pause attempt that never reached an
// agent and whose marker could not be cleared within the clean-up bound
// (docs/servers-ownsand-api-foundation.md#suspension-and-resume). The agent
// answers a fence with the current VM state, which is the PAUSED state of the
// earlier billing pause, so the API must not read that answer as a confirmed
// caller pause: billing keeps its ownership and resumes the sandbox.

// failAllPauseCleanups makes every write that clears a caller pause marker fail
// with a transient error until dropPauseCleanupFault runs, so that the bounded
// clean-up retry gives up.
func failAllPauseCleanups(t *testing.T, f *lateFixture) {
	t.Helper()
	failFirstPauseCleanups(t, f, 1<<30)
}

func dropPauseCleanupFault(t *testing.T, f *lateFixture) {
	t.Helper()
	if _, err := f.env.DB.Pool.Exec(t.Context(), `DROP TRIGGER fail_pause_cleanup ON sandboxes`); err != nil {
		t.Fatal(err)
	}
}

// billingPausedSandbox returns a fixture with a sandbox that billing paused
// and whose organization is suspended.
func billingPausedSandbox(t *testing.T) (f *lateFixture, id string) {
	t.Helper()
	f = newTracedLateFixture(t)
	id = f.create(t)
	f.suspendedPass(t, id)
	billingPauseID := f.waitPauses(t, 1)[0]
	sendPauseResult(f.agent, billingPauseID, id)
	waitState(t, f.org.OwnerClient, f.org.ID, id, ownsandv1.SandboxState_SANDBOX_STATE_PAUSED)
	if !pausedByBilling(t, f.env, id) {
		t.Fatal("billing does not own the pause of the sandbox")
	}
	return f, id
}

// strandUnsentCallerPause rejects the queued caller pause before delivery and
// fails the clean-up of its marker past the bound. The marker stays, and the
// attempt returns the unavailable error of the rejection. The clean-up fault
// stays installed.
func strandUnsentCallerPause(t *testing.T, f *lateFixture, id string) string {
	t.Helper()
	failAllPauseCleanups(t, f)
	conn := f.env.App.Service.Hub.Live(f.dev.ID)
	if conn == nil {
		t.Fatal("need a live channel for the caller pause")
	}
	pauses := pauseCommands(f.agent, id)
	ctx := context.WithValue(t.Context(), afterPauseRecordKey{}, func() {
		conn.Close(errors.New("test: close before enqueue"))
	})
	if err := f.invokeCallerPause(ctx, id); connect.CodeOf(err) != connect.CodeUnavailable {
		t.Fatalf("PauseSandbox = %v, want the unavailable error of the queue rejection", err)
	}
	marker := pendingCallerPause(t, f.env, id)
	if marker == "" {
		t.Fatal("the failed clean-up left no marker; the fixture did not strand the attempt")
	}
	if got := countLogs(f.env, `"msg":"caller_pause_queue_rejection_cleanup_failed"`); got != 1 {
		t.Fatalf("clean-up give-ups logged = %d, want 1", got)
	}
	if got := pauseCommands(f.agent, id); got != pauses {
		t.Fatalf("the rejected attempt dispatched a pause (%d -> %d)", pauses, got)
	}
	return marker
}

// reconnectPausedAgent connects a replacement agent that reports the sandbox
// PAUSED, as the agent of a VM that billing paused and no caller touched.
func reconnectPausedAgent(t *testing.T, f *lateFixture, id string, fence bool) {
	t.Helper()
	replacement := f.env.NewFakeAgent(f.dev)
	replacement.ResumeFenceSupported = true
	replacement.PauseFenceSupported = fence
	replacement.SetSandbox(id, ownsandv1.SandboxState_SANDBOX_STATE_PAUSED, 0)
	replacement.Connect()
	replacement.WaitFor("state report ack", func(e *ownsandv1.AgentEnvelope) bool { return e.GetStateAck().GetStateReport() != nil })
	f.agent = replacement
	// The agent reports a newer revision than its reconnect report. Wait for
	// the acknowledgement: the channel handles messages in order, so an update
	// that a test leaves in flight can wait for a sandbox row that the test
	// holds, in front of a later fence answer. The stored revision cannot show
	// this, because the replacement agent keeps the epoch of the device and
	// restarts its counter, so the earlier agent can have stored the same one.
	updated := f.agent.SetSandbox(id, ownsandv1.SandboxState_SANDBOX_STATE_PAUSED, 0)
	f.agent.SendUpdate(updated)
	replacement.WaitFor("sandbox update ack", func(e *ownsandv1.AgentEnvelope) bool {
		ack := e.GetStateAck().GetSandboxUpdate()
		return ack.GetSandboxId() == id && ack.GetRevision().GetCounter() == updated.GetRevision().GetCounter()
	})
}

// TestCallerPauseUnsentMarkerKeepsBillingOwnershipAndResumes strands a marker
// after a rejected enqueue, recovers the organization and runs the billing
// pass. The pass retires the marker without a fence, keeps the mark, and
// resumes the sandbox once.
func TestCallerPauseUnsentMarkerKeepsBillingOwnershipAndResumes(t *testing.T) {
	t.Parallel()
	for _, mode := range fenceModes {
		t.Run(mode.name, func(t *testing.T) {
			t.Parallel()
			f, id := billingPausedSandbox(t)
			strandUnsentCallerPause(t, f, id)
			dropPauseCleanupFault(t, f)
			reconnectPausedAgent(t, f, id, mode.fence)

			setOrgPhase(t, f.env, f.org, billing.PhaseAllowed)
			enforceBilling(t, f.env)
			waitState(t, f.org.OwnerClient, f.org.ID, id, ownsandv1.SandboxState_SANDBOX_STATE_RUNNING)
			if got := resumeCommands(f.agent, id); got != 1 {
				t.Fatalf("resume commands = %d, want 1", got)
			}
			noFenceCommands(t, f)
			if got := pendingCallerPause(t, f.env, id); got != "" {
				t.Fatalf("the billing pass left marker %s", got)
			}
			if !pausedByBilling(t, f.env, id) {
				t.Fatal("the billing pass cleared the billing mark")
			}
			if got := countLogs(f.env, `"msg":"caller_pause_undispatched_marker_retired"`); got != 1 {
				t.Fatalf("retirements logged = %d, want 1", got)
			}
		})
	}
}

// TestCallerPauseUnsentFenceAnswerSettlesAsRejection delivers the fence answer
// of an agent for the stranded marker before the billing pass runs. The answer
// reports PAUSED, which is the pause of billing, so the settlement releases the
// marker and keeps the billing mark, and the recovery resumes the sandbox.
func TestCallerPauseUnsentFenceAnswerSettlesAsRejection(t *testing.T) {
	t.Parallel()
	f, id := billingPausedSandbox(t)
	marker := strandUnsentCallerPause(t, f, id)
	dropPauseCleanupFault(t, f)
	reconnectPausedAgent(t, f, id, true)

	paused := f.agent.SetSandbox(id, ownsandv1.SandboxState_SANDBOX_STATE_PAUSED, 0)
	f.agent.Send(&ownsandv1.AgentEnvelope{Message: &ownsandv1.AgentEnvelope_CommandResult{CommandResult: &ownsandv1.AgentCommandResult{
		Result: &ownsandv1.AgentCommandResult_FenceResume{FenceResume: &ownsandv1.FenceResumeResult{ResumeCommandId: marker, Sandbox: paused}},
	}}})
	deadline := time.Now().Add(15 * time.Second)
	for pendingCallerPause(t, f.env, id) != "" {
		if time.Now().After(deadline) {
			t.Fatal("the fence answer did not settle the marker")
		}
		time.Sleep(50 * time.Millisecond)
	}
	if !pausedByBilling(t, f.env, id) {
		t.Fatal("the fence answer for an unsent attempt transferred the pause to the caller")
	}

	setOrgPhase(t, f.env, f.org, billing.PhaseAllowed)
	enforceBilling(t, f.env)
	waitState(t, f.org.OwnerClient, f.org.ID, id, ownsandv1.SandboxState_SANDBOX_STATE_RUNNING)
	if got := resumeCommands(f.agent, id); got != 1 {
		t.Fatalf("resume commands = %d, want 1", got)
	}
}

// TestCallerPauseUnsentFenceAnswerDuringRetirementKeepsBillingOwnership
// settles the delayed fence answer while the billing pass retires the stranded
// marker. A held sandbox row queues the settlement first and the retirement
// write second, so the settlement reads the registry after the retirement
// started and before the marker is cleared.
func TestCallerPauseUnsentFenceAnswerDuringRetirementKeepsBillingOwnership(t *testing.T) {
	t.Parallel()
	f, id := billingPausedSandbox(t)
	marker := strandUnsentCallerPause(t, f, id)
	dropPauseCleanupFault(t, f)
	reconnectPausedAgent(t, f, id, true)
	setOrgPhase(t, f.env, f.org, billing.PhaseAllowed)

	holder, err := f.env.DB.Pool.Begin(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = holder.Rollback(context.Background()) }()
	var holderPID uint32
	if err := holder.QueryRow(t.Context(), "SELECT pg_backend_pid() FROM sandboxes WHERE sandbox_id = $1 FOR UPDATE", id).Scan(&holderPID); err != nil {
		t.Fatal(err)
	}
	paused := f.agent.SetSandbox(id, ownsandv1.SandboxState_SANDBOX_STATE_PAUSED, 0)
	f.agent.Send(&ownsandv1.AgentEnvelope{Message: &ownsandv1.AgentEnvelope_CommandResult{CommandResult: &ownsandv1.AgentCommandResult{
		Result: &ownsandv1.AgentCommandResult_FenceResume{FenceResume: &ownsandv1.FenceResumeResult{ResumeCommandId: marker, Sandbox: paused}},
	}}})
	waitForBlockedFixtureQuery(t, f.env, "SELECT sandbox_id::text FROM sandboxes%WHERE caller_pause_command_id%", holderPID)

	passed := make(chan error, 1)
	go func() {
		ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
		defer cancel()
		passed <- f.env.App.Enforcer.Pass(ctx)
	}()
	waitForLockWaiterCount(t, f.env, 2)
	if err := holder.Commit(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := <-passed; err != nil {
		t.Fatalf("billing enforcement pass: %v", err)
	}

	waitState(t, f.org.OwnerClient, f.org.ID, id, ownsandv1.SandboxState_SANDBOX_STATE_RUNNING)
	if got := resumeCommands(f.agent, id); got != 1 {
		t.Fatalf("resume commands = %d, want 1", got)
	}
	if got := pendingCallerPause(t, f.env, id); got != "" {
		t.Fatalf("the overlapping retirement left marker %s", got)
	}
	if !pausedByBilling(t, f.env, id) {
		t.Fatal("the fence answer for an unsent attempt transferred the pause to the caller")
	}
}

// TestCallerPauseConfirmedPauseTakesOwnership is the control: a caller pause
// that reached the agent and returned PAUSED takes the pause from billing, so
// billing no longer resumes the sandbox.
func TestCallerPauseConfirmedPauseTakesOwnership(t *testing.T) {
	t.Parallel()
	f, id := billingPausedSandbox(t)
	f.agent.SetOnCommand(func(a *testenv.FakeAgent, cmd *ownsandv1.AgentCommand) *ownsandv1.AgentCommandResult {
		return a.DefaultAnswer(cmd)
	})
	// This pause must be confirmed. The 300 ms command wait of the late-pause
	// fixture is shorter than the round trip on a loaded runner.
	f.env.App.Service.SetNextCommandWaitForTest(30 * time.Second)
	if err := f.invokeCallerPause(t.Context(), id); err != nil {
		t.Fatalf("PauseSandbox = %v", err)
	}
	if pausedByBilling(t, f.env, id) {
		t.Fatal("a confirmed caller pause left the billing mark")
	}
	if got := pendingCallerPause(t, f.env, id); got != "" {
		t.Fatalf("the confirmed pause left marker %s", got)
	}
	setOrgPhase(t, f.env, f.org, billing.PhaseAllowed)
	enforceBilling(t, f.env)
	if got := resumeCommands(f.agent, id); got != 0 {
		t.Fatalf("billing resumed a caller-paused sandbox (%d resumes)", got)
	}
}
