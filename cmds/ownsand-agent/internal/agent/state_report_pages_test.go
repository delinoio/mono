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
	if size := proto.Size(report); size <= maxStateReportPageBytes {
		t.Fatalf("report size = %d, want > %d", size, maxStateReportPageBytes)
	}

	var sent []*ownsandv1.ChannelRequest
	send := func(request *ownsandv1.ChannelRequest) error {
		sent = append(sent, request)
		return nil
	}
	paging := make(chan *ownsandv1.StateReportPaging, 1)
	paging <- nil
	if err := sendInitialStateReport(t.Context(), send, report, paging); err == nil || len(sent) != 0 {
		t.Fatalf("report without paging limits sent %d requests with error %v", len(sent), err)
	}
	paging <- &ownsandv1.StateReportPaging{MaxPageBytes: maxStateReportPageBytes, MaxPages: 16, MaxSnapshots: 200_000}
	if err := sendInitialStateReport(t.Context(), send, report, paging); err != nil {
		t.Fatal(err)
	}
	if len(sent) < 2 {
		t.Fatalf("sent %d pages, want at least two", len(sent))
	}
	var assembled *ownsandv1.StateReport
	for i, request := range sent {
		if size := proto.Size(request); size > maxStateReportPageBytes {
			t.Fatalf("page %d contains %d bytes, want at most %d", i, size, maxStateReportPageBytes)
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

func TestSendInitialStateReportSinglePage(t *testing.T) {
	t.Parallel()

	report := &ownsandv1.StateReport{ReportSequence: 1}
	paging := make(chan *ownsandv1.StateReportPaging, 1)
	paging <- &ownsandv1.StateReportPaging{MaxPageBytes: 1024, MaxPages: 1, MaxSnapshots: 1}
	sent := 0
	if err := sendInitialStateReport(t.Context(), func(got *ownsandv1.ChannelRequest) error {
		sent++
		page := got.GetEnvelope().GetStateReportPage()
		if page.GetPageIndex() != 0 || !page.GetFinalPage() || !proto.Equal(page.GetReport(), report) {
			t.Fatalf("unexpected single page: %v", got)
		}
		return nil
	}, report, paging); err != nil || sent != 1 {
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

// pageFixtureReport returns a report whose metadata is larger than every
// snapshot, so a limit measured on the first page leaves room for later pages.
func pageFixtureReport(snapshots int) *ownsandv1.StateReport {
	report := &ownsandv1.StateReport{
		ReportSequence:  9,
		StateEpoch:      "019ae714-8010-7000-8000-000000000001",
		BuiltBaseImages: []ownsandv1.BaseImage{1},
	}
	for i := range 20 {
		report.Sandboxes = append(report.Sandboxes, &ownsandv1.SandboxStateEntry{
			SandboxId: fmt.Sprintf("019ae714-8010-7000-8000-%012x", i),
			Revision:  &ownsandv1.SandboxRevision{Counter: 3},
		})
	}
	for i := range snapshots {
		report.Snapshots = append(report.Snapshots, &ownsandv1.SnapshotStateEntry{SnapshotId: fmt.Sprintf("s%d", i)})
	}
	return report
}

// encodedPageSize returns the exact encoded size of the first page that holds
// the given number of snapshots, with or without the final-page flag.
func encodedPageSize(report *ownsandv1.StateReport, snapshots int, final bool) int {
	part := &ownsandv1.StateReport{
		ReportSequence:  report.GetReportSequence(),
		StateEpoch:      report.GetStateEpoch(),
		Sandboxes:       report.GetSandboxes(),
		BuiltBaseImages: report.GetBuiltBaseImages(),
		Snapshots:       report.GetSnapshots()[:snapshots],
	}
	return proto.Size(&ownsandv1.ChannelRequest{Envelope: &ownsandv1.AgentEnvelope{
		Message: &ownsandv1.AgentEnvelope_StateReportPage{StateReportPage: &ownsandv1.StateReportPage{Report: part, FinalPage: final}},
	}})
}

func TestStateReportPagesUseEncodedSize(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name      string
		snapshots int
		limit     func(*ownsandv1.StateReport) int
		wantPages int // zero expects an error
	}{
		{
			name:      "exact fit metadata only nonfinal first page",
			snapshots: 1,
			limit:     func(r *ownsandv1.StateReport) int { return encodedPageSize(r, 0, false) },
			wantPages: 2,
		},
		{
			name:      "final page that fits only without its flag moves a snapshot to a later page",
			snapshots: 2,
			limit:     func(r *ownsandv1.StateReport) int { return encodedPageSize(r, 2, false) },
			wantPages: 2,
		},
		{
			name:      "exact fit final page with its flag",
			snapshots: 2,
			limit:     func(r *ownsandv1.StateReport) int { return encodedPageSize(r, 2, true) },
			wantPages: 1,
		},
		{
			name:      "metadata exceeds the page size by one byte",
			snapshots: 2,
			limit:     func(r *ownsandv1.StateReport) int { return encodedPageSize(r, 0, false) - 1 },
		},
		{
			name:      "final metadata fits only without its flag",
			snapshots: 0,
			limit:     func(r *ownsandv1.StateReport) int { return encodedPageSize(r, 0, false) },
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			report := pageFixtureReport(test.snapshots)
			limit := test.limit(report)
			pages, err := stateReportPages(report, &ownsandv1.StateReportPaging{
				MaxPageBytes: uint32(limit), MaxPages: 16, MaxSnapshots: 100,
			})
			if test.wantPages == 0 {
				if err == nil {
					t.Fatalf("got %d pages, want an error", len(pages))
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if len(pages) != test.wantPages {
				t.Fatalf("got %d pages, want %d", len(pages), test.wantPages)
			}
			var snapshots []*ownsandv1.SnapshotStateEntry
			for i, request := range pages {
				if size := proto.Size(request); size > limit {
					t.Fatalf("page %d encodes to %d bytes, want at most %d", i, size, limit)
				}
				page := request.GetEnvelope().GetStateReportPage()
				if page.GetPageIndex() != uint32(i) || page.GetFinalPage() != (i == len(pages)-1) {
					t.Fatalf("page %d has incorrect framing", i)
				}
				snapshots = append(snapshots, page.GetReport().GetSnapshots()...)
			}
			if len(snapshots) != test.snapshots {
				t.Fatalf("pages hold %d snapshots, want %d", len(snapshots), test.snapshots)
			}
		})
	}
}

func TestStateReportPagesSnapshotExceedsLaterPage(t *testing.T) {
	t.Parallel()

	report := pageFixtureReport(1)
	// The snapshot is too large for the one-byte-smaller page that follows the
	// metadata-only first page.
	report.Snapshots[0].SnapshotId = string(make([]byte, 4096))
	limit := encodedPageSize(report, 0, false)
	if _, err := stateReportPages(report, &ownsandv1.StateReportPaging{
		MaxPageBytes: uint32(limit), MaxPages: 16, MaxSnapshots: 100,
	}); err == nil {
		t.Fatal("got no error for a snapshot larger than the page size")
	}
}
