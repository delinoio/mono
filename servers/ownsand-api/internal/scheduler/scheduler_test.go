// SPDX-License-Identifier: FSL-1.1-ALv2

package scheduler

import (
	"errors"
	"math"
	"strings"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/delinoio/mono/go/ownsand/validate"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

var now = time.Unix(1_800_000_000, 0)

func linuxDevice(id string) Device {
	return Device{
		ID: id, Online: true, LiveChannel: true,
		HostOS: ownsandv1.HostOs_HOST_OS_LINUX, Arch: ownsandv1.Arch_ARCH_AMD64,
		Capabilities: &ownsandv1.DeviceCapabilities{
			GuestOses:       []ownsandv1.GuestOs{ownsandv1.GuestOs_GUEST_OS_LINUX},
			BuiltBaseImages: []ownsandv1.BaseImage{ownsandv1.BaseImage_BASE_IMAGE_LINUX},
			FreeDiskBytes:   100 << 30,
		},
		Limits:     &ownsandv1.DeviceLimits{VcpuCount: 4, MemoryMib: 4096, DiskGib: 50, VcpuOvercommitPercent: 100},
		Allocation: &ownsandv1.DeviceAllocation{},
	}
}

func macDevice(id string) Device {
	d := linuxDevice(id)
	d.HostOS, d.Arch = ownsandv1.HostOs_HOST_OS_MACOS, ownsandv1.Arch_ARCH_ARM64
	d.Capabilities = &ownsandv1.DeviceCapabilities{
		GuestOses:            []ownsandv1.GuestOs{ownsandv1.GuestOs_GUEST_OS_LINUX, ownsandv1.GuestOs_GUEST_OS_MACOS},
		BuiltBaseImages:      []ownsandv1.BaseImage{ownsandv1.BaseImage_BASE_IMAGE_MACOS},
		MacosGuestsSupported: true,
		FreeDiskBytes:        500 << 30,
		MacosHardwareModels:  [][]byte{[]byte("model-a")},
	}
	d.Limits = &ownsandv1.DeviceLimits{VcpuCount: 16, MemoryMib: 65536, DiskGib: 400, VcpuOvercommitPercent: 100}
	return d
}

func linuxRequest() Request {
	return Request{VCPUCount: 2, MemoryMiB: 1024, DiskGiB: 10, GuestOS: ownsandv1.GuestOs_GUEST_OS_LINUX, BaseImage: ownsandv1.BaseImage_BASE_IMAGE_LINUX, NetworkMode: ownsandv1.NetworkMode_NETWORK_MODE_OUTBOUND}
}

func code(err error) ownsandv1.ErrorCode {
	var e *Error
	if errors.As(err, &e) {
		return e.Code
	}
	return 0
}

func TestPlaceComparesSharesExactly(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name                       string
		aVCPU, zVCPU               int64
		aMemory, zMemory           int64
		aMemoryLimit, zMemoryLimit int64
		want                       string
	}{
		{
			name:         "shares that round to the same float",
			aVCPU:        1,
			zVCPU:        1,
			aMemory:      100_000_000,
			zMemory:      99_999_999,
			aMemoryLimit: 200_000_001,
			zMemoryLimit: 199_999_999,
			want:         "z-device",
		},
		{
			name:         "cross-products wider than 64 bits",
			aVCPU:        1,
			zVCPU:        1,
			aMemory:      (1 << 62) - 1,
			zMemory:      (1 << 62) - 2,
			aMemoryLimit: math.MaxInt64,
			zMemoryLimit: math.MaxInt64,
			want:         "z-device",
		},
		{
			name:         "equal shares from different resources",
			aVCPU:        1,
			zMemory:      1024,
			aMemoryLimit: 4096,
			zMemoryLimit: 4096,
			want:         "a-device",
		},
	}
	req := linuxRequest()
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			a, z := linuxDevice("a-device"), linuxDevice("z-device")
			a.Limits.MemoryMib, z.Limits.MemoryMib = tc.aMemoryLimit, tc.zMemoryLimit
			a.Allocation = &ownsandv1.DeviceAllocation{VcpuTotalCount: proto.Int64(tc.aVCPU), MemoryMib: tc.aMemory, DiskGib: 1}
			z.Allocation = &ownsandv1.DeviceAllocation{VcpuTotalCount: proto.Int64(tc.zVCPU), MemoryMib: tc.zMemory, DiskGib: 1}
			for _, device := range []Device{a, z} {
				if outcome, reason := Evaluate(req, device, now); outcome != Eligible {
					t.Fatalf("Evaluate(%q) = %v, %q, want eligible", device.ID, outcome, reason)
				}
			}
			for _, devices := range [][]Device{{a, z}, {z, a}} {
				decision, err := Place(req, devices, now)
				if err != nil || decision.DeviceID != tc.want {
					t.Errorf("Place with %q first chose %+v, %v, want %q", devices[0].ID, decision, err, tc.want)
				}
			}
		})
	}
}

func TestErrorCodeRule(t *testing.T) {
	t.Parallel()
	offline := linuxDevice("d1")
	offline.Online = false
	if _, err := Place(linuxRequest(), []Device{offline}, now); code(err) != ownsandv1.ErrorCode_ERROR_CODE_UNAVAILABLE {
		t.Fatalf("offline: %v", err)
	}
	noChannel := linuxDevice("d1")
	noChannel.LiveChannel = false
	if _, err := Place(linuxRequest(), []Device{noChannel}, now); code(err) != ownsandv1.ErrorCode_ERROR_CODE_UNAVAILABLE {
		t.Fatalf("no live channel: %v", err)
	}
	full := linuxDevice("d1")
	full.Allocation = &ownsandv1.DeviceAllocation{VcpuTotalCount: proto.Int64(3)}
	if _, err := Place(linuxRequest(), []Device{full}, now); code(err) != ownsandv1.ErrorCode_ERROR_CODE_UNAVAILABLE {
		t.Fatalf("capacity: %v", err)
	}
	big := linuxRequest()
	big.VCPUCount = 5
	if _, err := Place(big, []Device{linuxDevice("d1")}, now); code(err) != ownsandv1.ErrorCode_ERROR_CODE_FAILED_PRECONDITION {
		t.Fatalf("over the limit: %v", err)
	}
	// Without device_id: one transient device makes the answer unavailable.
	if _, err := Place(big, []Device{linuxDevice("d1"), full}, now); code(err) != ownsandv1.ErrorCode_ERROR_CODE_FAILED_PRECONDITION {
		t.Fatalf("big request everywhere: %v", err)
	}
	if _, err := Place(linuxRequest(), []Device{macDevice("m1"), full}, now); code(err) != ownsandv1.ErrorCode_ERROR_CODE_UNAVAILABLE {
		t.Fatalf("one transient device: %v", err)
	}
	// With device_id, only that device counts.
	req := linuxRequest()
	req.DeviceID = "m1"
	if _, err := Place(req, []Device{macDevice("m1"), linuxDevice("d1")}, now); code(err) != ownsandv1.ErrorCode_ERROR_CODE_FAILED_PRECONDITION {
		t.Fatalf("explicit device without the base image: %v", err)
	}
	req.DeviceID = "missing"
	if _, err := Place(req, []Device{linuxDevice("d1")}, now); code(err) != ownsandv1.ErrorCode_ERROR_CODE_NOT_FOUND {
		t.Fatalf("explicit unknown device: %v", err)
	}
	filter := linuxRequest()
	filter.Arch = ownsandv1.Arch_ARCH_ARM64
	if _, err := Place(filter, []Device{linuxDevice("d1")}, now); code(err) != ownsandv1.ErrorCode_ERROR_CODE_FAILED_PRECONDITION {
		t.Fatalf("arch filter: %v", err)
	}
}

