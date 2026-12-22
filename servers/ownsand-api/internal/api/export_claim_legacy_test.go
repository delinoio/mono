// SPDX-License-Identifier: FSL-1.1-ALv2

package api_test

import (
	"context"
	"testing"

	"connectrpc.com/connect"

	"github.com/delinoio/mono/go/uuidv7"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/servers/ownsand-api/internal/testenv"
)

// legacyExportClaim is the claim statement of the application release that
// predates the export owner device (git revision
// 879995018933d7bb6651e215c2024e9c872b5d0b): it sets the command and the
// channel of the attempt and leaves export_device_id alone.
const legacyExportClaim = `UPDATE snapshots SET export_state = $2, export_part_size_bytes = $3, export_command_id = $4, export_channel_id = $5
	WHERE snapshot_id = $1`

// newUUID returns a new UUID v7 string.
func newUUID(t *testing.T) string {
	t.Helper()
	id, err := uuidv7.NewString()
	if err != nil {
		t.Fatal(err)
	}
	return id
}

// TestLegacyExportClaimRecoversAfterReupgrade checks the recovery of an
// export after an application rollback and a re-upgrade. A failed attempt
// ran on the imported copy's device B. The previous release then claims a new
// attempt on A, which holds the original, and leaves B as the owner device in
// an unguarded schema. After the control plane restarts and A reports on a
// new channel, the abandoned attempt fails and an export request dispatches a
// new command to A, although B cannot reconnect.
func TestLegacyExportClaimRecoversAfterReupgrade(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	env := testenv.New(t)
	org := env.NewOrg("alice")
	devA, agentA := setupAgent(t, env, org, nil)
	snapID := exportedSnapshot(t, org)
	devB, agentB := setupAgent(t, env, org, nil)
	created, err := org.OwnerClient.Sandbox.CreateSandbox(ctx, connect.NewRequest(importCreateReq(org.ID, snapID, devB.ID)))
	if err != nil {
		t.Fatal(err)
	}
	waitState(t, org.OwnerClient, org.ID, created.Msg.GetSandbox().GetSandboxId(), ownsandv1.SandboxState_SANDBOX_STATE_RUNNING)

	// The failed attempt of the current release ran on B. It is not live
	// anymore: B never reconnects in this test.
	failedCommand, failedChannel := newUUID(t), newUUID(t)
	if _, err := env.DB.Pool.Exec(ctx, `UPDATE snapshots SET export_state = $2, export_command_id = $3, export_channel_id = $4, export_device_id = $5, export_owner_command_id = $3
		WHERE snapshot_id = $1`, snapID, int16(ownsandv1.SnapshotExportState_SNAPSHOT_EXPORT_STATE_EXPORT_FAILED), failedCommand, failedChannel, devB.ID); err != nil {
		t.Fatal(err)
	}
	agentB.Close()
	testenv.Eventually(t, "the channel of B closed", func() bool { return env.App.Service.Hub.Live(devB.ID) == nil })

	// The previous release claims the export on A.
	liveA := env.App.Service.Hub.Live(devA.ID)
	if liveA == nil {
		t.Fatal("A has no live channel")
	}
	legacyCommand := newUUID(t)
	if _, err := env.DB.Pool.Exec(ctx, legacyExportClaim, snapID, int16(ownsandv1.SnapshotExportState_SNAPSHOT_EXPORT_STATE_EXPORTING), int64(1<<20), legacyCommand, liveA.ID); err != nil {
		t.Fatal(err)
	}
	var owner string
	if err := env.DB.Pool.QueryRow(ctx, "SELECT COALESCE(export_device_id::text, '') FROM snapshots WHERE snapshot_id = $1", snapID).Scan(&owner); err != nil {
		t.Fatal(err)
	}
	if owner != devA.ID {
		t.Fatalf("export owner device after the legacy claim = %q, want A (%s)", owner, devA.ID)
	}

	// The re-upgraded control plane starts while the legacy attempt is open.
	// A's fresh report fails the abandoned attempt: the owner is A and the
	// report comes on another channel.
	holdExports(agentA)
	reconnect(agentA)
	waitExportState(t, org.OwnerClient, org.ID, snapID, ownsandv1.SnapshotExportState_SNAPSHOT_EXPORT_STATE_EXPORT_FAILED)

	before := len(exportCommandIDs(agentA))
	if got := exportSnapshotRPC(t, org.OwnerClient, org.ID, snapID); got != ownsandv1.SnapshotExportState_SNAPSHOT_EXPORT_STATE_EXPORTING {
		t.Fatalf("export state after the new request = %v, want EXPORTING", got)
	}
	ids := waitExportCommands(t, agentA, before+1)
	command, channel := exportColumns(t, env, snapID)
	if command != ids[len(ids)-1] || command == legacyCommand || channel == liveA.ID {
		t.Fatalf("export columns = (%q, %q), want the new command %s on the replacement channel", command, channel, ids[len(ids)-1])
	}
}

// TestCurrentExportClaimKeepsCopyOwner is the control of the test above: the
// claim of the current release on the surviving copy B keeps B as the owner
// device, and the attempt records the marker that tells the database guard
// that the owner was assigned.
func TestCurrentExportClaimKeepsCopyOwner(t *testing.T) {
	t.Parallel()
	f := newCopyExportFixture(t)
	holdExports(f.agentB)
	exportSnapshotRPC(t, f.org.OwnerClient, f.org.ID, f.snapID)
	command := waitExportCommands(t, f.agentB, 1)[0]
	if got := f.ownerDevice(t); got != f.devB.ID {
		t.Fatalf("export owner device = %q, want B (%s)", got, f.devB.ID)
	}
	var marker string
	if err := f.env.DB.Pool.QueryRow(context.Background(), "SELECT COALESCE(export_owner_command_id::text, '') FROM snapshots WHERE snapshot_id = $1", f.snapID).Scan(&marker); err != nil {
		t.Fatal(err)
	}
	if marker != command {
		t.Fatalf("owner marker = %q, want the command %s", marker, command)
	}
}

