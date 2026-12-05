// SPDX-License-Identifier: FSL-1.1-ALv2

package api_test

import (
	"context"
	"testing"

	"connectrpc.com/connect"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/servers/ownsand-api/internal/events"
	"github.com/delinoio/mono/servers/ownsand-api/internal/testenv"
)

// markCopyOwnedExport puts the snapshot into an active export (EXPORTING)
// that runs on ownerID's imported copy, as a retry after the original's
// channel was lost does, and returns the command ID of the attempt. The owner
// marker is written in its own statement, as the claim trigger of migration
// 0026 resets the owner when the command changes without it.
func markCopyOwnedExport(t *testing.T, env *testenv.Env, snapID, ownerID string) string {
	t.Helper()
	ctx := context.Background()
	if _, err := env.DB.Pool.Exec(ctx, `UPDATE snapshots SET export_state = $2, export_command_id = gen_random_uuid(), export_channel_id = gen_random_uuid()
		WHERE snapshot_id = $1`, snapID, int16(ownsandv1.SnapshotExportState_SNAPSHOT_EXPORT_STATE_EXPORTING)); err != nil {
		t.Fatal(err)
	}
	if _, err := env.DB.Pool.Exec(ctx, "UPDATE snapshots SET export_owner_command_id = export_command_id, export_device_id = $2 WHERE snapshot_id = $1", snapID, ownerID); err != nil {
		t.Fatal(err)
	}
	command, _ := exportColumns(t, env, snapID)
	return command
}

// TestReciprocalDeviceRemovalsWithCopyOwnedExportsSettle checks two removals
// whose devices each own an active export on a copy of the other device's
// original snapshot. A transaction holds the first snapshot row that both
// removals lock, so that both removals are in flight at once before either
// writes its snapshot state. Both settle without a deadlock (SQLSTATE
// 40P01). Whichever removal runs first, the terminal state is the same: both
// exports failed with a clean-up job for their attempts, and neither
// snapshot has a holder left, so both records and their copy rows are gone.
func TestReciprocalDeviceRemovalsWithCopyOwnedExportsSettle(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	ctx := context.Background()
	org := env.NewOrg("alice")
	devA, _ := setupAgent(t, env, org, nil)
	snapA := exportedSnapshot(t, org)
	devB, _ := setupAgent(t, env, org, nil)
	snapB := exportedSnapshotOnDevice(t, org, devB.ID)
	for _, imp := range []struct{ snap, device string }{{snapA, devB.ID}, {snapB, devA.ID}} {
		created, err := org.OwnerClient.Sandbox.CreateSandbox(ctx, connect.NewRequest(importCreateReq(org.ID, imp.snap, imp.device)))
		if err != nil {
			t.Fatal(err)
		}
		waitState(t, org.OwnerClient, org.ID, created.Msg.GetSandbox().GetSandboxId(), ownsandv1.SandboxState_SANDBOX_STATE_RUNNING)
		if n := copyRowCount(t, env, imp.snap, imp.device); n != 1 {
			t.Fatalf("copy rows of %s on %s = %d, want 1", imp.snap, imp.device, n)
		}
	}
	attemptA := markCopyOwnedExport(t, env, snapA, devB.ID)
	attemptB := markCopyOwnedExport(t, env, snapB, devA.ID)

	first := snapA
	if snapB < first {
		first = snapB
	}
	holder := holdFixtureLock(t, env.DB.Pool, "SELECT 1 FROM snapshots WHERE snapshot_id = $1 FOR UPDATE", first)
	removeA := startFixtureLockWorker(t, "RemoveDevice A", func(ctx context.Context) error { return removeDeviceWithContext(ctx, org, devA.ID) })
	removeB := startFixtureLockWorker(t, "RemoveDevice B", func(ctx context.Context) error { return removeDeviceWithContext(ctx, org, devB.ID) })
	waitForDatabaseLockWaiters(t, env, 2)
	finishFixtureLock(t, "roll back", holder.Rollback)

	for name, done := range map[string]<-chan error{"RemoveDevice A": removeA, "RemoveDevice B": removeB} {
		err := <-done
		requireNoDeadlock(t, name, err)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
	}
	for _, id := range []string{snapA, snapB} {
		if n := snapshotRowCount(t, env, id); n != 0 {
			t.Fatalf("snapshot rows of %s after both removals = %d, want 0", id, n)
		}
	}
	var copies int
	if err := env.DB.Pool.QueryRow(ctx, "SELECT count(*) FROM snapshot_copies WHERE snapshot_id = ANY($1::uuid[])", []string{snapA, snapB}).Scan(&copies); err != nil {
		t.Fatal(err)
	}
	if copies != 0 {
		t.Fatalf("copy rows after both removals = %d, want 0", copies)
	}
	jobs := cleanupJobs(t, env)
	for snap, attempt := range map[string]string{snapA: attemptA, snapB: attemptB} {
		if _, ok := jobs[attemptPrefixOf(org.ID, snap, attempt)]; !ok {
			t.Fatalf("no clean-up job for the failed attempt %s of %s: %v", attempt, snap, jobs)
		}
	}
	for _, id := range []string{devA.ID, devB.ID} {
		var state int16
		if err := env.DB.Pool.QueryRow(ctx, "SELECT state FROM devices WHERE device_id = $1", id).Scan(&state); err != nil {
			t.Fatal(err)
		}
		if state != int16(ownsandv1.DeviceState_DEVICE_STATE_REMOVED) {
			t.Fatalf("device %s state = %d, want REMOVED", id, state)
		}
	}
}

