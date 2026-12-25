// SPDX-License-Identifier: FSL-1.1-ALv2

package github_test

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5"

	"github.com/delinoio/mono/go/ownsand"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/servers/sandrun-api/internal/testenv"
)

func TestUnlinkWaitsForJITRegistration(t *testing.T) {
	t.Parallel()
	for _, status := range []int{http.StatusNoContent, http.StatusUnprocessableEntity, http.StatusServiceUnavailable, http.StatusNotFound} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			// The gated JIT request keeps one application connection while the test
			// needs another.
			w := newGHWorld(t, worldOpts{}, testenv.WithPoolCapacityAtLeast(t, 2))
			inst := w.link(t, 501, "acme")
			w.createProfile(t, ghProfile("linux", 0))
			// While the JIT request and the unlink are staged they can hold
			// every pool connection, so observe on a dedicated connection.
			observer := newGitHubLockObserver(t, t.Context(), w)

			jitEntered, jitRelease := make(chan struct{}), make(chan struct{})
			releaseJIT := sync.OnceFunc(func() { close(jitRelease) })
			defer releaseJIT()
			w.gh.Update(func() {
				w.gh.JITGate = func() {
					close(jitEntered)
					<-jitRelease
				}
			})
			w.send(t, "workflow_job", job("queued", 501, 1, sandRunLinux, ""))
			awaitUnlinkStep(t, "JIT request", jitEntered)
			starting := w.runnersIn(t, sandrunv1.RunnerState_RUNNER_STATE_PREPARING)
			if len(starting) != 1 {
				t.Fatalf("preparing runners = %d, want 1", len(starting))
			}
			runnerID := starting[0].GetRunnerId()
			runnerName := "sandrun-" + runnerID
			var storedID *int64
			if err := w.env.DB.Pool.QueryRow(t.Context(), "SELECT github_runner_id FROM github_runners WHERE runner_id = $1", runnerID).
				Scan(&storedID); err != nil || storedID != nil {
				t.Fatalf("pending JIT placeholder ID = %v, error = %v", storedID, err)
			}

			deleteEntered, deleteRelease := make(chan int64, 1), make(chan struct{})
			releaseDelete := sync.OnceFunc(func() { close(deleteRelease) })
			defer releaseDelete()
			w.gh.Update(func() {
				w.gh.JITGate = nil
				if status == http.StatusServiceUnavailable {
					w.gh.FailDelete = status
				}
				w.gh.DeleteGate = func(id int64) {
					switch status {
					case http.StatusUnprocessableEntity:
						w.gh.SetBusy(runnerName, true)
					case http.StatusNotFound:
						w.gh.ForgetRunner(id)
					}
					select {
					case deleteEntered <- id:
					case <-deleteRelease:
						return
					}
					<-deleteRelease
				}
			})

			unlink := func() error {
				_, err := w.env.User(w.org.Admin).GitHub.UnlinkGitHubInstallation(t.Context(), connect.NewRequest(&sandrunv1.UnlinkGitHubInstallationRequest{
					OrganizationId: w.org.ID, InstallationId: inst.GetInstallationId(),
				}))
				return err
			}
			assertRetained := func() {
				t.Helper()
				if !installationPresentOn(t, observer, inst.GetInstallationId()) || w.os.Active(w.osOrg) != 1 || w.os.Calls("DeleteSandbox") != 0 {
					t.Fatal("the link or sandbox was removed before GitHub accepted the deletion")
				}
			}
			done := make(chan error, 1)
			go func() { done <- unlink() }()
			waitInstallationLock(t, observer, "UPDATE")
			assertRetained()
			if calls := w.gh.Calls("delete_runner"); calls != 0 {
				t.Fatalf("GitHub deletions while JIT was paused = %d, want 0", calls)
			}
			t.Log("PostgreSQL observed unlink waiting for JIT. The link and sandbox were still present.")

			releaseJIT()
			id := awaitUnlinkStep(t, "GitHub deletion", deleteEntered)
			if err := w.env.DB.Pool.QueryRow(t.Context(), "SELECT github_runner_id FROM github_runners WHERE runner_id = $1", runnerID).
				Scan(&storedID); err != nil || storedID == nil || *storedID != id {
				t.Fatalf("GitHub DELETE ID = %d, stored registration = %v, error = %v", id, storedID, err)
			}
			assertRetained()
			t.Log("GitHub DELETE targeted the newly published ID while the link and sandbox were present.")
			w.gh.Update(func() { w.gh.DeleteGate = nil })
			releaseDelete()

			err := awaitUnlinkStep(t, "unlink result", done)
			if status == http.StatusServiceUnavailable {
				wantCode(t, "unlink with GitHub unavailable", err, connect.CodeUnavailable)
				assertRetained()
				if _, ok := w.gh.RunnerByName(runnerName); !ok {
					t.Fatal("GitHub 503 did not preserve the registration")
				}
				w.gh.Update(func() { w.gh.FailDelete = 0 })
				err = unlink()
				t.Log("GitHub 503 preserved the registration, link and sandbox. Unlink retried after recovery.")
			}
			if err != nil {
				t.Fatal(err)
			}
			if installationPresent(t, w, inst.GetInstallationId()) {
				t.Fatal("installation link remained after unlink")
			}
			if status == http.StatusUnprocessableEntity {
				if _, ok := w.gh.RunnerByName(runnerName); !ok || w.os.Active(w.osOrg) != 1 || w.os.Calls("DeleteSandbox") != 0 {
					t.Fatal("GitHub's busy refusal did not preserve the registration and sandbox")
				}
				eventually(t, "the retained runner program to start", func() bool {
					return w.runner(t, runnerID).GetState() == sandrunv1.RunnerState_RUNNER_STATE_WAITING_FOR_WORK
				})
				w.progs.exit(starting[0].GetOwnsandSandboxId())
				t.Log("GitHub 422 kept the runner program and sandbox until the job could finish.")
			} else if _, ok := w.gh.RunnerByName(runnerName); ok {
				t.Fatal("registration remained after unlink")
			}
			eventually(t, "sandbox deleted", func() bool { return w.os.Active(w.osOrg) == 0 })
			if status == http.StatusNotFound && !strings.Contains(w.ghLogs.String(), `"op":"delete_runner","status":404`) {
				t.Fatal("GitHub did not return 404 for the absent registration")
			}
		})
	}
}

