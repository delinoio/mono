// SPDX-License-Identifier: FSL-1.1-ALv2

package api_test

import (
	"context"
	"testing"
	"time"

	"connectrpc.com/connect"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/servers/ownsand-api/internal/testenv"
)

// TestCreateSandboxEnqueueFailureFailsCreate checks that a CreateSandbox
// whose request ends before the create command is queued does not leave the
// committed CREATING reservation behind: the sandbox becomes FAILED with
// CREATE_FAILED, its capacity is released although the request context that
// caused the failure is done, the channel stays open, and a replay of the
// idempotency key returns the failed record and queues no command.
func TestCreateSandboxEnqueueFailureFailsCreate(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	env.App.Service.Hub.QueueFullWait = 30 * time.Second
	ctx := context.Background()
	org := env.NewOrg("alice")
	c := org.OwnerClient
	// The device has room for exactly one create, so a released reservation
	// is visible as a second create that places.
	dev, agent := setupAgent(t, env, org, &ownsandv1.DeviceLimits{VcpuCount: 2, MemoryMib: 8192, DiskGib: 100, VcpuOvercommitPercent: 100})

	saturate(t, env, agent)
	req := createReq(org.ID)
	// The queue-full wait is far longer than the test, so once the placement
	// committed the create command send waits for room that never comes.
	// Canceling the request then ends its context while the channel stays
	// open.
	rpcCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	rpcDone := make(chan error, 1)
	go func() {
		_, err := c.Sandbox.CreateSandbox(rpcCtx, connect.NewRequest(req))
		rpcDone <- err
	}()
	testenv.Eventually(t, "sandbox record committed", func() bool {
		list, err := c.Sandbox.ListSandboxes(ctx, connect.NewRequest(&ownsandv1.ListSandboxesRequest{OrganizationId: org.ID, IncludeEnded: true}))
		return err == nil && len(list.Msg.GetSandboxes()) == 1
	})
	testenv.Eventually(t, "create send entered", func() bool { return env.App.Service.PendingCommands() == 1 })
	cancel()
	select {
	case err := <-rpcDone:
		if connect.CodeOf(err) != connect.CodeCanceled {
			t.Fatalf("create after cancellation = %v, want canceled", err)
		}
	case <-time.After(rpcTimeout):
		t.Fatal("create did not return after cancellation")
	}

	list, err := c.Sandbox.ListSandboxes(ctx, connect.NewRequest(&ownsandv1.ListSandboxesRequest{OrganizationId: org.ID, IncludeEnded: true}))
	if err != nil {
		t.Fatal(err)
	}
	if n := len(list.Msg.GetSandboxes()); n != 1 {
		t.Fatalf("sandboxes = %d, want the one record of the failed attempt", n)
	}
	sandboxID := list.Msg.GetSandboxes()[0].GetSandboxId()
	assertImportCreateFailed(t, org, sandboxID, dev.ID)
	if conn := env.App.Service.Hub.Get(dev.ID); conn == nil || conn.Context().Err() != nil {
		t.Fatal("the channel must stay connected")
	}

	// The idempotency key replays the failed record; it does not start a
	// new create.
	replay, err := c.Sandbox.CreateSandbox(ctx, connect.NewRequest(req))
	if err != nil {
		t.Fatal(err)
	}
	if got := replay.Msg.GetSandbox(); got.GetSandboxId() != sandboxID || got.GetState() != ownsandv1.SandboxState_SANDBOX_STATE_FAILED ||
		got.GetEndReason() != ownsandv1.SandboxEndReason_SANDBOX_END_REASON_CREATE_FAILED {
		t.Fatalf("replay = %v, want the failed record %s", got, sandboxID)
	}

	// The agent reads again: no create command for the failed sandbox
	// arrived, and the released capacity serves a new create.
	agent.ResumeReads()
	agent.Heartbeat(901)
	agent.WaitFor("heartbeat ack after the resume", func(e *ownsandv1.AgentEnvelope) bool { return e.GetHeartbeatAck().GetSequence() == 901 })
	for _, cmd := range agent.Commands() {
		if cmd.GetCreateSandbox().GetSandboxId() == sandboxID {
			t.Fatal("the agent received the create command of the failed sandbox")
		}
	}
	next, err := c.Sandbox.CreateSandbox(ctx, connect.NewRequest(createReq(org.ID)))
	if err != nil {
		t.Fatalf("a create after the failed one: %v", err)
	}
	waitState(t, c, org.ID, next.Msg.GetSandbox().GetSandboxId(), ownsandv1.SandboxState_SANDBOX_STATE_RUNNING)
}

// TestCreateSandboxAdmittedBeforeCancellationAppliesResult checks that a
// create waiting for a full queue keeps its reservation if the writer
// frees a slot before the caller cancels. The agent result can arrive later.
func TestCreateSandboxAdmittedBeforeCancellationAppliesResult(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	env.App.Service.Hub.QueueFullWait = committedStateQueueFullWait
	org := env.NewOrg("alice")
	_, agent := setupAgent(t, env, org, nil)
	results := make(chan *ownsandv1.AgentCommandResult, 1)
	agent.SetOnCommand(func(a *testenv.FakeAgent, cmd *ownsandv1.AgentCommand) *ownsandv1.AgentCommandResult {
		result := a.DefaultAnswer(cmd)
		if cmd.GetCreateSandbox() == nil {
			return result
		}
		result.CommandId = cmd.GetCommandId()
		results <- result
		return nil
	})
	saturate(t, env, agent)

	rpcCtx, cancel := context.WithCancel(t.Context())
	defer cancel()
	rpcDone := make(chan error, 1)
	go func() {
		_, err := org.OwnerClient.Sandbox.CreateSandbox(rpcCtx, connect.NewRequest(createReq(org.ID)))
		rpcDone <- err
	}()
	testenv.Eventually(t, "create send entered", func() bool { return env.App.Service.PendingCommands() == 1 })
	select {
	case err := <-rpcDone:
		t.Fatalf("create finished before the agent resumed reads: %v", err)
	default:
	}
	agent.ResumeReads()

	var result *ownsandv1.AgentCommandResult
	select {
	case result = <-results:
	case <-time.After(rpcTimeout):
		t.Fatal("agent did not receive the create command")
	}
	cancel()
	select {
	case err := <-rpcDone:
		if err != nil && connect.CodeOf(err) != connect.CodeCanceled {
			t.Fatalf("create returned an unexpected error: %v", err)
		}
	case <-time.After(rpcTimeout):
		t.Fatal("create did not return")
	}

	id := result.GetCreateSandbox().GetSandbox().GetSandboxId()
	waitState(t, org.OwnerClient, org.ID, id, ownsandv1.SandboxState_SANDBOX_STATE_CREATING)
	agent.Send(&ownsandv1.AgentEnvelope{Message: &ownsandv1.AgentEnvelope_CommandResult{CommandResult: result}})
	waitState(t, org.OwnerClient, org.ID, id, ownsandv1.SandboxState_SANDBOX_STATE_RUNNING)
}
