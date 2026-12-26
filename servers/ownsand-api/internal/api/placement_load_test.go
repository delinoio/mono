// SPDX-License-Identifier: FSL-1.1-ALv2

package api_test

import (
	"testing"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/servers/ownsand-api/internal/testenv"
)

func TestPlacementTracksHostLoadAndAdmission(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	org := env.NewOrg("alice")
	first, agent := setupAgent(t, env, org, nil)
	second, _ := setupAgent(t, env, org, nil)
	ctx := t.Context()
	set := func(seq uint64, paused bool, cpu uint32, memory int64) {
		t.Helper()
		// The acknowledgement precedes the heartbeat database update. A second
		// identical sample fences the first through the ordered dispatcher.
		for i := range uint64(2) {
			hb := &ownsandv1.Heartbeat{Sequence: seq + i, UpdateState: ownsandv1.AgentUpdateState_AGENT_UPDATE_STATE_UP_TO_DATE, NewWorkPaused: paused,
				HostLoad: &ownsandv1.HostLoad{CpuBusyPerMille: proto.Uint32(cpu), AvailableMemoryMib: proto.Int64(memory)}}
			agent.Send(&ownsandv1.AgentEnvelope{Message: &ownsandv1.AgentEnvelope_Heartbeat{Heartbeat: hb}})
			agent.WaitFor("heartbeat", func(e *ownsandv1.AgentEnvelope) bool { return e.GetHeartbeatAck().GetSequence() == seq+i })
		}
	}
	set(1, false, 980, 8192)
	resp, err := org.OwnerClient.Sandbox.CreateSandbox(ctx, connect.NewRequest(createReq(org.ID)))
	if err != nil || resp.Msg.GetSandbox().GetDeviceId() != second.ID {
		t.Fatalf("automatic placement did not avoid busy host: %v, %v", resp, err)
	}
	req := createReq(org.ID)
	req.Placement = &ownsandv1.Placement{DeviceId: &first.ID}
	set(3, false, 0, 32)
	if _, err := org.OwnerClient.Sandbox.CreateSandbox(ctx, connect.NewRequest(req)); connect.CodeOf(err) != connect.CodeUnavailable {
		t.Fatalf("low available memory: %v", err)
	}
	set(5, true, 0, 8192)
	if _, err := org.OwnerClient.Sandbox.CreateSandbox(ctx, connect.NewRequest(req)); connect.CodeOf(err) != connect.CodeUnavailable {
		t.Fatalf("admission paused: %v", err)
	}
	set(7, false, 0, 8192)
	if _, err := org.OwnerClient.Sandbox.CreateSandbox(ctx, connect.NewRequest(req)); err != nil {
		t.Fatal(err)
	}
}
