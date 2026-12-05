// SPDX-License-Identifier: FSL-1.1-ALv2

package api_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/servers/ownsand-api/internal/testenv"
)

// removeDeviceRPCForCopyTest removes the device through the RemoveDevice RPC.
func removeDeviceRPCForCopyTest(t *testing.T, org *testenv.Org, deviceID string) {
	t.Helper()
	if _, err := org.OwnerClient.Device.RemoveDevice(context.Background(), connect.NewRequest(&ownsandv1.RemoveDeviceRequest{OrganizationId: org.ID, DeviceId: deviceID})); err != nil {
		t.Fatal(err)
	}
}

// requireNoDeleteSnapshotAfterSync checks that the application of an import
// result for a removed device queued no delete_snapshot command for the agent.
// The caller has seen the result handled. The fixture then synchronizes the
// fake channel with a fresh heartbeat acknowledgement, which the server writes
// after every command that the result handling queued, and counts afterwards.
//
// The devices are marked removed in the database only. Their channel stays
// open, but the server closes it as soon as the heartbeat of a removed device
// updates the device row. A separate fixture transaction therefore holds the
// device row FOR UPDATE across the acknowledgement: the server sends the
// acknowledgement before that update and then waits on the lock, so the
// removal cannot close the channel before the agent got the acknowledgement.
// The lock is released after the count. The result handling is over before
// the lock is taken, so the lock order of the result handler is not changed.
func requireNoDeleteSnapshotAfterSync(t *testing.T, env *testenv.Env, agent *testenv.FakeAgent, deviceID, snapID string) {
	t.Helper()
	tx := holdFixtureLock(t, env.DB.Pool, "SELECT 1 FROM devices WHERE device_id = $1 FOR UPDATE", deviceID)
	syncAgentChannel(agent, 1)
	if n := deleteSnapshotCommands(agent, snapID); n != 0 {
		t.Fatalf("delete commands for the removed device = %d, want 0", n)
	}
	finishFixtureLock(t, "roll back", tx.Rollback)
}

// TestImportResultWaitsForInFlightDeviceRemoval checks the lock order: a
// result that arrives while a removal holds the device row FOR UPDATE and has
// already deleted the copy rows of the device waits for it and, when the
// removal commits, registers no copy row for the removed device and sends no
// delete_snapshot command.
func TestImportResultWaitsForInFlightDeviceRemoval(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	org := env.NewOrg("alice")
	snapID, devB, agentB := importFixture(t, env, org)
	importID := withholdImportResult(agentB)
	cmdID := startWithheldImport(t, org, snapID, devB.ID, agentB, importID)

	// A removal that has locked the device, marked it removed and deleted its
	// copy rows (the order of removeDeviceTx) but has not committed yet.
	tx := holdFixtureLock(t, env.DB.Pool, "SELECT 1 FROM devices WHERE device_id = $1 FOR UPDATE", devB.ID)
	ctx, cancel := context.WithTimeout(t.Context(), fixtureLockTimeout)
	defer cancel()
	if _, err := tx.Exec(ctx, "UPDATE devices SET state = $2 WHERE device_id = $1", devB.ID, int16(ownsandv1.DeviceState_DEVICE_STATE_REMOVED)); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, "DELETE FROM snapshot_copies WHERE device_id = $1", devB.ID); err != nil {
		t.Fatal(err)
	}

	sendImportResult(agentB, cmdID)
	waitForBlockedFixtureQuery(t, env, "SELECT state FROM devices WHERE device_id = $1 FOR SHARE", tx.Conn().PgConn().PID())
	finishFixtureLock(t, "commit", tx.Commit)
	testenv.Eventually(t, "import result skipped for the removed device", func() bool {
		return importResultEventLogged(env, "snapshot_import_result_device_removed", cmdID, "")
	})
	if n := copyRowCount(t, env, snapID, devB.ID); n != 0 {
		t.Fatalf("copy rows after the removal committed = %d, want 0", n)
	}
	requireNoDeleteSnapshotAfterSync(t, env, agentB, devB.ID, snapID)
	if strings.Contains(env.Logs.String(), "agent_command_result_apply_failed") {
		t.Fatalf("the result was logged as an apply failure:\n%s", env.Logs.String())
	}
}

