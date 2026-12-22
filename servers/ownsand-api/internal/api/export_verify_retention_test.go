// SPDX-License-Identifier: FSL-1.1-ALv2

package api_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"connectrpc.com/connect"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/servers/ownsand-api/internal/app"
	"github.com/delinoio/mono/servers/ownsand-api/internal/testenv"
)

// sourceDevice returns the device that holds the original of the fixture's
// snapshot.
func (f *exportVerifyFixture) sourceDevice(t *testing.T) string {
	t.Helper()
	var id string
	if err := f.env.DB.Pool.QueryRow(t.Context(), "SELECT device_id::text FROM snapshots WHERE snapshot_id = $1", f.snapID).Scan(&id); err != nil {
		t.Fatal(err)
	}
	return id
}

func (f *exportVerifyFixture) createTemplate(t *testing.T, name string) (*ownsandv1.Template, error) {
	t.Helper()
	res, err := f.org.OwnerClient.Snapshot.CreateTemplate(t.Context(), connect.NewRequest(&ownsandv1.CreateTemplateRequest{
		OrganizationId: f.org.ID, Name: name, SnapshotId: f.snapID,
	}))
	if err != nil {
		return nil, err
	}
	return res.Msg.GetTemplate(), nil
}

// rowCount counts the rows that reference the fixture's snapshot in table.
func (f *exportVerifyFixture) rowCount(t *testing.T, table string) int {
	t.Helper()
	var n int
	if err := f.env.DB.Pool.QueryRow(t.Context(), "SELECT count(*) FROM "+table+" WHERE snapshot_id = $1", f.snapID).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// tick advances the clock by d and makes what one verifier tick makes: a
// verification pass and then a retention pass.
func (f *exportVerifyFixture) tick(d time.Duration) {
	f.run(d)
	f.env.App.Control.RunSnapshotRetentionOnce(context.Background())
}

func (f *exportVerifyFixture) wantRetained(t *testing.T) {
	t.Helper()
	if _, err := f.org.OwnerClient.Snapshot.GetSnapshot(t.Context(), connect.NewRequest(&ownsandv1.GetSnapshotRequest{OrganizationId: f.org.ID, SnapshotId: f.snapID})); err != nil {
		t.Fatalf("get retained snapshot: %v", err)
	}
	if n := f.rowCount(t, "templates"); n != 1 {
		t.Fatalf("templates of the retained snapshot = %d, want 1", n)
	}
	f.wantLogCount(t, "unbacked_snapshot_retired", 0)
}

// wantRetired checks that the record and its templates are gone, that a
// clean-up job covers the snapshot prefix and that the retirement was logged
// once.
func (f *exportVerifyFixture) wantRetired(t *testing.T) {
	t.Helper()
	ctx := t.Context()
	c := f.org.OwnerClient
	if _, err := c.Snapshot.GetSnapshot(ctx, connect.NewRequest(&ownsandv1.GetSnapshotRequest{OrganizationId: f.org.ID, SnapshotId: f.snapID})); connect.CodeOf(err) != connect.CodeNotFound {
		t.Fatalf("get retired snapshot: %v, want not_found", err)
	}
	list, err := c.Snapshot.ListSnapshots(ctx, connect.NewRequest(&ownsandv1.ListSnapshotsRequest{OrganizationId: f.org.ID}))
	if err != nil {
		t.Fatal(err)
	}
	for _, sn := range list.Msg.GetSnapshots() {
		if sn.GetSnapshotId() == f.snapID {
			t.Fatal("the retired snapshot is still listed")
		}
	}
	if n := f.rowCount(t, "templates"); n != 0 {
		t.Fatalf("templates of the retired snapshot = %d, want none", n)
	}
	prefix := "organizations/" + f.org.ID + "/snapshots/" + f.snapID + "/"
	if _, ok := cleanupJobs(t, f.env)[prefix]; !ok {
		t.Fatalf("no clean-up job for %s: %v", prefix, cleanupJobs(t, f.env))
	}
	f.wantLogCount(t, "unbacked_snapshot_retired", 1, `"snapshot_id":"`+f.snapID+`"`, `"organization_id":"`+f.org.ID+`"`)
}

// TestExportVerificationRetiresDetachedSnapshot checks that a mismatch that
// removes the last backing of a detached snapshot deletes it with its
// templates, and that a later pass changes nothing.
func TestExportVerificationRetiresDetachedSnapshot(t *testing.T) {
	t.Parallel()
	f := newExportVerifyFixture(t)
	template, err := f.createTemplate(t, "retired")
	if err != nil {
		t.Fatal(err)
	}
	removeDeviceRPCForCopyTest(t, f.org, f.sourceDevice(t))
	other, _ := setupAgent(t, f.env, f.org, nil)
	f.env.Objects.RemoveObject(f.part2)
	f.run(verifyDelay)

	f.wantRetired(t)
	if _, ok := cleanupJobs(t, f.env)[f.prefix]; !ok {
		t.Fatalf("no clean-up job for the attempt %s", f.prefix)
	}
	f.wantLogCount(t, "export_verification_failed", 1, `"reason":"missing_part"`)
	if _, err := f.createTemplate(t, "after"); connect.CodeOf(err) != connect.CodeNotFound {
		t.Fatalf("create template from the retired snapshot: %v, want not_found", err)
	}
	for _, source := range []*ownsandv1.SandboxSource{
		{Source: &ownsandv1.SandboxSource_SnapshotId{SnapshotId: f.snapID}},
		{Source: &ownsandv1.SandboxSource_TemplateId{TemplateId: template.GetTemplateId()}},
	} {
		req := createReq(f.org.ID)
		req.Source = source
		req.Placement = &ownsandv1.Placement{DeviceId: &other.ID}
		if _, err := f.org.OwnerClient.Sandbox.CreateSandbox(t.Context(), connect.NewRequest(req)); connect.CodeOf(err) != connect.CodeNotFound {
			t.Fatalf("restore from %v: %v, want not_found", source, err)
		}
	}

	jobs, listings := len(cleanupJobs(t, f.env)), f.env.Objects.ListCalls()
	f.tick(verifyPoll)
	f.wantLogCount(t, "unbacked_snapshot_retired", 1)
	f.wantLogCount(t, "export_verification_failed", 1)
	if got := len(cleanupJobs(t, f.env)); got != jobs {
		t.Fatalf("clean-up jobs after a second pass = %d, want %d", got, jobs)
	}
	if got := f.env.Objects.ListCalls(); got != listings {
		t.Fatalf("listings after a second pass = %d, want %d", got, listings)
	}
}

// TestExportVerificationKeepsBackedDetachedSnapshot checks the detached
// snapshots that keep a backing: a matching export, a listing error (which
// decides nothing) and a registered copy.
func TestExportVerificationKeepsBackedDetachedSnapshot(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"matching export", "listing error", "surviving copy"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newExportVerifyFixture(t)
			if _, err := f.createTemplate(t, "kept"); err != nil {
				t.Fatal(err)
			}
			source := f.sourceDevice(t)
			switch name {
			case "surviving copy":
				_, agent := setupAgent(t, f.env, f.org, nil)
				agent.AddSnapshot(readySnapshotEntry(f.snapID))
				reportAndWait(t, f.env, agent)
				f.env.Objects.RemoveObject(f.part2)
			case "listing error":
				f.env.Objects.RemoveObject(f.part2)
				f.env.Objects.SetListFail(errors.New("r2 is down"))
			}
			removeDeviceRPCForCopyTest(t, f.org, source)
			f.run(verifyDelay)
			f.tick(verifyPoll)
			f.wantRetained(t)
			switch name {
			case "matching export":
				f.wantExported(t, true)
			case "listing error":
				f.wantExported(t, false)
				// The next successful listing still finds the difference.
				f.env.Objects.SetListFail(nil)
				f.tick(verifyPoll)
				f.wantRetired(t)
			case "surviving copy":
				f.wantFailed(t, "missing_part", f.part2)
			}
		})
	}
}