func TestJITRegistrationWaitsForUnlink(t *testing.T) {
	t.Parallel()
	// Dispatch runs only on demand so a background pass cannot race the
	// unlink under test. The reconciler still runs, as in unlinkWorld.
	// The paused unlink and the second JIT start keep application connections
	// while the test continues to use the pool.
	w := newGHWorld(t, worldOpts{manualDispatch: true}, testenv.WithPoolCapacityAtLeast(t, 2))
	ctx, cancel := context.WithCancel(t.Context())
	reconcilerDone := make(chan struct{})
	go func() {
		defer close(reconcilerDone)
		_ = w.l.Engine.RunReconciler(ctx)
	}()
	var passes sync.WaitGroup
	t.Cleanup(func() {
		cancel()
		<-reconcilerDone
		passes.Wait()
	})
	inst := w.link(t, 501, "acme")
	w.createProfile(t, ghProfile("linux", 0))
	// The staged unlink and JIT preparation can hold every pool connection,
	// so observe the lock wait on a dedicated connection.
	observer := newGitHubLockObserver(t, ctx, w)
	w.send(t, "workflow_job", job("queued", 501, 1, sandRunLinux, ""))
	w.l.Engine.Pass(ctx, w.org.ID)
	eventually(t, "one registered waiting runner", func() bool {
		return len(w.runnersIn(t, sandrunv1.RunnerState_RUNNER_STATE_WAITING_FOR_WORK)) == 1
	})
	firstID := w.runnersIn(t, sandrunv1.RunnerState_RUNNER_STATE_WAITING_FOR_WORK)[0].GetRunnerId()

	prepareEntered, prepareRelease := make(chan struct{}, 1), make(chan struct{})
	releasePrepare := sync.OnceFunc(func() { close(prepareRelease) })
	defer releasePrepare()
	w.os.SetExec(func(ctx context.Context, sandboxID string, params ownsand.ExecParams) (*ownsand.ExecResult, error) {
		if !strings.Contains(strings.Join(params.Command, " "), "--jitconfig") {
			select {
			case prepareEntered <- struct{}{}:
			default:
			}
			select {
			case <-prepareRelease:
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		}
		return w.progs.exec(ctx, sandboxID, params)
	}, w.progs.attach)
	w.send(t, "workflow_job", job("queued", 501, 2, sandRunLinux, ""))
	// The pass can block in the gated preparation, so it runs off the test
	// goroutine.
	passes.Add(1)
	go func() {
		defer passes.Done()
		w.l.Engine.Pass(ctx, w.org.ID)
	}()
	awaitUnlinkStep(t, "second runner preparation", prepareEntered)
	var secondID string
	for _, r := range w.runners(t) {
		if r.GetRunnerId() != firstID {
			secondID = r.GetRunnerId()
		}
	}
	if secondID == "" {
		t.Fatal("the second runner was not stored before its preparation")
	}

	deleteEntered, deleteRelease := make(chan struct{}), make(chan struct{})
	signalDelete := sync.OnceFunc(func() { close(deleteEntered) })
	releaseDelete := sync.OnceFunc(func() { close(deleteRelease) })
	defer releaseDelete()
	w.gh.Update(func() {
		w.gh.DeleteGate = func(int64) {
			signalDelete()
			<-deleteRelease
		}
	})
	done := make(chan error, 1)
	go func() {
		_, err := w.env.User(w.org.Admin).GitHub.UnlinkGitHubInstallation(t.Context(), connect.NewRequest(&sandrunv1.UnlinkGitHubInstallationRequest{
			OrganizationId: w.org.ID, InstallationId: inst.GetInstallationId(),
		}))
		done <- err
	}()
	awaitUnlinkStep(t, "unlink's GitHub deletion", deleteEntered)
	releasePrepare()
	waitInstallationLock(t, observer, "SHARE")
	w.gh.Update(func() { w.gh.DeleteGate = nil })
	releaseDelete()
	// Job 1 stays queued while unlink runs. Repeated passes dispatch its
	// replacement runner at every point of the unlink, until the unlink returns.
	//
	// The wait is bounded locally. A stalled unlink or dispatch pass fails here
	// with the stalled phase, so the test goroutine returns and cleanup can
	// cancel the reconciler and wait for the earlier pass.
	unlinkErr := awaitUnlinkWithDispatch(t, ctx, unlinkFinalWindow, unlinkPassWindow, done, func(passCtx context.Context) {
		w.l.Engine.Pass(passCtx, w.org.ID)
	})
	if unlinkErr != nil {
		t.Fatal(unlinkErr)
	}
	// Unlink commits the retirement of the first runner before its final
	// transaction. Job 1 is still queued in that window, so dispatch can
	// create a replacement runner, as the contract allows. If the replacement
	// commits before the final unlink transaction, unlink deletes it with the
	// second runner. If it commits after, its JIT start finds no active link,
	// and the runner fails with START_FAILED and its sandbox is deleted. So
	// the test cannot expect exactly two runners. It requires that the first
	// two runners are deleted, that any replacement has ended and that no
	// sandbox remains.
	deleted := sandrunv1.RunnerState_RUNNER_STATE_DELETED
	eventually(t, "both sandboxes deleted", func() bool {
		if w.os.Active(w.osOrg) != 0 {
			return false
		}
		for _, r := range w.runners(t) {
			if state := r.GetState(); state != deleted && state != sandrunv1.RunnerState_RUNNER_STATE_FAILED {
				return false
			}
		}
		return w.runner(t, firstID).GetState() == deleted && w.runner(t, secondID).GetState() == deleted
	})
	if calls := w.gh.Calls("generate_jitconfig"); calls != 1 || len(w.gh.Runners()) != 0 {
		t.Fatalf("JIT generation calls = %d, remaining registrations = %d", calls, len(w.gh.Runners()))
	}
	t.Log("PostgreSQL observed the second JIT start waiting on unlink. One JIT call registered the first runner. The second start made no GitHub JIT call.")
}

func TestUnlinkReleasesLabelBeforeJIT(t *testing.T) {
	t.Parallel()
	gate := newRenameQueryGate("FROM github_installations WHERE github_installation_id = $1 FOR SHARE", false)
	gate.armOn = "INSERT INTO github_runners"
	w := newGHWorld(t, worldOpts{manualDispatch: true}, gate.install(t))
	defer gate.release()
	ctx := t.Context()
	inst := w.link(t, 501, "acme")
	profileID := w.createProfile(t, ghProfile("linux", 0))
	w.send(t, "workflow_job", job("queued", 501, 1, sandRunLinux, ""))
	w.l.Engine.Pass(ctx, w.org.ID)
	done := make(chan error, 1)
	go func() { done <- w.l.Engine.RunReconciler(ctx) }()
	t.Cleanup(func() { <-done })
	awaitUnlinkStep(t, "committed label reservation before the JIT transaction", gate.entered)
	var runnerID string
	if err := w.env.DB.Pool.QueryRow(ctx, "SELECT runner_id FROM github_runners WHERE NOT registration_removed").Scan(&runnerID); err != nil {
		t.Fatal(err)
	}

	if err := w.unlink(t, inst.GetInstallationId()); err != nil {
		t.Fatal(err)
	}
	w.assertUnlinkRetired(t, runnerID)
	gate.release()
	eventually(t, "the resumed start to observe the missing installation", func() bool {
		return strings.Contains(w.env.Logs.String(), "the GitHub installation of the runner pool is not linked or not active")
	})
	renameGitHubProfile(t, w, profileID)
	if _, err := claimLinuxLabel(t, w, ""); err != nil {
		t.Fatalf("claim the released label: %v", err)
	}
	if calls := w.gh.Calls("generate_jitconfig"); calls != 0 {
		t.Fatalf("GitHub JIT calls = %d, want 0", calls)
	}
	t.Log("Unlink released the committed reservation before JIT. A different profile claimed the old label.")
}

func TestUnlinkKeepsLabelAfterUncertainJIT(t *testing.T) {
	t.Parallel()
	w := newGHWorld(t, worldOpts{manualDispatch: true})
	ctx := t.Context()
	inst := w.link(t, 501, "acme")
	profileID := w.createProfile(t, ghProfile("linux", 0))
	w.gh.Update(func() { w.gh.FailJIT = http.StatusServiceUnavailable })
	w.send(t, "workflow_job", job("queued", 501, 1, sandRunLinux, ""))
	w.l.Engine.Pass(ctx, w.org.ID)
	done := make(chan error, 1)
	go func() { done <- w.l.Engine.RunReconciler(ctx) }()
	t.Cleanup(func() { <-done })
	eventually(t, "runner start to fail after the GitHub 503", func() bool {
		return len(w.runnersIn(t, sandrunv1.RunnerState_RUNNER_STATE_FAILED)) == 1
	})
	if calls := w.gh.Calls("generate_jitconfig"); calls != 1 {
		t.Fatalf("GitHub JIT calls = %d, want 1", calls)
	}

	if err := w.unlink(t, inst.GetInstallationId()); err != nil {
		t.Fatal(err)
	}
	renameGitHubProfile(t, w, profileID)
	_, err := claimLinuxLabel(t, w, "")
	wantCode(t, "reuse after an uncertain JIT attempt", err, connect.CodeFailedPrecondition)
	t.Log("GitHub returned 503. Unlink succeeded and the unknown registration continued to block label reuse.")
}

func TestUnlinkRetiresRegisteredRunnersOnFailure(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		jobs bool
	}{
		{name: "queued jobs", jobs: true},
		{name: "warm reserve"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w, installationID, first, second := unlinkWorld(t, tc.jobs)
			ctx := t.Context()
			failed, ok := w.gh.RunnerByName("sandrun-" + second.GetRunnerId())
			if !ok {
				t.Fatal("second runner has no registration")
			}
			w.gh.Update(func() {
				w.gh.DeleteGate = func(id int64) {
					if id == failed.ID {
						w.gh.Update(func() { w.gh.FailDelete = http.StatusServiceUnavailable })
					}
				}
			})

			wantCode(t, "partial unlink", w.unlink(t, installationID), connect.CodeUnavailable)
			w.assertUnlinkRetired(t, first.GetRunnerId())
			if !installationPresent(t, w, installationID) {
				t.Fatal("partial unlink removed the installation")
			}
			if state := w.runner(t, second.GetRunnerId()).GetState(); state != sandrunv1.RunnerState_RUNNER_STATE_WAITING_FOR_WORK {
				t.Fatalf("runner that GitHub failed to remove changed state: %v", state)
			}
			if _, ok := w.gh.RunnerByName(failed.Name); !ok || w.os.Active(w.osOrg) != 1 {
				t.Fatal("partial unlink did not preserve the second registration and sandbox")
			}
			if tc.jobs {
				for _, id := range []int64{1, 2} {
					if r := w.requestOfJob(t, id); r.GetState() != sandrunv1.RequestState_REQUEST_STATE_QUEUED {
						t.Fatalf("job %d changed state: %v", id, r)
					}
				}
			}
			if calls := w.gh.Calls("delete_runner"); calls != 2 {
				t.Fatalf("GitHub DELETE calls = %d, want 2", calls)
			}
			w.l.Engine.Pass(ctx, w.org.ID)
			if got := len(w.runners(t)); got != 3 || w.os.Active(w.osOrg) != 2 {
				t.Fatalf("replacement pass left %d stored runners and %d active sandboxes, want 3 and 2", got, w.os.Active(w.osOrg))
			}
			t.Log("GitHub 503 kept the installation active. One replacement sandbox started on the next dispatch pass.")

			w.gh.Update(func() { w.gh.FailDelete, w.gh.DeleteGate = 0, nil })
			if err := w.unlink(t, installationID); err != nil {
				t.Fatal(err)
			}
			if installationPresent(t, w, installationID) || len(w.gh.Runners()) != 0 || w.os.Active(w.osOrg) != 0 {
				t.Fatal("retry left the installation, a registration or a sandbox")
			}
		})
	}
}

