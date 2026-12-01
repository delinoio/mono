// SPDX-License-Identifier: FSL-1.1-ALv2

package api_test

import (
	"context"
	"errors"
	"io"
	"testing"
	"time"

	"connectrpc.com/connect"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/servers/ownsand-api/internal/api"
	"github.com/delinoio/mono/servers/ownsand-api/internal/testenv"
)

func TestPagedInitialReportReconcilesOnlyAfterFinalPage(t *testing.T) {
	t.Parallel()

	env := testenv.New(t)
	org := env.NewOrg("alice")
	dev := env.EnrollDevice(org.ID, org.OwnerClient, ownsandv1.HostOs_HOST_OS_LINUX, ownsandv1.Arch_ARCH_AMD64)
	env.WaitForChannelAdmission()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()

	open := func() *connect.BidiStreamForClient[ownsandv1.ChannelRequest, ownsandv1.ChannelResponse] {
		t.Helper()
		stream := env.Clients(env.SessionCredential(dev)).Agent.Channel(ctx)
		t.Cleanup(func() { _ = stream.CloseResponse() })
		if err := stream.Send(&ownsandv1.ChannelRequest{Envelope: &ownsandv1.AgentEnvelope{
			Message: &ownsandv1.AgentEnvelope_CapabilityReport{CapabilityReport: &ownsandv1.CapabilityReport{}},
		}}); err != nil {
			t.Fatal(err)
		}
		resp, err := stream.Receive()
		if err != nil {
			t.Fatal(err)
		}
		if cfg := resp.GetEnvelope().GetConfiguration().GetStateReportPaging(); cfg.GetMaxPageBytes() != api.MaxRequestBytes ||
			cfg.GetMaxPages() < 2 || cfg.GetMaxSnapshots() == 0 {
			t.Fatalf("paging configuration = %v", cfg)
		}
		return stream
	}
	send := func(stream *connect.BidiStreamForClient[ownsandv1.ChannelRequest, ownsandv1.ChannelResponse], page *ownsandv1.StateReportPage) {
		t.Helper()
		if err := stream.Send(&ownsandv1.ChannelRequest{Envelope: &ownsandv1.AgentEnvelope{
			Message: &ownsandv1.AgentEnvelope_StateReportPage{StateReportPage: page},
		}}); err != nil {
			t.Fatal(err)
		}
	}
	first := &ownsandv1.StateReportPage{Report: &ownsandv1.StateReport{StateEpoch: dev.Epoch, ReportSequence: 19}}
	last := &ownsandv1.StateReportPage{PageIndex: 1, FinalPage: true, Report: &ownsandv1.StateReport{
		Snapshots: []*ownsandv1.SnapshotStateEntry{readySnapshotEntry("019ae714-8010-7000-8000-000000000001")},
	}}

	interrupted := open()
	send(interrupted, first)
	if err := interrupted.CloseRequest(); err != nil {
		t.Fatal(err)
	}
	if resp, err := interrupted.Receive(); !errors.Is(err, io.EOF) {
		t.Fatalf("unfinished report returned %v, error %v, want EOF", resp, err)
	}
	if env.App.Service.Hub.Live(dev.ID) != nil {
		t.Fatal("an unfinished state report made the device eligible")
	}

	replacement := open()
	send(replacement, first)
	send(replacement, last)
	resp, err := replacement.Receive()
	if err != nil {
		t.Fatal(err)
	}
	if ack := resp.GetEnvelope().GetStateAck().GetStateReport(); ack.GetReportSequence() != 19 {
		t.Fatalf("first response after the final page = %v, want the full report acknowledgement", resp)
	}
	resp, err = replacement.Receive()
	if err != nil {
		t.Fatal(err)
	}
	if got := resp.GetEnvelope().GetCommand().GetDeleteSnapshot().GetSnapshotId(); got != last.GetReport().GetSnapshots()[0].GetSnapshotId() {
		t.Fatalf("snapshot delete after the acknowledgement = %q", got)
	}
	if env.App.Service.Hub.Live(dev.ID) == nil {
		t.Fatal("the device is ineligible after its completed report")
	}
}
