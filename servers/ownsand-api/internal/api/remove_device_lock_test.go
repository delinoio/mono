// SPDX-License-Identifier: FSL-1.1-ALv2

package api_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/servers/ownsand-api/internal/events"
	"github.com/delinoio/mono/servers/ownsand-api/internal/testenv"
)

func waitForLockWaiterCount(t *testing.T, env *testenv.Env, count int) {
	t.Helper()
	waitForDatabaseLockWaiters(t, env, count)
}

type removalRecords struct {
	removeTime, tombstoneExpireTime time.Time
	removeAudits, removeEvents      int
}

func readRemovalRecords(t *testing.T, env *testenv.Env, orgID, deviceID string) removalRecords {
	t.Helper()
	ctx := context.Background()
	var r removalRecords
	if err := env.DB.Pool.QueryRow(ctx, "SELECT remove_time, tombstone_expire_time FROM devices WHERE organization_id = $1 AND device_id = $2", orgID, deviceID).Scan(&r.removeTime, &r.tombstoneExpireTime); err != nil {
		t.Fatal(err)
	}
	if err := env.DB.Pool.QueryRow(ctx, "SELECT count(*) FROM audit_events WHERE organization_id = $1 AND target_id = $2 AND action = $3",
		orgID, deviceID, int16(ownsandv1.AuditAction_AUDIT_ACTION_DEVICE_REMOVED)).Scan(&r.removeAudits); err != nil {
		t.Fatal(err)
	}
	if err := env.DB.Pool.QueryRow(ctx, "SELECT count(*) FROM control_events WHERE device_id = $1 AND kind = $2", deviceID, int16(events.KindDeviceRemoved)).Scan(&r.removeEvents); err != nil {
		t.Fatal(err)
	}
	return r
}

func removeDevice(org *testenv.Org, deviceID string) error {
	return removeDeviceWithContext(context.Background(), org, deviceID)
}

func removeDeviceWithContext(ctx context.Context, org *testenv.Org, deviceID string) error {
	_, err := org.OwnerClient.Device.RemoveDevice(ctx, connect.NewRequest(&ownsandv1.RemoveDeviceRequest{OrganizationId: org.ID, DeviceId: deviceID}))
	return err
}

// TestConcurrentRemoveDeviceWritesOneRemoval holds the device row lock so
// that two RemoveDevice calls are in flight at once, then lets both run.
// Both succeed, and the removal runs once: one audit event and one control
// event.
func TestConcurrentRemoveDeviceWritesOneRemoval(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	org := env.NewOrg("alice")
	dev := env.EnrollDevice(org.ID, org.OwnerClient, ownsandv1.HostOs_HOST_OS_LINUX, ownsandv1.Arch_ARCH_AMD64)
	holder := holdFixtureLock(t, env.DB.Pool, "SELECT 1 FROM devices WHERE device_id = $1 FOR UPDATE", dev.ID)
	remove := func(ctx context.Context) error { return removeDeviceWithContext(ctx, org, dev.ID) }
	first := startFixtureLockWorker(t, "first RemoveDevice", remove)
	firstPID := waitForBlockedFixtureQuery(t, env, deviceRemovalLock, holder.Conn().PgConn().PID())
	second := startFixtureLockWorker(t, "second RemoveDevice", remove)
	waitForBlockedFixtureQuery(t, env, deviceRemovalLock, firstPID)
	finishFixtureLock(t, "roll back", holder.Rollback)
	for i, err := range []error{<-first, <-second} {
		requireNoDeadlock(t, "RemoveDevice", err)
		if err != nil {
			t.Fatalf("RemoveDevice %d failed: %v", i, err)
		}
	}
	if r := readRemovalRecords(t, env, org.ID, dev.ID); r.removeAudits != 1 || r.removeEvents != 1 {
		t.Fatalf("removal records = %+v, want one audit event and one control event", r)
	}
}