// TestUnlinkMarkerWriteFailureIsInternal checks that a database failure while
// recording the removal marker is not reported as a GitHub failure.
func TestUnlinkMarkerWriteFailureIsInternal(t *testing.T) {
	t.Parallel()
	w, installationID, first, second := unlinkWorld(t, false)
	ctx := t.Context()
	// The trigger names this test's runners so tests that share the database
	// do not hit it.
	if _, err := w.env.DB.Pool.Exec(ctx, fmt.Sprintf(`
		CREATE FUNCTION fail_removal_marker() RETURNS trigger LANGUAGE plpgsql AS $$
		BEGIN
			RAISE EXCEPTION 'injected removal marker write failure';
		END;
		$$;
		CREATE TRIGGER fail_removal_marker
			BEFORE UPDATE ON github_runners
			FOR EACH ROW WHEN (NEW.registration_removed AND NEW.runner_id IN ('%s', '%s')) EXECUTE FUNCTION fail_removal_marker();`, first.GetRunnerId(), second.GetRunnerId())); err != nil {
		t.Fatal(err)
	}
	err := w.unlink(t, installationID)
	wantCode(t, "unlink with a failing marker write", err, connect.CodeInternal)
	if err != nil && strings.Contains(err.Error(), "GitHub runner registration could not be removed") {
		t.Fatalf("database failure reported as a GitHub failure: %v", err)
	}
	if w.gh.Calls("delete_runner") != 1 {
		t.Fatalf("GitHub DELETE calls = %d, want 1", w.gh.Calls("delete_runner"))
	}
	if !installationPresent(t, w, installationID) {
		t.Fatal("failed marker write removed the installation")
	}
	if state := w.runner(t, first.GetRunnerId()).GetState(); state != sandrunv1.RunnerState_RUNNER_STATE_WAITING_FOR_WORK {
		t.Fatalf("runner state after failed marker write = %v", state)
	}
}

