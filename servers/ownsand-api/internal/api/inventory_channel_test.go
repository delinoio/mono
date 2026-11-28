// SPDX-License-Identifier: FSL-1.1-ALv2

package api_test

import (
	"context"
	"testing"
	"time"

	"connectrpc.com/connect"

	"github.com/delinoio/mono/protos/delino/ownsand/channelinventory"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/servers/ownsand-api/internal/testenv"
)

func TestInventoryOnReplacedTLSChannel(t *testing.T) {
	t.Parallel()
	f := newStateReportLockFixture(t)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	open := func() *connect.BidiStreamForClient[ownsandv1.ChannelRequest, ownsandv1.ChannelResponse] {
		s := f.env.Clients(f.env.SessionCredential(f.dev)).Agent.Channel(ctx)
		if err := s.Send(nil); err != nil {
			t.Fatal(err)
		}
		resp, err := s.Receive()
		if err != nil || !resp.GetEnvelope().GetConfiguration().GetMultipartInventorySupported() {
			t.Fatalf("configuration does not advertise inventory support: %v, %v", resp, err)
		}
		return s
	}
	send := func(s *connect.BidiStreamForClient[ownsandv1.ChannelRequest, ownsandv1.ChannelResponse], env *ownsandv1.AgentEnvelope) {
		t.Helper()
		if err := s.Send(&ownsandv1.ChannelRequest{Envelope: env}); err != nil {
			t.Fatal(err)
		}
	}
	entry := f.agent.Sandbox(f.sandboxID)
	entry.State = ownsandv1.SandboxState_SANDBOX_STATE_PAUSED
	entry.Revision.Counter++
	report := &ownsandv1.StateReport{ReportSequence: 11, StateEpoch: f.dev.Epoch, Sandboxes: []*ownsandv1.SandboxStateEntry{entry}}
	parts, err := channelinventory.ReportParts(report)
	if err != nil || len(parts) < 2 {
		t.Fatalf("partition report: got %d parts, %v", len(parts), err)
	}

	old := open()
	send(old, parts[0])
	send(old, &ownsandv1.AgentEnvelope{Message: &ownsandv1.AgentEnvelope_Heartbeat{Heartbeat: &ownsandv1.Heartbeat{Sequence: 1}}})
	got, err := old.Receive()
	if err != nil || got.GetEnvelope().GetHeartbeatAck().GetSequence() != 1 {
		t.Fatalf("got a response other than the heartbeat acknowledgement while staging: %v, %v", got, err)
	}
	if r := readSandboxRecord(t, f.env, f.sandboxID); r.state != ownsandv1.SandboxState_SANDBOX_STATE_RUNNING {
		t.Fatalf("state during incomplete inventory = %v, want RUNNING", r.state)
	}
	if f.env.App.Service.Hub.Live(f.dev.ID) != nil {
		t.Fatal("an incomplete inventory made its channel eligible for placement")
	}

	current := open()
	report.ReportSequence++
	parts, err = channelinventory.ReportParts(report)
	if err != nil {
		t.Fatal(err)
	}
	for _, part := range parts {
		send(current, part)
	}
	var revision *ownsandv1.SandboxRevision
	for {
		res, err := current.Receive()
		if err != nil {
			t.Fatal(err)
		}
		ack := res.GetEnvelope().GetInventoryAckPart()
		if ack == nil {
			continue
		}
		if seq := ack.GetAck().GetReportSequence(); seq != report.GetReportSequence() {
			t.Fatalf("acknowledgement sequence = %d, want %d", seq, report.GetReportSequence())
		}
		for _, sandbox := range ack.GetAck().GetSandboxes() {
			revision = sandbox.GetRevision()
		}
		if ack.GetComplete() {
			break
		}
	}
	if revision.GetCounter() != entry.GetRevision().GetCounter() {
		t.Fatalf("acknowledged revision = %v, want %v", revision, entry.GetRevision())
	}
	if r := readSandboxRecord(t, f.env, f.sandboxID); r.state != entry.GetState() || r.counter != int64(entry.GetRevision().GetCounter()) {
		t.Fatalf("committed state = %v, want state %v and revision %v", r, entry.GetState(), entry.GetRevision())
	}
	testenv.Eventually(t, "multipart channel eligible", func() bool {
		return f.env.App.Service.Hub.Live(f.dev.ID) != nil
	})
	if res, err := old.Receive(); err == nil {
		t.Fatalf("replaced channel still produced a response: %v", res)
	}
}
