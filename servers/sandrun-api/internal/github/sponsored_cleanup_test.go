// SPDX-License-Identifier: FSL-1.1-ALv2

package github_test

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/servers/sandrun-api/internal/db"
	"github.com/delinoio/mono/servers/sandrun-api/internal/profile"
)

func TestSponsoredNoDeviceDuringProfileDeletion(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name         string
		cleanupFirst bool
		expired      bool
		reconcile    bool
	}{
		{name: "deletion_first"},
		{name: "cleanup_first", cleanupFirst: true},
		{name: "cleanup_first_expired", cleanupFirst: true, expired: true},
		{name: "deletion_first_reconcile", reconcile: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := newGHWorld(t, worldOpts{manualDispatch: true})
			const installation, sponsor, other = 501, 9001, 9002
			w.link(t, installation, "acme")
			profileID := w.createProfile(t, ghProfile("linux", 0))
			w.createProfile(t, ghProfile("other", 0))
			w.send(t, "workflow_job", job("queued", installation, sponsor, sandRunLinux, ""))
			sponsorID := w.requestOfJob(t, sponsor).GetRequestId()
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			var workers sync.WaitGroup
			defer func() {
				cancel()
				workers.Wait()
			}()
			observer := newGitHubLockObserver(t, ctx, w)

			prepared, deleteProfile := make(chan struct{}), make(chan struct{})
			w.l.Profiles.OnDeletion(profile.DeletionHook{
				Name: "gate after work cleanup",
				Prepare: func(ctx context.Context, _, _ string) error {
					close(prepared)
					select {
					case <-deleteProfile:
						return nil
					case <-ctx.Done():
						return ctx.Err()
					}
				},
			})
			deletion := make(chan error, 1)
			workers.Go(func() {
				_, err := w.env.User(w.org.Admin).Profile.DeleteRunnerProfile(ctx, connect.NewRequest(&sandrunv1.DeleteRunnerProfileRequest{
					OrganizationId: w.org.ID, RunnerProfileId: profileID,
				}))
				deletion <- err
			})
			select {
			case <-prepared:
			case <-ctx.Done():
				t.Fatal("deletion did not reach the prepare gate")
			}

			var calls atomic.Int32
			creates := make(chan *ownsandv1.CreateSandboxRequest, 8)
			rejectCreate := make(chan struct{})
			factory := newCreateSandboxPeer(t, func(ctx context.Context, req *ownsandv1.CreateSandboxRequest) error {
				call := calls.Add(1)
				select {
				case creates <- req:
				case <-ctx.Done():
					return ctx.Err()
				}
				if tc.reconcile && call == 1 {
					return context.DeadlineExceeded
				}
				select {
				case <-rejectCreate:
					return connect.NewError(connect.CodeFailedPrecondition, errors.New("no eligible device"))
				case <-ctx.Done():
					return ctx.Err()
				}
			})
			client, err := factory.New(w.osOrg, "osk_"+strings.Repeat("a", 43))
			if err != nil {
				t.Fatal(err)
			}
			w.os.SetCreateRequestHook(func(ctx context.Context, req *ownsandv1.CreateSandboxRequest) error {
				_, err := client.CreateSandbox(ctx, req)
				return err
			})
			awaitCreate := func() *ownsandv1.CreateSandboxRequest {
				t.Helper()
				select {
				case req := <-creates:
					return req
				case <-ctx.Done():
					t.Fatal("OwnSand never received CreateSandbox")
					return nil
				}
			}
			dispatchDone := make(chan struct{})
			workers.Go(func() {
				defer close(dispatchDone)
				w.l.Engine.Pass(ctx, w.org.ID)
			})
			first := awaitCreate()
			if tc.reconcile {
				select {
				case <-dispatchDone:
				case <-ctx.Done():
					t.Fatal("dispatcher did not return after the deadline error")
				}
				workers.Go(func() { _ = w.l.Engine.RunReconciler(ctx) })
				if retry := awaitCreate(); first.GetIdempotencyKey() == "" || !proto.Equal(first, retry) {
					t.Fatal("reconciliation changed the stored create or its idempotency key")
				}
				t.Log("The reconciler reused the original OwnSand create parameters and idempotency key.")
			}
			var runnerID, storedSponsor string
			if err := w.env.DB.Pool.QueryRow(ctx, `SELECT runner_id::text, sponsor_request_id::text FROM runners
				WHERE runner_profile_id = $1 AND request_id IS NULL AND ownsand_sandbox_id IS NULL`, profileID).Scan(&runnerID, &storedSponsor); err != nil || storedSponsor != sponsorID {
				t.Fatalf("late unbound reservation: runner %q, sponsor %q, error %v", runnerID, storedSponsor, err)
			}
			if tc.expired {
				w.env.Clock.Advance(2 * time.Hour)
			}
			w.send(t, "workflow_job", job("queued", installation, other, []string{"self-hosted", "sandrun-other"}, ""))
			otherBefore := w.requestOfJob(t, other)
			if otherBefore.GetState() != sandrunv1.RequestState_REQUEST_STATE_QUEUED {
				t.Fatalf("unrelated job before cleanup: %v", otherBefore)
			}

			// Hold the sponsor so whichever operation starts first keeps its
			// other locks until the second operation reaches its lock wait.
			barrier := beginGitHubTestBarrier(t, ctx, w, "sponsor barrier")
			defer rollbackGitHubTestBarrier(t, barrier)
			if _, err := barrier.Exec(ctx, "UPDATE requests SET start_attempts = 1 WHERE request_id = $1", sponsorID); err != nil {
				t.Fatal(err)
			}
			barrierPID := int32(barrier.Conn().PgConn().PID())
			// The backend of the cleanup that the retried create starts, which
			// the reconcile case must see finish before it stops the reconciler.
			var retryCleanupPID int32
			if tc.cleanupFirst {
				close(rejectCreate)
				cleanupPID, _ := waitForGitHubTestLockMatchingSQL(t, ctx, observer, []int32{barrierPID}, "%FROM requests WHERE request_id =% FOR UPDATE")
				close(deleteProfile)
				waitForGitHubTestLockMatchingSQL(t, ctx, observer, []int32{cleanupPID}, "SELECT 1 FROM runner_profiles WHERE % FOR UPDATE")
			} else {
				close(deleteProfile)
				deletePID, _ := waitForGitHubTestLockMatchingSQL(t, ctx, observer, []int32{barrierPID}, "SELECT request_id::text FROM requests WHERE % FOR UPDATE")
				close(rejectCreate)
				// Without the profile lock, cleanup waits for the sponsor while
				// holding the runner. Release the barrier in either case so
				// PostgreSQL can surface the resulting deadlock.
				cleanupPID, query := waitForGitHubTestLockMatchingSQL(t, ctx, observer, []int32{deletePID, barrierPID},
					"SELECT 1 FROM runner_profiles WHERE % FOR SHARE", "%FROM requests WHERE request_id =% FOR UPDATE")
				retryCleanupPID = cleanupPID
				if !strings.HasSuffix(query, "FOR SHARE") {
					t.Error("cleanup waited for the sponsor before taking the profile lock")
				}
			}
			if err := barrier.Commit(ctx); err != nil {
				t.Fatal(err)
			}
			select {
			case err := <-deletion:
				if err != nil {
					t.Errorf("delete profile: %v", err)
				}
			case <-ctx.Done():
				t.Fatal("profile deletion did not finish")
			}
			select {
			case <-dispatchDone:
			case <-ctx.Done():
				t.Fatal("dispatch did not finish")
			}
			if tc.reconcile {
				// The retried create's cleanup waited for the profile lock that
				// the deletion held. Stopping the reconciler while that cleanup is
				// still running cancels its transaction and logs a failed cleanup,
				// which the log check below reports as a product failure.
				waitForGitHubTestBackendIdle(t, ctx, observer, retryCleanupPID)
				cancel()
				workers.Wait()
			}

			if logs := w.env.Logs.String(); strings.Contains(logs, "40P01") || strings.Contains(logs, "dispatch_drop_runner_failed") {
				t.Error("SandRun logged a failed cleanup or deadlock")
			}
			_, err = w.env.User(w.org.Admin).Profile.GetRunnerProfile(t.Context(), connect.NewRequest(&sandrunv1.GetRunnerProfileRequest{
				OrganizationId: w.org.ID, RunnerProfileId: profileID,
			}))
			wantCode(t, "get deleted profile", err, connect.CodeNotFound)
			wantState, wantReason := sandrunv1.RequestState_REQUEST_STATE_CANCELED, sandrunv1.RequestEndReason_REQUEST_END_REASON_PROFILE_DELETED
			wantRunner, wantRunnerReason := sandrunv1.RunnerState_RUNNER_STATE_DELETED, sandrunv1.RunnerEndReason_RUNNER_END_REASON_CLEAN_UP
			if tc.cleanupFirst {
				wantState, wantReason = sandrunv1.RequestState_REQUEST_STATE_FAILED, sandrunv1.RequestEndReason_REQUEST_END_REASON_NO_ELIGIBLE_DEVICE
				wantRunner, wantRunnerReason = sandrunv1.RunnerState_RUNNER_STATE_FAILED, sandrunv1.RunnerEndReason_RUNNER_END_REASON_START_FAILED
				if tc.expired {
					wantState, wantReason = sandrunv1.RequestState_REQUEST_STATE_EXPIRED, sandrunv1.RequestEndReason_REQUEST_END_REASON_MAX_QUEUE_WAIT
				}
			}
			if got := w.requestOfJob(t, sponsor); got.GetState() != wantState || got.GetEndReason() != wantReason ||
				got.GetStartAttempts() != 1 || got.GetRunnerId() != "" {
				t.Fatalf("sponsor after deletion: %v", got)
			}
			if got := w.runner(t, runnerID); got.GetState() != wantRunner || got.GetEndReason() != wantRunnerReason ||
				got.GetRequestId() != "" || got.GetOwnsandSandboxId() != "" {
				t.Fatalf("runner after deletion: %v", got)
			}
			if got := w.requestOfJob(t, other); !proto.Equal(got, otherBefore) {
				t.Fatalf("cleanup changed the unrelated queued job: %v", got)
			}
			t.Logf("Deletion committed. Runner end reason: %s. Sponsor end reason: %s. The start-attempt count remained 1.", wantRunnerReason, wantReason)
		})
	}
}