// TestRemoveImportingDeviceOverlapsSnapshotDeletion checks the order of a
// snapshot's row locks. DeleteSnapshot locks the snapshot row and then
// deletes it, which cascades to the copy rows. The removal of the device that
// holds the copy used to delete its copy rows first and then wait for the
// snapshot row, so the two crossed (SQLSTATE 40P01). A transaction that holds
// the templates table blocks DeleteSnapshot after it locked the snapshot row;
// the removal then runs up to its snapshot lock and waits for DeleteSnapshot.
// When DeleteSnapshot continues, both settle: the snapshot, its copy row and
// the device's state are the terminal state, one clean-up job and one delete
// event come from DeleteSnapshot, and the removal finds nothing left to
// settle for the snapshot.
func TestRemoveImportingDeviceOverlapsSnapshotDeletion(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	ctx := context.Background()
	org := env.NewOrg("alice")
	snapID, importerID := detachedExportedSnapshotWithCopy(t, env, org)
	if n := copyRowCount(t, env, snapID, importerID); n != 1 {
		t.Fatalf("copy rows of the importer = %d, want 1", n)
	}

	holder := holdFixtureLock(t, env.DB.Pool, "LOCK TABLE templates IN ACCESS EXCLUSIVE MODE")
	deleteDone := startFixtureLockWorker(t, "DeleteSnapshot", func(ctx context.Context) error {
		_, err := org.OwnerClient.Snapshot.DeleteSnapshot(ctx, connect.NewRequest(&ownsandv1.DeleteSnapshotRequest{OrganizationId: org.ID, SnapshotId: snapID}))
		return err
	})
	// DeleteSnapshot holds the snapshot row and waits for the table.
	deletePID := waitForBlockedFixtureQuery(t, env, "SELECT EXISTS (SELECT 1 FROM templates%", holder.Conn().PgConn().PID())
	removeDone := startFixtureLockWorker(t, "RemoveDevice", func(ctx context.Context) error { return removeDeviceWithContext(ctx, org, importerID) })
	waitForBlockedFixtureQuery(t, env, deviceSnapshotLock, deletePID)
	finishFixtureLock(t, "roll back", holder.Rollback)

	deleteErr, removeErr := <-deleteDone, <-removeDone
	requireNoDeadlock(t, "DeleteSnapshot", deleteErr)
	requireNoDeadlock(t, "RemoveDevice", removeErr)
	if deleteErr != nil {
		t.Fatalf("DeleteSnapshot: %v", deleteErr)
	}
	if removeErr != nil {
		t.Fatalf("RemoveDevice: %v", removeErr)
	}
	if n := snapshotRowCount(t, env, snapID); n != 0 {
		t.Fatalf("snapshot rows = %d, want 0", n)
	}
	if n := copyRowCount(t, env, snapID, importerID); n != 0 {
		t.Fatalf("copy rows of the importer = %d, want 0", n)
	}
	var state int16
	if err := env.DB.Pool.QueryRow(ctx, "SELECT state FROM devices WHERE device_id = $1", importerID).Scan(&state); err != nil {
		t.Fatal(err)
	}
	if state != int16(ownsandv1.DeviceState_DEVICE_STATE_REMOVED) {
		t.Fatalf("importer state = %d, want REMOVED", state)
	}
	var jobs, deleteEvents int
	if err := env.DB.Pool.QueryRow(ctx, "SELECT count(*) FROM r2_cleanup_jobs WHERE prefix = $1", snapshotPrefixOf(org.ID, snapID)).Scan(&jobs); err != nil {
		t.Fatal(err)
	}
	if err := env.DB.Pool.QueryRow(ctx, "SELECT count(*) FROM control_events WHERE device_id = $1 AND snapshot_id = $2 AND kind = $3",
		importerID, snapID, int16(events.KindSnapshotDeleted)).Scan(&deleteEvents); err != nil {
		t.Fatal(err)
	}
	if jobs != 1 || deleteEvents != 1 {
		t.Fatalf("clean-up jobs = %d, snapshot delete events = %d, want one of each", jobs, deleteEvents)
	}
}

