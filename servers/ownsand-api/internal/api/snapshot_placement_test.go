// SPDX-License-Identifier: FSL-1.1-ALv2

package api_test

import (
	"bytes"
	"context"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/servers/ownsand-api/internal/app"
	"github.com/delinoio/mono/servers/ownsand-api/internal/testenv"
)

func requirePlacementImport(t *testing.T, agent *testenv.FakeAgent, manifest []exportManifestPart) *ownsandv1.AgentCommand {
	t.Helper()
	command := agent.WaitFor("snapshot import", func(e *ownsandv1.AgentEnvelope) bool {
		return e.GetCommand().GetImportSnapshot() != nil
	}).GetCommand()
	parts := command.GetImportSnapshot().GetParts()
	if len(parts) != len(manifest) {
		t.Fatalf("received an import with %d parts, want %d", len(parts), len(manifest))
	}
	for i, part := range parts {
		want := manifest[i]
		if part.GetPartNumber() != want.PartNumber || part.GetSizeBytes() != want.SizeBytes || !bytes.Equal(part.GetSha256(), want.SHA256) {
			t.Fatalf("import part at index %d does not match the export manifest", i)
		}
	}
	return command
}

// requireSingleStatementSnapshotRead fails unless the blocked backend runs
// one statement that selects the export state and reads both the copy list
// and the manifest. The accepted outcomes of the placement race cannot tell a
// consistent read from separate reads of the export state and the manifest,
// so the test checks the statement text of the backend that waits on the
// lock.
func requireSingleStatementSnapshotRead(t *testing.T, env *testenv.Env, pid uint32) {
	t.Helper()
	var query string
	if err := env.DB.Pool.QueryRow(t.Context(),
		"SELECT query FROM pg_catalog.pg_stat_activity WHERE pid = $1 AND datname = current_database()",
		int32(pid)).Scan(&query); err != nil {
		t.Fatalf("read the statement of backend %d: %v", pid, err)
	}
	for _, want := range []string{"export_state", "snapshot_copies", "snapshot_parts"} {
		if !strings.Contains(query, want) {
			t.Fatalf("the blocked placement statement does not read %s, so the export state and the manifest may be read separately:\n%s", want, query)
		}
	}
}

