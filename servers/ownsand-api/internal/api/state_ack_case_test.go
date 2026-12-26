// SPDX-License-Identifier: FSL-1.1-ALv2

package api_test

import (
	"context"
	"strings"
	"testing"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/servers/ownsand-api/internal/testenv"
)

// TestStateAcksCarryLowercaseSandboxIDs checks that the acknowledgements of a
// full report and of an incremental update carry the lowercase sandbox ID and
// the acknowledged revision, for either spelling that the agent sends.
func TestStateAcksCarryLowercaseSandboxIDs(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	ctx := context.Background()
	org := env.NewOrg("alice")
	_, agent := setupAgent(t, env, org, nil)
	c := org.OwnerClient
	created, err := c.Sandbox.CreateSandbox(ctx, connect.NewRequest(createReq(org.ID)))
	if err != nil {
		t.Fatal(err)
	}
	id := created.Msg.GetSandbox().GetSandboxId()
	waitState(t, c, org.ID, id, ownsandv1.SandboxState_SANDBOX_STATE_RUNNING)

	for i, tc := range []struct {
		name string
		id   string
	}{
		{name: "lowercase", id: id},
		{name: "uppercase", id: mustUpper(t, id)},
	} {
		entry := agent.SetSandbox(id, ownsandv1.SandboxState_SANDBOX_STATE_RUNNING, ownsandv1.SandboxEndReason_SANDBOX_END_REASON_UNSPECIFIED)
		entry.SandboxId = tc.id
		want := &ownsandv1.SandboxUpdateAck{SandboxId: id, Revision: entry.GetRevision()}

		agent.SendUpdate(entry)
		update := agent.WaitFor(tc.name+" update acknowledgement", func(e *ownsandv1.AgentEnvelope) bool {
			a := e.GetStateAck().GetSandboxUpdate()
			return strings.EqualFold(a.GetSandboxId(), id) && a.GetRevision().GetCounter() == entry.GetRevision().GetCounter()
		}).GetStateAck().GetSandboxUpdate()
		if !proto.Equal(update, want) {
			t.Errorf("%s update acknowledgement = %v, want %v", tc.name, update, want)
		}

		// A sequence that no report of the fake agent uses.
		sequence := uint64(1000 + i)
		agent.Send(&ownsandv1.AgentEnvelope{Message: &ownsandv1.AgentEnvelope_StateReport{StateReport: &ownsandv1.StateReport{
			ReportSequence: sequence, StateEpoch: agent.Device.Epoch, Sandboxes: []*ownsandv1.SandboxStateEntry{entry},
		}}})
		report := agent.WaitFor(tc.name+" report acknowledgement", func(e *ownsandv1.AgentEnvelope) bool {
			a := e.GetStateAck().GetStateReport()
			return a != nil && a.GetReportSequence() == sequence
		}).GetStateAck().GetStateReport()
		if len(report.GetSandboxes()) != 1 || !proto.Equal(report.GetSandboxes()[0], want) {
			t.Errorf("%s report acknowledgement = %v, want %v", tc.name, report.GetSandboxes(), want)
		}
	}
}
