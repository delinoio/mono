// SPDX-License-Identifier: FSL-1.1-ALv2

package scheduler

import (
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

func TestCurrentHostPressure(t *testing.T) {
	t.Parallel()
	busy, spare := linuxDevice("a"), linuxDevice("z")
	busy.Capabilities.MemoryMib = 8192
	spare.Allocation.VcpuTotalCount = proto.Int64(2)
	busy.LoadTime = now
	for _, tc := range []struct {
		name      string
		cpu       uint32
		available int64
		age       time.Duration
		want      string
	}{
		{"host build", 900, 8192, 0, "z"},
		{"host memory", 0, 3072, 0, "z"},
		{"idle", 0, 8192, 0, "a"},
		{"stale", 999, 0, 45 * time.Second, "a"},
		{"invalid", 1001, -1, 0, "a"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			busy.HostLoad = &ownsandv1.HostLoad{CpuBusyPerMille: proto.Uint32(tc.cpu), AvailableMemoryMib: proto.Int64(tc.available)}
			got, err := Place(linuxRequest(), []Device{busy, spare}, now.Add(tc.age))
			if err != nil || got.DeviceID != tc.want {
				t.Fatalf("got %v, %v", got, err)
			}
		})
	}
}

func TestTransientHostAdmission(t *testing.T) {
	t.Parallel()
	d := linuxDevice("device")
	r := linuxRequest()
	r.DeviceID = d.ID
	d.LoadTime = now
	d.HostLoad = &ownsandv1.HostLoad{AvailableMemoryMib: proto.Int64(0)}
	if _, err := Place(r, []Device{d}, now); code(err) != ownsandv1.ErrorCode_ERROR_CODE_UNAVAILABLE {
		t.Fatalf("zero available memory: %v", err)
	}
	d.HostLoad = nil
	d.NewWorkPaused = true
	if _, err := Place(r, []Device{d}, now.Add(time.Hour)); code(err) != ownsandv1.ErrorCode_ERROR_CODE_UNAVAILABLE {
		t.Fatalf("paused: %v", err)
	}
	d.NewWorkPaused = false
	if _, err := Place(r, []Device{d}, now); err != nil {
		t.Fatal(err)
	}
}