// TestImportResultAfterDeviceRemovalRegistersNoCopy checks that a late
// result on the stream that RemoveDevice closed leaves no copy row.
func TestImportResultAfterDeviceRemovalRegistersNoCopy(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	org := env.NewOrg("alice")
	snapID, devB, agentB := importFixture(t, env, org)
	importID := withholdImportResult(agentB)
	cmdID := startWithheldImport(t, org, snapID, devB.ID, agentB, importID)

	removeDeviceRPCForCopyTest(t, org, devB.ID)
	agentB.WaitFor("device removal clean-up command", func(e *ownsandv1.AgentEnvelope) bool {
		return e.GetCommand().GetCleanUp() != nil
	})
	select {
	case <-agentB.Closed():
	case <-time.After(5 * time.Second):
		t.Fatal("the agent channel stayed open after device removal")
	}
	sendImportResult(agentB, cmdID)
	if n := copyRowCount(t, env, snapID, devB.ID); n != 0 {
		t.Fatalf("copy rows after the removal = %d, want 0", n)
	}
	if n := snapshotRowCount(t, env, snapID); n != 1 {
		t.Fatalf("snapshot rows = %d, want 1: an exported snapshot survives the removal of a device without its local record", n)
	}
}

// TestImportResultOnOpenChannelAfterRemovalCommitRegistersNoCopy checks that a result
// that the server handles on a still-open channel after the removal committed
// registers no row. Marking the device removed directly in the database
// keeps the channel open so the server receives the late result.
func TestImportResultOnOpenChannelAfterRemovalCommitRegistersNoCopy(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	ctx := context.Background()
	org := env.NewOrg("alice")
	snapID, devB, agentB := importFixture(t, env, org)
	importID := withholdImportResult(agentB)
	cmdID := startWithheldImport(t, org, snapID, devB.ID, agentB, importID)

	if _, err := env.DB.Pool.Exec(ctx, "UPDATE devices SET state = $2 WHERE device_id = $1", devB.ID, int16(ownsandv1.DeviceState_DEVICE_STATE_REMOVED)); err != nil {
		t.Fatal(err)
	}
	// Delay the result handler after the removal has committed. Observe its
	// blocked query before letting it read the committed device state.
	tx := holdFixtureLock(t, env.DB.Pool, "SELECT 1 FROM devices WHERE device_id = $1 FOR UPDATE", devB.ID)
	sendImportResult(agentB, cmdID)
	waitForBlockedFixtureQuery(t, env, "SELECT state FROM devices WHERE device_id = $1 FOR SHARE", tx.Conn().PgConn().PID())
	finishFixtureLock(t, "roll back", tx.Rollback)
	testenv.Eventually(t, "import result skipped for the removed device", func() bool {
		return importResultEventLogged(env, "snapshot_import_result_device_removed", cmdID, "")
	})
	if n := copyRowCount(t, env, snapID, devB.ID); n != 0 {
		t.Fatalf("copy rows for a removed device = %d, want 0", n)
	}
	requireNoDeleteSnapshotAfterSync(t, env, agentB, devB.ID, snapID)
}

// TestCopyRowRegisteredBeforeDeviceRemovalIsCleared checks that a copy row
// that an import registered before the removal is deleted by the removal.
func TestCopyRowRegisteredBeforeDeviceRemovalIsCleared(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	org := env.NewOrg("alice")
	c := org.OwnerClient
	snapID, devB, _ := importFixture(t, env, org)

	created, err := c.Sandbox.CreateSandbox(context.Background(), connect.NewRequest(importCreateReq(org.ID, snapID, devB.ID)))
	if err != nil {
		t.Fatal(err)
	}
	waitState(t, c, org.ID, created.Msg.GetSandbox().GetSandboxId(), ownsandv1.SandboxState_SANDBOX_STATE_RUNNING)
	if n := copyRowCount(t, env, snapID, devB.ID); n != 1 {
		t.Fatalf("copy rows after the import = %d, want 1 (an import on an active device registers its copy)", n)
	}
	removeDeviceRPCForCopyTest(t, org, devB.ID)
	if n := copyRowCount(t, env, snapID, devB.ID); n != 0 {
		t.Fatalf("copy rows after the removal = %d, want 0", n)
	}
}