// TestExportVerificationWaitsForPendingImport checks that a detached snapshot
// stays while a sandbox is being created from it on another device, and that a
// later pass settles it from the outcome of the import.
func TestExportVerificationWaitsForPendingImport(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"import succeeds", "import fails", "sandbox ends while the import runs", "sandbox ends before the copy is recorded", "import result lost"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newExportVerifyFixture(t)
			if _, err := f.createTemplate(t, "pending"); err != nil {
				t.Fatal(err)
			}
			source := f.sourceDevice(t)
			device, agent := setupAgent(t, f.env, f.org, nil)
			release := make(chan struct{})
			ctx := t.Context()
			agent.SetOnCommand(func(fa *testenv.FakeAgent, cmd *ownsandv1.AgentCommand) *ownsandv1.AgentCommandResult {
				if cmd.GetImportSnapshot() == nil {
					return fa.DefaultAnswer(cmd)
				}
				select {
				case <-release:
				case <-ctx.Done():
					return nil
				}
				if name == "import succeeds" || name == "sandbox ends before the copy is recorded" {
					return fa.DefaultAnswer(cmd)
				}
				return &ownsandv1.AgentCommandResult{CommandId: cmd.GetCommandId(), Error: &ownsandv1.ErrorDetail{Code: ownsandv1.ErrorCode_ERROR_CODE_INTERNAL, Message: "rejected by the test"}}
			})
			created, err := f.org.OwnerClient.Sandbox.CreateSandbox(ctx, connect.NewRequest(importCreateReq(f.org.ID, f.snapID, device.ID)))
			if err != nil {
				t.Fatal(err)
			}
			sandboxID := created.Msg.GetSandbox().GetSandboxId()
			testenv.Eventually(t, "import command", func() bool { return hasImportCommand(agent, f.snapID) })
			removeDeviceRPCForCopyTest(t, f.org, source)
			f.env.Objects.RemoveObject(f.part2)
			f.run(verifyDelay)
			f.tick(verifyPoll)
			f.wantRetained(t)
			f.wantFailed(t, "missing_part", f.part2)

			switch name {
			case "import succeeds":
				close(release)
				waitState(t, f.org.OwnerClient, f.org.ID, sandboxID, ownsandv1.SandboxState_SANDBOX_STATE_RUNNING)
				f.tick(verifyPoll)
				f.wantRetained(t)
			case "import fails":
				close(release)
				waitState(t, f.org.OwnerClient, f.org.ID, sandboxID, ownsandv1.SandboxState_SANDBOX_STATE_FAILED)
				f.tick(verifyPoll)
				f.wantRetired(t)
				f.tick(verifyPoll)
				f.wantLogCount(t, "unbacked_snapshot_retired", 1)
			case "sandbox ends while the import runs":
				// The assignment alone keeps the snapshot: the download is
				// still running on the channel.
				if _, err := f.env.DB.Pool.Exec(ctx, "UPDATE sandboxes SET agent_state = $2 WHERE sandbox_id = $1",
					sandboxID, int16(ownsandv1.SandboxState_SANDBOX_STATE_FAILED)); err != nil {
					t.Fatal(err)
				}
				f.tick(verifyPoll)
				f.wantRetained(t)
			case "sandbox ends before the copy is recorded":
				if _, err := f.env.DB.Pool.Exec(ctx, "UPDATE sandboxes SET agent_state = $2 WHERE sandbox_id = $1",
					sandboxID, int16(ownsandv1.SandboxState_SANDBOX_STATE_FAILED)); err != nil {
					t.Fatal(err)
				}
				// The device row lock stops the server after it accepted the
				// result, which ends the assignment, and before the copy row.
				holder, err := f.env.DB.Pool.Begin(ctx)
				if err != nil {
					t.Fatal(err)
				}
				defer func() { _ = holder.Rollback(context.Background()) }()
				if _, err := holder.Exec(ctx, "SELECT 1 FROM devices WHERE device_id = $1 FOR UPDATE", device.ID); err != nil {
					t.Fatal(err)
				}
				close(release)
				waitForLockWaiter(t, f.env, "SELECT state, capabilities FROM devices", "FOR UPDATE")
				f.tick(verifyPoll)
				f.wantRetained(t)
				if err := holder.Rollback(ctx); err != nil {
					t.Fatal(err)
				}
				testenv.Eventually(t, "copy registered", func() bool { return len(copyDevices(t, f.env, f.snapID)) == 1 })
				f.tick(verifyPoll)
				f.wantRetained(t)
			case "import result lost":
				// The channel ends with the result: the sandbox stays
				// CREATING until the next state report, which recovers the
				// copy.
				agent.Close()
				testenv.Eventually(t, "channel closed", func() bool { return f.env.App.Service.Hub.Live(device.ID) == nil })
				f.tick(verifyPoll)
				f.wantRetained(t)
				reconnected := f.env.NewFakeAgent(device)
				reconnected.AddSnapshot(readySnapshotEntry(f.snapID))
				reconnected.Connect()
				testenv.Eventually(t, "copy recovered", func() bool { return len(copyDevices(t, f.env, f.snapID)) == 1 })
				f.tick(verifyPoll)
				f.wantRetained(t)
			}
		})
	}
}

