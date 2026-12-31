// SPDX-License-Identifier: FSL-1.1-ALv2

package api

import (
	"testing"

	pb "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/servers/ownsand-api/internal/scheduler"
)

func TestQueueDefersOnlyDevicesThatReleasedCapacity(t *testing.T) {
	t.Parallel()
	devices := func(memory int64) []scheduler.Device {
		return []scheduler.Device{
			{ID: "a", Allocation: &pb.DeviceAllocation{MemoryMib: memory}},
			{ID: "b", Allocation: &pb.DeviceAllocation{}},
		}
	}
	pass := make(queueAllocations)
	for _, memory := range []int64{1024, 2048} {
		if got := pass.candidates(devices(memory)); len(got) != 2 {
			t.Fatalf("expected both devices before release, got %v", got)
		}
	}
	for range 2 {
		if got := pass.candidates(devices(1024)); len(got) != 1 || got[0].ID != "b" {
			t.Fatalf("expected only b for the rest of the poll, got %v", got)
		}
	}
}
