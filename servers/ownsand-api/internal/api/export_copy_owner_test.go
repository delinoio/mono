// SPDX-License-Identifier: FSL-1.1-ALv2

package api_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/servers/ownsand-api/internal/app"
	"github.com/delinoio/mono/servers/ownsand-api/internal/testenv"
)

// copyExportFixture is an exported snapshot whose original device A was
// removed after device B imported it, and whose verification then failed: the
// snapshot is READY and EXPORT_FAILED, and only the copy on B holds it.
type copyExportFixture struct {
	*exportVerifyFixture
	devB   *testenv.Device
	agentB *testenv.FakeAgent
}

func newCopyExportFixture(t *testing.T) *copyExportFixture {
	t.Helper()
	ctx := context.Background()
	ticks := make(chan time.Time)
	env := testenv.New(t, func(opts *app.Options) {
		opts.ExportVerifyTicks = ticks
		opts.Timing.ExportVerifyPoll = 0
	})
	org := env.NewOrg("alice")
	devA, _ := setupAgent(t, env, org, nil)
	snapID := exportedSnapshot(t, org)
	command, _ := exportColumns(t, env, snapID)
	prefix := attemptPrefixOf(org.ID, snapID, command)
	f := &exportVerifyFixture{env: env, org: org, snapID: snapID, ticks: ticks, prefix: prefix, part1: prefix + "1", part2: prefix + "2", exportedAt: env.Clock.Now()}

	// B imports the snapshot while its verification is pending.
	devB, agentB := setupAgent(t, env, org, nil)
	created, err := org.OwnerClient.Sandbox.CreateSandbox(ctx, connect.NewRequest(importCreateReq(org.ID, snapID, devB.ID)))
	if err != nil {
		t.Fatal(err)
	}
	waitState(t, org.OwnerClient, org.ID, created.Msg.GetSandbox().GetSandboxId(), ownsandv1.SandboxState_SANDBOX_STATE_RUNNING)
	if n := copyRowCount(t, env, snapID, devB.ID); n != 1 {
		t.Fatalf("copy rows of B = %d, want 1", n)
	}

	// Removing A detaches the exported original and keeps B's copy.
	if _, err := org.OwnerClient.Device.RemoveDevice(ctx, connect.NewRequest(&ownsandv1.RemoveDeviceRequest{OrganizationId: org.ID, DeviceId: devA.ID})); err != nil {
		t.Fatal(err)
	}
	var original *string
	if err := env.DB.Pool.QueryRow(ctx, "SELECT device_id::text FROM snapshots WHERE snapshot_id = $1", snapID).Scan(&original); err != nil {
		t.Fatal(err)
	}
	if original != nil {
		t.Fatalf("the original device of the snapshot = %s after its removal, want none", *original)
	}

	// The verification of the export fails: the snapshot stays READY on B.
	env.Objects.RemoveObject(f.part2)
	f.run(verifyDelay)
	f.wantFailed(t, "missing_part", f.part2)
	return &copyExportFixture{exportVerifyFixture: f, devB: devB, agentB: agentB}
}

// ownerDevice returns the export owner device of the snapshot row.
func (f *copyExportFixture) ownerDevice(t *testing.T) string {
	t.Helper()
	var owner string
	if err := f.env.DB.Pool.QueryRow(context.Background(), "SELECT COALESCE(export_device_id::text, '') FROM snapshots WHERE snapshot_id = $1", f.snapID).Scan(&owner); err != nil {
		t.Fatal(err)
	}
	return owner
}

