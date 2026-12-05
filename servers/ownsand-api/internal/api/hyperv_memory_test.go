// SPDX-License-Identifier: FSL-1.1-ALv2

package api_test

import (
	"context"
	"math"
	"strings"
	"testing"

	"connectrpc.com/connect"

	"github.com/delinoio/mono/go/uuidv7"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/servers/ownsand-api/internal/testenv"
)

// TestHyperVMemoryRounding checks that a Windows (Hyper-V) device reserves an
// odd memory request rounded up to an even number of MiB, that admission and
// the reported allocation use that effective size, that the sandbox keeps the
// requested size, and that a Linux device keeps the requested size.
func TestHyperVMemoryRounding(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	ctx := context.Background()
	org := env.NewOrg("alice")
	c := org.OwnerClient

	enroll := func(hostOS ownsandv1.HostOs, memoryLimit int64) *testenv.Device {
		dev := env.EnrollDevice(org.ID, c, hostOS, ownsandv1.Arch_ARCH_AMD64)
		if _, err := c.Device.UpdateDeviceLimits(ctx, connect.NewRequest(&ownsandv1.UpdateDeviceLimitsRequest{
			OrganizationId: org.ID, DeviceId: dev.ID,
			Limits: &ownsandv1.DeviceLimits{VcpuCount: 16, MemoryMib: memoryLimit, DiskGib: 100, VcpuOvercommitPercent: 100},
		})); err != nil {
			t.Fatal(err)
		}
		agent := env.NewFakeAgent(dev)
		agent.HostOS = hostOS
		agent.Connect()
		return dev
	}
	create := func(deviceID string, memoryMiB int64) (*ownsandv1.Sandbox, error) {
		req := createReq(org.ID)
		req.Placement = &ownsandv1.Placement{DeviceId: &deviceID}
		req.Resources.MemoryMib = memoryMiB
		resp, err := c.Sandbox.CreateSandbox(ctx, connect.NewRequest(req))
		if err != nil {
			return nil, err
		}
		return resp.Msg.GetSandbox(), nil
	}
	allocated := func(deviceID string) int64 {
		t.Helper()
		got, err := c.Device.GetDevice(ctx, connect.NewRequest(&ownsandv1.GetDeviceRequest{OrganizationId: org.ID, DeviceId: deviceID}))
		if err != nil {
			t.Fatal(err)
		}
		list, err := c.Device.ListDevices(ctx, connect.NewRequest(&ownsandv1.ListDevicesRequest{OrganizationId: org.ID}))
		if err != nil {
			t.Fatal(err)
		}
		var listed *ownsandv1.Device
		for _, d := range list.Msg.GetDevices() {
			if d.GetDeviceId() == deviceID {
				listed = d
				break
			}
		}
		if listed == nil {
			t.Fatalf("ListDevices did not return device %q", deviceID)
		}
		memory := got.Msg.GetDevice().GetAllocation().GetMemoryMib()
		if listedMemory := listed.GetAllocation().GetMemoryMib(); listedMemory != memory {
			t.Fatalf("ListDevices allocated memory for device %q = %d MiB, GetDevice = %d MiB", deviceID, listedMemory, memory)
		}
		return memory
	}

	// An odd request at an odd cap would reserve one MiB above the cap.
	win := enroll(ownsandv1.HostOs_HOST_OS_WINDOWS, 1023)
	if _, err := create(win.ID, 1023); testenv.Code(err) != connect.CodeFailedPrecondition {
		t.Fatalf("odd request at an odd cap: %v", err)
	}
	if got := allocated(win.ID); got != 0 {
		t.Fatalf("allocation after the rejected request = %d", got)
	}

	// Odd requests reserve the rounded size; the sandbox keeps its request.
	win = enroll(ownsandv1.HostOs_HOST_OS_WINDOWS, 2048)
	sb, err := create(win.ID, 1023)
	if err != nil {
		t.Fatalf("odd request with room: %v", err)
	}
	if got := sb.GetResources().GetMemoryMib(); got != 1023 {
		t.Fatalf("sandbox memory = %d, want the requested 1023", got)
	}
	if got := allocated(win.ID); got != 1024 {
		t.Fatalf("allocation after one odd request = %d, want 1024", got)
	}
	if _, err := create(win.ID, 1023); err != nil {
		t.Fatalf("second odd request with room: %v", err)
	}
	if got := allocated(win.ID); got != 2048 {
		t.Fatalf("allocation after two odd requests = %d, want 2048", got)
	}
	// The rounded reservations fill the cap: even 2 MiB do not fit, while the
	// unrounded sum 2046 would leave room for them.
	if _, err := create(win.ID, 2); testenv.Code(err) != connect.CodeUnavailable {
		t.Fatalf("request above the rounded allocation: %v", err)
	}

	// A Linux device reserves the requested size.
	lin := enroll(ownsandv1.HostOs_HOST_OS_LINUX, 1023)
	if _, err := create(lin.ID, 1023); err != nil {
		t.Fatalf("odd request on a Linux device: %v", err)
	}
	if got := allocated(lin.ID); got != 1023 {
		t.Fatalf("Linux allocation = %d, want 1023", got)
	}
}

