// SPDX-License-Identifier: FSL-1.1-ALv2

package api_test

import (
	"strings"
	"testing"

	"connectrpc.com/connect"

	"github.com/delinoio/mono/go/uuidv7"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/servers/ownsand-api/internal/app"
	"github.com/delinoio/mono/servers/ownsand-api/internal/testenv"
)

func TestPauseResumeRequiresAgentConfirmationAfterFailedRollback(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"pause_rollback", "resume_rollback"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newMarkerFixtureWith(t, func(o *app.Options) { o.Timing = commandExpiryTiming() })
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
			f.agent.SetOnCommand(func(a *testenv.FakeAgent, cmd *ownsandv1.AgentCommand) *ownsandv1.AgentCommandResult {
				if cmd.GetPauseSandbox() == nil && cmd.GetResumeSandbox() == nil {
					return a.DefaultAnswer(cmd)
				}
				return nil
			})
			if sb, err := retry(); sb != nil || connect.CodeOf(err) != connect.CodeUnavailable {
				t.Fatalf("retry without a state confirmation = %v, %v; want unavailable", sb, err)
			}
			if target == ownsandv1.SandboxState_SANDBOX_STATE_PAUSED {
				pauseID := pendingCallerPause(t, f.env, id)
				if pauseID == "" {
					t.Fatal("the caller pause lost its pending command")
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
