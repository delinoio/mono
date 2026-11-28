// SPDX-License-Identifier: Apache-2.0

// Package channelinventory encodes and bounds OwnSand agent inventory transfers.
package channelinventory

import (
	"errors"
	"sort"
	"time"

	"google.golang.org/protobuf/proto"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

const (
	// MaxRequestBytes and MaxResponseBytes are the existing peer receive
	// limits. They count the whole encoded protobuf RPC message.
	MaxRequestBytes  = 2 << 20
	MaxResponseBytes = 1<<20 + 128<<10

	// Limit retained wire data, decoded objects, and multipart overhead
	// separately. Even an empty repeated message creates a decoded object.
	MaxTransferBytes   = 64 << 20
	MaxTransferEntries = 128 << 10
	MaxTransferParts   = 128
	TransferTimeout    = 2 * time.Minute
)

var (
	ErrPartOrder     = errors.New("inventory parts must use consecutive indices starting at zero")
	ErrTransferLimit = errors.New("inventory transfer exceeds its byte, entry, or part limit")
	ErrEntryTooLarge = errors.New("an inventory entry exceeds the channel message limit")
)

// Budget counts the parts of one transfer. Use the complete RPC message size.
type Budget struct {
	Parts   uint32
	bytes   int
	entries int
}

func (b *Budget) Add(index uint32, size, entries int) error {
	if index != b.Parts {
		return ErrPartOrder
	}
	if b.Parts == MaxTransferParts || size > MaxTransferBytes-b.bytes || entries > MaxTransferEntries-b.entries {
		return ErrTransferLimit
	}
	b.Parts++
	b.bytes += size
	b.entries += entries
	return nil
}

func ReportEntryCount(r *ownsandv1.StateReport) int {
	return len(r.GetSandboxes()) + len(r.GetSnapshots()) + len(r.GetBuiltBaseImages())
}

func ReportEnvelope(report *ownsandv1.StateReport) *ownsandv1.AgentEnvelope {
	return &ownsandv1.AgentEnvelope{Message: &ownsandv1.AgentEnvelope_StateReport{StateReport: report}}
}

func AckEnvelope(ack *ownsandv1.StateReportAck) *ownsandv1.AgentEnvelope {
	return &ownsandv1.AgentEnvelope{Message: &ownsandv1.AgentEnvelope_StateAck{StateAck: &ownsandv1.StateAck{
		Ack: &ownsandv1.StateAck_StateReport{StateReport: ack},
	}}}
}

// ReportAck gives the acknowledgement for a report that committed. Its size
// is also known before the report is sent, including on legacy channels.
func ReportAck(report *ownsandv1.StateReport) *ownsandv1.StateReportAck {
	ack := &ownsandv1.StateReportAck{
		ReportSequence: report.GetReportSequence(),
		Sandboxes:      make([]*ownsandv1.SandboxUpdateAck, 0, len(report.GetSandboxes())),
	}
	for _, e := range report.GetSandboxes() {
		ack.Sandboxes = append(ack.Sandboxes, &ownsandv1.SandboxUpdateAck{SandboxId: e.GetSandboxId(), Revision: e.GetRevision()})
	}
	return ack
}

func LegacyFits(report *ownsandv1.StateReport, ack *ownsandv1.StateReportAck) bool {
	return requestSize(ReportEnvelope(report)) <= MaxRequestBytes && ResponseFits(AckEnvelope(ack))
}

func ResponseFits(env *ownsandv1.AgentEnvelope) bool { return responseSize(env) <= MaxResponseBytes }

func requestSize(env *ownsandv1.AgentEnvelope) int {
	return proto.Size(&ownsandv1.ChannelRequest{Envelope: env})
}

func responseSize(env *ownsandv1.AgentEnvelope) int {
	return proto.Size(&ownsandv1.ChannelResponse{Envelope: env})
}

// ReportParts plans a complete transfer before any part is sent.
func ReportParts(r *ownsandv1.StateReport) ([]*ownsandv1.AgentEnvelope, error) {
	if proto.Size(r) > MaxTransferBytes || ReportEntryCount(r) > MaxTransferEntries {
		return nil, ErrTransferLimit
	}
	plan := partPlan{size: requestSize, limit: MaxRequestBytes}
	newReport := func() *ownsandv1.StateReport {
		return &ownsandv1.StateReport{ReportSequence: r.GetReportSequence(), StateEpoch: r.GetStateEpoch()}
	}
	if err := collect(&plan, r.GetSandboxes(), func(entries []*ownsandv1.SandboxStateEntry) *ownsandv1.StateReport {
		report := newReport()
		report.Sandboxes = entries
		return report
	}); err != nil {
		return nil, err
	}
	if err := collect(&plan, r.GetSnapshots(), func(entries []*ownsandv1.SnapshotStateEntry) *ownsandv1.StateReport {
		report := newReport()
		report.Snapshots = entries
		return report
	}); err != nil {
		return nil, err
	}
	if err := collect(&plan, r.GetBuiltBaseImages(), func(entries []ownsandv1.BaseImage) *ownsandv1.StateReport {
		report := newReport()
		report.BuiltBaseImages = entries
		return report
	}); err != nil {
		return nil, err
	}
	err := plan.add(reportPart(newReport(), plan.budget.Parts, true), 0)
	return plan.parts, err
}

func reportPart(report *ownsandv1.StateReport, index uint32, complete bool) *ownsandv1.AgentEnvelope {
	return &ownsandv1.AgentEnvelope{Message: &ownsandv1.AgentEnvelope_InventoryReportPart{InventoryReportPart: &ownsandv1.InventoryReportPart{
		Report: report, Index: index, Complete: complete,
	}}}
}

func collect[T any](plan *partPlan, entries []T, report func([]T) *ownsandv1.StateReport) error {
	return partition(plan, entries, func(items []T, index uint32) *ownsandv1.AgentEnvelope {
		return reportPart(report(items), index, false)
	})
}

// AckParts partitions a complete acknowledgement using the agent's receive limit.
func AckParts(ack *ownsandv1.StateReportAck) ([]*ownsandv1.AgentEnvelope, error) {
	plan := partPlan{size: responseSize, limit: MaxResponseBytes}
	part := func(items []*ownsandv1.SandboxUpdateAck, index uint32, complete bool) *ownsandv1.AgentEnvelope {
		return &ownsandv1.AgentEnvelope{Message: &ownsandv1.AgentEnvelope_InventoryAckPart{InventoryAckPart: &ownsandv1.InventoryAckPart{
			Ack:   &ownsandv1.StateReportAck{ReportSequence: ack.GetReportSequence(), Sandboxes: items},
			Index: index, Complete: complete,
		}}}
	}
	if err := partition(&plan, ack.GetSandboxes(), func(items []*ownsandv1.SandboxUpdateAck, index uint32) *ownsandv1.AgentEnvelope {
		return part(items, index, false)
	}); err != nil {
		return nil, err
	}
	err := plan.add(part(nil, plan.budget.Parts, true), 0)
	return plan.parts, err
}

type partPlan struct {
	budget Budget
	parts  []*ownsandv1.AgentEnvelope
	size   func(*ownsandv1.AgentEnvelope) int
	limit  int
}

func (p *partPlan) add(env *ownsandv1.AgentEnvelope, entries int) error {
	size := p.size(env)
	if size > p.limit {
		return ErrEntryTooLarge
	}
	if err := p.budget.Add(p.budget.Parts, size, entries); err != nil {
		return err
	}
	p.parts = append(p.parts, env)
	return nil
}

// Find a fitting prefix using the complete encoded wrapper size. Grow the
// probe before the binary search to avoid walking the whole remaining inventory
// for a part that fits only a few entries.
func partition[T any](p *partPlan, entries []T, makePart func([]T, uint32) *ownsandv1.AgentEnvelope) error {
	for len(entries) > 0 {
		index := p.budget.Parts
		tooBig := func(n int) bool { return p.size(makePart(entries[:n], index)) > p.limit }
		low, high := 0, 1
		for high < len(entries) && !tooBig(high) {
			low, high = high, min(2*high, len(entries))
		}
		count := low + sort.Search(high-low, func(i int) bool { return tooBig(low + i + 1) })
		if count == 0 {
			return ErrEntryTooLarge
		}
		if err := p.add(makePart(entries[:count:count], index), count); err != nil {
			return err
		}
		entries = entries[count:]
	}
	return nil
}