func TestVCPUOvercommit(t *testing.T) {
	t.Parallel()
	d := linuxDevice("d1")
	d.Limits.VcpuOvercommitPercent = 200 // effective 8
	d.Allocation = &ownsandv1.DeviceAllocation{VcpuTotalCount: proto.Int64(6)}
	if _, err := Place(linuxRequest(), []Device{d}, now); err != nil {
		t.Fatalf("overcommitted capacity: %v", err)
	}
	d.Allocation = &ownsandv1.DeviceAllocation{VcpuTotalCount: proto.Int64(7)}
	if _, err := Place(linuxRequest(), []Device{d}, now); code(err) != ownsandv1.ErrorCode_ERROR_CODE_UNAVAILABLE {
		t.Fatalf("beyond the effective limit: %v", err)
	}
	// One sandbox never gets more vCPUs than the vCPU limit itself.
	d.Allocation = &ownsandv1.DeviceAllocation{}
	req := linuxRequest()
	req.VCPUCount = 5
	if _, err := Place(req, []Device{d}, now); code(err) != ownsandv1.ErrorCode_ERROR_CODE_FAILED_PRECONDITION {
		t.Fatalf("one sandbox over the vCPU limit: %v", err)
	}
	// Memory is never overcommitted.
	d.Allocation = &ownsandv1.DeviceAllocation{MemoryMib: 3500}
	if _, err := Place(linuxRequest(), []Device{d}, now); code(err) != ownsandv1.ErrorCode_ERROR_CODE_UNAVAILABLE {
		t.Fatalf("memory: %v", err)
	}
}

func TestMacOSRules(t *testing.T) {
	t.Parallel()
	req := Request{VCPUCount: 4, MemoryMiB: 8192, DiskGiB: 80, GuestOS: ownsandv1.GuestOs_GUEST_OS_MACOS, BaseImage: ownsandv1.BaseImage_BASE_IMAGE_MACOS}
	m := macDevice("m1")
	if _, err := Place(req, []Device{m}, now); err != nil {
		t.Fatalf("mac: %v", err)
	}
	// Two macOS guests, also when one is DELETING, block a third.
	m.Allocation = &ownsandv1.DeviceAllocation{MacosGuestCount: 2, VcpuTotalCount: proto.Int64(8), MemoryMib: 16384, DiskGib: 160}
	if _, err := Place(req, []Device{m}, now); code(err) != ownsandv1.ErrorCode_ERROR_CODE_UNAVAILABLE {
		t.Fatalf("third macOS guest: %v", err)
	}
	// Linux guests on the Mac do not count toward the limit.
	linux := linuxRequest()
	linux.BaseImage = 0
	if _, err := Place(linux, []Device{m}, now); err != nil {
		t.Fatalf("linux guest on a full Mac: %v", err)
	}
	// The host rule is isolated: each case changes only the host OS or only
	// the architecture of an otherwise eligible Mac, so no capability or limit
	// rule can produce the failure.
	for name, mutate := range map[string]func(*Device){
		"non-macOS host":     func(d *Device) { d.HostOS = ownsandv1.HostOs_HOST_OS_LINUX },
		"non-ARM64 Mac host": func(d *Device) { d.Arch = ownsandv1.Arch_ARCH_AMD64 },
	} {
		host := macDevice("m1")
		mutate(&host)
		_, err := Place(req, []Device{host}, now)
		if code(err) != ownsandv1.ErrorCode_ERROR_CODE_FAILED_PRECONDITION || !strings.Contains(err.Error(), "macOS guests need an Apple silicon Mac") {
			t.Fatalf("macOS guest on %s: %v", name, err)
		}
	}
	// A reserved machine identifier is transient.
	m = macDevice("m1")
	m.MachineIdentifierReserved = true
	if _, err := Place(req, []Device{m}, now); code(err) != ownsandv1.ErrorCode_ERROR_CODE_UNAVAILABLE {
		t.Fatalf("reserved identifier: %v", err)
	}
	// An unsupported hardware model is permanent.
	snapReq := req
	snapReq.BaseImage = 0
	snapReq.Snapshot = &Snapshot{ID: "s", DeviceID: "m1", HostOS: ownsandv1.HostOs_HOST_OS_MACOS, Arch: ownsandv1.Arch_ARCH_ARM64, GuestOS: ownsandv1.GuestOs_GUEST_OS_MACOS, MacOSHardwareModel: []byte("model-b")}
	if _, err := Place(snapReq, []Device{macDevice("m1")}, now); code(err) != ownsandv1.ErrorCode_ERROR_CODE_FAILED_PRECONDITION {
		t.Fatalf("hardware model: %v", err)
	}
}

func TestSnapshotPlacement(t *testing.T) {
	t.Parallel()
	snap := &Snapshot{ID: "s", DeviceID: "d2", HostOS: ownsandv1.HostOs_HOST_OS_LINUX, Arch: ownsandv1.Arch_ARCH_AMD64, GuestOS: ownsandv1.GuestOs_GUEST_OS_LINUX,
		VCPUCount: 2, MemoryMiB: 1024, DiskGiB: 10, NetworkMode: ownsandv1.NetworkMode_NETWORK_MODE_OUTBOUND, HasMemoryState: true}
	req := linuxRequest()
	req.BaseImage = 0
	req.Snapshot = snap
	d1, d2 := linuxDevice("d1"), linuxDevice("d2")
	d2.Allocation = &ownsandv1.DeviceAllocation{VcpuTotalCount: proto.Int64(2)}
	// Not exported: only the snapshot device.
	dec, err := Place(req, []Device{d1, d2}, now)
	if err != nil || dec.DeviceID != "d2" || !dec.MemoryRestore {
		t.Fatalf("local snapshot: %+v %v", dec, err)
	}
	// Different resources boot cold, still on d2.
	req.MemoryMiB = 2048
	dec, _ = Place(req, []Device{d1, d2}, now)
	if dec.DeviceID != "d2" || dec.MemoryRestore {
		t.Fatalf("cold boot: %+v", dec)
	}
	// Exported: the least loaded device, with an import.
	snap.Exported = true
	dec, _ = Place(req, []Device{d1, d2}, now)
	if dec.DeviceID != "d1" || !dec.NeedsImport {
		t.Fatalf("exported: %+v", dec)
	}
	// A device of another architecture never runs it.
	arm := linuxDevice("d0")
	arm.Arch = ownsandv1.Arch_ARCH_ARM64
	req.DeviceID = "d0"
	if _, err := Place(req, []Device{arm}, now); code(err) != ownsandv1.ErrorCode_ERROR_CODE_FAILED_PRECONDITION {
		t.Fatalf("arch mismatch: %v", err)
	}
}