func TestPlacementReadsSnapshotExportStateAndManifestTogether(t *testing.T) {
	t.Parallel()
	f := newExportVerifyFixture(t, func(o *app.Options) {
		o.Timing.OfflineSweep = time.Hour
	})
	ctx := t.Context()
	client := f.org.OwnerClient
	// Both imports stay unanswered for most of the test. Replace the
	// Timing.ImportWait deadline of the import flow with a context that
	// nothing expires, so a slow run cannot fail the first import through the
	// timeout path: that path ends in the same FAILED/CREATE_FAILED state as
	// the error result that the test injects below. The sandbox ID callback
	// only serves CreateSendWaiting, which this test does not observe.
	f.env.App.Service.UseManualImportExpiryForTest(func() string { return "" })
	manifest := f.manifest(t)
	if len(manifest) != 2 {
		t.Fatalf("fixture exported %d parts, want 2", len(manifest))
	}

	// Verify a normal import before the race and leave it in flight.
	startedDevice, startedAgent := setupAgent(t, f.env, f.org, nil)
	withholdImportResult(startedAgent)
	started, err := client.Sandbox.CreateSandbox(ctx, connect.NewRequest(importCreateReq(f.org.ID, f.snapID, startedDevice.ID)))
	if err != nil {
		t.Fatal(err)
	}
	startedCommand := requirePlacementImport(t, startedAgent, manifest)

	racingDevice, racingAgent := setupAgent(t, f.env, f.org, nil)
	withholdImportResult(racingAgent)
	// The old placement path reads export_state before reaching this table.
	// The verifier updates snapshots and snapshot_parts without this lock.
	holder := holdFixtureLock(t, f.env.DB.Pool, "LOCK TABLE snapshot_copies IN ACCESS EXCLUSIVE MODE")
	racing := startFixtureLockWorker(t, "CreateSandbox", func(ctx context.Context) error {
		_, err := client.Sandbox.CreateSandbox(ctx, connect.NewRequest(importCreateReq(f.org.ID, f.snapID, racingDevice.ID)))
		return err
	})
	blockedPID := waitForBlockedFixtureQuery(t, f.env, "SELECT %FROM snapshot_copies%", holder.Conn().PgConn().PID())
	requireSingleStatementSnapshotRead(t, f.env, blockedPID)
	f.env.Objects.RemoveObject(f.part2)
	// Make the export due without expiring the in-flight command.
	f.env.Clock.StepWall(verifyDelay)
	f.run(0)
	f.wantFailed(t, "missing_part", f.part2)
	finishFixtureLock(t, "release snapshot copies lock", holder.Rollback)

	// The statement can see either side of the verifier commit. If it sees
	// the earlier export, it must get that export's full manifest.
	err = <-racing
	wantReservations := 0
	switch testenv.Code(err) {
	case 0:
		requirePlacementImport(t, racingAgent, manifest)
		wantReservations = 1
		t.Log("racing placement sent the full manifest")
	case connect.CodeFailedPrecondition:
		t.Log("racing placement rejected the invalidated export")
	default:
		t.Fatalf("racing create: %v, want a complete import or failed_precondition", err)
	}
	_, err = client.Sandbox.CreateSandbox(ctx, connect.NewRequest(importCreateReq(f.org.ID, f.snapID, racingDevice.ID)))
	if testenv.Code(err) != connect.CodeFailedPrecondition {
		t.Fatalf("create after verification failed: %v, want failed_precondition", err)
	}

	var reservations int
	if err := f.env.DB.Pool.QueryRow(ctx, "SELECT count(*) FROM sandboxes WHERE device_id = $1", racingDevice.ID).Scan(&reservations); err != nil {
		t.Fatal(err)
	}
	if reservations != wantReservations {
		t.Fatalf("remote target has %d reservations, want %d", reservations, wantReservations)
	}

	grant := requestDownloadURLs(startedAgent, f.snapID, "invalidated-export")
	requireDenied(t, grant)
	sandboxID := started.Msg.GetSandbox().GetSandboxId()
	// The import must still be pending here, so the failure below comes only
	// from the error result of the agent.
	if pending := getSandbox(t, client, f.org.ID, sandboxID); pending.GetState() != ownsandv1.SandboxState_SANDBOX_STATE_CREATING {
		t.Fatalf("in-flight import is %v before the agent result, want CREATING", pending.GetState())
	}
	startedAgent.Send(&ownsandv1.AgentEnvelope{Message: &ownsandv1.AgentEnvelope_CommandResult{CommandResult: &ownsandv1.AgentCommandResult{
		CommandId: startedCommand.GetCommandId(), Error: grant.GetError(),
	}}})
	failed := waitState(t, client, f.org.ID, sandboxID, ownsandv1.SandboxState_SANDBOX_STATE_FAILED)
	if failed.GetEndReason() != ownsandv1.SandboxEndReason_SANDBOX_END_REASON_CREATE_FAILED {
		t.Fatalf("in-flight import ended with %v, want CREATE_FAILED", failed.GetEndReason())
	}
}

func TestPlacementWithEmptyExportManifestUsesLocalCopy(t *testing.T) {
	t.Parallel()
	f := newExportVerifyFixture(t)
	ctx := t.Context()
	client := f.org.OwnerClient
	local, localAgent := setupAgent(t, f.env, f.org, nil)
	localAgent.AddSnapshot(readySnapshotEntry(f.snapID))
	if got := reportAndWait(t, f.env, localAgent); got != 1 {
		t.Fatalf("recovered %d local copies, want 1", got)
	}

	// Model an exported row without any parts to exercise the remote
	// eligibility check independently of the export state.
	if _, err := f.env.DB.Pool.Exec(ctx, "DELETE FROM snapshot_parts WHERE snapshot_id = $1", f.snapID); err != nil {
		t.Fatal(err)
	}
	remote, _ := setupAgent(t, f.env, f.org, nil)
	if _, err := client.Sandbox.CreateSandbox(ctx, connect.NewRequest(importCreateReq(f.org.ID, f.snapID, remote.ID))); testenv.Code(err) != connect.CodeFailedPrecondition {
		t.Fatalf("remote create with empty manifest: %v, want failed_precondition", err)
	}
	created, err := client.Sandbox.CreateSandbox(ctx, connect.NewRequest(importCreateReq(f.org.ID, f.snapID, local.ID)))
	if err != nil {
		t.Fatal(err)
	}
	waitState(t, client, f.org.ID, created.Msg.GetSandbox().GetSandboxId(), ownsandv1.SandboxState_SANDBOX_STATE_RUNNING)
	for _, command := range localAgent.Commands() {
		if command.GetImportSnapshot() != nil {
			t.Fatal("placement tried to import a snapshot that the device holds")
		}
	}
}