// TestRemoveDeviceRepeatKeepsTombstone checks that a repeated removal of a
// visible tombstone succeeds, returns the tombstone and writes nothing.
func TestRemoveDeviceRepeatKeepsTombstone(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	org := env.NewOrg("alice")
	dev := env.EnrollDevice(org.ID, org.OwnerClient, ownsandv1.HostOs_HOST_OS_LINUX, ownsandv1.Arch_ARCH_AMD64)
	if err := removeDevice(org, dev.ID); err != nil {
		t.Fatal(err)
	}
	first := readRemovalRecords(t, env, org.ID, dev.ID)
	env.Clock.Advance(time.Minute)
	resp, err := org.OwnerClient.Device.RemoveDevice(context.Background(), connect.NewRequest(&ownsandv1.RemoveDeviceRequest{OrganizationId: org.ID, DeviceId: dev.ID}))
	if err != nil {
		t.Fatalf("repeated RemoveDevice: %v", err)
	}
	if got := resp.Msg.GetDevice(); got.GetState() != ownsandv1.DeviceState_DEVICE_STATE_REMOVED || got.GetDeviceId() != dev.ID {
		t.Fatalf("repeated RemoveDevice returned %v", got)
	}
	if second := readRemovalRecords(t, env, org.ID, dev.ID); second != first || first.removeAudits != 1 || first.removeEvents != 1 {
		t.Fatalf("records after the repeat = %+v, after the first call = %+v", second, first)
	}
}

// TestRemoveDeviceTombstoneStartsAfterCleanupLockWait holds the row lock of a
// snapshot of the device, starts the removal and advances the clock while the
// removal waits for the lock. The tombstone's remove_time must be the clock
// after the wait, and its expiry one tombstone lifetime later, so that the
// wait does not shorten the tombstone's life after the removal commits. A
// repeated removal keeps the committed timestamps.
func TestRemoveDeviceTombstoneStartsAfterCleanupLockWait(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	org := env.NewOrg("alice")
	dev, _ := setupAgent(t, env, org, nil)
	snapshotID := snapshotOnDevice(t, org)

	holder := holdFixtureLock(t, env.DB.Pool, "SELECT 1 FROM snapshots WHERE snapshot_id = $1 FOR UPDATE", snapshotID)
	done := startFixtureLockWorker(t, "RemoveDevice", func(ctx context.Context) error {
		return removeDeviceWithContext(ctx, org, dev.ID)
	})
	waitForBlockedFixtureQuery(t, env, deviceSnapshotLock, holder.Conn().PgConn().PID())
	// The removal holds the device row, in state REMOVED, and waits for the
	// snapshot row. The clock moves while it waits.
	env.Clock.Advance(2 * time.Minute)
	afterWait := env.Clock.Now()
	finishFixtureLock(t, "roll back", holder.Rollback)
	if err := <-done; err != nil {
		requireNoDeadlock(t, "RemoveDevice", err)
		t.Fatalf("RemoveDevice failed: %v", err)
	}

	r := readRemovalRecords(t, env, org.ID, dev.ID)
	if !r.removeTime.Equal(afterWait) {
		t.Fatalf("remove_time = %v, want the clock after the lock wait %v", r.removeTime, afterWait)
	}
	// tombstoneLifetime is unexported in package api, so the test repeats its
	// 365-day value.
	if want := afterWait.Add(365 * 24 * time.Hour); !r.tombstoneExpireTime.Equal(want) {
		t.Fatalf("tombstone_expire_time = %v, want %v (365 days after the wait)", r.tombstoneExpireTime, want)
	}
	if r.removeAudits != 1 || r.removeEvents != 1 {
		t.Fatalf("removal records = %+v, want one audit event and one control event", r)
	}

	env.Clock.Advance(time.Hour)
	if err := removeDevice(org, dev.ID); err != nil {
		t.Fatalf("repeated RemoveDevice: %v", err)
	}
	if again := readRemovalRecords(t, env, org.ID, dev.ID); again != r {
		t.Fatalf("records after the repeat = %+v, want the committed %+v", again, r)
	}
}

// eventDeliveryLockID is the advisory lock key that the deferred
// control_events_assign_delivery_id trigger takes (migration
// 0006_control_events_delivery_id.sql).
const eventDeliveryLockID int64 = 0x6f776e5f6374

// deliveryFlushQuery is the statement that fires the deferred event delivery
// trigger of a removal transaction before it stamps the tombstone. A held
// delivery lock stops the transaction in this statement.
const deliveryFlushQuery = "SET CONSTRAINTS control_events_assign_delivery_id IMMEDIATE"