// A memory-state restore needs the snapshot's disk size: a larger disk boots
// cold, so it must not take the source-device priority.
func TestSnapshotPlacementLargerDisk(t *testing.T) {
	t.Parallel()
	snap := &Snapshot{ID: "s", DeviceID: "d2", HostOS: ownsandv1.HostOs_HOST_OS_LINUX, Arch: ownsandv1.Arch_ARCH_AMD64, GuestOS: ownsandv1.GuestOs_GUEST_OS_LINUX,
		VCPUCount: 2, MemoryMiB: 1024, DiskGiB: 10, NetworkMode: ownsandv1.NetworkMode_NETWORK_MODE_OUTBOUND, HasMemoryState: true}
	req := linuxRequest()
	req.BaseImage = 0
	req.Snapshot = snap
	d1, d2 := linuxDevice("d1"), linuxDevice("d2")
	d2.Allocation = &ownsandv1.DeviceAllocation{VcpuTotalCount: proto.Int64(2)}
	devices := []Device{d1, d2}

	// Equal disk: the heavier source device keeps the memory restore.
	snap.Exported = true
	dec, err := Place(req, devices, now)
	if err != nil || dec.DeviceID != "d2" || !dec.MemoryRestore || dec.NeedsImport {
		t.Fatalf("equal disk: %+v %v", dec, err)
	}

	// Larger disk, exported: the least loaded device runs it, with an import
	// and without a memory restore.
	req.DiskGiB = 20
	dec, err = Place(req, devices, now)
	if err != nil || dec.DeviceID != "d1" || dec.MemoryRestore || !dec.NeedsImport {
		t.Fatalf("larger disk, exported: %+v %v", dec, err)
	}
	// With a tie in share, the lowest ID wins and the source holds the copy.
	d2.Allocation = nil
	dec, err = Place(req, []Device{d1, d2}, now)
	if err != nil || dec.DeviceID != "d1" || dec.MemoryRestore || !dec.NeedsImport {
		t.Fatalf("larger disk, tie: %+v %v", dec, err)
	}
	d2.Allocation = &ownsandv1.DeviceAllocation{VcpuTotalCount: proto.Int64(2)}
	// A device that holds an imported copy needs no import.
	snap.CopyDeviceIDs = []string{"d1"}
	dec, err = Place(req, devices, now)
	if err != nil || dec.DeviceID != "d1" || dec.MemoryRestore || dec.NeedsImport {
		t.Fatalf("larger disk, copy: %+v %v", dec, err)
	}
	snap.CopyDeviceIDs = nil

	// Larger disk, not exported: only the source device, cold.
	snap.Exported = false
	dec, err = Place(req, devices, now)
	if err != nil || dec.DeviceID != "d2" || dec.MemoryRestore || dec.NeedsImport {
		t.Fatalf("larger disk, not exported: %+v %v", dec, err)
	}

	// Explicit device selection keeps its rules.
	snap.Exported = true
	req.DeviceID = "d2"
	dec, err = Place(req, devices, now)
	if err != nil || dec.DeviceID != "d2" || dec.MemoryRestore || dec.NeedsImport {
		t.Fatalf("larger disk, explicit source device: %+v %v", dec, err)
	}
	req.DeviceID = "d1"
	dec, err = Place(req, devices, now)
	if err != nil || dec.DeviceID != "d1" || dec.MemoryRestore || !dec.NeedsImport {
		t.Fatalf("larger disk, explicit other device: %+v %v", dec, err)
	}
	snap.Exported = false
	if _, err := Place(req, devices, now); code(err) != ownsandv1.ErrorCode_ERROR_CODE_FAILED_PRECONDITION {
		t.Fatalf("larger disk, explicit device without a copy: %v", err)
	}
}

func TestUpdateStates(t *testing.T) {
	t.Parallel()
	d := linuxDevice("d1")
	d.UpdateState = ownsandv1.AgentUpdateState_AGENT_UPDATE_STATE_INSTALLING
	if _, err := Place(linuxRequest(), []Device{d}, now); code(err) != ownsandv1.ErrorCode_ERROR_CODE_UNAVAILABLE {
		t.Fatalf("installing: %v", err)
	}
	d.UpdateState = ownsandv1.AgentUpdateState_AGENT_UPDATE_STATE_PENDING_IDLE
	since := now.Add(-time.Hour)
	d.PendingIdleSince = &since
	if _, err := Place(linuxRequest(), []Device{d}, now); err != nil {
		t.Fatalf("pending idle for an hour: %v", err)
	}
	since = now.Add(-25 * time.Hour)
	if _, err := Place(linuxRequest(), []Device{d}, now); code(err) != ownsandv1.ErrorCode_ERROR_CODE_UNAVAILABLE {
		t.Fatalf("pending idle for a day: %v", err)
	}
	d.UpdateState = ownsandv1.AgentUpdateState_AGENT_UPDATE_STATE_UP_TO_DATE
	d.VersionRevoked = true
	if _, err := Place(linuxRequest(), []Device{d}, now); code(err) != ownsandv1.ErrorCode_ERROR_CODE_UNAVAILABLE {
		t.Fatalf("revoked version: %v", err)
	}
}

func TestFreeDisk(t *testing.T) {
	t.Parallel()
	d := linuxDevice("d1")
	d.Capabilities.FreeDiskBytes = 15 << 30
	d.UnreportedCreatingDiskGiB = 6
	if _, err := Place(linuxRequest(), []Device{d}, now); code(err) != ownsandv1.ErrorCode_ERROR_CODE_UNAVAILABLE {
		t.Fatalf("free disk minus unreported creates: %v", err)
	}
}

func TestFreeDiskPendingBaseImageCreates(t *testing.T) {
	t.Parallel()
	const pendingID, otherID = "sandbox-pending", "sandbox-other"
	pending := []PendingCreate{{SandboxID: pendingID, DiskGiB: 10}}
	tests := []struct {
		name      string
		freeGiB   int64
		setUp     []string
		pending   []PendingCreate
		unrep     int64
		requestGB int64
		wantFit   bool
	}{
		{name: "pending create without a setup list keeps the deduction", freeGiB: 15, pending: pending, requestGB: 10},
		{name: "pending create fits the remainder", freeGiB: 15, pending: pending, requestGB: 5, wantFit: true},
		{name: "list that names another sandbox keeps the deduction", freeGiB: 15, setUp: []string{otherID}, pending: pending, requestGB: 10},
		{name: "sample after setup stops the deduction", freeGiB: 5, setUp: []string{pendingID}, pending: pending, requestGB: 5, wantFit: true},
		{name: "sample after setup still limits by its free disk", freeGiB: 5, setUp: []string{pendingID}, pending: pending, requestGB: 6},
		{name: "legacy sample with the same bytes keeps the deduction", freeGiB: 5, pending: pending, requestGB: 5},
		{name: "only the sandbox set up is released", freeGiB: 12, setUp: []string{pendingID},
			pending: []PendingCreate{{SandboxID: pendingID, DiskGiB: 10}, {SandboxID: otherID, DiskGiB: 8}}, requestGB: 5},
		{name: "creates from a snapshot keep their own deduction", freeGiB: 12, setUp: []string{pendingID}, pending: pending, unrep: 8, requestGB: 5},
		{name: "no pending create", freeGiB: 15, requestGB: 10, wantFit: true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			d := linuxDevice("d1")
			d.Capabilities.FreeDiskBytes = tc.freeGiB << 30
			d.Capabilities.DiskSetupCompleteSandboxIds = tc.setUp
			d.PendingBaseImageCreates = tc.pending
			d.UnreportedCreatingDiskGiB = tc.unrep
			req := linuxRequest()
			req.DiskGiB = tc.requestGB
			_, err := Place(req, []Device{d}, now)
			if tc.wantFit {
				if err != nil {
					t.Fatalf("placement = %v, want a placement", err)
				}
				return
			}
			if code(err) != ownsandv1.ErrorCode_ERROR_CODE_UNAVAILABLE {
				t.Fatalf("placement = %v, want unavailable", err)
			}
		})
	}
}

func TestFreeDiskAtSignedLimit(t *testing.T) {
	t.Parallel()
	d := linuxDevice("d1")
	req := linuxRequest()
	req.DiskGiB = 1
	d.Capabilities.FreeDiskBytes = math.MaxInt64
	if dec, err := Place(req, []Device{d}, now); err != nil || dec.DeviceID != d.ID {
		t.Fatalf("placement with saturated free disk = %+v, %v, want %s", dec, err, d.ID)
	}

	d.Capabilities.FreeDiskBytes = (1 << 30) - 1
	if _, err := Place(req, []Device{d}, now); code(err) != ownsandv1.ErrorCode_ERROR_CODE_UNAVAILABLE {
		t.Fatalf("placement with insufficient disk = %v, want unavailable", err)
	}
}

