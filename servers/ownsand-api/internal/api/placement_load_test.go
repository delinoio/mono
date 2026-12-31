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
	check := func(online bool) bool {
		get, err := org.OwnerClient.Device.GetDevice(ctx, connect.NewRequest(&ownsandv1.GetDeviceRequest{OrganizationId: org.ID, DeviceId: first.ID}))
		if err != nil {
			t.Fatal(err)
		}
		list, err := org.OwnerClient.Device.ListDevices(ctx, connect.NewRequest(&ownsandv1.ListDevicesRequest{OrganizationId: org.ID}))
		if err != nil {
			t.Fatal(err)
		}
		for _, d := range list.Msg.Devices {
			if d.DeviceId != first.ID {
				continue
			}
			for _, got := range []*ownsandv1.Device{get.Msg.Device, d} {
				load := got.HostLoad
				if online {
					if !got.NewWorkPaused || load == nil || load.CpuBusyPerMille == nil || load.GetCpuBusyPerMille() != 0 || load.GetAvailableMemoryMib() != 8192 || !load.SampleTime.AsTime().Equal(env.Clock.Now()) {
						return false
					}
				} else if got.State != ownsandv1.DeviceState_DEVICE_STATE_OFFLINE || got.NewWorkPaused || load != nil {
					return false
				}
			}
			return true
		}
		return false
	}
	if !check(true) {
		t.Fatal("get and list must include the current admission flag and sample")
	}
	if _, err := org.OwnerClient.Sandbox.CreateSandbox(ctx, connect.NewRequest(req)); connect.CodeOf(err) != connect.CodeUnavailable {
		t.Fatalf("admission paused: %v", err)
	}
	set(7, false, 0, 8192)
	if _, err := org.OwnerClient.Sandbox.CreateSandbox(ctx, connect.NewRequest(req)); err != nil {
		t.Fatal(err)
	}
	agent.Close()
	testenv.Eventually(t, "offline device without live telemetry", func() bool { return check(false) })
}
