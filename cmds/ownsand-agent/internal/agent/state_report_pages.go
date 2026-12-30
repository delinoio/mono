// SPDX-License-Identifier: FSL-1.1-ALv2

package agent

import (
	"context"
	"errors"

	"google.golang.org/protobuf/encoding/protowire"
	"google.golang.org/protobuf/proto"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

// The transport caps each decoded ChannelRequest at 2 MiB.
const maxStateReportPageBytes = 2 << 20

func sendInitialStateReport(
	ctx context.Context,
	send func(*ownsandv1.ChannelRequest) error,
	report *ownsandv1.StateReport,
	paging <-chan *ownsandv1.StateReportPaging,
) error {
	var limits *ownsandv1.StateReportPaging
	select {
	case <-ctx.Done():
		return ctx.Err()
	case limits = <-paging:
	}
	if limits.GetMaxPages() == 0 || limits.GetMaxPageBytes() == 0 || limits.GetMaxSnapshots() == 0 {
		return errors.New("missing or invalid state report paging limits")
	}
	pages, err := stateReportPages(report, limits)
	if err != nil {
		return err
	}
	for _, page := range pages {
		if err := send(page); err != nil {
			return err
		}
	}
	return nil
}

// stateReportPages splits the snapshot list of a single inventory taken by the
// manager. All sandbox revisions stay on the first page and share one report
// acknowledgement. Keep the slices backed by the original inventory.
func stateReportPages(report *ownsandv1.StateReport, limits *ownsandv1.StateReportPaging) ([]*ownsandv1.ChannelRequest, error) {
	snapshots := report.GetSnapshots()
	if uint64(len(snapshots)) > uint64(limits.GetMaxSnapshots()) {
		return nil, errors.New("the initial state report exceeds the channel snapshot limit")
	}
	limit := int(min(limits.GetMaxPageBytes(), maxStateReportPageBytes))
	var pages []*ownsandv1.ChannelRequest
	for index := uint32(0); index < limits.GetMaxPages(); index++ {
		part := &ownsandv1.StateReport{}
		if index == 0 {
			part.ReportSequence = report.GetReportSequence()
			part.StateEpoch = report.GetStateEpoch()
			part.Sandboxes = report.GetSandboxes()
			part.BuiltBaseImages = report.GetBuiltBaseImages()
		}
		size := proto.Size(part)
		if stateReportPageSize(size, index, false) > limit {
			return nil, errors.New("the initial state report metadata exceeds the channel page size")
		}
		n := 0
		for _, snapshot := range snapshots {
			// StateReport.snapshots is length-delimited field 4.
			entrySize := protowire.SizeTag(4) + protowire.SizeBytes(proto.Size(snapshot))
			if stateReportPageSize(size+entrySize, index, false) > limit {
				break
			}
			n++
			size += entrySize
		}
		if n == len(snapshots) && stateReportPageSize(size, index, true) > limit {
			// The remaining snapshots fit only without the final-page flag. Move
			// the last one to the next page so that this page can stay nonfinal.
			if n == 0 {
				return nil, errors.New("the initial state report metadata exceeds the channel page size")
			}
			n--
		}
		if index != 0 && n == 0 {
			return nil, errors.New("a snapshot in the initial state report exceeds the channel page size")
		}
		part.Snapshots = snapshots[:n]
		snapshots = snapshots[n:]
		page := &ownsandv1.StateReportPage{Report: part, PageIndex: index, FinalPage: len(snapshots) == 0}
		pages = append(pages, &ownsandv1.ChannelRequest{Envelope: &ownsandv1.AgentEnvelope{
			Message: &ownsandv1.AgentEnvelope_StateReportPage{StateReportPage: page},
		}})
		if page.GetFinalPage() {
			return pages, nil
		}
	}
	return nil, errors.New("the initial state report exceeds the channel page count limit")
}

// stateReportPageSize counts each enclosing field and length prefix of the
// encoded ChannelRequest. Protobuf omits the false final-page flag, so only a
// final page includes it.
func stateReportPageSize(reportSize int, index uint32, final bool) int {
	size := protowire.SizeTag(1) + protowire.SizeBytes(reportSize) // StateReportPage.report
	if index != 0 {
		size += protowire.SizeTag(2) + protowire.SizeVarint(uint64(index))
	}
	if final {
		size += protowire.SizeTag(3) + 1
	}
	envelopeSize := protowire.SizeTag(18) + protowire.SizeBytes(size)
	return protowire.SizeTag(1) + protowire.SizeBytes(envelopeSize)
}