func TestAllocatedVCPUBeyondInt32(t *testing.T) {
	t.Parallel()
	const total = 2 * int64(math.MaxInt32)
	// The exact total decides capacity: the capped int32 field alone would
	// look like 2147483647 and leave room under a 4294967294 limit.
	d := linuxDevice("d1")
	d.Limits.VcpuCount = math.MaxInt32
	d.Limits.VcpuOvercommitPercent = 200 // effective 4294967294
	d.Allocation = &ownsandv1.DeviceAllocation{VcpuTotalCount: proto.Int64(total)}
	if _, err := Place(linuxRequest(), []Device{d}, now); code(err) != ownsandv1.ErrorCode_ERROR_CODE_UNAVAILABLE {
		t.Fatalf("exact allocation at the limit: %v", err)
	}
	d.Allocation = &ownsandv1.DeviceAllocation{VcpuTotalCount: proto.Int64(total - 2)}
	if _, err := Place(linuxRequest(), []Device{d}, now); err != nil {
		t.Fatalf("exact allocation with room: %v", err)
	}
	// Ranking uses the exact value: the fuller device ranks last.
	a, b := linuxDevice("a"), linuxDevice("b")
	for _, x := range []*Device{&a, &b} {
		x.Limits.VcpuCount = math.MaxInt32
		x.Limits.VcpuOvercommitPercent = 400
	}
	a.Allocation = &ownsandv1.DeviceAllocation{VcpuTotalCount: proto.Int64(total)}
	b.Allocation = &ownsandv1.DeviceAllocation{VcpuTotalCount: proto.Int64(math.MaxInt32)}
	dec, err := Place(linuxRequest(), []Device{a, b}, now)
	if err != nil || dec.DeviceID != "b" {
		t.Fatalf("ranking = %v, %v", dec, err)
	}
}

func windowsDevice(id string) Device {
	d := linuxDevice(id)
	d.HostOS = ownsandv1.HostOs_HOST_OS_WINDOWS
	return d
}

func TestEffectiveMemoryMiB(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		host      ownsandv1.HostOs
		requested int64
		want      int64
	}{
		{ownsandv1.HostOs_HOST_OS_WINDOWS, 511, 512},
		{ownsandv1.HostOs_HOST_OS_WINDOWS, 512, 512},
		{ownsandv1.HostOs_HOST_OS_WINDOWS, 1, 2},
		{ownsandv1.HostOs_HOST_OS_WINDOWS, math.MaxInt64, math.MaxInt64}, // saturates; Evaluate rejects it before any reservation
		{ownsandv1.HostOs_HOST_OS_LINUX, 511, 511},
		{ownsandv1.HostOs_HOST_OS_MACOS, 511, 511},
		{ownsandv1.HostOs_HOST_OS_UNSPECIFIED, 511, 511},
	} {
		if got := EffectiveMemoryMiB(tc.host, tc.requested); got != tc.want {
			t.Errorf("EffectiveMemoryMiB(%v, %d) = %d, want %d", tc.host, tc.requested, got, tc.want)
		}
	}
}

// TestHyperVMemoryMaxInt64 checks that a Windows host rejects the largest
// signed 64-bit memory request, which Hyper-V would round up to 2^63, before
// any reservation, whatever the guest OS, the placement and the device limit.
func TestHyperVMemoryMaxInt64(t *testing.T) {
	t.Parallel()
	const reason = "the request needs more memory than the device limit"
	maxLimit := func(d Device) Device {
		d.Limits.MemoryMib = math.MaxInt64
		return d
	}
	windowsGuest := func(r Request) Request {
		r.GuestOS = ownsandv1.GuestOs_GUEST_OS_WINDOWS
		r.BaseImage = ownsandv1.BaseImage_BASE_IMAGE_UNSPECIFIED
		r.NetworkMode = ownsandv1.NetworkMode_NETWORK_MODE_NONE
		return r
	}
	winDevice := func(id string) Device {
		d := maxLimit(windowsDevice(id))
		d.Capabilities.GuestOses = append(d.Capabilities.GuestOses, ownsandv1.GuestOs_GUEST_OS_WINDOWS)
		return d
	}
	for _, tc := range []struct {
		name  string
		req   Request
		limit int64
		host  func(string) Device
		want  Outcome
	}{
		{"Linux guest on Windows at an equal limit", linuxRequest(), math.MaxInt64, winDevice, Permanent},
		{"Windows guest on Windows at an equal limit", windowsGuest(linuxRequest()), math.MaxInt64, winDevice, Permanent},
		{"Linux host at an equal limit", linuxRequest(), math.MaxInt64, func(id string) Device { return maxLimit(linuxDevice(id)) }, Eligible},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tc.req.MemoryMiB = tc.limit
			out, why := Evaluate(tc.req, tc.host("d"), now)
			if out != tc.want {
				t.Fatalf("Evaluate = %v %q, want %v", out, why, tc.want)
			}
			if tc.want == Permanent && why != reason {
				t.Errorf("reason = %q, want %q", why, reason)
			}
		})
	}

	// Explicit placement on the Windows device: a permanent failure.
	req := linuxRequest()
	req.MemoryMiB = math.MaxInt64
	req.DeviceID = "w"
	if _, err := Place(req, []Device{winDevice("w")}, now); code(err) != ownsandv1.ErrorCode_ERROR_CODE_FAILED_PRECONDITION {
		t.Fatalf("explicit Windows placement: %v", err)
	}
	// Automatic placement with only Windows candidates: a permanent failure.
	req.DeviceID = ""
	if _, err := Place(req, []Device{winDevice("w1"), winDevice("w2")}, now); code(err) != ownsandv1.ErrorCode_ERROR_CODE_FAILED_PRECONDITION {
		t.Fatalf("automatic placement with Windows candidates only: %v", err)
	}
	// Automatic placement still considers other host OSes.
	dec, err := Place(req, []Device{winDevice("w"), maxLimit(linuxDevice("l"))}, now)
	if err != nil || dec.DeviceID != "l" {
		t.Fatalf("automatic placement with a Linux candidate = %+v, %v", dec, err)
	}

	// Values below the largest value keep the rounding rule: an even value
	// fits an equal limit, an odd value rounds up one MiB and fits the even
	// rounded limit but not the odd limit one below it.
	for _, tc := range []struct {
		requested int64
		limit     int64
		want      Outcome
	}{
		{math.MaxInt64 - 1, math.MaxInt64 - 1, Eligible},
		{math.MaxInt64 - 2, math.MaxInt64 - 1, Eligible},
		{math.MaxInt64 - 2, math.MaxInt64 - 2, Permanent},
	} {
		d := winDevice("w")
		d.Limits.MemoryMib = tc.limit
		req := linuxRequest()
		req.MemoryMiB = tc.requested
		if out, why := Evaluate(req, d, now); out != tc.want {
			t.Errorf("Evaluate(memory %d, limit %d) = %v %q, want %v", tc.requested, tc.limit, out, why, tc.want)
		}
	}
}

// TestHyperVMemoryRounding checks that a Windows device compares the even
// rounded memory with its limit, and other hosts the requested memory.
func TestHyperVMemoryRounding(t *testing.T) {
	t.Parallel()
	req := linuxRequest()
	req.MemoryMiB = 4095 // the device limit is 4096

	// Rounds to 4096: fits exactly.
	if _, err := Place(req, []Device{windowsDevice("w")}, now); err != nil {
		t.Fatalf("odd request below an even limit: %v", err)
	}
	// Rounds to 4096 and exceeds an odd limit of 4095: permanent.
	d := windowsDevice("w")
	d.Limits.MemoryMib = 4095
	if _, err := Place(req, []Device{d}, now); code(err) != ownsandv1.ErrorCode_ERROR_CODE_FAILED_PRECONDITION {
		t.Fatalf("odd request at an odd limit: %v", err)
	}
	// The same request and limit on Linux keep the requested size.
	l := linuxDevice("l")
	l.Limits.MemoryMib = 4095
	if _, err := Place(req, []Device{l}, now); err != nil {
		t.Fatalf("Linux placement: %v", err)
	}
	// Transient rule: the allocation (already rounded) plus the rounded
	// request must fit.
	d = windowsDevice("w")
	d.Allocation = &ownsandv1.DeviceAllocation{MemoryMib: 1}
	if _, err := Place(req, []Device{d}, now); code(err) != ownsandv1.ErrorCode_ERROR_CODE_UNAVAILABLE {
		t.Fatalf("allocation plus rounded request above the limit: %v", err)
	}
	// An even request is not changed.
	even := linuxRequest()
	even.MemoryMiB = 4096
	if _, err := Place(even, []Device{windowsDevice("w")}, now); err != nil {
		t.Fatalf("even request at the limit: %v", err)
	}
}

