// SPDX-License-Identifier: FSL-1.1-ALv2

package api_test

import (
	"context"
	"testing"
	"time"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/servers/ownsand-api/internal/testenv"
)

// failParentExport marks the export of the snapshot as failed, as the export
// verification does when it rejects the uploaded data.
func failParentExport(t *testing.T, env *testenv.Env, snapID string) {
	t.Helper()
	if _, err := env.DB.Pool.Exec(context.Background(), "UPDATE snapshots SET export_state = $2 WHERE snapshot_id = $1",
		snapID, int16(ownsandv1.SnapshotExportState_SNAPSHOT_EXPORT_STATE_EXPORT_FAILED)); err != nil {
		t.Fatal(err)
	}
}

// TestLostImportResultRecoversCopyAfterExportFailed checks that a legitimate
// import whose result was lost still gets its copy recorded by the state
// report of the replacement channel after the export verification failed the
// parent snapshot (EXPORT_FAILED), and that a later DeleteSnapshot includes
// the importer in its cleanup fanout.
func TestLostImportResultRecoversCopyAfterExportFailed(t *testing.T) {
	t.Parallel()
	env := testenv.New(t, retryTiming(400*time.Millisecond, 20*time.Millisecond))
	org := env.NewOrg("alice")
	snapID, devB, agentB := importFixture(t, env, org)
	conn := env.App.Service.Hub.Get(devB.ID)
	if conn == nil {
		t.Fatal("the device has no channel")
	}
	importID := withholdImportResult(agentB)
	cmdID := startWithheldImport(t, org, snapID, devB.ID, agentB, importID)
	// The result application fails for good, so the copy row is never written.
	fault := importCopyFault(t, env)
	fault.on("23514", 1<<30)
	sendImportResult(agentB, cmdID)
	select {
	case <-conn.Done():
	case <-time.After(10 * time.Second):
		t.Fatal("the channel stayed open")
	}
	if n := copyRowCount(t, env, snapID, devB.ID); n != 0 {
		t.Fatalf("copy rows while the write failed = %d, want 0", n)
	}
	fault.off()
	failParentExport(t, env, snapID)

	reconnect(agentB)
	testenv.Eventually(t, "copy recovered", func() bool { return copyRowCount(t, env, snapID, devB.ID) == 1 })

	deleteSnapshotRPC(t, org, snapID)
	agentB.WaitFor("delete snapshot command", func(e *ownsandv1.AgentEnvelope) bool {
		return e.GetCommand().GetDeleteSnapshot().GetSnapshotId() == snapID
	})
	agentB.Eventually("local copy removed", func() bool { return !agentB.HasSnapshot(snapID) })
	if n := deleteSnapshotCommands(agentB, snapID); n != 1 {
		t.Fatalf("delete commands = %d, want 1", n)
	}
}

// TestUnimportedCopyOfExportFailedSnapshotIsNotRecorded checks that a device
// that never received an import of the snapshot cannot claim a copy of an
// EXPORT_FAILED snapshot by listing it.
func TestUnimportedCopyOfExportFailedSnapshotIsNotRecorded(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	org := env.NewOrg("alice")
	snapID, devB, agentB := importFixture(t, env, org)
	failParentExport(t, env, snapID)
	agentB.AddSnapshot(readySnapshotEntry(snapID))

	reconnect(agentB)
	agentB.WaitFor("stale copy clean-up or acknowledgement", func(e *ownsandv1.AgentEnvelope) bool { return e.GetConfiguration() != nil })
	time.Sleep(300 * time.Millisecond)
	if n := copyRowCount(t, env, snapID, devB.ID); n != 0 {
		t.Fatalf("copy rows for an unimported snapshot = %d, want 0", n)
	}
}
