// SPDX-License-Identifier: FSL-1.1-ALv2

package api_test

import (
	"context"
	"testing"

	"connectrpc.com/connect"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/servers/ownsand-api/internal/testenv"
)

// TestFailedInitialCapabilityReportKeepsPlacementRetryable checks that a new
// device whose first full capability write failed, while its state report
// stored built images, is not rejected with the permanent guest OS mismatch.
// Placement stays retryable (unavailable) until a complete capability report
// is stored, and then succeeds.
func TestFailedInitialCapabilityReportKeepsPlacementRetryable(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	org := env.NewOrg("alice")
	dev := env.EnrollDevice(org.ID, org.OwnerClient, ownsandv1.HostOs_HOST_OS_LINUX, ownsandv1.Arch_ARCH_AMD64)
	if _, err := org.OwnerClient.Device.ReplaceDeviceLimits(context.Background(), connect.NewRequest(&ownsandv1.ReplaceDeviceLimitsRequest{
		OrganizationId: org.ID, DeviceId: dev.ID,
		Limits: &ownsandv1.DeviceLimitsInput{VcpuCount: i32(4), MemoryMib: i64(8192), DiskGib: i64(100), VcpuOvercommitPercent: i32(100)},
	})); err != nil {
		t.Fatal(err)
	}
	// Fault the write that stores the first capabilities of the device. The
	// fault is one-shot, so the agent's later report is stored.
	fault := newUpdateFault(t, env, "initial_capability_fault", "devices", "OLD.capabilities IS NULL AND NEW.capabilities IS NOT NULL")
	fault.on("40001", 1)

	agent := env.NewFakeAgent(dev)
	agent.Connect()
	if fault.calls() != 1 {
		t.Fatalf("the fault was reached %d times, want 1", fault.calls())
	}
	var stored []byte
	if err := env.DB.Pool.QueryRow(context.Background(), "SELECT capabilities FROM devices WHERE device_id = $1", dev.ID).Scan(&stored); err != nil {
		t.Fatal(err)
	}
	if len(stored) != 0 {
		t.Fatalf("the state report created a partial capability record (%d bytes)", len(stored))
	}

	_, err := org.OwnerClient.Sandbox.CreateSandbox(context.Background(), connect.NewRequest(createReq(org.ID)))
	if got := connect.CodeOf(err); err == nil || got != connect.CodeUnavailable {
		t.Fatalf("create before the full capability report: code %v, err %v; want unavailable", got, err)
	}

	// The agent reports its capabilities again, as on its next connection.
	agent.Send(&ownsandv1.AgentEnvelope{Message: &ownsandv1.AgentEnvelope_CapabilityReport{CapabilityReport: &ownsandv1.CapabilityReport{
		HostOs: agent.HostOS, Arch: agent.Arch, AgentVersion: agent.AgentVersion, Capabilities: agent.Capabilities,
	}}})
	syncAgentChannel(agent, 100)
	created, err := org.OwnerClient.Sandbox.CreateSandbox(context.Background(), connect.NewRequest(createReq(org.ID)))
	if err != nil {
		t.Fatalf("create after the full capability report: %v", err)
	}
	waitState(t, org.OwnerClient, org.ID, created.Msg.GetSandbox().GetSandboxId(), ownsandv1.SandboxState_SANDBOX_STATE_RUNNING)
}