// TestMemoryCapacityCheck checks the transient memory rule over the whole
// range of the agent-reported allocation, including values where the sum of
// the allocation and the request does not fit in a signed 64-bit integer.
func TestMemoryCapacityCheck(t *testing.T) {
	t.Parallel()
	const limit = 4096
	for _, tc := range []struct {
		name      string
		allocated int64
		request   int64
		limit     int64
		want      Outcome
	}{
		{"empty device", 0, 1024, limit, Eligible},
		{"exact fit", limit - 1024, 1024, limit, Eligible},
		{"full device and a zero-sized remainder", limit, 0, limit, Eligible},
		{"one MiB over", limit - 1023, 1024, limit, Transient},
		{"allocation above a lowered limit", limit + 1, 1024, limit, Transient},
		{"allocation of the largest int64", math.MaxInt64, 1024, limit, Transient},
		{"allocation one below the largest int64", math.MaxInt64 - 1, 2, limit, Transient},
		{"largest allocation with the largest limit and request", math.MaxInt64, 1, math.MaxInt64, Transient},
		{"exact fit at the largest limit", math.MaxInt64 - 1024, 1024, math.MaxInt64, Eligible},
		{"one over at the largest limit", math.MaxInt64 - 1023, 1024, math.MaxInt64, Transient},
		{"request above the total", 0, limit + 1, limit, Permanent},
		{"request above the total with a huge allocation", math.MaxInt64, limit + 1, limit, Permanent},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := linuxRequest()
			req.MemoryMiB = tc.request
			d := linuxDevice("d")
			d.Limits.MemoryMib = tc.limit
			d.Allocation = &ownsandv1.DeviceAllocation{MemoryMib: tc.allocated}
			got, reason := Evaluate(req, d, now)
			if got != tc.want {
				t.Fatalf("Evaluate = %v (%q), want %v", got, reason, tc.want)
			}
			switch tc.want {
			case Transient:
				if reason != "running sandboxes hold the memory capacity" {
					t.Fatalf("reason = %q", reason)
				}
			case Permanent:
				if reason != "the request needs more memory than the device limit" {
					t.Fatalf("reason = %q", reason)
				}
			}
		})
	}

	// Place maps the outcomes to the API codes.
	req := linuxRequest()
	d := linuxDevice("d")
	d.Allocation = &ownsandv1.DeviceAllocation{MemoryMib: math.MaxInt64}
	if _, err := Place(req, []Device{d}, now); code(err) != ownsandv1.ErrorCode_ERROR_CODE_UNAVAILABLE {
		t.Fatalf("huge allocation: %v", err)
	}
	req.MemoryMiB = d.Limits.MemoryMib + 1
	if _, err := Place(req, []Device{d}, now); code(err) != ownsandv1.ErrorCode_ERROR_CODE_FAILED_PRECONDITION {
		t.Fatalf("request above the total: %v", err)
	}
}

// outboundNetworkDevice reports the outbound-network check as passed or
// failed.
func outboundNetworkDevice(id string, passed bool) Device {
	d := linuxDevice(id)
	d.Capabilities.HypervisorChecks = []*ownsandv1.HypervisorCheck{
		{CheckId: "linux-base-image", Passed: true},
		{CheckId: CheckOutboundNetwork, Passed: passed, Detail: "OUTBOUND sandboxes need CAP_NET_ADMIN, ip and nft"},
	}
	return d
}

// TestOutboundNetworkCheck checks that a device that reports a failed
// outbound-network check never gets an OUTBOUND sandbox, whatever its load.
func TestOutboundNetworkCheck(t *testing.T) {
	t.Parallel()
	failed, passed := outboundNetworkDevice("a-failed", false), outboundNetworkDevice("b-passed", true)
	// The failed device has the lower load and the lower ID, and still loses.
	passed.Allocation = &ownsandv1.DeviceAllocation{VcpuTotalCount: proto.Int64(2)}
	dec, err := Place(linuxRequest(), []Device{failed, passed}, now)
	if err != nil || dec.DeviceID != "b-passed" {
		t.Fatalf("auto placement = %+v, %v", dec, err)
	}

	// A lone failed device and a pinned failed device are permanent mismatches.
	if _, err := Place(linuxRequest(), []Device{failed}, now); code(err) != ownsandv1.ErrorCode_ERROR_CODE_FAILED_PRECONDITION {
		t.Fatalf("lone failed device: %v", err)
	}
	pinned := linuxRequest()
	pinned.DeviceID = "a-failed"
	if _, err := Place(pinned, []Device{failed, passed}, now); code(err) != ownsandv1.ErrorCode_ERROR_CODE_FAILED_PRECONDITION {
		t.Fatalf("pinned failed device: %v", err)
	}
	// The permanent rule decides the code even when a transient condition
	// also holds.
	offline := outboundNetworkDevice("offline", false)
	offline.Online = false
	if _, err := Place(linuxRequest(), []Device{offline}, now); code(err) != ownsandv1.ErrorCode_ERROR_CODE_FAILED_PRECONDITION {
		t.Fatalf("offline failed device: %v", err)
	}

	// NONE requests do not need the check.
	none := linuxRequest()
	none.NetworkMode = ownsandv1.NetworkMode_NETWORK_MODE_NONE
	dec, err = Place(none, []Device{failed, passed}, now)
	if err != nil || dec.DeviceID != "a-failed" {
		t.Fatalf("NONE request = %+v, %v", dec, err)
	}

	// A report without the check, and an empty report, stay eligible.
	omitted := linuxDevice("omitted")
	if _, err := Place(linuxRequest(), []Device{omitted}, now); err != nil {
		t.Fatalf("report without the check: %v", err)
	}
	other := linuxDevice("other")
	other.Capabilities.HypervisorChecks = []*ownsandv1.HypervisorCheck{{CheckId: "linux-base-image", Passed: false}}
	if _, err := Place(linuxRequest(), []Device{other}, now); err != nil {
		t.Fatalf("another failed check: %v", err)
	}
}

func TestWindowsGuestOutboundPlacement(t *testing.T) {
	t.Parallel()
	device := outboundNetworkDevice("hyper-v", true)
	device.HostOS = ownsandv1.HostOs_HOST_OS_WINDOWS
	device.Capabilities.GuestOses = append(device.Capabilities.GuestOses, ownsandv1.GuestOs_GUEST_OS_WINDOWS)
	device.Capabilities.BuiltBaseImages = append(device.Capabilities.BuiltBaseImages, ownsandv1.BaseImage_BASE_IMAGE_WINDOWS)

	linuxOutbound := linuxRequest()
	windowsOutbound := linuxOutbound
	windowsOutbound.GuestOS = ownsandv1.GuestOs_GUEST_OS_WINDOWS
	windowsOutbound.BaseImage = ownsandv1.BaseImage_BASE_IMAGE_WINDOWS
	windowsNone := windowsOutbound
	windowsNone.NetworkMode = ownsandv1.NetworkMode_NETWORK_MODE_NONE

	for _, tc := range []struct {
		name   string
		req    Request
		online bool
		want   Outcome
	}{
		{"Windows OUTBOUND online", windowsOutbound, true, Permanent},
		{"Windows OUTBOUND offline", windowsOutbound, false, Permanent},
		{"Windows NONE online", windowsNone, true, Eligible},
		{"Linux OUTBOUND online", linuxOutbound, true, Eligible},
	} {
		t.Run(tc.name, func(t *testing.T) {
			device.Online, device.LiveChannel = tc.online, tc.online
			got, reason := Evaluate(tc.req, device, now)
			if got != tc.want {
				t.Fatalf("Evaluate = %v (%s), want %v", got, reason, tc.want)
			}
		})
	}
}