// commitOutcome is the server's reply to a faulted COMMIT.
func commitOutcome(rollback bool) string {
	if rollback {
		return "ROLLBACK"
	}
	return "COMMIT"
}

// TestExportVerifierRetiresStrandedSnapshot checks that a pass retires a
// record that an earlier release left detached after a failed verification, and
// that a lost COMMIT reply still logs the retirement once.
func TestExportVerifierRetiresStrandedSnapshot(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name            string
		fault, rollback bool
	}{
		{name: "committed"},
		{name: "commit reply lost", fault: true},
		{name: "rolled back", fault: true, rollback: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			var fault *transactionCommitFault
			var options []testenv.Option
			if tc.fault {
				fault = newTransactionCommitFault(t, false, tc.rollback, func(query string) bool {
					return query == "DELETE FROM snapshots WHERE organization_id = $1 AND snapshot_id = $2 RETURNING export_state"
				})
				fault.release()
				options = append(options, func(o *app.Options) { fault.install(t, o) })
			}
			f := newExportVerifyFixture(t, options...)
			if _, err := f.createTemplate(t, "stranded"); err != nil {
				t.Fatal(err)
			}
			removeDeviceRPCForCopyTest(t, f.org, f.sourceDevice(t))
			if _, err := f.env.DB.Pool.Exec(context.Background(), "UPDATE snapshots SET export_state = $2 WHERE snapshot_id = $1",
				f.snapID, int16(ownsandv1.SnapshotExportState_SNAPSHOT_EXPORT_STATE_EXPORT_FAILED)); err != nil {
				t.Fatal(err)
			}
			if tc.fault {
				f.tick(time.Second)
			} else {
				// Drive the worker itself, which makes both passes.
				f.ticks <- f.env.Clock.Now()
				waitLog(t, f.env, `"msg":"unbacked_snapshot_retired"`)
			}
			if tc.fault {
				fault.wantOutcome(t, commitOutcome(tc.rollback))
			}
			if !tc.rollback {
				f.wantRetired(t)
				f.wantLogCount(t, "unbacked_snapshot_retirement_retry", 0)
				return
			}
			f.wantRetained(t)
			f.wantLogCount(t, "unbacked_snapshot_retirement_retry", 1)
		})
	}
}

