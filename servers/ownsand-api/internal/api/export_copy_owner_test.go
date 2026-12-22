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
	devA   *testenv.Device
	agentA *testenv.FakeAgent
	devB   *testenv.Device
	agentB *testenv.FakeAgent
	// localOnly is a READY snapshot that only A holds (no export, no copy).
	// It is set only when the original device A is kept.
	localOnly string
}

func newCopyExportFixture(t *testing.T) *copyExportFixture {
	t.Helper()
	return newCopyExportFixtureWith(t, false)
}

// newCopyExportFixtureWith builds the copy export fixture. With keepOriginal
// the original device A is not removed: it stays the original of the snapshot
// (and a template references the snapshot) when the verification fails, so
// the caller decides how A is lost afterwards.
func newCopyExportFixtureWith(t *testing.T, keepOriginal bool) *copyExportFixture {
	t.Helper()
	ctx := context.Background()
	ticks := make(chan time.Time)
	env := testenv.New(t, func(opts *app.Options) {
		opts.ExportVerifyTicks = ticks
		opts.Timing.ExportVerifyPoll = 0
	})
	org := env.NewOrg("alice")
	devA, agentA := setupAgent(t, env, org, nil)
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

	localOnly := ""
	if keepOriginal {
		// A keeps the original. A template references the snapshot, and a
		// second snapshot exists only on A.
		if _, err := org.OwnerClient.Snapshot.CreateTemplate(ctx, connect.NewRequest(&ownsandv1.CreateTemplateRequest{OrganizationId: org.ID, SnapshotId: snapID, Name: "base"})); err != nil {
			t.Fatal(err)
		}
		placement := devA.ID
		request := createReq(org.ID)
		request.Placement = &ownsandv1.Placement{DeviceId: &placement}
		sandbox, err := org.OwnerClient.Sandbox.CreateSandbox(ctx, connect.NewRequest(request))
		if err != nil {
			t.Fatal(err)
		}
		waitState(t, org.OwnerClient, org.ID, sandbox.Msg.GetSandbox().GetSandboxId(), ownsandv1.SandboxState_SANDBOX_STATE_RUNNING)
		localOnly = plainSnapshot(t, org, sandbox.Msg.GetSandbox().GetSandboxId())
	} else {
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
	}

	// The verification of the export fails: the snapshot stays READY on B.
	env.Objects.RemoveObject(f.part2)
	f.run(verifyDelay)
	f.wantFailed(t, "missing_part", f.part2)
	return &copyExportFixture{exportVerifyFixture: f, devA: devA, agentA: agentA, devB: devB, agentB: agentB, localOnly: localOnly}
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
	// A command that the rejected retry queued can still be in flight when
	// the RPC returns, so wait for the fake to receive everything queued
	// before the history is read.
	syncAgentChannel(f.agentB, 1)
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

// completeCopyExport lets B finish the retry that it owns: it signs URLs for
// the current attempt, uploads the parts, reports them and waits for EXPORTED
// and then for the verification.
func (f *copyExportFixture) completeCopyExport(t *testing.T, attempt string) {
	t.Helper()
	requestUploadURLs(f.agentB, f.snapID, "complete")
	grant := waitGrant(f.agentB, "complete")
	if grant.GetError() != nil || len(grant.GetPartUrls()) != 2 {
		t.Fatalf("grant for the owner = %v, want two URLs", grant)
	}
	prefix := attemptPrefixOf(f.org.ID, f.snapID, attempt)
	f.env.Objects.PutSized(prefix+"1", 1<<20)
	f.env.Objects.PutSized(prefix+"2", 1<<20)
	sendExportResult(f.agentB, attempt, partsFor(grant))
	waitExportState(t, f.org.OwnerClient, f.org.ID, f.snapID, ownsandv1.SnapshotExportState_SNAPSHOT_EXPORT_STATE_EXPORTED)
	f.run(verifyDelay)
	f.wantExported(t, true)
}

// TestSurvivingCopyExportSurvivesOriginalLoss checks that losing the original
// device A does not delete a snapshot while the retry of its failed export
// runs on B's imported copy. The verification fails while A is still the
// original, A goes offline and B owns the retry. A is then lost either when
// it reports an inventory that omits the snapshot or when an administrator
// removes it. In both cases the snapshot, its template, B's copy row and the
// active export (owner B) stay, the missing original is detached, nothing is
// queued for clean-up and B's result completes the retry. A snapshot that
// only A holds follows the existing rule and is deleted without clean-up.
func TestSurvivingCopyExportSurvivesOriginalLoss(t *testing.T) {
	t.Parallel()
	for _, loss := range []string{"inventory omission", "device removal"} {
		t.Run(loss, func(t *testing.T) {
			t.Parallel()
			f := newCopyExportFixtureWith(t, true)
			ctx := context.Background()
			c := f.org.OwnerClient

			f.agentA.Close()
			testenv.Eventually(t, "the channel of A closed", func() bool { return f.env.App.Service.Hub.Live(f.devA.ID) == nil })
			holdExports(f.agentB)
			if got := exportSnapshotRPC(t, c, f.org.ID, f.snapID); got != ownsandv1.SnapshotExportState_SNAPSHOT_EXPORT_STATE_EXPORTING {
				t.Fatalf("retry state = %v, want EXPORTING", got)
			}
			attempt := waitExportCommands(t, f.agentB, 1)[0]
			var original *string
			if err := f.env.DB.Pool.QueryRow(ctx, "SELECT device_id::text FROM snapshots WHERE snapshot_id = $1", f.snapID).Scan(&original); err != nil {
				t.Fatal(err)
			}
			if original == nil || *original != f.devA.ID || f.ownerDevice(t) != f.devB.ID {
				t.Fatalf("original = %v, export owner = %q, want A (%s) and B (%s)", original, f.ownerDevice(t), f.devA.ID, f.devB.ID)
			}
			jobsBefore := cleanupJobs(t, f.env)

			switch loss {
			case "inventory omission":
				// A reconnects and reports neither snapshot.
				f.agentA.ForgetSnapshot(f.snapID)
				f.agentA.ForgetSnapshot(f.localOnly)
				before := len(stateReportLogs(t, f.env, f.devA.ID))
				f.agentA.Connect()
				testenv.Eventually(t, "state report of A applied", func() bool { return len(stateReportLogs(t, f.env, f.devA.ID)) > before })
			case "device removal":
				if err := removeDevice(f.org, f.devA.ID); err != nil {
					t.Fatal(err)
				}
			}

			if n := snapshotRowCount(t, f.env, f.snapID); n != 1 {
				t.Fatalf("snapshot rows after losing the original = %d, want 1", n)
			}
			original = nil
			if err := f.env.DB.Pool.QueryRow(ctx, "SELECT device_id::text FROM snapshots WHERE snapshot_id = $1", f.snapID).Scan(&original); err != nil {
				t.Fatal(err)
			}
			if original != nil {
				t.Fatalf("original device = %s after it was lost, want none", *original)
			}
			if got := snapshotExportState(t, c, f.org.ID, f.snapID); got != ownsandv1.SnapshotExportState_SNAPSHOT_EXPORT_STATE_EXPORTING {
				t.Fatalf("export state = %v, want the active EXPORTING", got)
			}
			if got := f.ownerDevice(t); got != f.devB.ID {
				t.Fatalf("export owner device = %q, want B (%s)", got, f.devB.ID)
			}
			if command, _ := exportColumns(t, f.env, f.snapID); command != attempt {
				t.Fatalf("export command = %q, want the unchanged attempt %q", command, attempt)
			}
			if n := copyRowCount(t, f.env, f.snapID, f.devB.ID); n != 1 {
				t.Fatalf("copy rows of B = %d, want 1", n)
			}
			var templates int
			if err := f.env.DB.Pool.QueryRow(ctx, "SELECT count(*) FROM templates WHERE snapshot_id = $1", f.snapID).Scan(&templates); err != nil {
				t.Fatal(err)
			}
			if templates != 1 {
				t.Fatalf("templates = %d, want 1", templates)
			}
			// The snapshot that only A held follows the existing rule.
			if n := snapshotRowCount(t, f.env, f.localOnly); n != 0 {
				t.Fatalf("snapshot rows of the snapshot that only A held = %d, want 0", n)
			}
			jobsAfter := cleanupJobs(t, f.env)
			if len(jobsAfter) != len(jobsBefore) {
				t.Fatalf("clean-up jobs = %v, want the unchanged %v", jobsAfter, jobsBefore)
			}
			for prefix := range jobsAfter {
				if _, ok := jobsBefore[prefix]; !ok {
					t.Fatalf("new clean-up job %s after losing the original", prefix)
				}
			}
			syncAgentChannel(f.agentB, 1)
			if n := deleteSnapshotCommands(f.agentB, f.snapID); n != 0 {
				t.Fatalf("delete commands for B = %d, want 0", n)
			}

			f.completeCopyExport(t, attempt)
		})
	}
}

// TestRemovingDeviceFailsExportOfLegacyOwner checks the device removal rule
// for an active export whose row has no owner device (export_device_id is
// NULL, as a claim by a release from before the column leaves it), where the
// device that holds the original owns the export. Removing that device fails
// the attempt (owner_device_removed) with a clean-up job although B's imported
// copy keeps the snapshot, and the retry then runs on B. The controls keep the
// export: an explicit owner on another device whose original is removed, and
// the removal of an unrelated device.
func TestRemovingDeviceFailsExportOfLegacyOwner(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		// owner is the export_device_id to write: "" is NULL, "A" and "B"
		// name the original's device and the copy's device.
		owner string
		// remove names the device to remove: "A" (the original) or "C".
		remove string
		// failed is whether the removal must fail the active export.
		failed bool
	}{
		{name: "legacy owner removed", owner: "", remove: "A", failed: true},
		{name: "explicit copy owner, original removed", owner: "B", remove: "A", failed: false},
		{name: "legacy owner, unrelated device removed", owner: "", remove: "C", failed: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newCopyExportFixtureWith(t, true)
			ctx := context.Background()
			c := f.org.OwnerClient
			devC, _ := setupAgent(t, f.env, f.org, nil)

			// The retry runs on the original's device A, which stays online.
			// A also received the command of the first export, so the retry
			// is the command after the ones it has.
			earlier := len(exportCommandIDs(f.agentA))
			holdExports(f.agentA)
			if got := exportSnapshotRPC(t, c, f.org.ID, f.snapID); got != ownsandv1.SnapshotExportState_SNAPSHOT_EXPORT_STATE_EXPORTING {
				t.Fatalf("retry state = %v, want EXPORTING", got)
			}
			attempt := waitExportCommands(t, f.agentA, earlier+1)[earlier]
			if current, _ := exportColumns(t, f.env, f.snapID); current != attempt {
				t.Fatalf("export command on the row = %q, want the retry %q", current, attempt)
			}
			if got := f.ownerDevice(t); got != f.devA.ID {
				t.Fatalf("export owner device = %q, want A (%s)", got, f.devA.ID)
			}
			// Rewrite the owner column only: the claim guard of migration 0026
			// acts on a changed command or channel, which this update leaves.
			var owner any
			switch tc.owner {
			case "A":
				owner = f.devA.ID
			case "B":
				owner = f.devB.ID
			}
			if _, err := f.env.DB.Pool.Exec(ctx, "UPDATE snapshots SET export_device_id = $2 WHERE snapshot_id = $1", f.snapID, owner); err != nil {
				t.Fatal(err)
			}
			jobsBefore := cleanupJobs(t, f.env)

			removed := f.devA.ID
			if tc.remove == "C" {
				removed = devC.ID
			}
			if err := removeDevice(f.org, removed); err != nil {
				t.Fatal(err)
			}

			// B's copy keeps the snapshot in every case.
			if n := snapshotRowCount(t, f.env, f.snapID); n != 1 {
				t.Fatalf("snapshot rows after the removal = %d, want 1", n)
			}
			if n := copyRowCount(t, f.env, f.snapID, f.devB.ID); n != 1 {
				t.Fatalf("copy rows of B = %d, want 1", n)
			}
			jobsAfter := cleanupJobs(t, f.env)
			state := snapshotExportState(t, c, f.org.ID, f.snapID)
			command, _ := exportColumns(t, f.env, f.snapID)
			if !tc.failed {
				if state != ownsandv1.SnapshotExportState_SNAPSHOT_EXPORT_STATE_EXPORTING || command != attempt {
					t.Fatalf("export = (%v, %q), want the unchanged EXPORTING attempt %q", state, command, attempt)
				}
				if len(jobsAfter) != len(jobsBefore) {
					t.Fatalf("clean-up jobs = %v, want the unchanged %v", jobsAfter, jobsBefore)
				}
				return
			}
			if state != ownsandv1.SnapshotExportState_SNAPSHOT_EXPORT_STATE_EXPORT_FAILED {
				t.Fatalf("export state = %v, want EXPORT_FAILED", state)
			}
			if _, ok := jobsAfter[attemptPrefixOf(f.org.ID, f.snapID, attempt)]; !ok {
				t.Fatalf("no clean-up job for the attempt %s: %v", attempt, jobsAfter)
			}
			f.wantLog(t, `"reason":"owner_device_removed"`)

			// The copy retries: the original is detached and B owns the new
			// attempt, which completes.
			holdExports(f.agentB)
			if got := exportSnapshotRPC(t, c, f.org.ID, f.snapID); got != ownsandv1.SnapshotExportState_SNAPSHOT_EXPORT_STATE_EXPORTING {
				t.Fatalf("retry state on the copy = %v, want EXPORTING", got)
			}
			retry := waitExportCommands(t, f.agentB, 1)[0]
			if retry == attempt || f.ownerDevice(t) != f.devB.ID {
				t.Fatalf("retry command %q (old %q), owner %q, want a new attempt owned by B (%s)", retry, attempt, f.ownerDevice(t), f.devB.ID)
			}
			f.completeCopyExport(t, retry)
		})
	}
}