// TestWindowsPlacementAcrossImageReplacement checks placement with the
// built-image lists that a Windows agent reports around an image replacement:
// the agent keeps BASE_IMAGE_WINDOWS while its probe is deferred and reports
// the replacement afterwards, so the pinned device stays eligible. A report
// that omitted the image (the failure that the agent no longer sends) makes
// the placement permanently fail for that attempt.
func TestWindowsPlacementAcrossImageReplacement(t *testing.T) {
	t.Parallel()
	windows := func(images ...ownsandv1.BaseImage) Device {
		device := linuxDevice("windows-device")
		device.HostOS = ownsandv1.HostOs_HOST_OS_WINDOWS
		device.Capabilities.GuestOses = []ownsandv1.GuestOs{ownsandv1.GuestOs_GUEST_OS_LINUX, ownsandv1.GuestOs_GUEST_OS_WINDOWS}
		device.Capabilities.BuiltBaseImages = images
		return device
	}
	req := linuxRequest()
	req.GuestOS, req.BaseImage, req.NetworkMode = ownsandv1.GuestOs_GUEST_OS_WINDOWS, ownsandv1.BaseImage_BASE_IMAGE_WINDOWS, ownsandv1.NetworkMode_NETWORK_MODE_NONE
	linux, win := ownsandv1.BaseImage_BASE_IMAGE_LINUX, ownsandv1.BaseImage_BASE_IMAGE_WINDOWS

	retained := windows(linux, win) // the last report kept during the install
	if dec, err := Place(req, []Device{retained}, now); err != nil || dec.DeviceID != "windows-device" {
		t.Errorf("placement with the retained capability = %+v, %v", dec, err)
	}
	refreshed := windows(linux, win) // the report of the replacement generation
	if dec, err := Place(req, []Device{refreshed}, now); err != nil || dec.DeviceID != "windows-device" {
		t.Errorf("placement with the refreshed capability = %+v, %v", dec, err)
	}
	omitted := windows(linux) // what a probe without a retained answer would report
	if got, _ := Evaluate(req, omitted, now); got != Permanent {
		t.Errorf("a report without BASE_IMAGE_WINDOWS evaluates as %v, want %v", got, Permanent)
	}
}

// macSnapshot is an exported macOS snapshot that mac "holder" took.
func macSnapshot(exported bool) *Snapshot {
	return &Snapshot{ID: "s", DeviceID: "holder", Exported: exported, HostOS: ownsandv1.HostOs_HOST_OS_MACOS, Arch: ownsandv1.Arch_ARCH_ARM64,
		GuestOS: ownsandv1.GuestOs_GUEST_OS_MACOS, MacOSHardwareModel: []byte("model-b")}
}

func macSnapshotRequest(s *Snapshot) Request {
	return Request{VCPUCount: 4, MemoryMiB: 8192, DiskGiB: 80, GuestOS: ownsandv1.GuestOs_GUEST_OS_MACOS, NetworkMode: ownsandv1.NetworkMode_NETWORK_MODE_NONE, Snapshot: s}
}

// TestMacOSSnapshotUnknownModel checks that a destination that omits the
// hardware model of an exported macOS snapshot is unknown, not unsupported:
// it is eligible and imports first, an automatic placement prefers a device
// that reports the model, and a device that holds the snapshot keeps the
// membership rule.
func TestMacOSSnapshotUnknownModel(t *testing.T) {
	t.Parallel()
	snap := macSnapshot(true)
	req := macSnapshotRequest(snap)
	holder := macDevice("holder") // holds the snapshot and lists model-a only
	unknown := macDevice("a-unknown")
	reporting := macDevice("b-reporting")
	reporting.Capabilities.MacosHardwareModels = [][]byte{[]byte("model-a"), []byte("model-b")}

	// An explicit destination that omits the model is eligible and imports.
	pinned := req
	pinned.DeviceID = "a-unknown"
	dec, err := Place(pinned, []Device{holder, unknown, reporting}, now)
	if err != nil || dec.DeviceID != "a-unknown" || !dec.NeedsImport {
		t.Fatalf("explicit unknown device = %+v, %v", dec, err)
	}

	// The unknown device has the lowest load and the lowest ID, and still
	// loses to a device that reports support.
	reporting.Allocation = &ownsandv1.DeviceAllocation{VcpuTotalCount: proto.Int64(8), MemoryMib: 16384, DiskGib: 160}
	dec, err = Place(req, []Device{unknown, reporting}, now)
	if err != nil || dec.DeviceID != "b-reporting" || !dec.NeedsImport {
		t.Fatalf("preference for the reporting device = %+v, %v", dec, err)
	}

	// Without a qualifying device, unknown devices run it, ranked by load
	// and then by ID.
	other := macDevice("c-unknown")
	other.Allocation = &ownsandv1.DeviceAllocation{VcpuTotalCount: proto.Int64(2)}
	unknown.Allocation = &ownsandv1.DeviceAllocation{VcpuTotalCount: proto.Int64(4)}
	dec, err = Place(req, []Device{unknown, other}, now)
	if err != nil || dec.DeviceID != "c-unknown" || !dec.NeedsImport {
		t.Fatalf("unknown devices only = %+v, %v", dec, err)
	}
	// A transient condition on the reporting device leaves the unknown device.
	busy := reporting
	busy.Online = false
	dec, err = Place(req, []Device{busy, unknown}, now)
	if err != nil || dec.DeviceID != "a-unknown" {
		t.Fatalf("reporting device offline = %+v, %v", dec, err)
	}

	// The device that holds the snapshot keeps the membership rule: it
	// lists model-a only, so it is a permanent mismatch for model-b.
	local := req
	local.DeviceID = "holder"
	if _, err := Place(local, []Device{holder}, now); code(err) != ownsandv1.ErrorCode_ERROR_CODE_FAILED_PRECONDITION {
		t.Fatalf("holder without the model: %v", err)
	}
	// So does a device with an imported copy.
	copied := macSnapshot(true)
	copied.CopyDeviceIDs = []string{"a-unknown"}
	if _, err := Place(macSnapshotRequest(copied), []Device{unknown}, now); code(err) != ownsandv1.ErrorCode_ERROR_CODE_FAILED_PRECONDITION {
		t.Fatalf("copy holder without the model: %v", err)
	}

	// An unexported snapshot runs only where it is, and a request without
	// a model has no unknown devices.
	if _, err := Place(macSnapshotRequest(macSnapshot(false)), []Device{unknown}, now); code(err) != ownsandv1.ErrorCode_ERROR_CODE_FAILED_PRECONDITION {
		t.Fatalf("unexported snapshot on another device: %v", err)
	}
	noModel := macSnapshot(true)
	noModel.MacOSHardwareModel = nil
	dec, err = Place(macSnapshotRequest(noModel), []Device{unknown, reporting}, now)
	if err != nil || dec.DeviceID != "a-unknown" {
		t.Fatalf("snapshot without a model = %+v, %v", dec, err)
	}
}