// TestExportVerificationRetirementCommitReply checks that a mismatch that
// retires its snapshot reports both outcomes once when the COMMIT reply is
// lost, and neither when the transaction rolled back.
func TestExportVerificationRetirementCommitReply(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name     string
		rollback bool
	}{{name: "committed"}, {name: "rolled back", rollback: true}} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			fault := newTransactionCommitFault(t, false, tc.rollback, func(query string) bool {
				return query == "DELETE FROM snapshots WHERE organization_id = $1 AND snapshot_id = $2 RETURNING export_state"
			})
			fault.release()
			f := newExportVerifyFixture(t, func(o *app.Options) { fault.install(t, o) })
			if _, err := f.createTemplate(t, "ambiguous"); err != nil {
				t.Fatal(err)
			}
			removeDeviceRPCForCopyTest(t, f.org, f.sourceDevice(t))
			f.env.Objects.RemoveObject(f.part2)
			f.run(verifyDelay)
			fault.wantOutcome(t, commitOutcome(tc.rollback))
			if !tc.rollback {
				f.wantRetired(t)
				f.wantLogCount(t, "export_verification_failed", 1)
				f.wantLogCount(t, "export_verification_retry", 0)
				return
			}
			f.wantRetained(t)
			f.wantExported(t, false)
			f.wantLogCount(t, "export_verification_failed", 0)
			f.wantLogCount(t, "export_verification_retry", 1, `"reason":"database_error"`)
		})
	}
}