func TestUnlinkRetirementSurvivesFinalCommitFailure(t *testing.T) {
	t.Parallel()
	w, installationID, first, second := unlinkWorld(t, true)
	ctx := t.Context()
	if _, err := w.env.DB.Pool.Exec(ctx, fmt.Sprintf(`
		CREATE FUNCTION fail_runner_retirement() RETURNS trigger LANGUAGE plpgsql AS $$
		BEGIN
			RAISE EXCEPTION 'injected runner retirement commit failure' USING ERRCODE = '40001';
		END;
		$$;
		CREATE CONSTRAINT TRIGGER fail_runner_retirement
			AFTER UPDATE ON runners DEFERRABLE INITIALLY DEFERRED
			FOR EACH ROW WHEN (NEW.state = %d) EXECUTE FUNCTION fail_runner_retirement();`, int16(sandrunv1.RunnerState_RUNNER_STATE_DELETING))); err != nil {
		t.Fatal(err)
	}
	wantCode(t, "failed runner retirement commit", w.unlink(t, installationID), connect.CodeInternal)
	if _, ok := w.gh.RunnerByName("sandrun-" + first.GetRunnerId()); ok || w.gh.Calls("delete_runner") != 1 {
		t.Fatal("the failed commit must stop unlink after the first GitHub DELETE")
	}
	if state := w.runner(t, first.GetRunnerId()).GetState(); state != sandrunv1.RunnerState_RUNNER_STATE_WAITING_FOR_WORK ||
		!installationPresent(t, w, installationID) || w.os.Active(w.osOrg) != 2 {
		t.Fatalf("the failed retirement commit left runner state %v or changed the installation or sandboxes", state)
	}
	var removed bool
	if err := w.env.DB.Pool.QueryRow(ctx, "SELECT registration_removed FROM github_runners WHERE runner_id = $1", first.GetRunnerId()).
		Scan(&removed); err != nil || !removed {
		t.Fatalf("removal marker after failed retirement commit = %v, error = %v, want it committed", removed, err)
	}
	t.Log("GitHub accepted the first removal and the marker committed. The failed runner commit kept the runner idle and stopped unlink.")

	// A dispatch pass before any unlink retry must not count the runner whose
	// registration GitHub already removed: it needs replacement capacity.
	w.l.Engine.Pass(ctx, w.org.ID)
	if got := len(w.runners(t)); got != 3 || w.os.Active(w.osOrg) != 3 {
		t.Fatalf("dispatch pass left %d stored runners and %d active sandboxes, want 3 and 3 (one replacement)", got, w.os.Active(w.osOrg))
	}
	// The replacement starts asynchronously. Unlink retires only idle runners
	// with a registration in committed steps, so wait until the replacement is
	// registered and idle. Otherwise the final rollback also rolls back the
	// deletion of a still-starting replacement and keeps its sandbox active.
	eventually(t, "the replacement runner registered and idle", func() bool {
		return len(w.runnersIn(t, sandrunv1.RunnerState_RUNNER_STATE_WAITING_FOR_WORK)) == 3 && len(w.gh.Runners()) == 2
	})
	t.Log("The dispatch pass excluded the runner without a registration and started a replacement.")

	if _, err := w.env.DB.Pool.Exec(ctx, "DROP TRIGGER fail_runner_retirement ON runners"); err != nil {
		t.Fatal(err)
	}
	// Simulate a marker left by an older unlink implementation.
	if _, err := w.env.DB.Pool.Exec(ctx, "UPDATE github_runners SET registration_removed = true WHERE runner_id = $1", second.GetRunnerId()); err != nil {
		t.Fatal(err)
	}
	reg, ok := w.gh.RunnerByName("sandrun-" + second.GetRunnerId())
	if !ok {
		t.Fatal("second runner has no registration")
	}
	w.gh.ForgetRunner(reg.ID)
	if _, err := w.env.DB.Pool.Exec(ctx, `
		CREATE FUNCTION fail_final_unlink() RETURNS trigger LANGUAGE plpgsql AS $$
		BEGIN
			RAISE EXCEPTION 'injected unlink commit failure' USING ERRCODE = '40001';
		END;
		$$;
		CREATE CONSTRAINT TRIGGER fail_final_unlink
			AFTER DELETE ON github_installations DEFERRABLE INITIALLY DEFERRED
			FOR EACH ROW EXECUTE FUNCTION fail_final_unlink();`); err != nil {
		t.Fatal(err)
	}
	wantCode(t, "failed final unlink commit", w.unlink(t, installationID), connect.CodeInternal)
	w.assertUnlinkRetired(t, first.GetRunnerId())
	w.assertUnlinkRetired(t, second.GetRunnerId())
	if !installationPresent(t, w, installationID) || w.os.Active(w.osOrg) != 0 {
		t.Fatal("final rollback failed to preserve the link or kept retired sandboxes")
	}
	for _, id := range []int64{1, 2} {
		if r := w.requestOfJob(t, id); r.GetState() != sandrunv1.RequestState_REQUEST_STATE_QUEUED {
			t.Fatalf("final rollback did not preserve job %d: %v", id, r)
		}
	}
	if w.gh.Calls("delete_runner") != 2 {
		t.Fatalf("GitHub DELETE calls = %d, want 2: the first runner and the replacement; the stored markers skip the others", w.gh.Calls("delete_runner"))
	}
	t.Log("Stored markers retired both runners and unlink removed the replacement registration. PostgreSQL rejected the final commit and kept both jobs queued.")

	if _, err := w.env.DB.Pool.Exec(ctx, "DROP TRIGGER fail_final_unlink ON github_installations"); err != nil {
		t.Fatal(err)
	}
	if err := w.unlink(t, installationID); err != nil {
		t.Fatal(err)
	}
	for _, id := range []int64{1, 2} {
		r := w.requestOfJob(t, id)
		if r.GetState() != sandrunv1.RequestState_REQUEST_STATE_CANCELED ||
			r.GetEndReason() != sandrunv1.RequestEndReason_REQUEST_END_REASON_INTEGRATION_REMOVED {
			t.Fatalf("unlink retry did not cancel job %d: %v", id, r)
		}
	}
	var audits int
	if err := w.env.DB.Pool.QueryRow(ctx, "SELECT count(*) FROM audit_events WHERE organization_id = $1 AND action = $2",
		w.org.ID, int16(sandrunv1.AuditAction_AUDIT_ACTION_GITHUB_INSTALLATION_UNLINKED)).Scan(&audits); err != nil || audits != 1 {
		t.Fatalf("unlink audit count = %d, error = %v, want 1", audits, err)
	}
}

