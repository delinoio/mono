// SPDX-License-Identifier: FSL-1.1-ALv2

package agent

import (
	"testing"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

func TestInventoryAckRequiresAllRevisions(t *testing.T) {
	const seq = 42
	first := &ownsandv1.SandboxUpdateAck{SandboxId: "first", Revision: &ownsandv1.SandboxRevision{Counter: 1}}
	second := &ownsandv1.SandboxUpdateAck{SandboxId: "second", Revision: &ownsandv1.SandboxRevision{Counter: 2}}
	expected := &ownsandv1.StateReportAck{ReportSequence: seq, Sandboxes: []*ownsandv1.SandboxUpdateAck{first, second}}
	part := func(index uint32, complete bool, entries ...*ownsandv1.SandboxUpdateAck) *ownsandv1.InventoryAckPart {
		return &ownsandv1.InventoryAckPart{Index: index, Complete: complete, Ack: &ownsandv1.StateReportAck{ReportSequence: seq, Sandboxes: entries}}
	}

	ack := inventoryAck{expected: expected}
	if complete, err := ack.add(part(0, false, first)); complete || err != nil {
		t.Fatalf("first part returned complete=%v, err=%v", complete, err)
	}
	for name, invalid := range map[string]*ownsandv1.InventoryAckPart{
		"premature completion": part(1, true),
		"wrong revision":       part(1, true, &ownsandv1.SandboxUpdateAck{SandboxId: "second"}),
		"wrong sequence":       {Index: 1, Complete: true, Ack: &ownsandv1.StateReportAck{ReportSequence: seq + 1, Sandboxes: []*ownsandv1.SandboxUpdateAck{second}}},
		"duplicate part":       part(0, false, first),
	} {
		t.Run(name, func(t *testing.T) {
			receiver := ack
			if complete, err := receiver.add(invalid); complete || err == nil {
				t.Fatalf("invalid part returned complete=%v, err=%v", complete, err)
			}
		})
	}
	if complete, err := ack.add(part(1, true, second)); !complete || err != nil {
		t.Fatalf("final part returned complete=%v, err=%v", complete, err)
	}
}
