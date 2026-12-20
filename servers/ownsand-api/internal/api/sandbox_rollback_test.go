// SPDX-License-Identifier: FSL-1.1-ALv2

package api_test

import (
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"

	"github.com/delinoio/mono/go/uuidv7"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/servers/ownsand-api/internal/testenv"
)

// rollbackReplyDelay delays the ordinary replies that the rollback test must
// accept. It exceeds the 300 ms wait that the test used for every command, and
// stays far below the normal five-second fixture wait.
const rollbackReplyDelay = 400 * time.Millisecond

// rollbackWithheldWait is the test-controlled expiry of the single withheld
// retry.
const rollbackWithheldWait = 300 * time.Millisecond

func TestPauseResumeRequiresAgentConfirmationAfterFailedRollback(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"pause_rollback", "resume_rollback"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			// The original error and the confirming retry keep the normal
			// fixture wait. Only the withheld retry gets a short wait.
			f := newMarkerFixture(t)
			id := f.create(t)
			client := f.org.OwnerClient
			pause := func() (*ownsandv1.Sandbox, error) { return pauseRPC(client, f.org.ID, id) }
			resume := func() (*ownsandv1.Sandbox, error) {
				resp, err := client.Sandbox.ResumeSandbox(t.Context(), connect.NewRequest(&ownsandv1.ResumeSandboxRequest{
					OrganizationId: f.org.ID, SandboxId: id,
				}))
				if err != nil {
					return nil, err
				}
				return resp.Msg.GetSandbox(), nil
			}

			original, retry := pause, resume
			target, other := ownsandv1.SandboxState_SANDBOX_STATE_RUNNING, ownsandv1.SandboxState_SANDBOX_STATE_PAUSED
			if name == "resume_rollback" {
				f.suspendAll(t, id)
				setOrgPhase(t, f.env, f.org, ownsandv1.BillingPhase_BILLING_PHASE_ALLOWED)
				original, retry = resume, pause
				target, other = other, target
			}
			const originalError = "could not persist revision; could not undo runtime move"
			f.agent.SetOnCommand(func(a *testenv.FakeAgent, cmd *ownsandv1.AgentCommand) *ownsandv1.AgentCommandResult {
				if cmd.GetPauseSandbox() == nil && cmd.GetResumeSandbox() == nil {
					return a.DefaultAnswer(cmd)
				}
				// The runtime changed, but the record write and undo failed.
				a.SetSandbox(id, other, 0)
				// An ordinary reply can take longer than 300 ms.
				time.Sleep(rollbackReplyDelay)
				return &ownsandv1.AgentCommandResult{
					CommandId: cmd.GetCommandId(),
					Error:     &ownsandv1.ErrorDetail{Code: ownsandv1.ErrorCode_ERROR_CODE_INTERNAL, Message: originalError},
				}
			})
			if sb, err := original(); sb != nil || connect.CodeOf(err) != connect.CodeInternal || !strings.Contains(err.Error(), originalError) {
				t.Fatalf("original command = %v, %v; want the original error", sb, err)
			}
			if sb := getSandbox(t, client, f.org.ID, id); sb.GetState() != target {
				t.Fatalf("record after failure = %v, want %v", sb.GetState(), target)
			}
			if state := f.agent.Sandbox(id).GetState(); state != other {
				t.Fatalf("fake runtime after failure = %v, want %v", state, other)
			}
			// The retry gets no answer. The agent stops reading right after
			// a heartbeat acknowledgement, so the retry's wait ends before
			// the agent read the command. The withholding hook stays
			// installed until the fixture observed that command.
			isCommand := func(cmd *ownsandv1.AgentCommand) bool {
				return cmd.GetPauseSandbox() != nil || cmd.GetResumeSandbox() != nil
			}
			f.agent.SetOnCommand(func(a *testenv.FakeAgent, cmd *ownsandv1.AgentCommand) *ownsandv1.AgentCommandResult {
				if !isCommand(cmd) {
					return a.DefaultAnswer(cmd)
				}
				return nil
			})
			known := map[string]bool{}
			for _, cmd := range f.agent.Commands() {
				known[cmd.GetCommandId()] = true
			}
			const stallSequence = 700
			f.agent.StallReadsAfter(func(e *ownsandv1.AgentEnvelope) bool { return e.GetHeartbeatAck().GetSequence() == stallSequence })
			f.agent.Heartbeat(stallSequence)
			f.agent.WaitForT(t, "stalling heartbeat ack", func(e *ownsandv1.AgentEnvelope) bool {
				return e.GetHeartbeatAck().GetSequence() == stallSequence
			})
			svc := f.env.App.Service
			svc.SetNextCommandWaitForTest(rollbackWithheldWait)
			sb, err := retry()
			if sb != nil || connect.CodeOf(err) != connect.CodeUnavailable || !strings.Contains(err.Error(), "timed out") {
				t.Fatalf("retry without a state confirmation = %v, %v; want unavailable from the command wait", sb, err)
			}
			if svc.NextCommandWaitPendingForTest() {
				t.Fatal("the retry did not use the command wait override")
			}
			// The stalled agent did not read since the heartbeat, so the
			// RPC returned before the command arrived.
			for _, cmd := range f.agent.Commands() {
				if !known[cmd.GetCommandId()] && isCommand(cmd) {
					t.Fatal("the stalled agent received the retry before the RPC returned")
				}
			}
			f.agent.ResumeReads()
			// WaitForT scans every received envelope, so it must skip the
			// commands of the original attempt.
			retryEnv := f.agent.WaitForT(t, "the retry command of the sandbox", func(e *ownsandv1.AgentEnvelope) bool {
				cmd := e.GetCommand()
				if cmd == nil || known[cmd.GetCommandId()] {
					return false
				}
				if target == ownsandv1.SandboxState_SANDBOX_STATE_PAUSED {
					return cmd.GetPauseSandbox().GetSandboxId() == id
				}
				return cmd.GetResumeSandbox().GetSandboxId() == id
			})
			retryID := retryEnv.GetCommand().GetCommandId()
			if target == ownsandv1.SandboxState_SANDBOX_STATE_PAUSED {
				pauseID := pendingCallerPause(t, f.env, id)
				if pauseID == "" {
					t.Fatal("the caller pause lost its pending command")
				}
				if pauseID != retryID {
					t.Fatalf("pending caller pause = %s, want the received retry command %s", pauseID, retryID)
				}
				fenceID, err := uuidv7.NewString()
				if err != nil {
					t.Fatal(err)
				}
				f.agent.Send(&ownsandv1.AgentEnvelope{Message: &ownsandv1.AgentEnvelope_CommandResult{
					CommandResult: &ownsandv1.AgentCommandResult{
						CommandId: fenceID,
						Result: &ownsandv1.AgentCommandResult_FenceResume{
							FenceResume: &ownsandv1.FenceResumeResult{ResumeCommandId: pauseID},
						},
					},
				}})
				testenv.Eventually(t, "the fence releases the caller pause", func() bool {
					return pendingCallerPause(t, f.env, id) == ""
				})
				if !pausedByBilling(t, f.env, id) {
					t.Fatal("the completion-only fence cleared the billing mark")
				}
			}
			f.agent.SetOnCommand(func(a *testenv.FakeAgent, cmd *ownsandv1.AgentCommand) *ownsandv1.AgentCommandResult {
				// An ordinary reply can take longer than 300 ms.
				time.Sleep(rollbackReplyDelay)
				return a.DefaultAnswer(cmd)
			})
			if sb, err := retry(); err != nil || sb.GetState() != target {
				t.Fatalf("confirmed retry = %v, %v; want %v", sb, err, target)
			}
			if state := f.agent.Sandbox(id).GetState(); state != target {
				t.Fatalf("fake runtime after recovery = %v, want %v", state, target)
			}
			if target == ownsandv1.SandboxState_SANDBOX_STATE_PAUSED && pausedByBilling(t, f.env, id) {
				t.Fatal("confirmed caller pause left the billing mark")
			}
		})
	}
}

func TestSameStateResumeReturnsUnavailableOnChannelClose(t *testing.T) {
	t.Parallel()
	f := newMarkerFixture(t)
	id := f.create(t)
	withholdAll(f.agent)

	done := make(chan error, 1)
	go func() {
		_, err := f.org.OwnerClient.Sandbox.ResumeSandbox(t.Context(), connect.NewRequest(&ownsandv1.ResumeSandboxRequest{
			OrganizationId: f.org.ID, SandboxId: id,
		}))
		done <- err
	}()
	f.agent.WaitFor("same-state resume", func(e *ownsandv1.AgentEnvelope) bool {
		return e.GetCommand().GetResumeSandbox().GetSandboxId() == id
	})
	f.agent.Close()
	if err := <-done; connect.CodeOf(err) != connect.CodeUnavailable || !strings.Contains(err.Error(), "channel closed") {
		t.Fatalf("ResumeSandbox after the channel closed = %v, want unavailable", err)
	}
}
