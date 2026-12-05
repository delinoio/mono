// SPDX-License-Identifier: FSL-1.1-ALv2

package api_test

import (
	"context"
	"testing"

	"connectrpc.com/connect"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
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