// TestRemovalTombstoneStartsAfterEventDeliveryLockWait holds the event
// delivery advisory lock, starts a device removal or an organization
// deletion that removes two devices, and advances the clock while the
// transaction waits for the lock that the deferred delivery trigger takes.
// The tombstone's remove_time must be the clock after the wait and its
// expiry one tombstone lifetime later, so that the wait does not shorten the
// tombstone's life after the commit. The removal and its events stay
// atomic: one audit event and one control event for each device. A repeated
// removal keeps the committed timestamps.
func TestRemovalTombstoneStartsAfterEventDeliveryLockWait(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name   string
		remove func(ctx context.Context, org *testenv.Org, deviceID string) error
		// audits is the number of device removal audit events for each
		// device: an organization deletion writes its own audit event only.
		audits int
	}{
		{"RemoveDevice", func(ctx context.Context, org *testenv.Org, deviceID string) error {
			return removeDeviceWithContext(ctx, org, deviceID)
		}, 1},
		{"DeleteOrganization", func(ctx context.Context, org *testenv.Org, _ string) error {
			return deleteOrganizationWithContext(ctx, org)
		}, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			env := testenv.New(t)
			org := env.NewOrg("alice")
			first := env.EnrollDevice(org.ID, org.OwnerClient, ownsandv1.HostOs_HOST_OS_LINUX, ownsandv1.Arch_ARCH_AMD64)
			second := env.EnrollDevice(org.ID, org.OwnerClient, ownsandv1.HostOs_HOST_OS_LINUX, ownsandv1.Arch_ARCH_AMD64)

			holder := holdFixtureLock(t, env.DB.Pool, "SELECT pg_advisory_xact_lock($1)", eventDeliveryLockID)
			done := startFixtureLockWorker(t, tc.name, func(ctx context.Context) error {
				return tc.remove(ctx, org, first.ID)
			})
			waitForBlockedFixtureQuery(t, env, deliveryFlushQuery, holder.Conn().PgConn().PID())
			// The transaction holds every row lock of the removal and
			// waits for the event delivery lock. The clock moves while it
			// waits.
			env.Clock.Advance(2 * time.Minute)
			afterWait := env.Clock.Now()
			finishFixtureLock(t, "roll back", holder.Rollback)
			if err := <-done; err != nil {
				requireNoDeadlock(t, tc.name, err)
				t.Fatalf("%s failed: %v", tc.name, err)
			}

			removed := []string{first.ID}
			if tc.name == "DeleteOrganization" {
				removed = append(removed, second.ID)
			}
			var committed []removalRecords
			for _, deviceID := range removed {
				r := readRemovalRecords(t, env, org.ID, deviceID)
				if !r.removeTime.Equal(afterWait) {
					t.Fatalf("device %s remove_time = %v, want the clock after the event delivery lock wait %v", deviceID, r.removeTime, afterWait)
				}
				// tombstoneLifetime is unexported in package api, so the
				// test repeats its 365-day value.
				if want := afterWait.Add(365 * 24 * time.Hour); !r.tombstoneExpireTime.Equal(want) {
					t.Fatalf("device %s tombstone_expire_time = %v, want %v (365 days after the wait)", deviceID, r.tombstoneExpireTime, want)
				}
				if r.removeAudits != tc.audits || r.removeEvents != 1 {
					t.Fatalf("device %s removal records = %+v, want %d audit event and one control event", deviceID, r, tc.audits)
				}
				committed = append(committed, r)
			}

			if tc.name == "RemoveDevice" {
				// The second device stays active and unstamped.
				var state int16
				var removeTime *time.Time
				if err := env.DB.Pool.QueryRow(context.Background(), "SELECT state, remove_time FROM devices WHERE device_id = $1", second.ID).Scan(&state, &removeTime); err != nil {
					t.Fatal(err)
				}
				if ownsandv1.DeviceState(state) == ownsandv1.DeviceState_DEVICE_STATE_REMOVED || removeTime != nil {
					t.Fatalf("untouched device state = %v, remove_time = %v", ownsandv1.DeviceState(state), removeTime)
				}
				env.Clock.Advance(time.Hour)
				if err := removeDevice(org, first.ID); err != nil {
					t.Fatalf("repeated RemoveDevice: %v", err)
				}
				if again := readRemovalRecords(t, env, org.ID, first.ID); again != committed[0] {
					t.Fatalf("records after the repeat = %+v, want the committed %+v", again, committed[0])
				}
			}
		})
	}
}

