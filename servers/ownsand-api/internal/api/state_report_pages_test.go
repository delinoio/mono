// SPDX-License-Identifier: FSL-1.1-ALv2

package api

import (
	"fmt"
	"slices"
	"testing"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/encoding/protowire"
	"google.golang.org/protobuf/proto"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

func reportPageEnvelope(index uint32, final bool, report *ownsandv1.StateReport) *ownsandv1.AgentEnvelope {
	return &ownsandv1.AgentEnvelope{Message: &ownsandv1.AgentEnvelope_StateReportPage{
		StateReportPage: &ownsandv1.StateReportPage{PageIndex: index, FinalPage: final, Report: report},
	}}
}

func TestStateReportAssemblyEmptyOpener(t *testing.T) {
	t.Parallel()

	var assembly stateReportAssembly
	if env, err := assembly.receive(&ownsandv1.AgentEnvelope{}, false); err != nil || env != nil {
		t.Fatalf("empty opener returned envelope %v and error %v", env, err)
	}
	first := reportPageEnvelope(0, true, &ownsandv1.StateReport{StateEpoch: "019ae714-8010-7000-8000-000000000001"})
	if env, err := assembly.receive(first, false); err != nil || env != first {
		t.Fatalf("first report after opener returned envelope %v and error %v", env, err)
	}
}

func TestStateReportAssembly(t *testing.T) {
	t.Parallel()

	const epoch = "019ae714-8010-7000-8000-000000000001"
	start := &ownsandv1.StateReport{StateEpoch: epoch, ReportSequence: 7}
	// A sender that uses the removed field leaves the oneof empty.
	body, err := proto.Marshal(start)
	if err != nil {
		t.Fatal(err)
	}
	wire := protowire.AppendBytes(protowire.AppendTag(nil, 4, protowire.BytesType), body)
	unpaged := &ownsandv1.AgentEnvelope{}
	if err := proto.Unmarshal(wire, unpaged); err != nil {
		t.Fatal(err)
	}
	continuation := &ownsandv1.StateReport{Snapshots: []*ownsandv1.SnapshotStateEntry{{SnapshotId: epoch}}}
	for _, tc := range []struct {
		name       string
		reconciled bool
		first      *ownsandv1.AgentEnvelope
		last       *ownsandv1.AgentEnvelope
		code       connect.Code
	}{
		{name: "complete", first: reportPageEnvelope(0, false, start), last: reportPageEnvelope(1, true, continuation)},
		{name: "skipped index", first: reportPageEnvelope(0, false, start), last: reportPageEnvelope(2, true, continuation), code: connect.CodeInvalidArgument},
		{name: "repeated metadata", first: reportPageEnvelope(0, false, start), last: reportPageEnvelope(1, true, start), code: connect.CodeInvalidArgument},
		{name: "interleaved heartbeat", first: reportPageEnvelope(0, false, start), last: &ownsandv1.AgentEnvelope{
			Message: &ownsandv1.AgentEnvelope_Heartbeat{Heartbeat: &ownsandv1.Heartbeat{Sequence: 1}},
		}, code: connect.CodeInvalidArgument},
		{name: "interleaved empty envelope", first: reportPageEnvelope(0, false, start), last: &ownsandv1.AgentEnvelope{}, code: connect.CodeInvalidArgument},
		{name: "interleaved legacy report", first: reportPageEnvelope(0, false, start), last: unpaged, code: connect.CodeInvalidArgument},
		{name: "missing envelope", last: nil, code: connect.CodeInvalidArgument},
		{name: "missing start on replacement channel", last: reportPageEnvelope(1, true, continuation), code: connect.CodeInvalidArgument},
		{name: "unpaged report", last: unpaged, code: connect.CodeInvalidArgument},
		{name: "unpaged report after reconciliation", reconciled: true, last: unpaged, code: connect.CodeInvalidArgument},
		{name: "already reconciled", reconciled: true, last: reportPageEnvelope(0, false, start), code: connect.CodeInvalidArgument},
		{name: "too many snapshots", last: reportPageEnvelope(0, true, &ownsandv1.StateReport{
			StateEpoch: epoch, Snapshots: make([]*ownsandv1.SnapshotStateEntry, maxStateReportSnapshots+1),
		}), code: connect.CodeResourceExhausted},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			var assembly stateReportAssembly
			if tc.first != nil {
				// Assembly owns the received message and may add snapshots.
				start := tc.first.GetStateReportPage().GetReport()
				first := &ownsandv1.StateReport{StateEpoch: start.GetStateEpoch(), ReportSequence: start.GetReportSequence()}
				if env, err := assembly.receive(reportPageEnvelope(0, false, first), false); err != nil || env != nil {
					t.Fatalf("first page forwarded with error %v", err)
				}
			}
			env, err := assembly.receive(tc.last, tc.reconciled)
			if tc.code != 0 {
				if connect.CodeOf(err) != tc.code || env != nil {
					t.Fatalf("invalid page returned envelope %v and error %v, want %v", env, err, tc.code)
				}
				return
			}
			report := env.GetStateReportPage().GetReport()
			if err != nil || report.GetReportSequence() != 7 || report.GetStateEpoch() != epoch ||
				len(report.GetSnapshots()) != 1 || report.GetSnapshots()[0].GetSnapshotId() != epoch {
				t.Fatalf("assembled report = %v, error %v", report, err)
			}
		})
	}
}

func TestStateReportAssemblyPageLimit(t *testing.T) {
	t.Parallel()

	// The last allowed index accepts a final page and rejects a nonfinal page.
	for _, tc := range []struct {
		name      string
		lastFinal bool
	}{
		{name: "final page at the limit", lastFinal: true},
		{name: "nonfinal page at the limit", lastFinal: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			const epoch = "019ae714-8010-7000-8000-000000000001"
			var assembly stateReportAssembly
			var wantIDs []string
			for i := uint32(0); i < maxStateReportPages; i++ {
				id := fmt.Sprintf("snapshot-%02d", i)
				wantIDs = append(wantIDs, id)
				report := &ownsandv1.StateReport{Snapshots: []*ownsandv1.SnapshotStateEntry{{SnapshotId: id}}}
				if i == 0 {
					report.StateEpoch = epoch
					report.ReportSequence = 7
				}
				last := i == maxStateReportPages-1
				env, err := assembly.receive(reportPageEnvelope(i, last && tc.lastFinal, report), false)
				switch {
				case !last:
					if env != nil || err != nil {
						t.Fatalf("page %d returned envelope %v, error %v", i, env, err)
					}
				case !tc.lastFinal:
					if env != nil || connect.CodeOf(err) != connect.CodeResourceExhausted {
						t.Fatalf("too many pages returned envelope %v, error %v", env, err)
					}
				default:
					full := env.GetStateReportPage().GetReport()
					if err != nil || full.GetReportSequence() != 7 || full.GetStateEpoch() != epoch {
						t.Fatalf("assembled report = %v, error %v", full, err)
					}
					var gotIDs []string
					for _, snapshot := range full.GetSnapshots() {
						gotIDs = append(gotIDs, snapshot.GetSnapshotId())
					}
					if !slices.Equal(gotIDs, wantIDs) {
						t.Fatalf("assembled snapshot IDs = %v, want %v", gotIDs, wantIDs)
					}
				}
			}
		})
	}
}