func unlinkWorld(t *testing.T, queuedJobs bool, options ...testenv.Option) (*ghWorld, string, *sandrunv1.Runner, *sandrunv1.Runner) {
	t.Helper()
	w := newGHWorld(t, worldOpts{manualDispatch: true}, options...)
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = w.l.Engine.RunReconciler(ctx)
	}()
	w.stopReconciler = sync.OnceFunc(func() {
		cancel()
		<-done
	})
	t.Cleanup(w.stopReconciler)
	inst := w.link(t, 501, "acme")
	if queuedJobs {
		w.createProfile(t, ghProfile("linux", 0))
		for _, id := range []int64{1, 2} {
			w.send(t, "workflow_job", job("queued", 501, id, sandRunLinux, ""))
		}
	} else {
		w.createProfile(t, ghProfile("linux", 2))
	}
	w.l.Engine.Pass(ctx, w.org.ID)
	waiting := sandrunv1.RunnerState_RUNNER_STATE_WAITING_FOR_WORK
	eventually(t, "two registered idle runners", func() bool { return len(w.runnersIn(t, waiting)) == 2 })
	runners := w.runnersIn(t, waiting)
	var firstID string
	if err := w.env.DB.Pool.QueryRow(ctx, "SELECT runner_id FROM runners ORDER BY runner_id LIMIT 1").Scan(&firstID); err != nil {
		t.Fatal(err)
	}
	if runners[0].GetRunnerId() != firstID {
		runners[0], runners[1] = runners[1], runners[0]
	}
	return w, inst.GetInstallationId(), runners[0], runners[1]
}

