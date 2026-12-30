// SPDX-License-Identifier: FSL-1.1-ALv2

package api_test

import (
	"context"
	"testing"
	"time"

	"connectrpc.com/connect"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/servers/ownsand-api/internal/testenv"
)

// diskReservationFixture is one eligible device with 15 GiB of free disk and a
// 40 GiB configured disk limit. Its fake agent holds every create in CREATING:
// it records the sandbox, sends the first CREATING update and never answers
// the command, as an agent whose disk setup has not finished.
type diskReservationFixture struct {
	t     *testing.T
	env   *testenv.Env
	org   *testenv.Org
	agent *testenv.FakeAgent
	seq   uint64
	// updated receives the ID of a sandbox after the agent sent its first
	// CREATING update.
	updated chan string
}

func newDiskReservationFixture(t *testing.T) *diskReservationFixture {
	t.Helper()
	env := testenv.New(t)
	org := env.NewOrg("alice")
	dev := env.EnrollDevice(org.ID, org.OwnerClient, ownsandv1.HostOs_HOST_OS_LINUX, ownsandv1.Arch_ARCH_AMD64)
	if _, err := org.OwnerClient.Device.ReplaceDeviceLimits(context.Background(), connect.NewRequest(&ownsandv1.ReplaceDeviceLimitsRequest{
		OrganizationId: org.ID, DeviceId: dev.ID,
		Limits: &ownsandv1.DeviceLimitsInput{VcpuCount: i32(16), MemoryMib: i64(16384), DiskGib: i64(40), VcpuOvercommitPercent: i32(100)},
	})); err != nil {
		t.Fatal(err)
	}
	agent := env.NewFakeAgentT(t, dev)
	agent.Capabilities.FreeDiskBytes = 15 << 30
	agent.Connect()
	updated := make(chan string, 8)
	agent.SetOnCommand(func(a *testenv.FakeAgent, cmd *ownsandv1.AgentCommand) *ownsandv1.AgentCommandResult {
		if c := cmd.GetCreateSandbox(); c != nil {
			a.SendUpdate(a.SetSandbox(c.GetSandboxId(), ownsandv1.SandboxState_SANDBOX_STATE_CREATING, 0))
			updated <- c.GetSandboxId()
		}
		return nil
	})
	return &diskReservationFixture{t: t, env: env, org: org, agent: agent, updated: updated}
}

// sync waits until the server has handled everything that the agent sent.
func (f *diskReservationFixture) sync() {
	f.t.Helper()
	f.seq++
	syncAgentChannel(f.agent, f.seq)
}

// create asks for a base-image sandbox with diskGiB and returns its ID, or the
// connect code of the failure.
func (f *diskReservationFixture) create(diskGiB int64) (string, connect.Code, bool) {
	f.t.Helper()
	req := createReq(f.org.ID)
	req.Resources.DiskGib = diskGiB
	resp, err := f.org.OwnerClient.Sandbox.CreateSandbox(context.Background(), connect.NewRequest(req))
	if err != nil {
		return "", connect.CodeOf(err), false
	}
	return resp.Msg.GetSandbox().GetSandboxId(), 0, true
}

// createFirst reserves a 10 GiB create and applies its first CREATING update.
func (f *diskReservationFixture) createFirst() string {
	f.t.Helper()
	id, code, ok := f.create(10)
	if !ok {
		f.t.Fatalf("first 10 GiB create failed: %v", code)
	}
	select {
	case got := <-f.updated:
		if got != id {
			f.t.Fatalf("the agent sent the CREATING update of %s, want %s", got, id)
		}
	case <-time.After(30 * time.Second):
		f.t.Fatal("the agent did not receive the create command of the first sandbox")
	}
	// The update left the agent before this heartbeat, so the acknowledgement
	// shows that the server handled the update.
	f.sync()
	var state int16
	var epoch string
	if err := f.env.DB.Pool.QueryRow(context.Background(),
		"SELECT agent_state, revision_epoch FROM sandboxes WHERE sandbox_id = $1", id).Scan(&state, &epoch); err != nil {
		f.t.Fatal(err)
	}
	if state != int16(ownsandv1.SandboxState_SANDBOX_STATE_CREATING) || epoch == "" {
		f.t.Fatalf("first sandbox is stored as state %d epoch %q, want CREATING with the revision of the update", state, epoch)
	}
	return id
}

// sample sends a free-disk sample whose paired list names setUp.
func (f *diskReservationFixture) sample(freeGiB int64, setUp ...string) {
	f.t.Helper()
	f.agent.Capabilities.FreeDiskBytes = freeGiB << 30
	f.agent.Capabilities.DiskSetupCompleteSandboxIds = setUp
	f.agent.SendCapabilityReport()
	f.sync()
}