func TestHyperVWindowsDiskLimit(t *testing.T) {
	t.Parallel()
	const limit = validate.MaxHyperVWindowsDiskGiB
	windows := linuxDevice("hyper-v")
	windows.HostOS = ownsandv1.HostOs_HOST_OS_WINDOWS
	windows.Limits.DiskGib = 100000
	windows.Capabilities.FreeDiskBytes = 100000 << 30
	windows.Capabilities.GuestOses = append(windows.Capabilities.GuestOses, ownsandv1.GuestOs_GUEST_OS_WINDOWS)
	windows.Capabilities.BuiltBaseImages = append(windows.Capabilities.BuiltBaseImages, ownsandv1.BaseImage_BASE_IMAGE_WINDOWS)
	winGuest := func(gib int64) Request {
		r := linuxRequest()
		r.DiskGiB = gib
		r.GuestOS, r.BaseImage, r.NetworkMode = ownsandv1.GuestOs_GUEST_OS_WINDOWS, ownsandv1.BaseImage_BASE_IMAGE_WINDOWS, ownsandv1.NetworkMode_NETWORK_MODE_NONE
		return r
	}
	for _, tc := range []struct {
		name string
		gib  int64
		want Outcome
	}{
		{"at the limit", limit, Eligible},
		{"one GiB above the limit", limit + 1, Permanent},
		{"70000 GiB", 70000, Permanent},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got, reason := Evaluate(winGuest(tc.gib), windows, now); got != tc.want {
				t.Fatalf("Evaluate = %v (%s), want %v", got, reason, tc.want)
			}
		})
	}
	if _, err := Place(winGuest(limit+1), []Device{windows}, now); code(err) != ownsandv1.ErrorCode_ERROR_CODE_FAILED_PRECONDITION {
		t.Fatalf("Place above the limit = %v, want a failed precondition", err)
	}
	// The Linux guest rule keeps its own, lower limit.
	linuxGuest := linuxRequest()
	linuxGuest.DiskGiB = validate.MaxHyperVLinuxDiskGiB + 1
	if got, _ := Evaluate(linuxGuest, windows, now); got != Permanent {
		t.Fatalf("Linux guest above its fixed VHD limit = %v, want Permanent", got)
	}
}

func TestHyperVLinuxDiskLimit(t *testing.T) {
	t.Parallel()
	windows := linuxDevice("hyper-v")
	windows.HostOS = ownsandv1.HostOs_HOST_OS_WINDOWS
	windows.Limits.DiskGib = 5000
	windows.Capabilities.FreeDiskBytes = 5000 << 30
	windows.Capabilities.GuestOses = append(windows.Capabilities.GuestOses, ownsandv1.GuestOs_GUEST_OS_WINDOWS)
	windows.Capabilities.BuiltBaseImages = append(windows.Capabilities.BuiltBaseImages, ownsandv1.BaseImage_BASE_IMAGE_WINDOWS)
	linux := linuxDevice("linux")
	linux.Limits.DiskGib = 5000
	linux.Capabilities.FreeDiskBytes = 5000 << 30
	mac := macDevice("mac")
	mac.Limits.DiskGib = 5000
	mac.Capabilities.BuiltBaseImages = append(mac.Capabilities.BuiltBaseImages, ownsandv1.BaseImage_BASE_IMAGE_LINUX)
	mac.Capabilities.FreeDiskBytes = 5000 << 30

	req := func(gib int64) Request {
		r := linuxRequest()
		r.DiskGiB = gib
		return r
	}
	winGuest := func(gib int64) Request {
		r := req(gib)
		r.GuestOS, r.BaseImage, r.NetworkMode = ownsandv1.GuestOs_GUEST_OS_WINDOWS, ownsandv1.BaseImage_BASE_IMAGE_WINDOWS, ownsandv1.NetworkMode_NETWORK_MODE_NONE
		return r
	}
	for _, tc := range []struct {
		name string
		req  Request
		dev  Device
		want Outcome
	}{
		{"Windows host 2040", req(2040), windows, Eligible},
		{"Windows host 2041", req(2041), windows, Permanent},
		{"Linux host 2041", req(2041), linux, Eligible},
		{"macOS host 2041", req(2041), mac, Eligible},
		{"Windows guest 2041 on Windows host", winGuest(2041), windows, Eligible},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got, reason := Evaluate(tc.req, tc.dev, now); got != tc.want {
				t.Fatalf("Evaluate = %v (%s), want %v", got, reason, tc.want)
			}
		})
	}
	d, err := Place(req(2041), []Device{windows, linux}, now)
	if err != nil || d.DeviceID != "linux" {
		t.Fatalf("Place = %+v, %v, want the Linux host", d, err)
	}
	if _, err := Place(req(2041), []Device{windows}, now); code(err) != ownsandv1.ErrorCode_ERROR_CODE_FAILED_PRECONDITION {
		t.Fatalf("Place on a Windows host only = %v, want an error", err)
	}
}

// TestPartialCapabilityRecordIsNotReported covers a device whose first full
// capability write failed while a state report stored built images: the stored
// record lists no guest OS and must read as "not reported" (retryable), not as
// a permanent guest OS mismatch.
func TestPartialCapabilityRecordIsNotReported(t *testing.T) {
	t.Parallel()
	partial := linuxDevice("d1")
	partial.Capabilities = &ownsandv1.DeviceCapabilities{
		BuiltBaseImages: []ownsandv1.BaseImage{ownsandv1.BaseImage_BASE_IMAGE_LINUX},
	}
	if _, err := Place(linuxRequest(), []Device{partial}, now); code(err) != ownsandv1.ErrorCode_ERROR_CODE_UNAVAILABLE {
		t.Fatalf("partial record: %v", err)
	}
	req := linuxRequest()
	req.DeviceID = "d1"
	if _, err := Place(req, []Device{partial}, now); code(err) != ownsandv1.ErrorCode_ERROR_CODE_UNAVAILABLE {
		t.Fatalf("partial record with an explicit device: %v", err)
	}
	// A later complete report restores placement.
	if got, err := Place(linuxRequest(), []Device{linuxDevice("d1")}, now); err != nil || got.DeviceID != "d1" {
		t.Fatalf("complete record: %v %v", got, err)
	}
}

// TestFailedEntitlementReportIsPermanent covers a macOS agent without the
// virtualization entitlement: its complete report lists no guest OS and a
// failed virtualization-entitlement check, which is a permanent mismatch for
// every guest OS, unlike the partial record that lists only built images.
func TestFailedEntitlementReportIsPermanent(t *testing.T) {
	t.Parallel()
	unentitled := func(id string) Device {
		d := macDevice(id)
		d.Capabilities = &ownsandv1.DeviceCapabilities{
			FreeDiskBytes: 100 << 30,
			HypervisorChecks: []*ownsandv1.HypervisorCheck{
				{CheckId: "virtualization-framework", Passed: true},
				{CheckId: CheckVirtualizationEntitlement, Passed: false, Detail: "the agent executable lacks the entitlement"},
			},
		}
		return d
	}
	for _, guest := range []ownsandv1.GuestOs{ownsandv1.GuestOs_GUEST_OS_LINUX, ownsandv1.GuestOs_GUEST_OS_MACOS} {
		req := linuxRequest()
		req.GuestOS, req.BaseImage = guest, ownsandv1.BaseImage_BASE_IMAGE_UNSPECIFIED
		req.HostOS, req.Arch = ownsandv1.HostOs_HOST_OS_MACOS, ownsandv1.Arch_ARCH_ARM64
		d := unentitled("d1")
		if _, err := Place(req, []Device{d}, now); code(err) != ownsandv1.ErrorCode_ERROR_CODE_FAILED_PRECONDITION {
			t.Fatalf("guest %v: %v, want failed_precondition", guest, err)
		}
		req.DeviceID = "d1"
		if _, err := Place(req, []Device{d}, now); code(err) != ownsandv1.ErrorCode_ERROR_CODE_FAILED_PRECONDITION {
			t.Fatalf("guest %v with an explicit device: %v, want failed_precondition", guest, err)
		}
		// The permanent rule decides the code while the device is offline.
		offline := unentitled("d1")
		offline.Online = false
		if _, err := Place(req, []Device{offline}, now); code(err) != ownsandv1.ErrorCode_ERROR_CODE_FAILED_PRECONDITION {
			t.Fatalf("guest %v offline: %v, want failed_precondition", guest, err)
		}
	}

	// A record without guest OS and without the failed check stays "not
	// reported", also when it carries a passing entitlement check.
	partial := macDevice("d2")
	partial.Capabilities = &ownsandv1.DeviceCapabilities{
		BuiltBaseImages:  []ownsandv1.BaseImage{ownsandv1.BaseImage_BASE_IMAGE_LINUX},
		HypervisorChecks: []*ownsandv1.HypervisorCheck{{CheckId: CheckVirtualizationEntitlement, Passed: true}},
	}
	req := linuxRequest()
	req.BaseImage = ownsandv1.BaseImage_BASE_IMAGE_UNSPECIFIED
	req.HostOS, req.Arch = ownsandv1.HostOs_HOST_OS_MACOS, ownsandv1.Arch_ARCH_ARM64
	if _, err := Place(req, []Device{partial}, now); code(err) != ownsandv1.ErrorCode_ERROR_CODE_UNAVAILABLE {
		t.Fatalf("partial record: %v, want unavailable", err)
	}
	// Another device that qualifies still gets the request.
	got, err := Place(req, []Device{unentitled("d1"), macDevice("d3")}, now)
	if err != nil || got.DeviceID != "d3" {
		t.Fatalf("placement beside an unentitled device = %+v, %v", got, err)
	}
}