// omitFromOriginal reconnects the original device A with an inventory that
// lists neither snapshot of the fixture and waits until it is applied.
func (f *copyExportFixture) omitFromOriginal(t *testing.T) {
	t.Helper()
	f.agentA.Close()
	testenv.Eventually(t, "the channel of A closed", func() bool { return f.env.App.Service.Hub.Live(f.devA.ID) == nil })
	f.agentA.ForgetSnapshot(f.snapID)
	f.agentA.ForgetSnapshot(f.localOnly)
	before := len(stateReportLogs(t, f.env, f.devA.ID))
	f.agentA.Connect()
	testenv.Eventually(t, "state report of A applied", func() bool { return len(stateReportLogs(t, f.env, f.devA.ID)) > before })
}

// wantDetachedOnCopy checks that the snapshot, its template and B's copy row
// stay without an original device and that B got no delete command.
func (f *copyExportFixture) wantDetachedOnCopy(t *testing.T) {
	t.Helper()
	if n := snapshotRowCount(t, f.env, f.snapID); n != 1 {
		t.Fatalf("snapshot rows = %d, want 1: B holds a copy", n)
	}
	if owner := snapshotOwnerDevice(t, f.env, f.snapID); owner != "" {
		t.Fatalf("original device = %s, want none", owner)
	}
	if n := templateRowCount(t, f.env, f.snapID); n != 1 {
		t.Fatalf("template rows = %d, want 1", n)
	}
	if n := copyRowCount(t, f.env, f.snapID, f.devB.ID); n != 1 {
		t.Fatalf("copy rows of B = %d, want 1", n)
	}
	for _, device := range []string{f.devA.ID, f.devB.ID} {
		if n := snapshotDeletedEventCount(t, f.env, f.snapID, device); n != 0 {
			t.Fatalf("snapshot-deleted events for %s = %d, want 0", device, n)
		}
	}
	syncAgentChannel(f.agentB, 1)
	if n := deleteSnapshotCommands(f.agentB, f.snapID); n != 0 {
		t.Fatalf("delete commands for B = %d, want 0", n)
	}
}