func (f *diskReservationFixture) sandboxRows() int {
	f.t.Helper()
	var n int
	if err := f.env.DB.Pool.QueryRow(context.Background(), "SELECT count(*) FROM sandboxes WHERE organization_id = $1", f.org.ID).Scan(&n); err != nil {
		f.t.Fatal(err)
	}
	return n
}

// wantUnavailable checks that a create of diskGiB gets the transient capacity
// outcome and reserves nothing.
func (f *diskReservationFixture) wantUnavailable(diskGiB int64, why string) {
	f.t.Helper()
	before := f.sandboxRows()
	if id, code, ok := f.create(diskGiB); ok || code != connect.CodeUnavailable {
		f.t.Fatalf("%s: %d GiB create = (%q, %v, %v), want unavailable", why, diskGiB, id, code, ok)
	}
	if after := f.sandboxRows(); after != before {
		f.t.Fatalf("%s: %d sandbox rows after the refused create, want %d", why, after, before)
	}
}

func (f *diskReservationFixture) wantPlaced(diskGiB int64, why string) {
	f.t.Helper()
	if id, code, ok := f.create(diskGiB); !ok {
		f.t.Fatalf("%s: %d GiB create failed with %v, want a placement (sandbox %q)", why, diskGiB, code, id)
	}
}

// TestCreatingUpdateKeepsDiskReservation checks that neither the first
// CREATING lifecycle update, nor a free-disk sample taken before the setup,
// nor a full state report releases the physical disk reservation of a
// base-image create.
func TestCreatingUpdateKeepsDiskReservation(t *testing.T) {
	t.Parallel()
	f := newDiskReservationFixture(t)
	first := f.createFirst()
	f.wantUnavailable(10, "after the first CREATING update")

	// A sample that the agent took before the setup shows the same 15 GiB. It
	// lists nothing, and its late arrival must not release the reservation.
	f.sample(15)
	f.wantUnavailable(10, "after a sample taken before the setup")

	// A list that does not name the sandbox changes nothing either.
	f.sample(15, "00000000-0000-7000-8000-000000000000")
	f.wantUnavailable(10, "after a sample that lists another sandbox")

	f.agent.SendStateReport()
	f.sync()
	f.wantUnavailable(10, "after a full state report")
	if got := f.sandboxRows(); got != 1 {
		t.Fatalf("%d sandbox rows, want only %s", got, first)
	}
}

// TestDiskSetupSampleReleasesReservation checks that a sample that lists the
// sandbox as set up releases the deduction, and that the same bytes from a
// legacy report without the list do not.
func TestDiskSetupSampleReleasesReservation(t *testing.T) {
	t.Parallel()
	f := newDiskReservationFixture(t)
	first := f.createFirst()

	// 5 GiB measured after the setup, without the list: the conservative
	// fallback still deducts the 10 GiB and charges the same space twice.
	f.sample(5)
	f.wantUnavailable(5, "legacy 5 GiB sample without the setup list")

	f.sample(5, first)
	f.wantUnavailable(6, "paired sample leaves 5 GiB")
	// The list is agent-channel state and stays out of the device API.
	got, err := f.org.OwnerClient.Device.GetDevice(context.Background(), connect.NewRequest(&ownsandv1.GetDeviceRequest{
		OrganizationId: f.org.ID, DeviceId: f.agent.Device.ID,
	}))
	if err != nil {
		t.Fatal(err)
	}
	if caps := got.Msg.GetDevice().GetCapabilities(); caps.GetFreeDiskBytes() != 5<<30 || len(caps.GetDiskSetupCompleteSandboxIds()) != 0 {
		t.Fatalf("device capabilities = %v, want 5 GiB free and no setup list", caps)
	}
	f.wantPlaced(5, "paired sample after the setup")
}

// TestTerminalCreateReleasesDiskReservation checks that a create that ends
// releases its reservation through the existing lifecycle.
func TestTerminalCreateReleasesDiskReservation(t *testing.T) {
	t.Parallel()
	f := newDiskReservationFixture(t)
	first := f.createFirst()
	f.wantUnavailable(10, "while the first create holds its disk")

	f.agent.SendUpdate(f.agent.SetSandbox(first, ownsandv1.SandboxState_SANDBOX_STATE_FAILED, ownsandv1.SandboxEndReason_SANDBOX_END_REASON_CREATE_FAILED))
	f.sample(15)
	f.wantPlaced(10, "after the first create failed")
}
