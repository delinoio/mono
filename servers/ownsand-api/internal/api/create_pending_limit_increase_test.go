// SPDX-License-Identifier: FSL-1.1-ALv2

package api_test

import (
	"context"
	"strings"
	"testing"

	"connectrpc.com/connect"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/servers/ownsand-api/internal/testenv"
)

// stalenessCheckingAgent makes the fake agent apply the check of the real
// agent: a create is rejected when its vCPU count exceeds the stricter of the
// command limits and the last configuration that the agent received. The
// configuration queued before a command is already in the received list when
// the command arrives, because the channel keeps its order.
func stalenessCheckingAgent(agent *testenv.FakeAgent) {
	agent.SetOnCommand(func(fa *testenv.FakeAgent, cmd *ownsandv1.AgentCommand) *ownsandv1.AgentCommandResult {
		create := cmd.GetCreateSandbox()
		if create == nil {
			return fa.DefaultAnswer(cmd)
		}
		var current *ownsandv1.DeviceLimits
		for _, e := range fa.Received() {
			if c := e.GetConfiguration(); c != nil {
				current = c.GetLimits()
			}
		}
		allowed := min(create.GetLimits().GetVcpuCount(), current.GetVcpuCount())
		if create.GetResources().GetVcpuCount() > allowed {
			return &ownsandv1.AgentCommandResult{Error: &ownsandv1.ErrorDetail{
				Code: ownsandv1.ErrorCode_ERROR_CODE_FAILED_PRECONDITION, Message: "sandbox vCPU count exceeds the device vCPU limit",
			}}
		}
		return fa.DefaultAnswer(cmd)
	})
}

// setLimitsWithoutEvent changes the stored device limits without writing the
// control event, so no configuration reaches the agent until the control
// plane sends one for another reason. It stands for a configuration delivery
// that is delayed for any length of time after the change committed.
func setLimitsWithoutEvent(t *testing.T, env *testenv.Env, deviceID string, vcpu int32) {
	t.Helper()
	if _, err := env.DB.Pool.Exec(context.Background(), "UPDATE devices SET limit_vcpu_count = $2 WHERE device_id = $1", deviceID, vcpu); err != nil {
		t.Fatal(err)
	}
}

// TestCreateAfterLimitIncreaseWaitsForConfiguration checks that a create that
// fits the committed limits does not reach CREATE_FAILED because the agent
// still holds the previous limits: the control plane queues the configuration
// before the create command, and the same idempotency key completes.
func TestCreateAfterLimitIncreaseWaitsForConfiguration(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	ctx := context.Background()
	org := env.NewOrg("alice")
	dev, agent := setupAgent(t, env, org, &ownsandv1.DeviceLimits{VcpuCount: 1, MemoryMib: 8192, DiskGib: 100, VcpuOvercommitPercent: 100})
	agent.WaitFor("initial configuration", func(e *ownsandv1.AgentEnvelope) bool { return e.GetConfiguration() != nil })
	agent.WaitFor("state report ack", func(e *ownsandv1.AgentEnvelope) bool { return e.GetStateAck().GetStateReport() != nil })
	stalenessCheckingAgent(agent)

	setLimitsWithoutEvent(t, env, dev.ID, 2)
	req := createReq(org.ID)
	req.Placement = &ownsandv1.Placement{DeviceId: &dev.ID}
	first, err := org.OwnerClient.Sandbox.CreateSandbox(ctx, connect.NewRequest(req))
	if err != nil {
		t.Fatal(err)
	}
	id := first.Msg.GetSandbox().GetSandboxId()
	running := waitState(t, org.OwnerClient, org.ID, id, ownsandv1.SandboxState_SANDBOX_STATE_RUNNING)
	if running.GetEndReason() == ownsandv1.SandboxEndReason_SANDBOX_END_REASON_CREATE_FAILED {
		t.Fatalf("sandbox = %v", running)
	}

	// The configuration with the new limits was queued before the command.
	var sawConfig bool
	for _, e := range agent.Received() {
		if c := e.GetConfiguration(); c != nil && c.GetLimits().GetVcpuCount() == 2 {
			sawConfig = true
		}
		if e.GetCommand().GetCreateSandbox() != nil && !sawConfig {
			t.Fatal("the create command reached the agent before the configuration with the new limits")
		}
	}
	if !sawConfig {
		t.Fatal("the agent never received the configuration with the new limits")
	}

	// The same idempotency key returns the same sandbox.
	again, err := org.OwnerClient.Sandbox.CreateSandbox(ctx, connect.NewRequest(req))
	if err != nil {
		t.Fatal(err)
	}
	if got := again.Msg.GetSandbox().GetSandboxId(); got != id {
		t.Fatalf("replay returned sandbox %s, want %s", got, id)
	}
	if got := getSandbox(t, org.OwnerClient, org.ID, id); got.GetState() != ownsandv1.SandboxState_SANDBOX_STATE_RUNNING {
		t.Fatalf("sandbox after replay = %v", got)
	}
}