func TestPlacementRequiresCapabilityReport(t *testing.T) {
	t.Parallel()
	a, b := linuxDevice("a"), linuxDevice("b")
	req := linuxRequest()
	if d, err := Place(req, []Device{a, b}, now); err != nil || d.DeviceID != "a" {
		t.Fatalf("placement = %v, %v, want device a", d, err)
	}
	a.Capabilities = nil
	if _, err := Place(req, []Device{a}, now); code(err) != ownsandv1.ErrorCode_ERROR_CODE_UNAVAILABLE {
		t.Fatalf("no capability report yet: %v, want unavailable", err)
	}
}

// TestComputeShortage checks the free capacity rule that a create shares with
// the resume of a sandbox without a VM.
func TestComputeShortage(t *testing.T) {
	t.Parallel()
	limits := &ownsandv1.DeviceLimits{VcpuCount: 4, MemoryMib: 4096, VcpuOvercommitPercent: 150}
	for _, tc := range []struct {
		name                string
		usedVCPU, usedMemMB int64
		vcpus               int32
		memory              int64
		fits                bool
	}{
		{"empty device", 0, 0, 4, 4096, true},
		{"overcommitted vCPUs", 2, 0, 4, 1, true},
		{"above the overcommit", 3, 0, 4, 1, false},
		{"above the limit of one sandbox", 0, 0, 5, 1, false},
		{"last memory", 0, 1024, 1, 3072, true},
		{"above the memory", 0, 1025, 1, 3072, false},
		{"memory above the limit", 0, 0, 1, 4097, false},
		{"saturated allocation", 0, math.MaxInt64, 1, 1, false},
	} {
		alloc := &ownsandv1.DeviceAllocation{VcpuTotalCount: &tc.usedVCPU, MemoryMib: tc.usedMemMB}
		if got := ComputeShortage(limits, alloc, tc.vcpus, tc.memory); (got == "") != tc.fits {
			t.Errorf("%s: shortage = %q, want fits = %v", tc.name, got, tc.fits)
		}
	}
}

// TestPlaceExcludesNonisolatingTestRuntime verifies that normal placement
// never uses a device that reports the process test runtime, which runs
// sandboxes as host processes without isolation.
func TestPlaceExcludesNonisolatingTestRuntime(t *testing.T) {
	t.Parallel()
	withCheck := func(id, check string, passed bool) Device {
		d := linuxDevice(id)
		d.Capabilities.HypervisorChecks = []*ownsandv1.HypervisorCheck{{CheckId: check, Passed: passed}}
		return d
	}
	testRuntime := func(id string) Device { return withCheck(id, "process-test-runtime", false) }
	// The Firecracker runtime reports its checks; all pass on a ready host.
	isolating := func(id string) Device { return withCheck(id, "kvm-access", true) }

	if outcome, reason := Evaluate(linuxRequest(), testRuntime("a-test"), now); outcome != Permanent {
		t.Fatalf("test runtime outcome = %d (%q), want Permanent", outcome, reason)
	}
	if outcome, reason := Evaluate(linuxRequest(), isolating("b-isolating"), now); outcome != Eligible {
		t.Fatalf("isolating runtime outcome = %d (%q), want Eligible", outcome, reason)
	}

	// The test runtime has the lower device ID, so it would win a tie.
	dec, err := Place(linuxRequest(), []Device{testRuntime("a-test"), isolating("b-isolating")}, now)
	if err != nil || dec.DeviceID != "b-isolating" {
		t.Fatalf("Place = %+v, %v, want b-isolating", dec, err)
	}

	// An explicit device selection does not bypass the rule, and the
	// mismatch is permanent also while the device is offline.
	pinned := linuxRequest()
	pinned.DeviceID = "a-test"
	offline := testRuntime("a-test")
	offline.Online, offline.LiveChannel = false, false
	_, err = Place(pinned, []Device{offline}, now)
	if code(err) != ownsandv1.ErrorCode_ERROR_CODE_FAILED_PRECONDITION || !strings.Contains(err.Error(), "nonisolating test runtime") {
		t.Fatalf("pinned offline test runtime error = %v, want failed_precondition", err)
	}

	// A test stack allows the test runtime; the other rules still apply.
	allowed := linuxRequest()
	allowed.AllowTestRuntime = true
	if outcome, reason := Evaluate(allowed, testRuntime("a-test"), now); outcome != Eligible {
		t.Fatalf("allowed test runtime outcome = %d (%q), want Eligible", outcome, reason)
	}
	if outcome, reason := Evaluate(allowed, offline, now); outcome != Transient {
		t.Fatalf("allowed offline test runtime outcome = %d (%q), want Transient", outcome, reason)
	}

	// On an Apple silicon Mac the process runtime reports macOS guest
	// support, so a test stack that allows the test runtime can place a
	// MACOS guest; without that capability, or without allowing test
	// runtimes, placement stays permanently rejected.
	mac := macDevice("a-test-mac")
	mac.Capabilities.HypervisorChecks = []*ownsandv1.HypervisorCheck{{CheckId: "process-test-runtime", Passed: false}}
	macRequest := Request{VCPUCount: 2, MemoryMiB: 1024, DiskGiB: 10, GuestOS: ownsandv1.GuestOs_GUEST_OS_MACOS, BaseImage: ownsandv1.BaseImage_BASE_IMAGE_MACOS, AllowTestRuntime: true}
	if outcome, reason := Evaluate(macRequest, mac, now); outcome != Eligible {
		t.Fatalf("macOS guest on an allowed test runtime outcome = %d (%q), want Eligible", outcome, reason)
	}
	notAllowed := macRequest
	notAllowed.AllowTestRuntime = false
	if outcome, reason := Evaluate(notAllowed, mac, now); outcome != Permanent || reason != "the device runs the nonisolating test runtime" {
		t.Fatalf("macOS guest without allowing the test runtime outcome = %d (%q), want Permanent nonisolating test runtime", outcome, reason)
	}
	unsupported := mac
	unsupported.Capabilities = proto.Clone(mac.Capabilities).(*ownsandv1.DeviceCapabilities)
	unsupported.Capabilities.MacosGuestsSupported = false
	if outcome, reason := Evaluate(macRequest, unsupported, now); outcome != Permanent || reason != "the device does not support macOS guests" {
		t.Fatalf("macOS guest without macOS guest support outcome = %d (%q), want Permanent unsupported macOS guests", outcome, reason)
	}
}
