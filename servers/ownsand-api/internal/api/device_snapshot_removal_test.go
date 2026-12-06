// SPDX-License-Identifier: FSL-1.1-ALv2

package api_test

import (
	"context"
	"testing"

	"connectrpc.com/connect"
	"github.com/google/uuid"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/servers/ownsand-api/internal/events"
	"github.com/delinoio/mono/servers/ownsand-api/internal/testenv"
)

// failSnapshotExport marks the export of the snapshot as failed, as a failed
// export verification does: the parts are gone, so only a registered
// imported copy can still serve the snapshot.
func failSnapshotExport(t *testing.T, env *testenv.Env, snapID string) {
	t.Helper()
	ctx := context.Background()
	if _, err := env.DB.Pool.Exec(ctx, "DELETE FROM snapshot_parts WHERE snapshot_id = $1", snapID); err != nil {
		t.Fatal(err)
	}
	if _, err := env.DB.Pool.Exec(ctx, "UPDATE snapshots SET export_state = $2 WHERE snapshot_id = $1",
		snapID, int16(ownsandv1.SnapshotExportState_SNAPSHOT_EXPORT_STATE_EXPORT_FAILED)); err != nil {
		t.Fatal(err)
	}
}

// registerCopyRow records a registered imported copy of the snapshot.
func registerCopyRow(t *testing.T, env *testenv.Env, snapID, deviceID string) {
	t.Helper()
	if _, err := env.DB.Pool.Exec(context.Background(), "INSERT INTO snapshot_copies (snapshot_id, device_id) VALUES ($1, $2)", snapID, deviceID); err != nil {
		t.Fatal(err)
	}
}

// addTemplateRow inserts a template that references the snapshot.
func addTemplateRow(t *testing.T, env *testenv.Env, orgID, snapID string) {
	t.Helper()
	if _, err := env.DB.Pool.Exec(context.Background(), `INSERT INTO templates (template_id, organization_id, name, snapshot_id, created_by_kind, created_by_id, create_time)
		VALUES ($1, $2, 'tpl', $3, 0, 'test', now())`, uuid.NewString(), orgID, snapID); err != nil {
		t.Fatal(err)
	}
}