// TestRemovingExportOwnerCopyKeepsRetryAndCleanup checks that removing the
// device that owns an export on its copy still fails the attempt with a
// clean-up job for its prefix while another device holds a copy: the
// snapshot stays EXPORT_FAILED and the next retry runs on the other copy.
func TestRemovingExportOwnerCopyKeepsRetryAndCleanup(t *testing.T) {
	t.Parallel()
	f := newCopyExportFixture(t)
	ctx := context.Background()
	c := f.org.OwnerClient

	devC, agentC := setupAgent(t, f.env, f.org, nil)
	if _, err := f.env.DB.Pool.Exec(ctx, "INSERT INTO snapshot_copies (snapshot_id, device_id) VALUES ($1, $2)", f.snapID, devC.ID); err != nil {
		t.Fatal(err)
	}
	holdExports(f.agentB)
	exportSnapshotRPC(t, c, f.org.ID, f.snapID)
	attempt := waitExportCommands(t, f.agentB, 1)[0]
	if got := f.ownerDevice(t); got != f.devB.ID {
		t.Fatalf("export owner device = %q, want B (%s)", got, f.devB.ID)
	}

	if err := removeDevice(f.org, f.devB.ID); err != nil {
		t.Fatal(err)
	}
	if got := snapshotExportState(t, c, f.org.ID, f.snapID); got != ownsandv1.SnapshotExportState_SNAPSHOT_EXPORT_STATE_EXPORT_FAILED {
		t.Fatalf("export state = %v, want EXPORT_FAILED", got)
	}
	if n := copyRowCount(t, f.env, f.snapID, f.devB.ID); n != 0 {
		t.Fatalf("copy rows of the removed B = %d, want 0", n)
	}
	if n := copyRowCount(t, f.env, f.snapID, devC.ID); n != 1 {
		t.Fatalf("copy rows of C = %d, want 1", n)
	}
	if _, ok := cleanupJobs(t, f.env)[attemptPrefixOf(f.org.ID, f.snapID, attempt)]; !ok {
		t.Fatalf("no clean-up job for the attempt %s: %v", attempt, cleanupJobs(t, f.env))
	}
	f.wantLog(t, `"reason":"owner_device_removed"`)

	holdExports(agentC)
	if got := exportSnapshotRPC(t, c, f.org.ID, f.snapID); got != ownsandv1.SnapshotExportState_SNAPSHOT_EXPORT_STATE_EXPORTING {
		t.Fatalf("retry state = %v, want EXPORTING", got)
	}
	waitExportCommands(t, agentC, 1)
	if got := f.ownerDevice(t); got != devC.ID {
		t.Fatalf("export owner device after the retry = %q, want C (%s)", got, devC.ID)
	}
}
