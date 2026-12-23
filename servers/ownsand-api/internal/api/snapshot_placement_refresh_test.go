// SPDX-License-Identifier: FSL-1.1-ALv2

package api_test

import (
	"context"
	"testing"

	"connectrpc.com/connect"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/servers/ownsand-api/internal/testenv"
)

// TestPlacementRefreshesSnapshotLocationAfterDeviceLock checks that a create
// from an exported snapshot places against the copy list that is committed
// once the device locks are free. A state report that reconciles the target
// device holds its device row while it detaches the original or an imported
// copy, so the placement view read before the wait is stale.
func TestPlacementRefreshesSnapshotLocationAfterDeviceLock(t *testing.T) {
	t.Parallel()
	const (
		originalCopy = "original"
		importedCopy = "imported"
	)
	for _, tc := range []struct {
		name string
		// kind is the copy that the target device holds before the report.
		kind string
		// detach reports whether the gated report removes that copy.
		detach bool
	}{
		{name: "detached imported copy is imported again", kind: importedCopy, detach: true},
		{name: "detached original copy is imported again", kind: originalCopy, detach: true},
		{name: "kept imported copy is used directly", kind: importedCopy},
		{name: "kept original copy is used directly", kind: originalCopy},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newExportVerifyFixture(t)
			ctx := t.Context()
			client := f.org.OwnerClient
			manifest := f.manifest(t)
			target, agent := setupAgent(t, f.env, f.org, nil)
			pool := f.env.DB.Pool
			var detachSQL string
			switch tc.kind {
			case importedCopy:
				agent.AddSnapshot(readySnapshotEntry(f.snapID))
				if got := reportAndWait(t, f.env, agent); got != 1 {
					t.Fatalf("recovered %d local copies, want 1", got)
				}
				detachSQL = "DELETE FROM snapshot_copies WHERE snapshot_id = $1 AND device_id = $2"
			case originalCopy:
				if _, err := pool.Exec(ctx, "UPDATE snapshots SET device_id = $2 WHERE snapshot_id = $1", f.snapID, target.ID); err != nil {
					t.Fatal(err)
				}
				detachSQL = "UPDATE snapshots SET device_id = NULL WHERE snapshot_id = $1 AND device_id = $2"
			}

			// The holder stands for the state report: it owns the device row
			// and has uncommitted changes while CreateSandbox waits.
			holder := holdFixtureLock(t, pool, "SELECT 1 FROM devices WHERE device_id = $1 FOR UPDATE", target.ID)
			racing := startFixtureLockWorker(t, "CreateSandbox", func(ctx context.Context) error {
				_, err := client.Sandbox.CreateSandbox(ctx, connect.NewRequest(importCreateReq(f.org.ID, f.snapID, target.ID)))
				return err
			})
			waitForBlockedFixtureQuery(t, f.env, placementDeviceLock, holder.Conn().PgConn().PID())
			if tc.detach {
				if _, err := holder.Exec(ctx, detachSQL, f.snapID, target.ID); err != nil {
					t.Fatal(err)
				}
			}
			finishFixtureLock(t, "commit the reconciliation", func(ctx context.Context) error { return holder.Commit(ctx) })
			if err := <-racing; err != nil {
				t.Fatalf("create: %v", err)
			}

			// The create command is the last placement step in both branches, so
			// wait for it before the command list is read: a list read earlier
			// could miss a create that follows the import.
			createAfterPlacement := func() {
				agent.WaitForT(t, "create command", func(e *ownsandv1.AgentEnvelope) bool { return e.GetCommand().GetCreateSandbox() != nil })
			}
			if tc.detach {
				requirePlacementImport(t, agent, manifest)
				createAfterPlacement()
				importIndex, createIndex := -1, -1
				for i, c := range agent.Commands() {
					switch {
					case c.GetImportSnapshot() != nil && importIndex < 0:
						importIndex = i
					case c.GetCreateSandbox() != nil && createIndex < 0:
						createIndex = i
					}
				}
				if importIndex < 0 || createIndex < importIndex {
					t.Fatalf("command order import=%d create=%d, want the create after the import", importIndex, createIndex)
				}
				return
			}
			createAfterPlacement()
			if hasImportCommand(agent, f.snapID) {
				t.Fatal("placement imported a snapshot that the device still holds")
			}
		})
	}
}

