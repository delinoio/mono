// SPDX-License-Identifier: FSL-1.1-ALv2

package api_test

import (
	"context"
	"slices"
	"testing"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/servers/ownsand-api/internal/billing"
)

// The tests in this file cover the recheck of a billing pause under the
// sandbox ordering lock (docs/servers-ownsand-api-foundation.md#suspension-and-resume):
// the pause step reads the current state and ownership of its sandbox, not
// the state of the target selection, and sends a pause command only for a
// RUNNING sandbox that billing marks in that step or marked before.

// TestBillingPauseSendsNothingAfterCallerPauseCompleted selects the pause
// target of a suspended organization, keeps every slot of its organization busy,
// completes a caller's pause of the queued sandbox, and releases the pass.
// The caller pause already paused the sandbox and removed its mark, so the
// pass must send no further pause command and must not mark the sandbox.
func TestBillingPauseSendsNothingAfterCallerPauseCompleted(t *testing.T) {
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
	// The victim's target was selected while its sandbox was RUNNING and
	// unmarked. A caller's pause completes before the sandbox reaches a slot.
	// The deadline is shorter than the command wait of the fixture, so the
	// pause fails when it has to wait for a held command to give up its
	// ordering slot. The held count alone cannot show this, because a
	// command stays held after its wait ends.
	pauseCtx, cancel := context.WithTimeout(t.Context(), fixtureLockTimeout)
	defer cancel()
	if _, err := pauseRPCWithContext(pauseCtx, c, f.victim.ID, f.victimSandbox); err != nil {
		t.Fatalf("PauseSandbox while the billing replies are withheld: %v", err)
	}
	if got := hold.heldCount(); got != f.replyLimit {
		t.Fatalf("held billing replies after the caller pause = %d, want %d", got, f.replyLimit)
	}
	if got := pauseCommands(f.victimAgent, f.victimSandbox); got != 1 {
		t.Fatalf("pause commands after the caller pause = %d, want 1", got)
	}
	hold.Release()
	f.finishPass(t)

	if got := pauseCommands(f.victimAgent, f.victimSandbox); got != 1 {
		t.Fatalf("pause commands for the caller-paused sandbox = %d, want 1 (the caller's)", got)
	}
	if pausedByBilling(t, f.env, f.victimSandbox) {
		t.Fatal("the pass marked a sandbox that a caller had paused")
	}
	if s := getSandbox(t, c, f.victim.ID, f.victimSandbox); s.GetState() != ownsandv1.SandboxState_SANDBOX_STATE_PAUSED {
		t.Fatalf("the caller-paused sandbox is %v, want PAUSED", s.GetState())
	}
	// The sandboxes of the organization that stays suspended are enforced.
	for _, id := range f.otherSandboxes {
		waitState(t, f.other.OwnerClient, f.other.ID, id, ownsandv1.SandboxState_SANDBOX_STATE_PAUSED)
		if !pausedByBilling(t, f.env, id) {
			t.Fatalf("sandbox %s of the suspended organization has no billing mark", id)
		}
	}
}

// TestBillingPauseRetriesMarkedRunningSandbox is the control: a RUNNING
// sandbox that an earlier attempt of billing already marked (the attempt's
// command was lost) still gets its pause command, once, and keeps its mark.
func TestBillingPauseRetriesMarkedRunningSandbox(t *testing.T) {
	t.Parallel()
	f := newStaleFixture(t)
	c := f.victim.OwnerClient
	if _, err := f.env.DB.Pool.Exec(t.Context(), `UPDATE sandboxes SET paused_by_billing = true WHERE sandbox_id = $1`, f.victimSandbox); err != nil {
		t.Fatal(err)
	}
	f.setPhase(t, f.victim, billing.PhaseSuspended)

	targets := f.startPass(t, "pause")
	if !slices.Contains(targets.pause, f.victimSandbox) {
		t.Fatalf("pause target list %v is missing sandbox %s", targets.pause, f.victimSandbox)
	}
	f.finishPass(t)

	waitState(t, c, f.victim.ID, f.victimSandbox, ownsandv1.SandboxState_SANDBOX_STATE_PAUSED)
	if got := pauseCommands(f.victimAgent, f.victimSandbox); got != 1 {
		t.Fatalf("pause commands for the marked RUNNING sandbox = %d, want 1", got)
	}
	if !pausedByBilling(t, f.env, f.victimSandbox) {
		t.Fatal("the retry cleared the billing mark")
	}
}
