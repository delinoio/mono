// SPDX-License-Identifier: FSL-1.1-ALv2

package api_test

import (
	"fmt"
	"slices"
	"testing"

	"connectrpc.com/connect"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

// rejectCleanupJobCommit makes the COMMIT of every transaction that inserts a
// clean-up job of the organization fail while the returned function has not
// been called. Both removals that fail an export insert such a job, so the
// failure arrives at the commit, after all statements of the RPC succeeded.
// The error code is not a serialization failure, so the transaction is not
// retried and the RPC fails.
func rejectCleanupJobCommit(t *testing.T, f *copyExportFixture) (allow func()) {
	t.Helper()
	for _, stmt := range []string{
		`CREATE TABLE reject_removal_commit_enabled (enabled boolean)`,
		`INSERT INTO reject_removal_commit_enabled VALUES (true)`,
		`CREATE FUNCTION reject_removal_commit() RETURNS trigger LANGUAGE plpgsql AS $$
			BEGIN
				IF EXISTS (SELECT 1 FROM reject_removal_commit_enabled WHERE enabled) THEN
					RAISE EXCEPTION 'test: removal commit rejected' USING ERRCODE = '23514';
				END IF;
				RETURN NEW;
			END $$`,
		fmt.Sprintf(`CREATE CONSTRAINT TRIGGER reject_removal_commit AFTER INSERT ON r2_cleanup_jobs
			DEFERRABLE INITIALLY DEFERRED FOR EACH ROW
			WHEN (NEW.organization_id = '%s')
			EXECUTE FUNCTION reject_removal_commit()`, f.org.ID),
	} {
		if _, err := f.env.DB.Pool.Exec(t.Context(), stmt); err != nil {
			t.Fatal(err)
		}
	}
	return func() {
		t.Helper()
		if _, err := f.env.DB.Pool.Exec(t.Context(), "DELETE FROM reject_removal_commit_enabled"); err != nil {
			t.Fatal(err)
		}
	}
}

func checkExportFailureLogs(t *testing.T, f *copyExportFixture, want []exportLog) {
	t.Helper()
	if got := snapshotExportLogs(f.env, f.snapID, "export_failed"); !slices.Equal(got, want) {
		t.Fatalf("snapshot %s export_failed logs = %+v, want %+v", f.snapID, got, want)
	}
}

// TestExportFailureLogOnDeviceRemovalAfterCommit checks that the export
// failure that RemoveDevice and DeleteOrganization cause is logged only after
// the transaction commits. A rejected commit emits no terminal warning,
// keeps the EXPORTING state and records no clean-up job for the attempt, and
// the successful retry logs the failure once.
func TestExportFailureLogOnDeviceRemovalAfterCommit(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name   string
		remove func(t *testing.T, f *copyExportFixture) error
	}{
		{"RemoveDevice", func(t *testing.T, f *copyExportFixture) error {
			_, err := f.org.OwnerClient.Device.RemoveDevice(t.Context(), connect.NewRequest(&ownsandv1.RemoveDeviceRequest{OrganizationId: f.org.ID, DeviceId: f.devB.ID}))
			return err
		}},
		{"DeleteOrganization", func(t *testing.T, f *copyExportFixture) error {
			_, err := f.org.OwnerClient.Organization.DeleteOrganization(t.Context(), connect.NewRequest(&ownsandv1.DeleteOrganizationRequest{OrganizationId: f.org.ID}))
			return err
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newCopyExportFixture(t)
			holdExports(f.agentB)
			exportSnapshotRPC(t, f.org.OwnerClient, f.org.ID, f.snapID)
			attempt := waitExportCommands(t, f.agentB, 1)[0]
			_, channel := exportColumns(t, f.env, f.snapID)
			// The fixture already logged the failure of the earlier attempt.
			before := snapshotExportLogs(f.env, f.snapID, "export_failed")
			allow := rejectCleanupJobCommit(t, f)

			if got := connect.CodeOf(tc.remove(t, f)); got != connect.CodeInternal {
				t.Fatalf("rejected %s code = %v, want internal", tc.name, got)
			}
			f.wantLog(t, "test: removal commit rejected")
			checkExportFailureLogs(t, f, before)
			if got := snapshotExportState(t, f.org.OwnerClient, f.org.ID, f.snapID); got != ownsandv1.SnapshotExportState_SNAPSHOT_EXPORT_STATE_EXPORTING {
				t.Fatalf("export state after the rejected commit = %v, want EXPORTING", got)
			}
			if gotCommand, gotChannel := exportColumns(t, f.env, f.snapID); gotCommand != attempt || gotChannel != channel {
				t.Fatalf("export owner after the rejected commit = (%s, %s), want (%s, %s)", gotCommand, gotChannel, attempt, channel)
			}
			if _, ok := cleanupJobs(t, f.env)[attemptPrefixOf(f.org.ID, f.snapID, attempt)]; ok {
				t.Fatal("rejected commit left a clean-up job for the attempt")
			}

			allow()
			if err := tc.remove(t, f); err != nil {
				t.Fatalf("retry of %s: %v", tc.name, err)
			}
			want := exportLog{Message: "export_failed", Level: "WARN", SnapshotID: f.snapID, CommandID: attempt, Reason: "owner_device_removed"}
			checkExportFailureLogs(t, f, append(before, want))
			if _, ok := cleanupJobs(t, f.env)[attemptPrefixOf(f.org.ID, f.snapID, attempt)]; !ok {
				t.Fatal("committed removal recorded no clean-up job for the attempt")
			}
			t.Logf("rejected COMMIT of %s logged no terminal warning and kept EXPORTING. The retry logged one export_failed", tc.name)
		})
	}
}