func templateRowCount(t *testing.T, env *testenv.Env, snapID string) int {
	t.Helper()
	var n int
	if err := env.DB.Pool.QueryRow(context.Background(), "SELECT count(*) FROM templates WHERE snapshot_id = $1", snapID).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// snapshotOwnerDevice returns the device_id of the snapshot ("" when NULL).
func snapshotOwnerDevice(t *testing.T, env *testenv.Env, snapID string) string {
	t.Helper()
	var owner *string
	if err := env.DB.Pool.QueryRow(context.Background(), "SELECT device_id::text FROM snapshots WHERE snapshot_id = $1", snapID).Scan(&owner); err != nil {
		t.Fatal(err)
	}
	if owner == nil {
		return ""
	}
	return *owner
}

// TestRemoveDeviceKeepsSnapshotWithImportedCopyAfterFailedExport checks the
// first ordering: the export failed, another device holds a registered copy,
// and the owner device is removed. The snapshot and its template stay, are
// detached from the removed device and remain placeable on the copy holder.
func TestRemoveDeviceKeepsSnapshotWithImportedCopyAfterFailedExport(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	org := env.NewOrg("alice")
	snapID, devB, _ := importFixture(t, env, org)
	devA := snapshotOwnerDevice(t, env, snapID)
	if devA == "" {
		t.Fatal("the snapshot has no owner device")
	}
	registerCopyRow(t, env, snapID, devB.ID)
	failSnapshotExport(t, env, snapID)
	addTemplateRow(t, env, org.ID, snapID)

	removeDeviceRPCForCopyTest(t, org, devA)

	if n := snapshotRowCount(t, env, snapID); n != 1 {
		t.Fatalf("snapshot rows = %d, want 1: the imported copy on another device keeps the snapshot", n)
	}
	if owner := snapshotOwnerDevice(t, env, snapID); owner != "" {
		t.Fatalf("snapshot device_id = %q, want NULL after the owner was removed", owner)
	}
	if n := templateRowCount(t, env, snapID); n != 1 {
		t.Fatalf("template rows = %d, want 1", n)
	}
	if n := copyRowCount(t, env, snapID, devB.ID); n != 1 {
		t.Fatalf("copy rows of the holder = %d, want 1", n)
	}
	got, err := org.OwnerClient.Snapshot.GetSnapshot(context.Background(), connect.NewRequest(&ownsandv1.GetSnapshotRequest{OrganizationId: org.ID, SnapshotId: snapID}))
	if err != nil {
		t.Fatalf("GetSnapshot after the owner removal: %v", err)
	}
	if loc := got.Msg.GetSnapshot().GetDeviceId(); loc != "" {
		t.Fatalf("snapshot location = %q, want no device", loc)
	}
	// Removing the last holder afterwards deletes the snapshot and the template.
	removeDeviceRPCForCopyTest(t, org, devB.ID)
	if n := snapshotRowCount(t, env, snapID); n != 0 {
		t.Fatalf("snapshot rows after the last holder was removed = %d, want 0", n)
	}
	if n := templateRowCount(t, env, snapID); n != 0 {
		t.Fatalf("template rows after the last holder was removed = %d, want 0", n)
	}
}

// TestRemoveDeviceDeletesDetachedSnapshotWithoutExport checks the second
// ordering: the snapshot was detached while it was exported, the export later
// failed, and the last imported holder is removed. The record and its
// templates go away and a snapshot-deleted event is written for the holder.
func TestRemoveDeviceDeletesDetachedSnapshotWithoutExport(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	org := env.NewOrg("alice")
	snapID, devB, _ := importFixture(t, env, org)
	devA := snapshotOwnerDevice(t, env, snapID)
	registerCopyRow(t, env, snapID, devB.ID)
	addTemplateRow(t, env, org.ID, snapID)

	// The owner is removed while the snapshot is still exported: the record
	// stays without a device.
	removeDeviceRPCForCopyTest(t, org, devA)
	if owner := snapshotOwnerDevice(t, env, snapID); owner != "" || snapshotRowCount(t, env, snapID) != 1 {
		t.Fatalf("exported snapshot after the owner removal: owner %q, rows %d", owner, snapshotRowCount(t, env, snapID))
	}
	failSnapshotExport(t, env, snapID)

	removeDeviceRPCForCopyTest(t, org, devB.ID)

	if n := snapshotRowCount(t, env, snapID); n != 0 {
		t.Fatalf("snapshot rows = %d, want 0: no export and no copy is left", n)
	}
	if n := templateRowCount(t, env, snapID); n != 0 {
		t.Fatalf("template rows = %d, want 0", n)
	}
	// The removed last holder gets the event, once: its copy row was deleted
	// before the snapshot record, so the event needs the departing device as
	// an explicit recipient. A repeated removal changes nothing.
	if n := snapshotDeletedEventCount(t, env, snapID, devB.ID); n != 1 {
		t.Fatalf("snapshot-deleted events for the removed holder = %d, want 1", n)
	}
	removeDeviceRPCForCopyTest(t, org, devB.ID)
	if n := snapshotDeletedEventCount(t, env, snapID, devB.ID); n != 1 {
		t.Fatalf("snapshot-deleted events after a repeated removal = %d, want 1", n)
	}
}

// snapshotDeletedEventCount counts the snapshot-deleted control events of one
// snapshot that are addressed to one device.
func snapshotDeletedEventCount(t *testing.T, env *testenv.Env, snapID, deviceID string) int {
	t.Helper()
	var n int
	if err := env.DB.Pool.QueryRow(context.Background(), "SELECT count(*) FROM control_events WHERE snapshot_id = $1 AND device_id = $2 AND kind = $3",
		snapID, deviceID, int16(events.KindSnapshotDeleted)).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// TestRemoveDeviceKeepsDetachedSnapshotWithExport checks that a detached,
// exported snapshot stays when its imported holder is removed.
func TestRemoveDeviceKeepsDetachedSnapshotWithExport(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	org := env.NewOrg("alice")
	snapID, devB, _ := importFixture(t, env, org)
	devA := snapshotOwnerDevice(t, env, snapID)
	registerCopyRow(t, env, snapID, devB.ID)
	removeDeviceRPCForCopyTest(t, org, devA)
	removeDeviceRPCForCopyTest(t, org, devB.ID)
	if n := snapshotRowCount(t, env, snapID); n != 1 {
		t.Fatalf("snapshot rows = %d, want 1: the export is still usable", n)
	}
	if n := snapshotDeletedEventCount(t, env, snapID, devB.ID); n != 0 {
		t.Fatalf("snapshot-deleted events = %d, want 0: the snapshot was not deleted", n)
	}
}

// TestDeleteOrganizationRemovesSnapshotsWithImportedCopies checks that the
// device removals of an organization deletion do not keep snapshots alive.
func TestDeleteOrganizationRemovesSnapshotsWithImportedCopies(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	org := env.NewOrg("alice")
	snapID, devB, _ := importFixture(t, env, org)
	registerCopyRow(t, env, snapID, devB.ID)
	failSnapshotExport(t, env, snapID)
	addTemplateRow(t, env, org.ID, snapID)
	if _, err := org.OwnerClient.Organization.DeleteOrganization(context.Background(), connect.NewRequest(&ownsandv1.DeleteOrganizationRequest{OrganizationId: org.ID})); err != nil {
		t.Fatal(err)
	}
	if n := snapshotRowCount(t, env, snapID); n != 0 {
		t.Fatalf("snapshot rows after organization deletion = %d, want 0", n)
	}
	if n := templateRowCount(t, env, snapID); n != 0 {
		t.Fatalf("template rows after organization deletion = %d, want 0", n)
	}
}