// TestPlacementRefreshReadsOneCommittedSourceAfterDeviceLock checks that a
// create from an exported snapshot takes the export state, the manifest and
// the copy list from one committed read once the device locks are free. The
// verifier fails an export and deletes its manifest in one commit, and a state
// report that reconciles the target device can detach its copy in the same
// window, so the placement must not combine the old export state or manifest
// with the new copy list. The valid-source control keeps the export and
// detaches the copy: the placement imports the full manifest.
func TestPlacementRefreshReadsOneCommittedSourceAfterDeviceLock(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		// invalidate reports whether the gated commit fails the export and
		// deletes its manifest.
		invalidate bool
		// detach reports whether the gated commit removes the target's copy.
		detach bool
		// wantImport reports whether the placement imports the snapshot.
		wantImport bool
		// wantCode is the code of the create (zero for success).
		wantCode connect.Code
	}{
		{name: "invalidated export and detached copy find no source", invalidate: true, detach: true, wantCode: connect.CodeFailedPrecondition},
		{name: "invalidated export keeps the local copy", invalidate: true},
		{name: "valid export imports after the copy is detached", detach: true, wantImport: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newExportVerifyFixture(t)
			ctx := t.Context()
			client := f.org.OwnerClient
			manifest := f.manifest(t)
			target, agent := setupAgent(t, f.env, f.org, nil)
			pool := f.env.DB.Pool
			agent.AddSnapshot(readySnapshotEntry(f.snapID))
			if got := reportAndWait(t, f.env, agent); got != 1 {
				t.Fatalf("recovered %d local copies, want 1", got)
			}

			holder := holdFixtureLock(t, pool, "SELECT 1 FROM devices WHERE device_id = $1 FOR UPDATE", target.ID)
			racing := startFixtureLockWorker(t, "CreateSandbox", func(ctx context.Context) error {
				_, err := client.Sandbox.CreateSandbox(ctx, connect.NewRequest(importCreateReq(f.org.ID, f.snapID, target.ID)))
				return err
			})
			// CreateSandbox has read the source and waits for the device lock.
			waitForBlockedFixtureQuery(t, f.env, placementDeviceLock, holder.Conn().PgConn().PID())
			if tc.invalidate {
				if _, err := holder.Exec(ctx, "UPDATE snapshots SET export_state = $2 WHERE snapshot_id = $1", f.snapID,
					int16(ownsandv1.SnapshotExportState_SNAPSHOT_EXPORT_STATE_EXPORT_FAILED)); err != nil {
					t.Fatal(err)
				}
				if _, err := holder.Exec(ctx, "DELETE FROM snapshot_parts WHERE snapshot_id = $1", f.snapID); err != nil {
					t.Fatal(err)
				}
			}
			if tc.detach {
				if _, err := holder.Exec(ctx, "DELETE FROM snapshot_copies WHERE snapshot_id = $1 AND device_id = $2", f.snapID, target.ID); err != nil {
					t.Fatal(err)
				}
			}
			finishFixtureLock(t, "commit the reconciliation", func(ctx context.Context) error { return holder.Commit(ctx) })

			err := <-racing
			if got := testenv.Code(err); got != tc.wantCode {
				t.Fatalf("create: %v (code %v), want code %v", err, got, tc.wantCode)
			}
			if tc.wantImport {
				requirePlacementImport(t, agent, manifest)
				return
			}
			// The create command is the last placement step, so wait for it
			// before the command list is read: an import that follows a
			// create the test has not observed yet would otherwise be missed.
			if tc.wantCode == 0 {
				agent.WaitForT(t, "create command", func(e *ownsandv1.AgentEnvelope) bool { return e.GetCommand().GetCreateSandbox() != nil })
			}
			if hasImportCommand(agent, f.snapID) {
				t.Fatal("placement queued an import from a manifest that is no longer committed")
			}
			var reservations int
			if err := pool.QueryRow(ctx, "SELECT count(*) FROM sandboxes WHERE device_id = $1", target.ID).Scan(&reservations); err != nil {
				t.Fatal(err)
			}
			wantReservations := 0
			if tc.wantCode == 0 {
				wantReservations = 1
			}
			if reservations != wantReservations {
				t.Fatalf("target has %d reservations, want %d", reservations, wantReservations)
			}
		})
	}
}
