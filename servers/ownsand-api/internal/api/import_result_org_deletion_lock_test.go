// SPDX-License-Identifier: FSL-1.1-ALv2

package api_test

import (
	"context"
	"strings"
	"testing"

	"connectrpc.com/connect"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/servers/ownsand-api/internal/testenv"
)

// TestImportResultDuringOrganizationDeletionDoesNotDeadlock checks the lock
// order between an import result and an organization deletion that removes
// the source (snapshot-holding) device first. The deletion holds the
// snapshot row and then needs the importer's device row, while the result
// holds the importer's device row FOR UPDATE and needs the snapshot row. The
// deletion locks all device rows before any snapshot row, so the two
// serialize: the deletion succeeds and the result finds the device removed.
func TestImportResultDuringOrganizationDeletionDoesNotDeadlock(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	org := env.NewOrg("alice")
	snapID, devB, agentB := importFixture(t, env, org)
	importID := withholdImportResult(agentB)
	cmdID := startWithheldImport(t, org, snapID, devB.ID, agentB, importID)

	// Stall the deletion on the snapshot row of the source device, so it
	// holds the source device and, with the fix, every device row.
	holder := holdFixtureLock(t, env.DB.Pool, "SELECT 1 FROM snapshots WHERE snapshot_id = $1 FOR UPDATE", snapID)
	holderPID := holder.Conn().PgConn().PID()
	deleted, cancelDelete := startCancelableFixtureLockWorker(t, "organization deletion", func(ctx context.Context) error {
		_, err := org.OwnerClient.Organization.DeleteOrganization(ctx, connect.NewRequest(&ownsandv1.DeleteOrganizationRequest{OrganizationId: org.ID}))
		return err
	})
	waitForBlockedFixtureQuery(t, env, "SELECT % FROM snapshots WHERE device_id = $1%FOR UPDATE", holderPID)

	// The result arrives while the deletion is stalled. Both statements now
	// wait: the deletion on the holder, the result on the holder (before the
	// fix) or on the deletion's device row lock (with the fix).
	sendImportResult(agentB, cmdID)
	waitForDatabaseLockWaiters(t, env, 2)
	finishFixtureLock(t, "roll back", holder.Rollback)

	if err := awaitFixtureLockWorker(t, deleted, cancelDelete, "organization deletion"); err != nil {
		t.Fatalf("DeleteOrganization = %v, want success without a lock cycle", err)
	}
	// The deletion closes the importer's channel, so the result may be
	// dropped with it instead of logged; the deletion must not depend on it.
	for _, table := range []string{"organizations", "snapshots", "snapshot_copies"} {
		var n int
		query := "SELECT count(*) FROM " + table + " WHERE snapshot_id = $1"
		arg := any(snapID)
		if table == "organizations" {
			query, arg = "SELECT count(*) FROM organizations WHERE organization_id = $1", org.ID
		}
		if err := env.DB.Pool.QueryRow(t.Context(), query, arg).Scan(&n); err != nil {
			t.Fatal(err)
		}
		if n != 0 {
			t.Fatalf("%s rows after the deletion = %d, want 0", table, n)
		}
	}
	var live int
	if err := env.DB.Pool.QueryRow(t.Context(), "SELECT count(*) FROM devices WHERE organization_id = $1 AND state <> $2", org.ID, int16(ownsandv1.DeviceState_DEVICE_STATE_REMOVED)).Scan(&live); err != nil {
		t.Fatal(err)
	}
	if live != 0 {
		t.Fatalf("active devices after the deletion = %d, want 0", live)
	}
	if strings.Contains(env.Logs.String(), "40P01") || strings.Contains(env.Logs.String(), "deadlock detected") {
		t.Fatalf("a deadlock was logged:\n%s", env.Logs.String())
	}
}