// vcpuLimitPlacementReason is the part of the placement rejection that names
// the device vCPU limit.
const vcpuLimitPlacementReason = "the request has more vCPUs than the device vCPU limit"

// decreaseLimitSequence is the heartbeat sequence that bounds the command
// stream of TestCreateAfterLimitDecreaseStaysRejected.
const decreaseLimitSequence uint64 = 575

// TestCreateAfterLimitDecreaseStaysRejected checks that a decrease that the
// agent has not received yet is still enforced: the control plane refuses the
// request at placement, before any reservation or command exists.
func TestCreateAfterLimitDecreaseStaysRejected(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	ctx := context.Background()
	org := env.NewOrg("alice")
	dev, agent := setupAgent(t, env, org, &ownsandv1.DeviceLimits{VcpuCount: 4, MemoryMib: 8192, DiskGib: 100, VcpuOvercommitPercent: 100})
	agent.WaitFor("initial configuration", func(e *ownsandv1.AgentEnvelope) bool { return e.GetConfiguration() != nil })
	agent.WaitFor("state report ack", func(e *ownsandv1.AgentEnvelope) bool { return e.GetStateAck().GetStateReport() != nil })
	stalenessCheckingAgent(agent)

	setLimitsWithoutEvent(t, env, dev.ID, 1)
	req := createReq(org.ID)
	req.Placement = &ownsandv1.Placement{DeviceId: &dev.ID}
	_, err := org.OwnerClient.Sandbox.CreateSandbox(ctx, connect.NewRequest(req))
	if err == nil {
		t.Fatal("a create above the decreased vCPU limit was accepted")
	}
	// Any other error, such as an early NOT_FOUND, must not pass for the
	// placement rejection.
	if code := testenv.Code(err); code != connect.CodeFailedPrecondition {
		t.Fatalf("create error code = %v, want %v: %v", code, connect.CodeFailedPrecondition, err)
	}
	if !strings.Contains(err.Error(), vcpuLimitPlacementReason) {
		t.Fatalf("create error = %v, want the reason %q", err, vcpuLimitPlacementReason)
	}
	// Enqueueing a command returns before the fake records it, so wait for the
	// acknowledgement of a fresh heartbeat before counting the creates.
	waitStreamDrained(t, agent, decreaseLimitSequence, "heartbeat after the rejected create")
	var creates int
	for _, e := range agent.Received() {
		if e.GetCommand().GetCreateSandbox() != nil {
			creates++
		}
	}
	if creates != 0 {
		t.Fatalf("the agent received %d create commands, want 0", creates)
	}
	var rows int
	if err := env.DB.Pool.QueryRow(ctx, "SELECT count(*) FROM sandboxes WHERE organization_id = $1", org.ID).Scan(&rows); err != nil || rows != 0 {
		t.Fatalf("sandbox rows = %d, %v", rows, err)
	}
}
