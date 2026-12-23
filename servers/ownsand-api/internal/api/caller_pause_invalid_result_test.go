// SPDX-License-Identifier: FSL-1.1-ALv2

package api_test

import (
	"testing"

	"google.golang.org/protobuf/proto"

	"github.com/delinoio/mono/go/uuidv7"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/servers/ownsand-api/internal/billing"
	"github.com/delinoio/mono/servers/ownsand-api/internal/testenv"
)

// The tests in this file cover a result that fails the validation of its state
// entry and answers a caller pause attempt that never reached an agent
// (docs/servers-ownsand-api-foundation.md#suspension-and-resume). Such a
// result settles nothing, so the API must keep the record of the attempt:
// without it, billing waits for the marker or a later fence answer transfers
// the earlier billing pause to the caller.

// invalidPauseEntries corrupts a valid PAUSED entry so that the settlement
// does not apply it.
var invalidPauseEntries = []struct {
	name    string
	corrupt func(t *testing.T, entry *ownsandv1.SandboxStateEntry)
}{
	{"foreign sandbox ID", func(t *testing.T, entry *ownsandv1.SandboxStateEntry) {
		t.Helper()
		foreign, err := uuidv7.NewString()
		if err != nil {
			t.Fatal(err)
		}
		entry.SandboxId = foreign
	}},
	{"no revision", func(_ *testing.T, entry *ownsandv1.SandboxStateEntry) { entry.Revision = nil }},
}

// strandedAttemptWithInvalidResult leaves an undispatched caller pause marker
// on a billing-paused sandbox, then delivers a late result for it whose state
// entry is invalid and waits until the API handled it.
func strandedAttemptWithInvalidResult(t *testing.T, fence bool, corrupt func(*testing.T, *ownsandv1.SandboxStateEntry)) (f *lateFixture, id, marker string) {
	t.Helper()
	f, id = billingPausedSandbox(t)
	marker = strandUnsentCallerPause(t, f, id)
	dropPauseCleanupFault(t, f)
	reconnectPausedAgent(t, f, id, fence)

	entry := proto.Clone(f.agent.SetSandbox(id, ownsandv1.SandboxState_SANDBOX_STATE_PAUSED, 0)).(*ownsandv1.SandboxStateEntry)
	corrupt(t, entry)
	f.agent.Send(&ownsandv1.AgentEnvelope{Message: &ownsandv1.AgentEnvelope_CommandResult{CommandResult: &ownsandv1.AgentCommandResult{
		CommandId: marker, Result: &ownsandv1.AgentCommandResult_Sandbox{Sandbox: &ownsandv1.SandboxCommandResult{Sandbox: entry}},
	}}})
	testenv.Eventually(t, "the API handles the invalid result", func() bool {
		return countLogs(f.env, `"msg":"caller_pause_result_unsettled"`) == 1
	})
	if got := pendingCallerPause(t, f.env, id); got != marker {
		t.Fatalf("the invalid result changed the marker to %q, want %s", got, marker)
	}
	if !pausedByBilling(t, f.env, id) {
		t.Fatal("the invalid result cleared the billing mark")
	}
	return f, id, marker
}

// resumeOnce recovers the organization, runs one billing pass and expects one
// automatic resume of the sandbox that billing still owns.
func resumeOnce(t *testing.T, f *lateFixture, id string) {
	t.Helper()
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
}

// TestCallerPauseInvalidResultKeepsUndispatchedRecord runs the billing pass
// after the invalid result. The pass retires the attempt without a fence and
// resumes the sandbox.
func TestCallerPauseInvalidResultKeepsUndispatchedRecord(t *testing.T) {
	t.Parallel()
	for _, mode := range fenceModes {
		for _, invalid := range invalidPauseEntries {
			t.Run(mode.name+"/"+invalid.name, func(t *testing.T) {
				t.Parallel()
				f, id, _ := strandedAttemptWithInvalidResult(t, mode.fence, invalid.corrupt)
				resumeOnce(t, f, id)
				if got := countLogs(f.env, `"msg":"caller_pause_undispatched_marker_retired"`); got != 1 {
					t.Fatalf("retirements logged = %d, want 1", got)
				}
			})
		}
	}
}

// TestCallerPauseFenceAnswerAfterInvalidResultSettlesAsRejection delivers a
// valid fence answer after the invalid result. The attempt is still recorded
// as undispatched, so the PAUSED answer keeps billing's ownership.
func TestCallerPauseFenceAnswerAfterInvalidResultSettlesAsRejection(t *testing.T) {
	t.Parallel()
	f, id, marker := strandedAttemptWithInvalidResult(t, true, invalidPauseEntries[0].corrupt)

	paused := f.agent.SetSandbox(id, ownsandv1.SandboxState_SANDBOX_STATE_PAUSED, 0)
	f.agent.Send(&ownsandv1.AgentEnvelope{Message: &ownsandv1.AgentEnvelope_CommandResult{CommandResult: &ownsandv1.AgentCommandResult{
		Result: &ownsandv1.AgentCommandResult_FenceResume{FenceResume: &ownsandv1.FenceResumeResult{ResumeCommandId: marker, Sandbox: paused}},
	}}})
	testenv.Eventually(t, "the fence answer settles the marker", func() bool { return pendingCallerPause(t, f.env, id) == "" })
	if !pausedByBilling(t, f.env, id) {
		t.Fatal("the fence answer for an unsent attempt transferred the pause to the caller")
	}
	resumeOnce(t, f, id)
}
