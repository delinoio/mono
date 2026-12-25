// SPDX-License-Identifier: FSL-1.1-ALv2

package layers_test

import (
	"context"
	"fmt"
	"testing"

	"connectrpc.com/connect"

	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/servers/sandrun-api/internal/devsession"
)

// failRunnerFinalization makes the write that ends runnerID (DELETING to
// DELETED) fail until the returned function drops the fault. The fault
// applies only when the write keeps the end reason, as the finalization does.
// Other writes, such as a bulk end that sets another reason, pass, so a
// teardown that skips the finalization error is not masked by the fault.
func failRunnerFinalization(t *testing.T, w *workWorld, runnerID string) (restore func()) {
	t.Helper()
	ctx := context.Background()
	if _, err := w.env.DB.Pool.Exec(ctx, fmt.Sprintf(`
		CREATE FUNCTION fail_runner_finalization() RETURNS trigger LANGUAGE plpgsql AS $$
		BEGIN
			IF NEW.runner_id::text = '%s' AND NEW.end_reason IS NOT DISTINCT FROM OLD.end_reason THEN
				RAISE EXCEPTION 'test finalization failure';
			END IF;
			RETURN NEW;
		END $$;
		CREATE TRIGGER fail_runner_finalization BEFORE UPDATE OF state ON runners
		FOR EACH ROW WHEN (NEW.state = %d) EXECUTE FUNCTION fail_runner_finalization();`,
		runnerID, sandrunv1.RunnerState_RUNNER_STATE_DELETED)); err != nil {
		t.Fatal(err)
	}
	return func() {
		t.Helper()
		if _, err := w.env.DB.Pool.Exec(ctx, "DROP TRIGGER fail_runner_finalization ON runners"); err != nil {
			t.Fatal(err)
		}
	}
}

// deleteWarmRunnerByUser warms one runner of a new profile, then deletes it as
// a user while its finalization write fails. The runner stays DELETING with
// DELETED_BY_USER although OwnSand has deleted its sandbox.
func deleteWarmRunnerByUser(t *testing.T, w *workWorld) (profileID, runnerID string, restore func()) {
	t.Helper()
	ctx := context.Background()
	profileID = w.createProfile(t, devProfileProto("finalization", 1, 0))
	eventually(t, "warm runner", func() bool {
		return profileRunnerCount(t, w, profileID, sandrunv1.RunnerState_RUNNER_STATE_WARM) == 1
	})
	if err := w.env.DB.Pool.QueryRow(ctx, "SELECT runner_id::text FROM runners WHERE runner_profile_id = $1", profileID).Scan(&runnerID); err != nil {
		t.Fatal(err)
	}
	// Keep the reconciler from warming a replacement runner.
	if _, err := w.env.DB.Pool.Exec(ctx, "UPDATE runner_profiles SET warm_count = 0 WHERE runner_profile_id = $1", profileID); err != nil {
		t.Fatal(err)
	}
	restore = failRunnerFinalization(t, w, runnerID)
	if _, err := w.env.User(w.org.Admin).Work.DeleteRunner(ctx, connect.NewRequest(&sandrunv1.DeleteRunnerRequest{
		OrganizationId: w.org.ID, RunnerId: runnerID,
	})); err != nil {
		t.Fatal(err)
	}
	eventually(t, "sandbox deleted", func() bool { return w.fake.Active(w.osOrg) == 0 })
	if r := w.runner(t, runnerID); r.GetState() != sandrunv1.RunnerState_RUNNER_STATE_DELETING ||
		r.GetEndReason() != sandrunv1.RunnerEndReason_RUNNER_END_REASON_DELETED_BY_USER {
		t.Fatalf("runner after the failed finalization: %v", r)
	}
	return profileID, runnerID, restore
}

func requireEndedByUser(t *testing.T, w *workWorld, runnerID string) {
	t.Helper()
	w.eventuallyRunner(t, "runner ends", runnerID, func(r *sandrunv1.Runner) bool {
		return r.GetState() == sandrunv1.RunnerState_RUNNER_STATE_DELETED
	})
	if r := w.runner(t, runnerID); r.GetEndReason() != sandrunv1.RunnerEndReason_RUNNER_END_REASON_DELETED_BY_USER {
		t.Fatalf("runner end reason = %v, want DELETED_BY_USER", r.GetEndReason())
	}
}

func TestOwnSandUnlinkKeepsLinkWhenRunnerFinalizationFails(t *testing.T) {
	t.Parallel()
	w := newWorkWorld(t, devsession.Timing{})
	_, runnerID, restore := deleteWarmRunnerByUser(t, w)
	originalID, _ := teardownLink(t, w)

	if err := unlinkOwnSand(context.Background(), w.env, w.org); err == nil {
		t.Fatal("unlink succeeded although the runner finalization failed")
	}
	if id, removing := teardownLink(t, w); id != originalID || removing {
		t.Fatalf("link after failed unlink = %q, removing %v", id, removing)
	}
	if r := w.runner(t, runnerID); r.GetState() != sandrunv1.RunnerState_RUNNER_STATE_DELETING ||
		r.GetEndReason() != sandrunv1.RunnerEndReason_RUNNER_END_REASON_DELETED_BY_USER {
		t.Fatalf("runner after failed unlink: %v", r)
	}

	restore()
	if err := unlinkOwnSand(context.Background(), w.env, w.org); err != nil {
		t.Fatalf("retry unlink: %v", err)
	}
	if id, _ := teardownLink(t, w); id != "" {
		t.Fatalf("link %s survived the retry", id)
	}
	requireEndedByUser(t, w, runnerID)
}

func TestProfileDeletionKeepsProfileWhenRunnerFinalizationFails(t *testing.T) {
	t.Parallel()
	w := newWorkWorld(t, devsession.Timing{})
	profileID, runnerID, restore := deleteWarmRunnerByUser(t, w)
	admin := w.env.User(w.org.Admin)
	deleteProfile := func() error {
		_, err := admin.Profile.DeleteRunnerProfile(context.Background(), connect.NewRequest(&sandrunv1.DeleteRunnerProfileRequest{
			OrganizationId: w.org.ID, RunnerProfileId: profileID,
		}))
		return err
	}

	if err := deleteProfile(); err == nil {
		t.Fatal("profile deletion succeeded although the runner finalization failed")
	}
	if _, err := admin.Profile.GetRunnerProfile(context.Background(), connect.NewRequest(&sandrunv1.GetRunnerProfileRequest{
		OrganizationId: w.org.ID, RunnerProfileId: profileID,
	})); err != nil {
		t.Fatalf("profile after failed deletion: %v", err)
	}
	if r := w.runner(t, runnerID); r.GetState() != sandrunv1.RunnerState_RUNNER_STATE_DELETING ||
		r.GetEndReason() != sandrunv1.RunnerEndReason_RUNNER_END_REASON_DELETED_BY_USER {
		t.Fatalf("runner after failed profile deletion: %v", r)
	}

	restore()
	if err := deleteProfile(); err != nil {
		t.Fatalf("retry profile deletion: %v", err)
	}
	requireEndedByUser(t, w, runnerID)
}