func (w *ghWorld) unlink(t *testing.T, installationID string) error {
	t.Helper()
	_, err := w.env.User(w.org.Admin).GitHub.UnlinkGitHubInstallation(t.Context(), connect.NewRequest(&sandrunv1.UnlinkGitHubInstallationRequest{
		OrganizationId: w.org.ID, InstallationId: installationID,
	}))
	return err
}

func (w *ghWorld) assertUnlinkRetired(t *testing.T, runnerID string) {
	t.Helper()
	r := w.runner(t, runnerID)
	if state := r.GetState(); (state != sandrunv1.RunnerState_RUNNER_STATE_DELETING && state != sandrunv1.RunnerState_RUNNER_STATE_DELETED) ||
		r.GetEndReason() != sandrunv1.RunnerEndReason_RUNNER_END_REASON_CLEAN_UP {
		t.Fatalf("runner %s did not retire with CLEAN_UP: %v", runnerID, r)
	}
	var removed bool
	if err := w.env.DB.Pool.QueryRow(t.Context(), "SELECT registration_removed FROM github_runners WHERE runner_id = $1", runnerID).
		Scan(&removed); err != nil || !removed {
		t.Fatalf("runner %s registration removed = %v, error = %v", runnerID, removed, err)
	}
	if _, ok := w.gh.RunnerByName("sandrun-" + runnerID); ok {
		t.Fatalf("runner %s still registered at GitHub", runnerID)
	}
}

