// SPDX-License-Identifier: FSL-1.1-ALv2

package api_test

import (
	"context"
	"testing"
	"time"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/servers/ownsand-api/internal/testenv"
)

// markDeviceRemovedWithoutEvent commits the REMOVED state directly. No
// control event is written, so the removal event worker cannot run and the
// channel stays open until a request of the agent observes the removal.
func markDeviceRemovedWithoutEvent(t *testing.T, env *testenv.Env, deviceID string) {
	t.Helper()
	if _, err := env.DB.Pool.Exec(context.Background(), "UPDATE devices SET state = $2 WHERE device_id = $1",
		deviceID, int16(ownsandv1.DeviceState_DEVICE_STATE_REMOVED)); err != nil {
		t.Fatal(err)
	}
}

// requireCleanUpThenClose waits for the channel close and checks that the
// agent received exactly one clean-up command, and that no envelope other
// than a heartbeat acknowledgement came after it. The server acknowledges
// every heartbeat it reads, and the channel handler reads heartbeats while the
// clean-up command and the close are still queued, so an acknowledgement may
// legally follow the clean-up command until the channel closes.
func requireCleanUpThenClose(t *testing.T, agent *testenv.FakeAgent, from int) {
	t.Helper()
	select {
	case <-agent.Closed():
	case <-time.After(10 * time.Second):
		t.Fatal("the channel stayed open after the request of a removed device")
	}
	cleanUps, last := 0, -1
	received := agent.Received()
	for i := from; i < len(received); i++ {
		if received[i].GetCommand().GetCleanUp() != nil {
			cleanUps++
			last = i
		}
	}
	if cleanUps != 1 {
		t.Fatalf("clean-up commands received = %d, want exactly 1 before the close", cleanUps)
	}
	for i := last + 1; i < len(received); i++ {
		if received[i].GetHeartbeatAck() != nil {
			continue
		}
		t.Fatalf("envelope %T after the clean-up command, want none", received[i].GetMessage())
	}
}

// TestHeartbeatOfRemovedDeviceSendsCleanUpBeforeClose checks that a
// heartbeat that observes a removed device on an open channel gets the
// clean-up command before the channel closes.
func TestHeartbeatOfRemovedDeviceSendsCleanUpBeforeClose(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	org := env.NewOrg("alice")
	dev, agent := setupAgent(t, env, org, nil)
	from := len(agent.Received())

	markDeviceRemovedWithoutEvent(t, env, dev.ID)
	agent.Heartbeat(1)
	requireCleanUpThenClose(t, agent, from)
}

// TestFirstStateReportOfRemovedDeviceSendsCleanUpBeforeClose checks the same
// order when the first state report of a channel observes the removal.
func TestFirstStateReportOfRemovedDeviceSendsCleanUpBeforeClose(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	org := env.NewOrg("alice")
	dev := env.EnrollDevice(org.ID, org.OwnerClient, ownsandv1.HostOs_HOST_OS_LINUX, ownsandv1.Arch_ARCH_AMD64)
	agent := env.NewFakeAgent(dev)
	env.WaitForChannelAdmission()
	agent.OpenChannelWithoutStateReport()
	testenv.Eventually(t, "the channel to be registered", func() bool { return env.App.Service.Hub.Get(dev.ID) != nil })

	markDeviceRemovedWithoutEvent(t, env, dev.ID)
	agent.SendStateReport()
	requireCleanUpThenClose(t, agent, 0)
}

// TestRemovalRacingHeartbeatsSendsOneCleanUp overlaps RemoveDevice with a
// heartbeat on the open channel. A fixture row lock queues the removal first
// and the heartbeat's device write behind it, so the heartbeat is in flight
// while the removal commits. Whichever of the heartbeat and the removal event
// worker observes the removal first, the agent gets exactly one clean-up
// command and then the close.
func TestRemovalRacingHeartbeatsSendsOneCleanUp(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	org := env.NewOrg("alice")
	dev, agent := setupAgent(t, env, org, nil)
	from := len(agent.Received())

	holder := holdFixtureLock(t, env.DB.Pool, "SELECT 1 FROM devices WHERE device_id = $1 FOR UPDATE", dev.ID)
	removed := startFixtureLockWorker(t, "RemoveDevice", func(ctx context.Context) error {
		return removeDeviceWithContext(ctx, org, dev.ID)
	})
	removePID := waitForBlockedFixtureQuery(t, env, deviceRemovalLock, holder.Conn().PgConn().PID())
	agent.Heartbeat(1)
	// Fails the test if the heartbeat never reaches its device write.
	waitForBlockedFixtureQuery(t, env, deviceHeartbeatUpdate, removePID)
	finishFixtureLock(t, "roll back", holder.Rollback)

	if err := <-removed; err != nil {
		t.Fatal(err)
	}
	requireCleanUpThenClose(t, agent, from)
}