// TestRemoveDeviceAfterOrganizationDeletion holds the device row lock so
// that DeleteOrganization stops after it took the organization lock, starts
// RemoveDevice for the same device, and lets the deletion commit. RemoveDevice
// must return not_found and must neither write a device removal audit event
// nor overwrite the tombstone timestamps the deletion wrote. The clock does
// not move between the two operations, so a rewrite of the same instant would
// leave the final timestamps unchanged. A fixture-only trigger therefore
// records every committed update of the device's removal columns, and the test
// requires exactly one: the deletion's.
func TestRemoveDeviceAfterOrganizationDeletion(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	org := env.NewOrg("alice")
	dev := env.EnrollDevice(org.ID, org.OwnerClient, ownsandv1.HostOs_HOST_OS_LINUX, ownsandv1.Arch_ARCH_AMD64)
	installRemovalUpdateLog(t, env)

	holder := holdFixtureLock(t, env.DB.Pool, "SELECT 1 FROM devices WHERE device_id = $1 FOR UPDATE", dev.ID)
	deleted := startFixtureLockWorker(t, "DeleteOrganization", func(ctx context.Context) error {
		return deleteOrganizationWithContext(ctx, org)
	})
	deletionPID := waitForBlockedFixtureQuery(t, env, organizationDeviceLock, holder.Conn().PgConn().PID())
	// The deletion stamps the tombstone after it locked the device row, so
	// it reads the clock after the rollback below. Fix that clock before
	// RemoveDevice starts: an overwrite by RemoveDevice would use a later one.
	env.Clock.Advance(time.Minute)
	deletionClock := env.Clock.Now()
	removed := startFixtureLockWorker(t, "RemoveDevice", func(ctx context.Context) error {
		return removeDeviceWithContext(ctx, org, dev.ID)
	})
	waitForBlockedFixtureQuery(t, env, organizationShareLock, deletionPID)
	finishFixtureLock(t, "roll back", holder.Rollback)
	if err := <-deleted; err != nil {
		t.Fatalf("DeleteOrganization: %v", err)
	}
	err := <-removed
	requireNoDeadlock(t, "RemoveDevice", err)
	if testenv.Code(err) != connect.CodeNotFound {
		t.Fatalf("RemoveDevice after the deletion: %v, want not_found", err)
	}
	r := readRemovalRecords(t, env, org.ID, dev.ID)
	if r.removeAudits != 0 || r.removeEvents != 1 {
		t.Fatalf("removal records = %+v, want no device removal audit event and the deletion's control event", r)
	}
	if !r.removeTime.Equal(deletionClock) {
		t.Fatalf("remove_time = %v, want the deletion's %v", r.removeTime, deletionClock)
	}
	// tombstoneLifetime is unexported in package api, so the test repeats its
	// 365-day value.
	if want := deletionClock.Add(365 * 24 * time.Hour); !r.tombstoneExpireTime.Equal(want) {
		t.Fatalf("tombstone_expire_time = %v, want the deletion's %v", r.tombstoneExpireTime, want)
	}
	// The timestamps above cannot tell a rewrite of the same instant from no
	// rewrite. The log can: the deletion is the only committed writer.
	if n := removalUpdateCount(t, env, dev.ID); n != 1 {
		t.Fatalf("committed updates of remove_time or tombstone_expire_time = %d, want exactly the deletion's one", n)
	}
	// Negative control: the log counts a committed same-value assignment, so
	// the check above would fail for a timestamp-only rewrite by RemoveDevice.
	if _, err := env.DB.Pool.Exec(context.Background(), "UPDATE devices SET remove_time = remove_time WHERE device_id = $1", dev.ID); err != nil {
		t.Fatal(err)
	}
	if n := removalUpdateCount(t, env, dev.ID); n != 2 {
		t.Fatalf("committed updates after a same-value assignment = %d, want 2", n)
	}
}

// installRemovalUpdateLog installs a fixture-only trigger on the test
// database. It writes the device ID to a fixture-local table in the
// transaction of every update of devices that assigns remove_time or
// tombstone_expire_time, also when the new value equals the old one. A rolled
// back update leaves no row. The log is per test: every test runs on its own
// database.
func installRemovalUpdateLog(t *testing.T, env *testenv.Env) {
	t.Helper()
	for _, stmt := range []string{
		"CREATE TABLE removal_update_log (device_id uuid NOT NULL)",
		`CREATE FUNCTION log_removal_update() RETURNS trigger LANGUAGE plpgsql AS $$
			BEGIN
				INSERT INTO removal_update_log (device_id) VALUES (NEW.device_id);
				RETURN NULL;
			END $$`,
		`CREATE TRIGGER log_removal_update AFTER UPDATE OF remove_time, tombstone_expire_time ON devices
			FOR EACH ROW EXECUTE FUNCTION log_removal_update()`,
	} {
		if _, err := env.DB.Pool.Exec(context.Background(), stmt); err != nil {
			t.Fatal(err)
		}
	}
}