// TestSponsoredNoDeviceDuringDeactivation covers a definitive no-device result
// for an unbound sponsored runner that races with the deactivation of the
// installation. Deactivation locks open requests and then idle runners, so the
// cleanup must lock the sponsor before the runner instead of the reverse.
func TestSponsoredNoDeviceDuringDeactivation(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name         string
		cleanupFirst bool
	}{
		{name: "deactivation_first"},
		{name: "cleanup_first", cleanupFirst: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := newGHWorld(t, worldOpts{manualDispatch: true})
			const installation, sponsor = 501, 9001
			w.link(t, installation, "acme")
			profileID := w.createProfile(t, ghProfile("linux", 0))
			w.send(t, "workflow_job", job("queued", installation, sponsor, sandRunLinux, ""))
			sponsorID := w.requestOfJob(t, sponsor).GetRequestId()
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			var workers sync.WaitGroup
			defer func() {
				cancel()
				workers.Wait()
			}()
			observer := newGitHubLockObserver(t, ctx, w)

			creates := make(chan struct{}, 8)
			rejectCreate := make(chan struct{})
			factory := newCreateSandboxPeer(t, func(ctx context.Context, _ *ownsandv1.CreateSandboxRequest) error {
				select {
				case creates <- struct{}{}:
				case <-ctx.Done():
					return ctx.Err()
				}
				select {
				case <-rejectCreate:
					return connect.NewError(connect.CodeFailedPrecondition, errors.New("no eligible device"))
				case <-ctx.Done():
					return ctx.Err()
				}
			})
			client, err := factory.New(w.osOrg, "osk_"+strings.Repeat("a", 43))
			if err != nil {
				t.Fatal(err)
			}
			w.os.SetCreateRequestHook(func(ctx context.Context, req *ownsandv1.CreateSandboxRequest) error {
				_, err := client.CreateSandbox(ctx, req)
				return err
			})
			dispatchDone := make(chan struct{})
			workers.Go(func() {
				defer close(dispatchDone)
				w.l.Engine.Pass(ctx, w.org.ID)
			})
			select {
			case <-creates:
			case <-ctx.Done():
				t.Fatal("OwnSand never received CreateSandbox")
			}
			var runnerID, storedSponsor string
			if err := w.env.DB.Pool.QueryRow(ctx, `SELECT runner_id::text, sponsor_request_id::text FROM runners
				WHERE runner_profile_id = $1 AND request_id IS NULL AND ownsand_sandbox_id IS NULL`, profileID).Scan(&runnerID, &storedSponsor); err != nil || storedSponsor != sponsorID {
				t.Fatalf("unbound sponsored reservation: runner %q, sponsor %q, error %v", runnerID, storedSponsor, err)
			}

			// Hold the sponsor so that whichever operation starts first waits
			// for it before the second operation arrives.
			barrier := beginGitHubTestBarrier(t, ctx, w, "sponsor barrier")
			defer rollbackGitHubTestBarrier(t, barrier)
			if _, err := barrier.Exec(ctx, "UPDATE requests SET start_attempts = 1 WHERE request_id = $1", sponsorID); err != nil {
				t.Fatal(err)
			}
			barrierPID := int32(barrier.Conn().PgConn().PID())
			const cleanupQuery = "%FROM requests WHERE request_id =% FOR UPDATE"
			const deactivationQuery = "SELECT request_id::text, state FROM requests%WHERE organization_id =%FOR UPDATE"
			deactivation := make(chan int, 1)
			startDeactivation := func() {
				// The webhook only deactivates when GitHub reports the suspension.
				w.gh.SetSuspended(installation, true)
				workers.Go(func() {
					// The scenario context cancels the HTTP request, so
					// workers.Wait() cannot block on an unanswered delivery.
					_, status := w.gh.SendContext(ctx, "installation", installationEvent("suspend", installation, "acme"))
					deactivation <- status
				})
			}
			// requireRunnerUnlocked proves that the waiting cleanup does not
			// hold the runner: a NOWAIT lock must succeed at once.
			requireRunnerUnlocked := func() {
				t.Helper()
				// The waiting cleanup and deactivation can hold every pool
				// connection, so the probe uses a dedicated one.
				probe := beginGitHubTestBarrier(t, ctx, w, "runner lock probe")
				defer rollbackGitHubTestBarrier(t, probe)
				var locked string
				if err := probe.QueryRow(ctx, "SELECT runner_id::text FROM runners WHERE runner_id = $1 FOR UPDATE NOWAIT", runnerID).Scan(&locked); err != nil {
					t.Fatalf("cleanup holds the runner lock while it waits for the sponsor: %v", err)
				}
			}
			if tc.cleanupFirst {
				close(rejectCreate)
				cleanupPID, _ := waitForGitHubTestLockMatchingSQL(t, ctx, observer, []int32{barrierPID}, cleanupQuery)
				requireRunnerUnlocked()
				startDeactivation()
				waitForGitHubTestLockMatchingSQL(t, ctx, observer, []int32{barrierPID, cleanupPID}, deactivationQuery)
			} else {
				startDeactivation()
				deactivationPID, _ := waitForGitHubTestLockMatchingSQL(t, ctx, observer, []int32{barrierPID}, deactivationQuery)
				close(rejectCreate)
				waitForGitHubTestLockMatchingSQL(t, ctx, observer, []int32{barrierPID, deactivationPID}, cleanupQuery)
				requireRunnerUnlocked()
			}
			if err := barrier.Commit(ctx); err != nil {
				t.Fatal(err)
			}
			select {
			case status := <-deactivation:
				if status != http.StatusNoContent {
					t.Errorf("suspend webhook returned HTTP %d, want %d", status, http.StatusNoContent)
				}
			case <-ctx.Done():
				t.Fatal("deactivation did not finish")
			}
			select {
			case <-dispatchDone:
			case <-ctx.Done():
				t.Fatal("dispatch did not finish")
			}

			if logs := w.env.Logs.String(); strings.Contains(logs, "40P01") || strings.Contains(logs, "dispatch_drop_runner_failed") {
				t.Error("SandRun logged a failed cleanup or deadlock")
			}
			wantState, wantReason := sandrunv1.RequestState_REQUEST_STATE_CANCELED, sandrunv1.RequestEndReason_REQUEST_END_REASON_INTEGRATION_REMOVED
			// The deactivation commits the idle runner as DELETING. The webhook
			// answers HTTP 204 first and then deletes the sandbox in the
			// background, so the runner reaches DELETED shortly after the answer.
			wantRunner, wantRunnerReason := sandrunv1.RunnerState_RUNNER_STATE_DELETED, sandrunv1.RunnerEndReason_RUNNER_END_REASON_CLEAN_UP
			if tc.cleanupFirst {
				wantState, wantReason = sandrunv1.RequestState_REQUEST_STATE_FAILED, sandrunv1.RequestEndReason_REQUEST_END_REASON_NO_ELIGIBLE_DEVICE
				wantRunner, wantRunnerReason = sandrunv1.RunnerState_RUNNER_STATE_FAILED, sandrunv1.RunnerEndReason_RUNNER_END_REASON_START_FAILED
			}
			if got := w.requestOfJob(t, sponsor); got.GetState() != wantState || got.GetEndReason() != wantReason ||
				got.GetStartAttempts() != 1 || got.GetRunnerId() != "" {
				t.Fatalf("sponsor after deactivation: %v", got)
			}
			if !tc.cleanupFirst {
				eventually(t, "the deactivated runner to finish its background deletion", func() bool {
					return w.runner(t, runnerID).GetState() == wantRunner
				})
			}
			if got := w.runner(t, runnerID); got.GetState() != wantRunner || got.GetEndReason() != wantRunnerReason ||
				got.GetRequestId() != "" || got.GetOwnsandSandboxId() != "" {
				t.Fatalf("runner after deactivation: %v", got)
			}
			t.Logf("Deactivation committed with HTTP 204. Runner end reason: %s. Sponsor end reason: %s.", wantRunnerReason, wantReason)
		})
	}
}