// newMaxMemoryDevice enrolls a connected device whose memory limit is the
// largest signed 64-bit value.
func newMaxMemoryDevice(t *testing.T, env *testenv.Env, org *testenv.Org, hostOS ownsandv1.HostOs) (*testenv.Device, *ownsandv1.UpdateDeviceLimitsRequest, *testenv.FakeAgent) {
	t.Helper()
	dev := env.EnrollDevice(org.ID, org.OwnerClient, hostOS, ownsandv1.Arch_ARCH_AMD64)
	limits := &ownsandv1.UpdateDeviceLimitsRequest{
		OrganizationId: org.ID, DeviceId: dev.ID,
		Limits: &ownsandv1.DeviceLimits{VcpuCount: 64, MemoryMib: math.MaxInt64, DiskGib: 1000, VcpuOvercommitPercent: 100},
	}
	if _, err := org.OwnerClient.Device.UpdateDeviceLimits(context.Background(), connect.NewRequest(limits)); err != nil {
		t.Fatalf("set initial device limits: %v", err)
	}
	agent := env.NewFakeAgent(dev)
	agent.HostOS = hostOS
	agent.Connect()
	return dev, limits, agent
}

// deviceAllocatedMemory returns the allocated memory that GetDevice and
// ListDevices report for a device, and fails when they differ.
func deviceAllocatedMemory(t *testing.T, org *testenv.Org, deviceID string) int64 {
	t.Helper()
	ctx := context.Background()
	c := org.OwnerClient
	got, err := c.Device.GetDevice(ctx, connect.NewRequest(&ownsandv1.GetDeviceRequest{OrganizationId: org.ID, DeviceId: deviceID}))
	if err != nil {
		t.Fatalf("GetDevice: %v", err)
	}
	list, err := c.Device.ListDevices(ctx, connect.NewRequest(&ownsandv1.ListDevicesRequest{OrganizationId: org.ID}))
	if err != nil {
		t.Fatalf("ListDevices: %v", err)
	}
	for _, d := range list.Msg.GetDevices() {
		if d.GetDeviceId() == deviceID {
			memory := got.Msg.GetDevice().GetAllocation().GetMemoryMib()
			if listed := d.GetAllocation().GetMemoryMib(); listed != memory {
				t.Fatalf("ListDevices allocated memory = %d, GetDevice = %d", listed, memory)
			}
			return memory
		}
	}
	t.Fatal("ListDevices did not return the device")
	return 0
}

// TestHyperVMemoryMaxInt64 checks the admission of the largest signed 64-bit
// memory request. Hyper-V rounds an odd memory up to an even number of MiB, and
// the rounded value of this request, 2^63, is out of range, so a Windows device
// rejects it before the server reserves anything. Smaller requests keep the
// rounding rule, and other hosts accept the request at an equal limit.
func TestHyperVMemoryMaxInt64(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	ctx := context.Background()
	org := env.NewOrg("alice")
	c := org.OwnerClient

	for _, tc := range []struct {
		name      string
		hostOS    ownsandv1.HostOs
		requested int64
		want      int64
	}{
		{"Windows odd below MaxInt64", ownsandv1.HostOs_HOST_OS_WINDOWS, math.MaxInt64 - 2, math.MaxInt64 - 1},
		{"Windows even below MaxInt64", ownsandv1.HostOs_HOST_OS_WINDOWS, math.MaxInt64 - 1, math.MaxInt64 - 1},
		{"Linux at MaxInt64", ownsandv1.HostOs_HOST_OS_LINUX, math.MaxInt64, math.MaxInt64},
		{"Linux odd below MaxInt64", ownsandv1.HostOs_HOST_OS_LINUX, math.MaxInt64 - 2, math.MaxInt64 - 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dev, _, _ := newMaxMemoryDevice(t, env, org, tc.hostOS)
			req := createReq(org.ID)
			req.Placement = &ownsandv1.Placement{DeviceId: &dev.ID}
			req.Resources.MemoryMib = tc.requested
			if _, err := c.Sandbox.CreateSandbox(ctx, connect.NewRequest(req)); err != nil {
				t.Fatalf("CreateSandbox: %v", err)
			}
			if memory := deviceAllocatedMemory(t, org, dev.ID); memory != tc.want {
				t.Errorf("allocated memory = %d, want %d", memory, tc.want)
			}
		})
	}

	if strings.Contains(env.Logs.String(), "SQLSTATE 22003") {
		t.Error("the control plane logged a PostgreSQL numeric overflow")
	}
}

