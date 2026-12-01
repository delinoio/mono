// SPDX-License-Identifier: FSL-1.1-ALv2

package agent

import (
	"context"
	"fmt"
	"testing"

	"google.golang.org/protobuf/proto"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

func TestSendInitialStateReportPages(t *testing.T) {
	t.Parallel()

	report := &ownsandv1.StateReport{
		ReportSequence: 9,
		StateEpoch:     "019ae714-8010-7000-8000-000000000001",
		Sandboxes: []*ownsandv1.SandboxStateEntry{{
			SandboxId: "019ae714-8010-7000-8000-000000000002",
			Revision:  &ownsandv1.SandboxRevision{Counter: 3},
		}},
		BuiltBaseImages: []ownsandv1.BaseImage{1},
	}
	for i := range 30_000 {
		report.Snapshots = append(report.Snapshots, &ownsandv1.SnapshotStateEntry{
			SnapshotId:      fmt.Sprintf("019ae714-8010-7000-8000-%012x", i),
			SourceSandboxId: fmt.Sprintf("019ae714-8010-7001-8000-%012x", i),
		})
	}
	request := stateReportRequest(report)
	if size := proto.Size(request); size <= legacyStateReportBytes {
		t.Fatalf("legacy request size = %d, want > %d", size, legacyStateReportBytes)
	}

	var sent []*ownsandv1.ChannelRequest
	send := func(request *ownsandv1.ChannelRequest) error {
		sent = append(sent, request)
		return nil
	}
	paging := make(chan *ownsandv1.StateReportPaging, 1)
	paging <- nil
	if err := sendInitialStateReport(t.Context(), send, request, paging); err == nil || len(sent) != 0 {
		t.Fatalf("oversized report to a legacy server sent %d requests with error %v", len(sent), err)
	}
	paging <- &ownsandv1.StateReportPaging{MaxPageBytes: legacyStateReportBytes, MaxPages: 16, MaxSnapshots: 200_000}
	if err := sendInitialStateReport(t.Context(), send, request, paging); err != nil {
		t.Fatal(err)
	}
	if len(sent) < 2 {
		t.Fatalf("sent %d pages, want at least two", len(sent))
	}
	var assembled *ownsandv1.StateReport
	for i, request := range sent {
		if size := proto.Size(request); size > legacyStateReportBytes {
			t.Fatalf("page %d contains %d bytes, want at most %d", i, size, legacyStateReportBytes)
		}
		page := request.GetEnvelope().GetStateReportPage()
		if page == nil || page.GetPageIndex() != uint32(i) || page.GetFinalPage() != (i == len(sent)-1) {
			t.Fatalf("page %d has incorrect framing", i)
		}
		part := page.GetReport()
		if i == 0 {
			assembled = proto.CloneOf(part)
			continue
		}
		if part.GetStateEpoch() != "" || part.GetReportSequence() != 0 || len(part.GetSandboxes()) != 0 || len(part.GetBuiltBaseImages()) != 0 {
			t.Fatalf("page %d repeats report metadata", i)
		}
		assembled.Snapshots = append(assembled.Snapshots, part.GetSnapshots()...)
	}
	if !proto.Equal(assembled, report) {
		t.Fatal("pages did not preserve the inventory and report metadata")
	}
}

func TestSendInitialStateReportLegacy(t *testing.T) {
	t.Parallel()

	request := stateReportRequest(&ownsandv1.StateReport{ReportSequence: 1})
	sent := 0
	if err := sendInitialStateReport(t.Context(), func(got *ownsandv1.ChannelRequest) error {
		sent++
		if got != request {
			t.Fatal("the small report did not use the legacy request")
		}
		return nil
	}, request, nil); err != nil || sent != 1 {
		t.Fatalf("small report sent %d requests with error %v", sent, err)
	}
}

func TestSendInitialStateReportCanceledWhileWaitingForPaging(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	paging := make(chan *ownsandv1.StateReportPaging)
	if err := sendInitialStateReport(ctx, nil, nil, paging); err != context.Canceled {
		t.Fatalf("error = %v, want context.Canceled", err)
	}
}