// TestExportRetryRunsOnSurvivingCopy checks that an explicit retry of a
// failed export runs on an imported copy when the original device is gone:
// the copy's agent receives the one command and uploads, the attempt is
// owned by the copy's device, only that channel can sign upload URLs for it,
// and the retry verifies.
func TestExportRetryRunsOnSurvivingCopy(t *testing.T) {
	t.Parallel()
	f := newCopyExportFixture(t)
	ctx := context.Background()
	c := f.org.OwnerClient

	holdExports(f.agentB)
	if got := exportSnapshotRPC(t, c, f.org.ID, f.snapID); got != ownsandv1.SnapshotExportState_SNAPSHOT_EXPORT_STATE_EXPORTING {
		t.Fatalf("retry state = %v, want EXPORTING", got)
	}
	ids := waitExportCommands(t, f.agentB, 1)
	command, channel := exportColumns(t, f.env, f.snapID)
	if command != ids[0] || channel == "" {
		t.Fatalf("export columns = (%q, %q), want command %s and a channel", command, channel, ids[0])
	}
	if got := f.ownerDevice(t); got != f.devB.ID {
		t.Fatalf("export owner device = %q, want B (%s)", got, f.devB.ID)
	}

	// A repeat call dispatches nothing while B's channel owns the attempt.
	if got := exportSnapshotRPC(t, c, f.org.ID, f.snapID); got != ownsandv1.SnapshotExportState_SNAPSHOT_EXPORT_STATE_EXPORTING {
		t.Fatalf("repeat state = %v, want EXPORTING", got)
	}
	// The RPC returns once the hub queued a command, so wait for the fake
	// to process everything queued before the count is final.
	syncAgentChannel(f.agentB, 1)
	if got := exportCommandIDs(f.agentB); len(got) != 1 || got[0] != ids[0] {
		t.Fatalf("export commands on B = %v, want only %s", got, ids[0])
	}

	// Only the owning channel signs upload URLs: another device that is
	// connected gets none, and B gets URLs of the current attempt's prefix.
	_, agentC := setupAgent(t, f.env, f.org, nil)
	requestUploadURLs(agentC, f.snapID, "other-device")
	requireDenied(t, waitGrant(agentC, "other-device"))
	requestUploadURLs(f.agentB, f.snapID, "owner")
	grant := waitGrant(f.agentB, "owner")
	if grant.GetError() != nil || len(grant.GetPartUrls()) != 2 {
		t.Fatalf("grant for the owner = %v, want two URLs", grant)
	}
	attemptKey := attemptPrefixOf(f.org.ID, f.snapID, command)
	for _, u := range grant.GetPartUrls() {
		if !strings.Contains(u.GetUrl(), attemptKey) {
			t.Fatalf("URL %s does not address the current attempt prefix %s", u.GetUrl(), attemptKey)
		}
	}

	// B uploads the parts of the attempt and reports them.
	f.env.Objects.PutSized(attemptKey+"1", 1<<20)
	f.env.Objects.PutSized(attemptKey+"2", 1<<20)
	sendExportResult(f.agentB, command, partsFor(grant))
	waitExportState(t, c, f.org.ID, f.snapID, ownsandv1.SnapshotExportState_SNAPSHOT_EXPORT_STATE_EXPORTED)
	f.wantExported(t, false)
	f.run(verifyDelay)
	f.wantExported(t, true)
	_ = ctx
}

// exportErr runs ExportSnapshot and returns the error, which must be one.
func exportErr(t *testing.T, f *copyExportFixture) error {
	t.Helper()
	_, err := f.org.OwnerClient.Snapshot.ExportSnapshot(context.Background(), connect.NewRequest(&ownsandv1.ExportSnapshotRequest{OrganizationId: f.org.ID, SnapshotId: f.snapID}))
	if err == nil {
		t.Fatal("export succeeded, want an error")
	}
	return err
}

// TestExportRetryFailsWithoutAvailableCopy checks the controls: a copy
// whose agent has no live channel and a snapshot that no device holds both
// fail the retry without a claim, and the snapshot stays EXPORT_FAILED.
func TestExportRetryFailsWithoutAvailableCopy(t *testing.T) {
	t.Parallel()
	f := newCopyExportFixture(t)
	ctx := context.Background()

	previousOwner := f.ownerDevice(t)
	f.agentB.Close()
	testenv.Eventually(t, "the channel of B closed", func() bool { return f.env.App.Service.Hub.Live(f.devB.ID) == nil })
	if got := connect.CodeOf(exportErr(t, f)); got != connect.CodeUnavailable {
		t.Fatalf("code with an offline copy = %v, want unavailable", got)
	}
	if got := snapshotExportState(t, f.org.OwnerClient, f.org.ID, f.snapID); got != ownsandv1.SnapshotExportState_SNAPSHOT_EXPORT_STATE_EXPORT_FAILED {
		t.Fatalf("export state = %v, want EXPORT_FAILED", got)
	}
	if got := f.ownerDevice(t); got != previousOwner {
		t.Fatalf("export owner device = %q after the rejected retry, want the unchanged %q", got, previousOwner)
	}

	f.agentB.Connect()
	if _, err := f.env.DB.Pool.Exec(ctx, "DELETE FROM snapshot_copies WHERE snapshot_id = $1", f.snapID); err != nil {
		t.Fatal(err)
	}
	if got := connect.CodeOf(exportErr(t, f)); got != connect.CodeFailedPrecondition {
		t.Fatalf("code without a holder = %v, want failed precondition", got)
	}
	if got := exportCommandIDs(f.agentB); len(got) != 0 {
		t.Fatalf("export commands on B = %v, want none", got)
	}
}