// removalUpdateCount returns the number of committed updates that
// installRemovalUpdateLog recorded for the device.
func removalUpdateCount(t *testing.T, env *testenv.Env, deviceID string) int {
	t.Helper()
	var n int
	if err := env.DB.Pool.QueryRow(context.Background(), "SELECT count(*) FROM removal_update_log WHERE device_id = $1", deviceID).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// snapshotOnDevice creates a running sandbox on the device and a READY
// snapshot of it, and returns the snapshot ID.
func snapshotOnDevice(t *testing.T, org *testenv.Org) string {
	t.Helper()
	created, err := org.OwnerClient.Sandbox.CreateSandbox(context.Background(), connect.NewRequest(createReq(org.ID)))
	if err != nil {
		t.Fatal(err)
	}
	sandboxID := created.Msg.GetSandbox().GetSandboxId()
	waitState(t, org.OwnerClient, org.ID, sandboxID, ownsandv1.SandboxState_SANDBOX_STATE_RUNNING)
	return plainSnapshot(t, org, sandboxID)
}

// snapshotRow reads the device link and the export state of a snapshot. The
// record is absent when found is false.
func snapshotRow(t *testing.T, env *testenv.Env, snapshotID string) (deviceID *string, export ownsandv1.SnapshotExportState, found bool) {
	t.Helper()
	var state int16
	err := env.DB.Pool.QueryRow(context.Background(), "SELECT device_id::text, export_state FROM snapshots WHERE snapshot_id = $1", snapshotID).Scan(&deviceID, &state)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, 0, false
	}
	if err != nil {
		t.Fatal(err)
	}
	return deviceID, ownsandv1.SnapshotExportState(state), true
}

// TestRemoveDevicePreservesSnapshotExportedDuringRemoval holds the row lock
// of a snapshot whose export is still running, starts the removal of its
// device and then lets the export finish. The removal must keep the exported
// snapshot, without a local copy and without a clean-up job. A snapshot that
// was never exported is deleted with the device.
func TestRemoveDevicePreservesSnapshotExportedDuringRemoval(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	ctx := context.Background()
	org := env.NewOrg("alice")
	dev, _ := setupAgent(t, env, org, nil)
	exporting := snapshotOnDevice(t, org)
	local := snapshotOnDevice(t, org)
	if _, err := env.DB.Pool.Exec(ctx, "UPDATE snapshots SET export_state = $2 WHERE snapshot_id = $1",
		exporting, int16(ownsandv1.SnapshotExportState_SNAPSHOT_EXPORT_STATE_EXPORTING)); err != nil {
		t.Fatal(err)
	}

	// The export result transaction: it holds the snapshot row until it
	// commits the EXPORTED state.
	holder := holdFixtureLock(t, env.DB.Pool, "SELECT 1 FROM snapshots WHERE snapshot_id = $1 FOR UPDATE", exporting)
	done := startFixtureLockWorker(t, "RemoveDevice", func(ctx context.Context) error {
		return removeDeviceWithContext(ctx, org, dev.ID)
	})
	waitForBlockedFixtureQuery(t, env, deviceSnapshotLock, holder.Conn().PgConn().PID())
	lockCtx, cancel := context.WithTimeout(t.Context(), fixtureLockTimeout)
	defer cancel()
	if _, err := holder.Exec(lockCtx, "UPDATE snapshots SET export_state = $2 WHERE snapshot_id = $1",
		exporting, int16(ownsandv1.SnapshotExportState_SNAPSHOT_EXPORT_STATE_EXPORTED)); err != nil {
		t.Fatal(err)
	}
	finishFixtureLock(t, "commit", holder.Commit)
	if err := <-done; err != nil {
		requireNoDeadlock(t, "RemoveDevice", err)
		t.Fatalf("RemoveDevice failed: %v", err)
	}

	deviceID, export, found := snapshotRow(t, env, exporting)
	if !found {
		t.Fatal("the snapshot that finished exporting during the removal was deleted")
	}
	if deviceID != nil || export != ownsandv1.SnapshotExportState_SNAPSHOT_EXPORT_STATE_EXPORTED {
		t.Fatalf("snapshot device_id = %v, export state = %s, want no device and EXPORTED", deviceID, export)
	}
	if copies := copyDevices(t, env, exporting); len(copies) != 0 {
		t.Fatalf("exported snapshot keeps local copies on %v", copies)
	}
	if jobs := cleanupJobs(t, env); len(jobs) != 0 {
		t.Fatalf("clean-up jobs = %v, want none for a preserved snapshot", jobs)
	}
	if _, _, found := snapshotRow(t, env, local); found {
		t.Fatal("the local-only snapshot of the removed device was kept")
	}
	if r := readRemovalRecords(t, env, org.ID, dev.ID); r.removeAudits != 1 || r.removeEvents != 1 {
		t.Fatalf("removal records = %+v, want one audit event and one control event", r)
	}
}