func awaitUnlinkStep[T any](t *testing.T, step string, ch <-chan T) T {
	t.Helper()
	select {
	case value := <-ch:
		return value
	case <-time.After(10 * time.Second):
		t.Fatalf("timed out waiting for %s", step)
		var zero T
		return zero
	}
}

const (
	// unlinkFinalWindow bounds the wait for the final unlink result once the
	// GitHub deletion gate is open.
	unlinkFinalWindow = 15 * time.Second
	// unlinkPassWindow bounds one dispatch pass in that wait. A pass takes
	// milliseconds, so a longer pass is stalled.
	unlinkPassWindow = 10 * time.Second
)

// awaitUnlinkWithDispatch runs dispatch passes until the unlink result arrives
// on done, and returns that result. Each pass gets a context that expires after
// passWindow, so a blocked pass returns instead of holding the test goroutine.
// The wait fails with a message that names the stalled phase: one dispatch
// pass, or the final unlink result when passes keep returning but the unlink
// does not finish within finalWindow. A result is accepted only when it is
// read before finalWindow ends. A pass can run past that deadline, so the
// helper checks the deadline again when it reads the result that arrived
// during the pass, and a late result fails the wait like a missing one.
func awaitUnlinkWithDispatch(t pollT, parent context.Context, finalWindow, passWindow time.Duration, done <-chan error, pass func(context.Context)) error {
	t.Helper()
	deadline := time.Now().Add(finalWindow)
	for {
		select {
		case err := <-done:
			if !time.Now().Before(deadline) {
				t.Fatalf("timed out after %s waiting for the final unlink result: the result arrived after the deadline", finalWindow)
				return nil
			}
			return err
		default:
		}
		if !time.Now().Before(deadline) {
			t.Fatalf("timed out after %s waiting for the final unlink result", finalWindow)
			return nil
		}
		passCtx, cancelPass := context.WithTimeout(parent, passWindow)
		pass(passCtx)
		stalled := passCtx.Err() != nil && parent.Err() == nil
		cancelPass()
		if stalled {
			select {
			case err := <-done:
				if time.Now().Before(deadline) {
					return err
				}
			default:
			}
			t.Fatalf("timed out after %s waiting for a dispatch pass during unlink to return", passWindow)
			return nil
		}
	}
}

// waitInstallationLock waits until a statement waits for the row lock of a
// GitHub installation in the given mode. It queries on the observer connection,
// not the application pool, and its deadline covers every query.
func waitInstallationLock(t *testing.T, observer *pgx.Conn, mode string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), eventuallyWindow)
	defer cancel()
	ticker := time.NewTicker(20 * time.Millisecond)
	defer ticker.Stop()
	pattern := "SELECT % FROM github_installations WHERE github_installation_id = $1 FOR " + mode
	for {
		var waiting bool
		if err := observer.QueryRow(ctx, `SELECT EXISTS (
			SELECT 1 FROM pg_stat_activity WHERE datname = current_database()
			AND wait_event_type = 'Lock' AND query LIKE $1
		)`, pattern).Scan(&waiting); err != nil {
			t.Fatalf("observe an installation row lock wait for %s: %v", mode, err)
		}
		if waiting {
			return
		}
		select {
		case <-ctx.Done():
			t.Fatalf("timed out waiting for an installation row lock wait for %s: %v", mode, ctx.Err())
		case <-ticker.C:
		}
	}
}