// TestHyperVMemoryMaxInt64Rejected checks that a Windows device rejects a
// request of the largest signed 64-bit memory with failed_precondition, with an
// explicit device and with automatic placement among Windows devices only, and
// that the server creates no sandbox, reservation or create key and sends no
// command.
func TestHyperVMemoryMaxInt64Rejected(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	ctx := context.Background()

	count := func(t *testing.T, orgID, table string) int {
		t.Helper()
		var n int
		if err := env.DB.Pool.QueryRow(ctx, "SELECT count(*) FROM "+table+" WHERE organization_id = $1", orgID).Scan(&n); err != nil {
			t.Fatalf("count %s: %v", table, err)
		}
		return n
	}
	for _, tc := range []struct {
		name     string
		explicit bool
	}{
		{"explicit device", true},
		{"automatic placement with Windows candidates only", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			org := env.NewOrg("alice")
			c := org.OwnerClient
			dev, _, agent := newMaxMemoryDevice(t, env, org, ownsandv1.HostOs_HOST_OS_WINDOWS)
			agents := []*testenv.FakeAgent{agent}
			if !tc.explicit {
				_, _, second := newMaxMemoryDevice(t, env, org, ownsandv1.HostOs_HOST_OS_WINDOWS)
				agents = append(agents, second)
			}
			before := make([]int, len(agents))
			for i, a := range agents {
				before[i] = len(a.Commands())
			}

			req := createReq(org.ID)
			if tc.explicit {
				req.Placement = &ownsandv1.Placement{DeviceId: &dev.ID}
			}
			req.Resources.MemoryMib = math.MaxInt64
			_, err := c.Sandbox.CreateSandbox(ctx, connect.NewRequest(req))
			if testenv.Code(err) != connect.CodeFailedPrecondition {
				t.Fatalf("CreateSandbox error = %v, want failed_precondition", err)
			}
			if want := "the request needs more memory than the device limit"; !strings.Contains(err.Error(), want) {
				t.Errorf("CreateSandbox error = %q, want it to contain %q", err, want)
			}
			for _, table := range []string{"sandboxes", "sandbox_create_keys"} {
				if n := count(t, org.ID, table); n != 0 {
					t.Errorf("%s rows = %d, want 0", table, n)
				}
			}
			if memory := deviceAllocatedMemory(t, org, dev.ID); memory != 0 {
				t.Errorf("allocated memory = %d, want 0", memory)
			}
			for i, a := range agents {
				if after := len(a.Commands()); after != before[i] {
					t.Errorf("agent %d received %d commands after the rejected request", i, after-before[i])
				}
			}
		})
	}
}

// TestHyperVMemoryMaxInt64LegacyReservation checks that a reservation of the
// largest signed 64-bit memory on a Windows device, which an earlier server
// version admitted, stays readable: GetDevice, ListDevices and a device limit
// update report it without a numeric overflow in SQL.
func TestHyperVMemoryMaxInt64LegacyReservation(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	ctx := context.Background()
	org := env.NewOrg("alice")
	c := org.OwnerClient
	dev, limits, _ := newMaxMemoryDevice(t, env, org, ownsandv1.HostOs_HOST_OS_WINDOWS)

	// The server admits no such request now, so write the record directly.
	sandboxID, _ := uuidv7.NewString()
	if _, err := env.DB.Pool.Exec(ctx, `INSERT INTO sandboxes (sandbox_id, organization_id, device_id, agent_state, vcpu_count, memory_mib, disk_gib,
		guest_os, host_os, arch, network_mode, idle_ttl_ms, max_ttl_ms, max_deadline, created_by_kind, created_by_id, create_time)
		VALUES ($1, $2, $3, 2, 1, $4, 1, 1, 3, 1, 1, 60000, 60000, now() + interval '1 hour', 1, 'alice', now())`,
		sandboxID, org.ID, dev.ID, int64(math.MaxInt64)); err != nil {
		t.Fatal(err)
	}
	if memory := deviceAllocatedMemory(t, org, dev.ID); memory != math.MaxInt64 {
		t.Errorf("allocated memory = %d, want %d", memory, int64(math.MaxInt64))
	}

	limits.Limits.MemoryMib = 8192
	updated, err := c.Device.UpdateDeviceLimits(ctx, connect.NewRequest(limits))
	if err != nil {
		t.Fatalf("lower device memory limit: %v", err)
	}
	if memory := updated.Msg.GetDevice().GetAllocation().GetMemoryMib(); memory != math.MaxInt64 {
		t.Errorf("UpdateDeviceLimits allocated memory = %d, want %d", memory, int64(math.MaxInt64))
	}
	got, err := c.Device.GetDevice(ctx, connect.NewRequest(&ownsandv1.GetDeviceRequest{OrganizationId: org.ID, DeviceId: dev.ID}))
	if err != nil {
		t.Fatalf("GetDevice after lowering memory limit: %v", err)
	}
	if memory := got.Msg.GetDevice().GetLimits().GetMemoryMib(); memory != limits.Limits.MemoryMib {
		t.Errorf("stored memory limit = %d, want %d", memory, limits.Limits.MemoryMib)
	}

	if strings.Contains(env.Logs.String(), "SQLSTATE 22003") {
		t.Error("the control plane logged a PostgreSQL numeric overflow")
	}
}