// TestStateReportOmittedOriginalKeepsSurvivingCopy checks that a report of the
// original device that omits a snapshot whose export verification failed does
// not delete it while another device holds an imported copy: that device can
// still restore it and retry the export.
func TestStateReportOmittedOriginalKeepsSurvivingCopy(t *testing.T) {
	t.Parallel()
	f := newCopyExportFixtureWith(t, true)
	ctx := context.Background()
	c := f.org.OwnerClient
	jobsBefore := cleanupJobs(t, f.env)

	// A repeated report changes nothing.
	for range 2 {
		f.omitFromOriginal(t)
		f.wantDetachedOnCopy(t)
		if got := snapshotExportState(t, c, f.org.ID, f.snapID); got != ownsandv1.SnapshotExportState_SNAPSHOT_EXPORT_STATE_EXPORT_FAILED {
			t.Fatalf("export state = %v, want EXPORT_FAILED", got)
		}
		if jobs := cleanupJobs(t, f.env); len(jobs) != len(jobsBefore) {
			t.Fatalf("clean-up jobs = %v, want the unchanged %v", jobs, jobsBefore)
		}
	}
	// The snapshot that only A held follows the existing rule.
	if n := snapshotRowCount(t, f.env, f.localOnly); n != 0 {
		t.Fatalf("snapshot rows of the snapshot that only A held = %d, want 0", n)
	}

	// B restores the snapshot from its copy.
	placement := f.devB.ID
	request := importCreateReq(f.org.ID, f.snapID, placement)
	restored, err := c.Sandbox.CreateSandbox(ctx, connect.NewRequest(request))
	if err != nil {
		t.Fatal(err)
	}
	waitState(t, c, f.org.ID, restored.Msg.GetSandbox().GetSandboxId(), ownsandv1.SandboxState_SANDBOX_STATE_RUNNING)

	holdExports(f.agentB)
	if got := exportSnapshotRPC(t, c, f.org.ID, f.snapID); got != ownsandv1.SnapshotExportState_SNAPSHOT_EXPORT_STATE_EXPORTING {
		t.Fatalf("retry state = %v, want EXPORTING", got)
	}
	attempt := waitExportCommands(t, f.agentB, 1)[0]
	if got := f.ownerDevice(t); got != f.devB.ID {
		t.Fatalf("export owner device = %q, want B (%s)", got, f.devB.ID)
	}
	f.completeCopyExport(t, attempt)
}

