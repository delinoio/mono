// SPDX-License-Identifier: FSL-1.1-ALv2

package api_test

import (
	"bytes"
	"context"
	"slices"
	"testing"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5"
	"google.golang.org/protobuf/proto"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/servers/ownsand-api/internal/testenv"
)

// observeMacOSImport returns the number of copy rows of a snapshot on a device
// and the macOS hardware models in the stored capabilities of the device, as
// committed reads see them. It reads on a dedicated connection with a bounded
// context: the schedule holds pooled connections (the stalled result and the
// waiting create), so a pooled read of a small pool would wait for them and
// could not end until an application timeout released them.
func observeMacOSImport(t *testing.T, env *testenv.Env, snapID, deviceID string) (int, [][]byte) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), fixtureLockTimeout)
	defer cancel()
	conn, err := pgx.ConnectConfig(ctx, env.DB.Pool.Config().ConnConfig)
	if err != nil {
		// Connection errors can contain credentials.
		t.Fatal("connect macOS import observer")
	}
	defer closeFixtureLockConn(t, conn)

	var copies int
	if err := conn.QueryRow(ctx, "SELECT count(*) FROM snapshot_copies WHERE snapshot_id = $1 AND device_id = $2", snapID, deviceID).Scan(&copies); err != nil {
		t.Fatal(err)
	}
	var raw []byte
	if err := conn.QueryRow(ctx, "SELECT capabilities FROM devices WHERE device_id = $1", deviceID).Scan(&raw); err != nil {
		t.Fatal(err)
	}
	caps := &ownsandv1.DeviceCapabilities{}
	if err := proto.Unmarshal(raw, caps); err != nil {
		t.Fatal(err)
	}
	return copies, caps.GetMacosHardwareModels()
}

// TestMacOSImportResultPublishesCopyAndModelTogether checks that a create
// that runs while an import result is applied sees the copy of the importing
// Mac and the hardware model that the import confirmed together, never the
// copy alone. The scheduler treats a device that holds the snapshot without
// the listed model as a permanent mismatch and checks that before the
// reservation of the machine identifier, so a copy that is visible without
// the model would turn the retryable `unavailable` of a reserved lineage into
// `failed_precondition`.
//
// The fixture stalls the import result after it holds the device row, so it
// is the transaction that the second create waits for. The create queues
// behind the result on the device row lock, as placement locks every device
// row of the organization first, and reads the device only after the result
// commits.
func TestMacOSImportResultPublishesCopyAndModelTogether(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	org := env.NewOrg("alice")
	c := org.OwnerClient
	devA, _ := macAgent(t, env, org, macModelA)
	snapID := exportedMacSnapshot(t, org, devA.ID)
	devB, agentB := macAgent(t, env, org) // reports no model
	importID := withholdImportResult(agentB)

	// The first create imports the snapshot on devB and reserves the machine
	// identifier of the snapshot from its creation.
	first, err := macSnapshotCreate(org, snapID, devB.ID)
	if err != nil {
		t.Fatalf("first create: %v", err)
	}
	cmdID := importID()
	agentB.AddSnapshot(readySnapshotEntry(snapID))

	// A transaction that inserted the copy row of devB and has not committed
	// yet stalls the result on its own copy insert, after the result locked
	// the device row.
	holder := holdFixtureLock(t, env.DB.Pool, "INSERT INTO snapshot_copies (snapshot_id, device_id) VALUES ($1, $2)", snapID, devB.ID)
	sendImportResult(agentB, cmdID)
	resultPID := waitForBlockedFixtureQuery(t, env, "INSERT INTO snapshot_copies%", holder.Conn().PgConn().PID())

	// The second create waits for the device row lock that the result holds.
	type outcome struct {
		sandbox *ownsandv1.Sandbox
		err     error
	}
	second, cancelSecond := startCancelableFixtureLockWorker(t, "second create", func(ctx context.Context) outcome {
		sb, err := macSnapshotCreateWithContext(ctx, org, snapID, devB.ID)
		return outcome{sb, err}
	})
	waitForBlockedFixtureQuery(t, env, "SELECT 1 FROM devices WHERE organization_id = $1 AND state <> $2 ORDER BY device_id FOR UPDATE", resultPID)

	// During the update: the create has no response, and neither the copy nor
	// the model is committed.
	select {
	case got := <-second:
		t.Fatalf("the second create returned during the import result update: %+v", got)
	default:
	}
	if n, models := observeMacOSImport(t, env, snapID, devB.ID); n != 0 || len(models) != 0 {
		t.Fatalf("committed state during the update = %d copy rows and models %q, want none", n, models)
	}

	// After the update commits, the create sees both and meets the reserved
	// lineage of the first sandbox: a retryable error, not a model mismatch.
	finishFixtureLock(t, "roll back", holder.Rollback)
	got := awaitFixtureLockWorker(t, second, cancelSecond, "second create")
	if got.err == nil {
		t.Fatalf("second create during the reservation = %v, want unavailable", got.sandbox.GetSandboxId())
	}
	if code := connect.CodeOf(got.err); code != connect.CodeUnavailable {
		t.Fatalf("second create code = %v (%v), want %v: the copy must not be visible without its model", code, got.err, connect.CodeUnavailable)
	}
	if n, models := observeMacOSImport(t, env, snapID, devB.ID); n != 1 || len(models) != 1 || !bytes.Equal(models[0], macModelA) {
		t.Fatalf("committed state after the update = %d copy rows and models %q, want 1 row and [%q]", n, models, macModelA)
	}

	// The first sandbox runs, and the lineage stays reserved while it runs.
	waitState(t, c, org.ID, first.GetSandboxId(), ownsandv1.SandboxState_SANDBOX_STATE_RUNNING)
	if sb, err := macSnapshotCreate(org, snapID, devB.ID); err == nil {
		t.Fatalf("create while the first sandbox runs = %v, want unavailable", sb.GetSandboxId())
	} else if code := connect.CodeOf(err); code != connect.CodeUnavailable {
		t.Fatalf("create while the first sandbox runs: code = %v (%v), want %v", code, err, connect.CodeUnavailable)
	}

	// After the first sandbox releases the lineage, the copy and the model
	// that the import confirmed let the next create reuse the copy.
	deleteSandboxAndWait(t, org, first.GetSandboxId())
	third, err := macSnapshotCreate(org, snapID, devB.ID)
	if err != nil {
		t.Fatalf("create after the lineage was released: %v", err)
	}
	waitState(t, c, org.ID, third.GetSandboxId(), ownsandv1.SandboxState_SANDBOX_STATE_RUNNING)
	defer deleteSandboxAndWait(t, org, third.GetSandboxId())
	if got := commandKinds(agentB); !slices.Equal(got, []string{"import", "create", "create"}) {
		t.Fatalf("commands on the importing device = %v, want [import create create]", got)
	}
}
