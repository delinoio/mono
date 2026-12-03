// SPDX-License-Identifier: FSL-1.1-ALv2

package api_test

import (
	"context"
	"sort"
	"testing"

	"connectrpc.com/connect"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/servers/ownsand-api/internal/testenv"
)

// failedSnapshotOnDevice creates a READY snapshot on the device, marks its
// export as failed (a started export, so its deletion records a clean-up
// job) and ends its sandbox, so the removal of the device has no sandbox
// to end and deletes the snapshot record.
func failedSnapshotOnDevice(t *testing.T, env *testenv.Env, org *testenv.Org, deviceID string) string {
	t.Helper()
	ctx := context.Background()
	request := createReq(org.ID)
	request.Placement = &ownsandv1.Placement{DeviceId: &deviceID}
	created, err := org.OwnerClient.Sandbox.CreateSandbox(ctx, connect.NewRequest(request))
	if err != nil {
		t.Fatal(err)
	}
	sandboxID := created.Msg.GetSandbox().GetSandboxId()
	waitState(t, org.OwnerClient, org.ID, sandboxID, ownsandv1.SandboxState_SANDBOX_STATE_RUNNING)
	snapshotID := plainSnapshot(t, org, sandboxID)
	if _, err := env.DB.Pool.Exec(ctx, "UPDATE snapshots SET export_state = $2 WHERE snapshot_id = $1",
		snapshotID, int16(ownsandv1.SnapshotExportState_SNAPSHOT_EXPORT_STATE_EXPORT_FAILED)); err != nil {
		t.Fatal(err)
	}
	if _, err := env.DB.Pool.Exec(ctx, "UPDATE sandboxes SET agent_state = $2 WHERE sandbox_id = $1",
		sandboxID, int16(ownsandv1.SandboxState_SANDBOX_STATE_DELETED)); err != nil {
		t.Fatal(err)
	}
	return snapshotID
}

// TestConcurrentRemoveDeviceWithReciprocalCopies removes two devices at once.
// Each device owns a snapshot (export failed, so the removal deletes it) with
// an imported copy on the other device. A fixture holds both snapshot rows, so
// both removals stop at their first snapshot lock and are released together:
// the interleaving in which each removal deleted its own copy rows first and
// then waits for the copy row of the other one deadlocked (SQLSTATE 40P01).
// Both removals must succeed and leave the state of two serial removals.
func TestConcurrentRemoveDeviceWithReciprocalCopies(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	ctx := context.Background()
	org := env.NewOrg("alice")
	devA, _ := setupAgent(t, env, org, nil)
	devB, _ := setupAgent(t, env, org, nil)
	snapA := failedSnapshotOnDevice(t, env, org, devA.ID)
	snapB := failedSnapshotOnDevice(t, env, org, devB.ID)
	for _, c := range [][2]string{{snapA, devB.ID}, {snapB, devA.ID}} {
		if _, err := env.DB.Pool.Exec(ctx, "INSERT INTO snapshot_copies (snapshot_id, device_id) VALUES ($1, $2)", c[0], c[1]); err != nil {
			t.Fatal(err)
		}
	}

	holder := holdFixtureLock(t, env.DB.Pool, "SELECT 1 FROM snapshots WHERE snapshot_id IN ($1, $2) ORDER BY snapshot_id FOR UPDATE", snapA, snapB)
	removeA := startFixtureLockWorker(t, "RemoveDevice A", func(ctx context.Context) error { return removeDeviceWithContext(ctx, org, devA.ID) })
	removeB := startFixtureLockWorker(t, "RemoveDevice B", func(ctx context.Context) error { return removeDeviceWithContext(ctx, org, devB.ID) })
	waitForLockWaiterCount(t, env, 2)
	finishFixtureLock(t, "roll back", holder.Rollback)
	for name, done := range map[string]<-chan error{"A": removeA, "B": removeB} {
		err := <-done
		requireNoDeadlock(t, "RemoveDevice "+name, err)
		if err != nil {
			t.Fatalf("RemoveDevice %s: %v", name, err)
		}
	}

	for _, id := range []string{snapA, snapB} {
		if _, _, found := snapshotRow(t, env, id); found {
			t.Fatalf("snapshot %s survived the removal of its device", id)
		}
		if copies := copyDevices(t, env, id); len(copies) != 0 {
			t.Fatalf("snapshot %s keeps copy rows %v", id, copies)
		}
	}
	var remaining int
	if err := env.DB.Pool.QueryRow(ctx, "SELECT count(*) FROM snapshot_copies WHERE device_id IN ($1, $2)", devA.ID, devB.ID).Scan(&remaining); err != nil {
		t.Fatal(err)
	}
	if remaining != 0 {
		t.Fatalf("%d copy rows remain on removed devices", remaining)
	}
	var prefixes []string
	for p := range cleanupJobs(t, env) {
		prefixes = append(prefixes, p)
	}
	sort.Strings(prefixes)
	want := []string{"organizations/" + org.ID + "/snapshots/" + snapA + "/", "organizations/" + org.ID + "/snapshots/" + snapB + "/"}
	sort.Strings(want)
	if len(prefixes) != 2 || prefixes[0] != want[0] || prefixes[1] != want[1] {
		t.Fatalf("clean-up job prefixes = %v, want %v", prefixes, want)
	}
	for _, d := range []*testenv.Device{devA, devB} {
		if r := readRemovalRecords(t, env, org.ID, d.ID); r.removeAudits != 1 || r.removeEvents != 1 {
			t.Fatalf("removal records of %s = %+v, want one audit event and one control event", d.ID, r)
		}
	}
}
