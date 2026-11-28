// SPDX-License-Identifier: FSL-1.1-ALv2

package agent

import (
	"errors"

	"google.golang.org/protobuf/proto"

	"github.com/delinoio/mono/protos/delino/ownsand/channelinventory"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

// inventoryAck verifies the parts against the sent revisions in order. The
// expected acknowledgement can be applied once every revision is confirmed,
// without storing a second copy of the entries from the wire.
type inventoryAck struct {
	expected *ownsandv1.StateReportAck
	index    uint32
	seen     int
}

func (a *inventoryAck) add(part *ownsandv1.InventoryAckPart) (bool, error) {
	ack := part.GetAck()
	if part.GetIndex() != a.index || a.index == channelinventory.MaxTransferParts {
		return false, channelinventory.ErrPartOrder
	}
	if ack.GetReportSequence() != a.expected.GetReportSequence() {
		return false, errors.New("inventory acknowledgement has the wrong report sequence")
	}
	remaining := a.expected.GetSandboxes()[a.seen:]
	entries := ack.GetSandboxes()
	if len(entries) > len(remaining) || (len(entries) == 0 && !part.GetComplete()) {
		return false, errors.New("inventory acknowledgement has an unexpected number of revisions")
	}
	for i, entry := range entries {
		if !proto.Equal(entry, remaining[i]) {
			return false, errors.New("inventory acknowledgement does not match the reported revision")
		}
	}
	a.index++
	a.seen += len(entries)
	if part.GetComplete() && a.seen != len(a.expected.GetSandboxes()) {
		return false, errors.New("inventory acknowledgement completed before confirming all revisions")
	}
	return part.GetComplete(), nil
}