// unmarkedExportClaim is the claim statement of the application release from
// between the export owner device and its marker (git revision
// 926b757925982739003b2c3b2812e89c3ad58730): it assigns the owner device in
// the claim and writes no marker.
const unmarkedExportClaim = `UPDATE snapshots SET export_state = $2, export_part_size_bytes = $3, export_command_id = $4, export_channel_id = $5, export_device_id = $6
	WHERE snapshot_id = $1`

// claimReselectedCopy fails an attempt on the copy B and retries it on B's
// live channel with unmarkedExportClaim, which claims the given command. The
// original device A was detached before.
func claimReselectedCopy(t *testing.T, f *copyExportFixture, command string) {
	t.Helper()
	ctx := context.Background()
	// The failed attempt of the current release ran on B: B is the previous
	// owner.
	failed, failedChannel := newUUID(t), newUUID(t)
	if _, err := f.env.DB.Pool.Exec(ctx, `UPDATE snapshots SET export_command_id = $2, export_channel_id = $3, export_device_id = $4, export_owner_command_id = $2
		WHERE snapshot_id = $1`, f.snapID, failed, failedChannel, f.devB.ID); err != nil {
		t.Fatal(err)
	}
	liveB := f.env.App.Service.Hub.Live(f.devB.ID)
	if liveB == nil {
		t.Fatal("B has no live channel")
	}
	if _, err := f.env.DB.Pool.Exec(ctx, unmarkedExportClaim, f.snapID, int16(ownsandv1.SnapshotExportState_SNAPSHOT_EXPORT_STATE_EXPORTING), int64(1<<20), command, liveB.ID, f.devB.ID); err != nil {
		t.Fatal(err)
	}
	if got := f.ownerDevice(t); got != f.devB.ID {
		t.Fatalf("export owner device after the unmarked claim = %q, want B (%s)", got, f.devB.ID)
	}
}

// TestUnmarkedExportClaimKeepsReselectedCopyOwner checks a retry by such a
// release on the copy B that already ran the failed attempt, after the
// original was detached. B stays the owner, so B's channel gets upload URLs
// and its result completes the export.
func TestUnmarkedExportClaimKeepsReselectedCopyOwner(t *testing.T) {
	t.Parallel()
	f := newCopyExportFixture(t)
	// The server applies a result only for a command that it sent, so B gets
	// the command from a real request before the claim statement repeats it.
	holdExports(f.agentB)
	exportSnapshotRPC(t, f.org.OwnerClient, f.org.ID, f.snapID)
	command := waitExportCommands(t, f.agentB, 1)[0]
	claimReselectedCopy(t, f, command)

	requestUploadURLs(f.agentB, f.snapID, "reselected-owner")
	grant := waitGrant(f.agentB, "reselected-owner")
	if grant.GetError() != nil || len(grant.GetPartUrls()) != 2 {
		t.Fatalf("grant for the reselected owner = %v, want two upload URLs", grant)
	}
	attemptKey := attemptPrefixOf(f.org.ID, f.snapID, command)
	f.env.Objects.PutSized(attemptKey+"1", 1<<20)
	f.env.Objects.PutSized(attemptKey+"2", 1<<20)
	sendExportResult(f.agentB, command, partsFor(grant))
	waitExportState(t, f.org.OwnerClient, f.org.ID, f.snapID, ownsandv1.SnapshotExportState_SNAPSHOT_EXPORT_STATE_EXPORTED)
}

// TestReplacementReportRetiresUnmarkedExportClaim checks that the attempt of
// that claim is not left EXPORTING when its result is lost: the report of a
// replacement channel of B fails it, and a new request runs on B.
func TestReplacementReportRetiresUnmarkedExportClaim(t *testing.T) {
	t.Parallel()
	f := newCopyExportFixture(t)
	command := newUUID(t)
	claimReselectedCopy(t, f, command)
	_, channel := exportColumns(t, f.env, f.snapID)

	holdExports(f.agentB)
	reconnect(f.agentB)
	waitExportState(t, f.org.OwnerClient, f.org.ID, f.snapID, ownsandv1.SnapshotExportState_SNAPSHOT_EXPORT_STATE_EXPORT_FAILED)

	before := len(exportCommandIDs(f.agentB))
	if got := exportSnapshotRPC(t, f.org.OwnerClient, f.org.ID, f.snapID); got != ownsandv1.SnapshotExportState_SNAPSHOT_EXPORT_STATE_EXPORTING {
		t.Fatalf("export state after the new request = %v, want EXPORTING", got)
	}
	ids := waitExportCommands(t, f.agentB, before+1)
	newCommand, newChannel := exportColumns(t, f.env, f.snapID)
	if newCommand != ids[len(ids)-1] || newCommand == command || newChannel == channel {
		t.Fatalf("export columns = (%q, %q), want the new command %s on the replacement channel", newCommand, newChannel, ids[len(ids)-1])
	}
	if got := f.ownerDevice(t); got != f.devB.ID {
		t.Fatalf("export owner device of the new attempt = %q, want B (%s)", got, f.devB.ID)
	}
}