func installationPresent(t *testing.T, w *ghWorld, installationID string) bool {
	t.Helper()
	return installationPresentOn(t, w.env.DB.Pool, installationID)
}

// installationPresentOn reads the installation link on the given connection.
// A fixture that stages operations on every pool connection passes its
// dedicated observer connection. The read has a deadline that covers the query.
func installationPresentOn(t *testing.T, conn interface {
	QueryRow(context.Context, string, ...any) pgx.Row
}, installationID string) bool {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	var present bool
	if err := conn.QueryRow(ctx, "SELECT EXISTS (SELECT 1 FROM github_installations WHERE installation_id = $1)", installationID).
		Scan(&present); err != nil {
		t.Fatal(err)
	}
	return present
}

// TestUnlinkSettlesPendingDeletingRegistration checks that unlink does not
// drop the registration retry of an unbound DELETING runner. While GitHub
// cannot remove the registration, unlink fails and keeps the link and the
// sandbox. After recovery, unlink removes the registration and records it.
func TestUnlinkSettlesPendingDeletingRegistration(t *testing.T) {
	t.Parallel()
	w, installationID, _, second := unlinkWorld(t, false)
	ctx := t.Context()
	registered, ok := w.gh.RunnerByName("sandrun-" + second.GetRunnerId())
	if !ok {
		t.Fatal("second runner has no registration")
	}
	// A GitHub 503 left the registration of the deleting runner pending.
	w.gh.Update(func() {
		w.gh.DeleteGate = func(id int64) {
			if id == registered.ID {
				w.gh.Update(func() { w.gh.FailDelete = http.StatusServiceUnavailable })
			}
		}
	})
	if _, err := w.env.DB.Pool.Exec(ctx, "UPDATE runners SET state = $1, end_reason = $2 WHERE runner_id = $3",
		int16(sandrunv1.RunnerState_RUNNER_STATE_DELETING), int16(sandrunv1.RunnerEndReason_RUNNER_END_REASON_DELETED_BY_USER), second.GetRunnerId()); err != nil {
		t.Fatal(err)
	}

	wantCode(t, "unlink with a pending registration", w.unlink(t, installationID), connect.CodeUnavailable)
	if !installationPresent(t, w, installationID) {
		t.Fatal("unlink removed the installation while a DELETING registration was pending")
	}
	if _, ok := w.gh.RunnerByName(registered.Name); !ok {
		t.Fatal("unlink lost the GitHub registration of the DELETING runner")
	}
	if !slices.ContainsFunc(w.os.Sandboxes(w.osOrg), func(sb *ownsandv1.Sandbox) bool {
		return sb.GetSandboxId() == second.GetOwnsandSandboxId() && !ownsand.IsTerminal(sb.GetState())
	}) {
		t.Fatal("unlink did not keep the sandbox of the DELETING runner")
	}
	var removed bool
	if err := w.env.DB.Pool.QueryRow(ctx, "SELECT registration_removed FROM github_runners WHERE runner_id = $1", second.GetRunnerId()).Scan(&removed); err != nil || removed {
		t.Fatalf("pending registration removed = %v, error = %v, want false", removed, err)
	}

	w.gh.Update(func() { w.gh.FailDelete, w.gh.DeleteGate = 0, nil })
	if err := w.unlink(t, installationID); err != nil {
		t.Fatal(err)
	}
	if installationPresent(t, w, installationID) {
		t.Fatal("retry left the installation")
	}
	if _, ok := w.gh.RunnerByName(registered.Name); ok {
		t.Fatal("retry left the GitHub registration of the DELETING runner")
	}
	if err := w.env.DB.Pool.QueryRow(ctx, "SELECT registration_removed FROM github_runners WHERE runner_id = $1", second.GetRunnerId()).Scan(&removed); err != nil || !removed {
		t.Fatalf("settled registration removed = %v, error = %v, want true", removed, err)
	}
	if r := w.runner(t, second.GetRunnerId()); r.GetEndReason() != sandrunv1.RunnerEndReason_RUNNER_END_REASON_DELETED_BY_USER {
		t.Fatalf("DELETING runner end reason = %v, want DELETED_BY_USER", r.GetEndReason())
	}
}