// TestCopyExportFailsOnChannelReplacementAndRetries checks that the export
// that runs on a copy follows the owner channel rule of the original: the
// copy's report on a replacement channel fails the attempt with a clean-up
// job, the old channel's URL requests are denied, and a retry runs again on
// the copy.
func TestCopyExportFailsOnChannelReplacementAndRetries(t *testing.T) {
	t.Parallel()
	f := newCopyExportFixture(t)
	c := f.org.OwnerClient

	holdExports(f.agentB)
	exportSnapshotRPC(t, c, f.org.ID, f.snapID)
	first := waitExportCommands(t, f.agentB, 1)[0]

	reconnect(f.agentB)
	waitExportState(t, c, f.org.ID, f.snapID, ownsandv1.SnapshotExportState_SNAPSHOT_EXPORT_STATE_EXPORT_FAILED)
	f.env.App.Control.RunCleanupOnce(context.Background())
	if _, ok := cleanupJobs(t, f.env)[attemptPrefixOf(f.org.ID, f.snapID, first)]; !ok {
		t.Fatalf("no clean-up job for the abandoned attempt %s: %v", first, cleanupJobs(t, f.env))
	}
	f.wantLog(t, `"reason":"owner_channel_replaced"`)

	// The copy keeps its row, so the retry runs on it again and only the
	// new attempt's channel signs URLs.
	holdExports(f.agentB)
	exportSnapshotRPC(t, c, f.org.ID, f.snapID)
	waitExportCommands(t, f.agentB, 2)
	// Wait for everything queued by the retry, so a third command cannot be
	// in flight when the history is compared.
	syncAgentChannel(f.agentB, 1)
	ids := exportCommandIDs(f.agentB)
	if len(ids) != 2 || ids[0] != first || ids[1] == first {
		t.Fatalf("export commands on B = %v, want %s and one new attempt", ids, first)
	}
	requestUploadURLs(f.agentB, f.snapID, "second")
	if grant := waitGrant(f.agentB, "second"); grant.GetError() != nil {
		t.Fatalf("grant for the current attempt = %v", grant)
	}
}

// TestRemovingCopyDeviceFailsItsExport checks that removing the device that
// runs an export on a copy fails the attempt and records a clean-up job for
// its prefix, so the snapshot is not stuck EXPORTING without an owner. The
// device is the last holder of a detached snapshot whose export failed, so
// the removal also deletes the snapshot record.
func TestRemovingCopyDeviceFailsItsExport(t *testing.T) {
	t.Parallel()
	f := newCopyExportFixture(t)
	ctx := context.Background()
	c := f.org.OwnerClient

	holdExports(f.agentB)
	exportSnapshotRPC(t, c, f.org.ID, f.snapID)
	attempt := waitExportCommands(t, f.agentB, 1)[0]

	if _, err := c.Device.RemoveDevice(ctx, connect.NewRequest(&ownsandv1.RemoveDeviceRequest{OrganizationId: f.org.ID, DeviceId: f.devB.ID})); err != nil {
		t.Fatal(err)
	}
	if n := snapshotRowCount(t, f.env, f.snapID); n != 0 {
		t.Fatalf("snapshot rows after removing its last holder = %d, want 0", n)
	}
	if _, ok := cleanupJobs(t, f.env)[attemptPrefixOf(f.org.ID, f.snapID, attempt)]; !ok {
		t.Fatalf("no clean-up job for the attempt %s: %v", attempt, cleanupJobs(t, f.env))
	}
	f.wantLog(t, `"reason":"owner_device_removed"`)
	if got := connect.CodeOf(exportErr(t, f)); got != connect.CodeNotFound {
		t.Fatalf("retry code for the deleted snapshot = %v, want not found", got)
	}
}