// TestStateReportOmittedOriginalFailsItsOwnExport checks that a retry that
// runs on the original device fails when that device reports that it no longer
// has the snapshot, while the imported copy keeps the snapshot and runs the
// next retry. A row without an owner device belongs to the original.
func TestStateReportOmittedOriginalFailsItsOwnExport(t *testing.T) {
	t.Parallel()
	for _, legacy := range []bool{false, true} {
		name := "explicit owner"
		if legacy {
			name = "legacy owner"
		}
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newCopyExportFixtureWith(t, true)
			ctx := context.Background()
			c := f.org.OwnerClient

			earlier := len(exportCommandIDs(f.agentA))
			holdExports(f.agentA)
			exportSnapshotRPC(t, c, f.org.ID, f.snapID)
			attempt := waitExportCommands(t, f.agentA, earlier+1)[earlier]
			if got := f.ownerDevice(t); got != f.devA.ID {
				t.Fatalf("export owner device = %q, want A (%s)", got, f.devA.ID)
			}
			if legacy {
				if _, err := f.env.DB.Pool.Exec(ctx, "UPDATE snapshots SET export_device_id = NULL WHERE snapshot_id = $1", f.snapID); err != nil {
					t.Fatal(err)
				}
			}
			jobsBefore := cleanupJobs(t, f.env)

			f.omitFromOriginal(t)
			f.wantDetachedOnCopy(t)
			waitExportState(t, c, f.org.ID, f.snapID, ownsandv1.SnapshotExportState_SNAPSHOT_EXPORT_STATE_EXPORT_FAILED)
			jobs := cleanupJobs(t, f.env)
			if _, ok := jobs[attemptPrefixOf(f.org.ID, f.snapID, attempt)]; !ok || len(jobs) != len(jobsBefore)+1 {
				t.Fatalf("clean-up jobs = %v, want %v and one for the attempt %s", jobs, jobsBefore, attempt)
			}
			f.wantLog(t, `"reason":"owner_snapshot_omitted"`)

			holdExports(f.agentB)
			exportSnapshotRPC(t, c, f.org.ID, f.snapID)
			retry := waitExportCommands(t, f.agentB, 1)[0]
			if retry == attempt || f.ownerDevice(t) != f.devB.ID {
				t.Fatalf("retry command %q (old %q), owner %q, want a new attempt owned by B (%s)", retry, attempt, f.ownerDevice(t), f.devB.ID)
			}
			f.completeCopyExport(t, retry)
		})
	}
}