func waitForSponsoredCleanupLock(t *testing.T, ctx context.Context, w *ghWorld, blockers []int32, patterns ...string) (int32, string) {
	t.Helper()
	return waitForGitHubTestLockMatchingSQL(t, ctx, w.env.DB.Pool, blockers, patterns...)
}

// waitForGitHubTestBackendIdle waits until the PostgreSQL backend has finished
// the transaction that it ran. A backend that waited for a lock stays active
// until it gets the lock and idles again after its transaction ends.
func waitForGitHubTestBackendIdle(t *testing.T, ctx context.Context, conn db.Querier, pid int32) {
	t.Helper()
	for {
		var state string
		if err := conn.QueryRow(ctx, "SELECT COALESCE((SELECT state FROM pg_stat_activity WHERE pid = $1), 'idle')", pid).Scan(&state); err != nil {
			t.Fatalf("observe PostgreSQL backend %d: %v", pid, err)
		}
		if state == "idle" {
			t.Logf("PostgreSQL backend %d finished its transaction", pid)
			return
		}
		select {
		case <-ctx.Done():
			t.Fatalf("PostgreSQL backend %d did not finish its transaction (state %s)", pid, state)
		case <-time.After(10 * time.Millisecond):
		}
	}
}

func waitForGitHubTestLockMatchingSQL(t *testing.T, ctx context.Context, conn db.Querier, blockers []int32, patterns ...string) (int32, string) {
	t.Helper()
	pid, query, err := queryGitHubTestLock(ctx, conn, `SELECT pid, query FROM pg_stat_activity
		WHERE datname = current_database() AND pid <> pg_backend_pid()
			AND pg_blocking_pids(pid) && $1::int[] AND query LIKE ANY($2) LIMIT 1`, blockers, patterns)
	if err != nil {
		t.Fatalf("observe PostgreSQL lock wait for %s: %v", strings.Join(patterns, " or "), err)
	}
	t.Logf("PostgreSQL backend %d waited on %s", pid, query)
	return int32(pid), query
}
