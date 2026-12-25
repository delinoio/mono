// SPDX-License-Identifier: FSL-1.1-ALv2

package github_test

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/servers/sandrun-api/internal/api"
	"github.com/delinoio/mono/servers/sandrun-api/internal/app"
	"github.com/delinoio/mono/servers/sandrun-api/internal/db"
	"github.com/delinoio/mono/servers/sandrun-api/internal/githubapi"
	"github.com/delinoio/mono/servers/sandrun-api/internal/layers"
	"github.com/delinoio/mono/servers/sandrun-api/internal/lease"
	"github.com/delinoio/mono/servers/sandrun-api/internal/testenv"
)

func TestSurplusLeaseRecovery(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name  string
		warm  int32
		retry bool
	}{
		{name: "last queued job"},
		{name: "queued job and warm reserve", warm: 1, retry: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := newGHWorld(t, worldOpts{manualDispatch: true})
			w.link(t, 501, "acme")
			w.createProfile(t, ghProfile("linux", tc.warm))
			stopDrivers := runSurplusTestDrivers(t, w)
			waiting := sandrunv1.RunnerState_RUNNER_STATE_WAITING_FOR_WORK
			for i := 0; i < int(tc.warm)+1; i++ {
				w.send(t, "workflow_job", job("queued", 501, int64(i+1), sandRunLinux, ""))
			}
			w.l.Engine.Pass(t.Context(), w.org.ID)
			// The dispatcher fills the reserve after queued demand is covered.
			w.l.Engine.Pass(t.Context(), w.org.ID)
			eventually(t, "idle pool runners", func() bool {
				return len(w.runnersIn(t, waiting)) == 2*int(tc.warm)+1
			})
			idle := w.runnersIn(t, waiting)
			newest := idle[0]
			for _, r := range idle[1:] {
				if r.GetCreatedAt().AsTime().After(newest.GetCreatedAt().AsTime()) ||
					(r.GetCreatedAt().AsTime().Equal(newest.GetCreatedAt().AsTime()) && r.GetRunnerId() > newest.GetRunnerId()) {
					newest = r
				}
			}
			runnerName := "sandrun-" + newest.GetRunnerId()
			if _, ok := w.gh.RunnerByName(runnerName); !ok {
				t.Fatal("newest runner has no GitHub registration")
			}

			var sandboxDeleted, orderViolation atomic.Bool
			w.os.SetDeleteHook(func(context.Context) error {
				if _, ok := w.gh.RunnerByName(runnerName); ok {
					orderViolation.Store(true)
				}
				sandboxDeleted.Store(true)
				return nil
			})
			if tc.retry {
				w.gh.Update(func() { w.gh.FailDelete = http.StatusServiceUnavailable })
			}
			completion := job("completed", 501, 1, sandRunLinux, "")
			guid := w.send(t, "workflow_job", completion)
			w.l.GitHub.Wait()
			ended := w.requestOfJob(t, 1)
			if ended.GetState() != sandrunv1.RequestState_REQUEST_STATE_CANCELED ||
				ended.GetEndReason() != sandrunv1.RequestEndReason_REQUEST_END_REASON_CANCELED_BY_SOURCE ||
				pendingSurplusGeneration(t, w) == "" || sandboxDeleted.Load() {
				t.Fatalf("completion did not leave durable cleanup work: %v", ended)
			}

			stopDrivers()
			w.env.Stop()
			if _, err := w.env.DB.Pool.Exec(t.Context(), "DELETE FROM instance_leases WHERE lease_name = $1 AND holder = 'manual-dispatch'", lease.Name); err != nil {
				t.Fatal(err)
			}
			replica := w.env.NewReplica(t, testenv.WithLayerOptions(layers.Options{OwnSand: w.os, GitHub: w.githubOptions(w.env.Clock.Now)}, &layers.Layers{}))
			w.env = replica
			w.gh.Target = replica.Server.URL + "/webhooks/github"
			w.gh.TargetClient = replica.Server.Client()

			if tc.retry {
				eventually(t, "transient GitHub removal failure", func() bool {
					return strings.Contains(replica.Logs.String(), "github_surplus_delete_failed")
				})
				if w.runner(t, newest.GetRunnerId()).GetState() != waiting || sandboxDeleted.Load() || pendingSurplusGeneration(t, w) == "" {
					t.Fatal("failed registration removal lost the runner or pending check")
				}
				w.gh.Update(func() { w.gh.FailDelete = 0 })
			}
			eventually(t, "newest runner deleted after lease acquisition", func() bool {
				return w.runner(t, newest.GetRunnerId()).GetState() == sandrunv1.RunnerState_RUNNER_STATE_DELETED
			})
			if r := w.runner(t, newest.GetRunnerId()); r.GetEndReason() != sandrunv1.RunnerEndReason_RUNNER_END_REASON_SURPLUS ||
				!sandboxDeleted.Load() || orderViolation.Load() {
				t.Fatalf("runner %v, sandbox deleted %v, deletion before registration removal %v", r, sandboxDeleted.Load(), orderViolation.Load())
			}
			for _, r := range idle {
				if r != newest && w.runner(t, r.GetRunnerId()).GetState() != waiting {
					t.Fatalf("runner %s did not stay for queued demand or the warm reserve", r.GetRunnerId())
				}
			}
			if tc.warm != 0 && w.requestOfJob(t, 2).GetState() != sandrunv1.RequestState_REQUEST_STATE_QUEUED {
				t.Fatal("recovery changed the remaining queued request")
			}

			eventually(t, "surplus generation acknowledged", func() bool { return pendingSurplusGeneration(t, w) == "" })
			body, err := json.Marshal(completion)
			if err != nil {
				t.Fatal(err)
			}
			if status := w.gh.SendRaw(w.gh.Headers("workflow_job", guid, body), body); status != http.StatusNoContent {
				t.Fatalf("duplicate status = %d", status)
			}
			got := w.requestOfJob(t, 1)
			if got.GetRequestId() != ended.GetRequestId() || !got.GetEndedAt().AsTime().Equal(ended.GetEndedAt().AsTime()) ||
				got.GetEndReason() != ended.GetEndReason() || len(w.requests(t)) != int(tc.warm)+1 || pendingSurplusGeneration(t, w) != "" {
				t.Fatalf("redelivery changed the terminal request or queued another check: %v", got)
			}
		})
	}
}

func TestQueuedRenameCleanupSurvivesLeaseRestart(t *testing.T) {
	t.Parallel()
	w := newGHWorld(t, worldOpts{manualDispatch: true})
	w.link(t, 501, "acme")
	profileID := w.createProfile(t, ghProfile("linux", 1))
	stopDrivers := runSurplusTestDrivers(t, w)
	w.l.Engine.Pass(t.Context(), w.org.ID)
	waiting := sandrunv1.RunnerState_RUNNER_STATE_WAITING_FOR_WORK
	eventually(t, "old-label warm runner", func() bool { return len(w.runnersIn(t, waiting)) == 1 })
	old := w.runnersIn(t, waiting)[0]
	oldName := "sandrun-" + old.GetRunnerId()
	assertRegistrationLabel(t, w, old.GetRunnerId(), "sandrun-linux", "acme")

	renameGitHubProfile(t, w, profileID)
	w.gh.Update(func() { w.gh.FailDelete = http.StatusServiceUnavailable })
	w.send(t, "workflow_job", job("queued", 501, 1, []string{renamedLabel}, ""))
	req := w.requestOfJob(t, 1)
	generation := pendingSurplusGeneration(t, w)
	if req.GetState() != sandrunv1.RequestState_REQUEST_STATE_QUEUED || generation == "" || w.gh.Calls("delete_runner") != 0 {
		t.Fatalf("queued webhook did not persist cleanup without contacting GitHub: request = %v, generation = %q", req, generation)
	}
	var trim bool
	if err := w.env.DB.Pool.QueryRow(t.Context(), "SELECT trim_surplus FROM github_surplus_checks WHERE generation = $1", generation).Scan(&trim); err != nil || trim {
		t.Fatalf("queued check requested trimming: trim = %v, error = %v", trim, err)
	}
	w.l.GitHub.CheckSurplusOnce(t.Context())
	if w.gh.Calls("delete_runner") != 1 || pendingSurplusGeneration(t, w) != generation || w.os.Calls("DeleteSandbox") != 0 {
		t.Fatal("the HTTP 503 did not preserve the pending check and sandbox")
	}
	assertRegistrationLabel(t, w, old.GetRunnerId(), "sandrun-linux", "acme")
	t.Log("One queued webhook persisted a rename-only check. The first GitHub DELETE returned 503 and left the check and sandbox intact.")

	stopDrivers()
	w.env.Stop()
	w.gh.Update(func() { w.gh.FailDelete = 0 })
	if _, err := w.env.DB.Pool.Exec(t.Context(), "DELETE FROM instance_leases WHERE lease_name = $1 AND holder = 'manual-dispatch'", lease.Name); err != nil {
		t.Fatal(err)
	}
	w.env = w.env.NewReplica(t, testenv.WithLayerOptions(layers.Options{OwnSand: w.os, GitHub: w.githubOptions(w.env.Clock.Now)}, &layers.Layers{}))
	eventually(t, "old-label runner deletion after lease acquisition", func() bool {
		return w.runner(t, old.GetRunnerId()).GetState() == sandrunv1.RunnerState_RUNNER_STATE_DELETED
	})
	_, registered := w.gh.RunnerByName(oldName)
	if deletes := w.gh.Calls("delete_runner"); registered || deletes != 2 {
		t.Fatalf("old runner registered = %v, GitHub DELETE calls = %d after retry", registered, deletes)
	}
	for _, sandbox := range w.os.Sandboxes(w.osOrg) {
		if sandbox.GetSandboxId() == old.GetOwnsandSandboxId() && sandbox.GetState() != ownsandv1.SandboxState_SANDBOX_STATE_DELETED {
			t.Fatal("the new lease holder kept the old sandbox")
		}
	}
	assertRenamedCapacity(t, w, old.GetRunnerId())
	eventually(t, "cleanup check acknowledged", func() bool { return pendingSurplusGeneration(t, w) == "" })
	got := w.requestOfJob(t, 1)
	if got.GetRequestId() != req.GetRequestId() || got.GetState() != req.GetState() || len(w.requests(t)) != 1 {
		t.Fatalf("replacement capacity changed the original request: got %v, want %v", got, req)
	}
	t.Log("The new lease holder removed the old registration and sandbox, registered new-label capacity, and preserved the original request without another webhook.")
}

func TestConfirmedRenameRetirementSurvivesLeaseHandover(t *testing.T) {
	t.Parallel()
	gate := newRenameQueryGate("runner_profile_id = $2 FOR SHARE", false)
	// The gate holds the connection of the paused retirement transaction
	// while the test reads the runner through the application. install clones
	// the pool config, so raise the capacity first.
	w := newGHWorld(t, worldOpts{manualDispatch: true}, testenv.WithPoolCapacityAtLeast(t, 2), gate.install(t))
	defer gate.release()
	w.link(t, 501, "acme")
	profileID := w.createProfile(t, ghProfile("linux", 2))
	stopDrivers := runSurplusTestDrivers(t, w)
	w.l.Engine.Pass(t.Context(), w.org.ID)
	waiting := sandrunv1.RunnerState_RUNNER_STATE_WAITING_FOR_WORK
	eventually(t, "two idle runners with the original label", func() bool { return len(w.runnersIn(t, waiting)) == 2 })
	originals := w.runnersIn(t, waiting)
	for _, r := range originals {
		assertRegistrationLabel(t, w, r.GetRunnerId(), "sandrun-linux", "acme")
	}

	renameGitHubProfile(t, w, profileID)
	w.send(t, "workflow_job", job("queued", 501, 1, []string{renamedLabel}, ""))
	req := w.requestOfJob(t, 1)
	w.gh.Update(func() { w.gh.DeleteGate = func(int64) { gate.armed.Store(true) } })
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan struct{})
	go func() {
		defer close(done)
		w.l.GitHub.CheckSurplusOnce(ctx)
	}()
	awaitUnlinkStep(t, "local retirement after GitHub deregistration", gate.entered)

	var old, healthy *sandrunv1.Runner
	for _, r := range originals {
		var removed bool
		if err := w.env.DB.Pool.QueryRow(t.Context(), "SELECT registration_removed FROM github_runners WHERE runner_id = $1",
			r.GetRunnerId()).Scan(&removed); err != nil {
			t.Fatal(err)
		}
		if removed {
			old = r
		} else {
			healthy = r
		}
	}
	if old == nil || healthy == nil || w.runner(t, old.GetRunnerId()).GetState() != waiting {
		t.Fatal("expected one committed removal while the old runner was still waiting")
	}
	if _, ok := w.gh.RunnerByName("sandrun-" + old.GetRunnerId()); ok || w.os.Calls("DeleteSandbox") != 0 || pendingSurplusGeneration(t, w) == "" {
		t.Fatal("expected GitHub deregistration with local retirement still pending")
	}
	cancel()
	awaitUnlinkStep(t, "interrupted rename cleanup", done)
	stopDrivers()
	setGitHubProfileName(t, w, profileID, "linux")
	w.env.Stop()
	t.Log("The first worker stopped after committing GitHub deregistration. The original label was restored before the next instance started.")

	if _, err := w.env.DB.Pool.Exec(t.Context(), "DELETE FROM instance_leases WHERE lease_name = $1 AND holder = 'manual-dispatch'", lease.Name); err != nil {
		t.Fatal(err)
	}
	w.env = w.env.NewReplica(t, testenv.WithLayerOptions(layers.Options{OwnSand: w.os, GitHub: w.githubOptions(w.env.Clock.Now)}, &layers.Layers{}))
	eventually(t, "deregistered runner retirement by the new lease holder", func() bool {
		return w.runner(t, old.GetRunnerId()).GetState() == sandrunv1.RunnerState_RUNNER_STATE_DELETED
	})
	if got := w.runner(t, old.GetRunnerId()).GetEndReason(); got != sandrunv1.RunnerEndReason_RUNNER_END_REASON_CLEAN_UP {
		t.Fatalf("deregistered runner end reason = %v, want CLEAN_UP", got)
	}
	for _, s := range w.os.Sandboxes(w.osOrg) {
		if s.GetSandboxId() == old.GetOwnsandSandboxId() && s.GetState() != ownsandv1.SandboxState_SANDBOX_STATE_DELETED {
			t.Fatal("the new lease holder kept the deregistered runner's sandbox")
		}
	}
	eventually(t, "healthy runner and replacement capacity under the restored label", func() bool {
		return len(w.runnersIn(t, waiting)) == 3
	})
	if w.runner(t, healthy.GetRunnerId()).GetState() != waiting || w.gh.Calls("delete_runner") != 1 {
		t.Fatal("the new lease holder removed a healthy runner or repeated GitHub deregistration")
	}
	for _, r := range w.runnersIn(t, waiting) {
		assertRegistrationLabel(t, w, r.GetRunnerId(), "sandrun-linux", "acme")
	}
	eventually(t, "cleanup check acknowledged", func() bool { return pendingSurplusGeneration(t, w) == "" })
	if got := w.requestOfJob(t, 1); got.GetRequestId() != req.GetRequestId() || got.GetState() != sandrunv1.RequestState_REQUEST_STATE_QUEUED {
		t.Fatalf("replacement capacity changed the queued request: %v", got)
	}
	t.Log("The new lease holder retired the deregistered runner and its sandbox, kept the healthy registration, and started capacity under the restored label.")
}

func TestSurplusRetriesRenamedRunnerRemoval(t *testing.T) {
	t.Parallel()
	w := newGHWorld(t, worldOpts{manualDispatch: true})
	w.link(t, 501, "acme")
	profileID := w.createProfile(t, ghProfile("linux", 1))
	runSurplusTestDrivers(t, w)
	waiting := sandrunv1.RunnerState_RUNNER_STATE_WAITING_FOR_WORK
	w.l.Engine.Pass(t.Context(), w.org.ID)
	eventually(t, "old-label warm runner", func() bool { return len(w.runnersIn(t, waiting)) == 1 })
	old := w.runnersIn(t, waiting)[0]
	oldName := "sandrun-" + old.GetRunnerId()
	oldReg, ok := w.gh.RunnerByName(oldName)
	if !ok {
		t.Fatal("old-label runner has no GitHub registration")
	}

	renameGitHubProfile(t, w, profileID)
	// Keep the old runner through queued-event cleanup while the new runner starts.
	w.gh.SetBusy(oldName, true)
	w.send(t, "workflow_job", job("queued", 501, 1, []string{renamedLabel}, ""))
	w.l.GitHub.CheckSurplusOnce(t.Context())
	w.gh.SetBusy(oldName, false)
	w.env.Clock.Advance(time.Second)
	w.l.Engine.Pass(t.Context(), w.org.ID)
	assertRenamedCapacity(t, w, old.GetRunnerId())
	var current *sandrunv1.Runner
	for _, r := range w.runnersIn(t, waiting) {
		if r.GetRunnerId() != old.GetRunnerId() {
			current = r
		}
	}
	if current == nil || !current.GetCreatedAt().AsTime().After(old.GetCreatedAt().AsTime()) {
		t.Fatalf("expected a newer current-label runner, got %v", current)
	}

	var oldAttempts, otherAttempts atomic.Int32
	var orderViolation atomic.Bool
	w.os.SetDeleteHook(func(context.Context) error {
		if _, ok := w.gh.RunnerByName(oldName); ok {
			orderViolation.Store(true)
		}
		return nil
	})
	var failOld atomic.Bool
	failOld.Store(true)
	w.gh.Update(func() {
		w.gh.DeleteGate = func(id int64) {
			status := 0
			if id == oldReg.ID {
				oldAttempts.Add(1)
				if failOld.Load() {
					status = http.StatusServiceUnavailable
				}
			} else {
				otherAttempts.Add(1)
			}
			w.gh.Update(func() { w.gh.FailDelete = status })
		}
	})
	w.send(t, "workflow_job", job("completed", 501, 1, []string{renamedLabel}, ""))
	var generation string
	var due time.Time
	const checkQuery = "SELECT generation::text, check_after FROM github_surplus_checks WHERE organization_id = $1"
	if err := w.env.DB.Pool.QueryRow(t.Context(), checkQuery, w.org.ID).Scan(&generation, &due); err != nil {
		t.Fatal(err)
	}

	w.l.GitHub.CheckSurplusOnce(t.Context())
	if oldAttempts.Load() != 1 || otherAttempts.Load() != 0 {
		t.Fatalf("GitHub delete attempts for old runner = %d, for others = %d, want 1 and 0", oldAttempts.Load(), otherAttempts.Load())
	}
	assertRegistrationLabel(t, w, old.GetRunnerId(), "sandrun-linux", "acme")
	assertRegistrationLabel(t, w, current.GetRunnerId(), renamedLabel, "acme")
	if w.runner(t, old.GetRunnerId()).GetState() != waiting || w.runner(t, current.GetRunnerId()).GetState() != waiting ||
		w.os.Active(w.osOrg) != 2 || w.os.Calls("DeleteSandbox") != 0 {
		t.Fatal("failed rename cleanup changed a waiting runner or its sandbox")
	}
	var retryGeneration string
	var retryDue time.Time
	err := w.env.DB.Pool.QueryRow(t.Context(), checkQuery, w.org.ID).Scan(&retryGeneration, &retryDue)
	if err != nil || retryGeneration != generation || !retryDue.After(due) {
		t.Fatalf("retry generation = %q, due = %v, want %q after %v, error = %v", retryGeneration, retryDue, generation, due, err)
	}

	failOld.Store(false)
	eventually(t, "same surplus check due for retry", func() bool {
		return surplusCheckDue(t, w.env.DB.Pool, generation)
	})
	w.l.GitHub.CheckSurplusOnce(t.Context())
	eventually(t, "old runner deleted", func() bool {
		return w.runner(t, old.GetRunnerId()).GetState() == sandrunv1.RunnerState_RUNNER_STATE_DELETED
	})
	if oldAttempts.Load() != 2 || otherAttempts.Load() != 0 {
		t.Fatalf("GitHub delete attempts after retry: old = %d, others = %d, want 2 and 0", oldAttempts.Load(), otherAttempts.Load())
	}
	if r := w.runner(t, old.GetRunnerId()); r.GetEndReason() != sandrunv1.RunnerEndReason_RUNNER_END_REASON_CLEAN_UP {
		t.Fatalf("old runner end reason = %v, want CLEAN_UP", r.GetEndReason())
	}
	if _, ok := w.gh.RunnerByName(oldName); ok || orderViolation.Load() || w.os.Active(w.osOrg) != 1 {
		t.Fatal("retry did not remove the old registration before deleting its sandbox")
	}
	for _, sandbox := range w.os.Sandboxes(w.osOrg) {
		if sandbox.GetSandboxId() == old.GetOwnsandSandboxId() && sandbox.GetState() != ownsandv1.SandboxState_SANDBOX_STATE_DELETED {
			t.Fatal("retry did not delete the old runner's sandbox")
		}
	}
	assertRegistrationLabel(t, w, current.GetRunnerId(), renamedLabel, "acme")
	if w.runner(t, current.GetRunnerId()).GetState() != waiting || pendingSurplusGeneration(t, w) != "" {
		t.Fatal("retry did not preserve the warm reserve and acknowledge the generation")
	}
}

func TestSurplusAcknowledgesBusyRenamedRunner(t *testing.T) {
	t.Parallel()
	w := newGHWorld(t, worldOpts{manualDispatch: true})
	w.link(t, 501, "acme")
	profileID := w.createProfile(t, ghProfile("linux", 1))
	runSurplusTestDrivers(t, w)
	waiting := sandrunv1.RunnerState_RUNNER_STATE_WAITING_FOR_WORK
	w.l.Engine.Pass(t.Context(), w.org.ID)
	eventually(t, "old-label warm runner", func() bool { return len(w.runnersIn(t, waiting)) == 1 })
	oldID := w.runnersIn(t, waiting)[0].GetRunnerId()
	renameGitHubProfile(t, w, profileID)
	w.gh.SetBusy("sandrun-"+oldID, true)

	w.send(t, "workflow_job", job("completed", 501, 1, []string{renamedLabel}, ""))
	if pendingSurplusGeneration(t, w) == "" {
		t.Fatal("completion did not schedule a surplus check")
	}
	w.l.GitHub.CheckSurplusOnce(t.Context())
	if w.gh.Calls("delete_runner") != 1 || !strings.Contains(w.env.Logs.String(), "github_runner_removal_refused") {
		t.Fatal("GitHub refusal did not take the busy path")
	}
	assertRegistrationLabel(t, w, oldID, "sandrun-linux", "acme")
	if w.runner(t, oldID).GetState() != waiting || w.os.Active(w.osOrg) != 1 || w.os.Calls("DeleteSandbox") != 0 {
		t.Fatal("GitHub refusal changed the old runner or its sandbox")
	}
	if pendingSurplusGeneration(t, w) != "" {
		t.Fatal("GitHub refusal left a pending retry")
	}
}

// A refused removal means the runner took a job, so it is not spare capacity.
// With a warm count of one and two idle runners, the refusal of the newest
// runner must leave the other runner in place instead of trimming the pool to
// zero.
func TestSurplusRefusalKeepsWarmReserve(t *testing.T) {
	t.Parallel()
	w := newGHWorld(t, worldOpts{manualDispatch: true})
	w.link(t, 501, "acme")
	w.createProfile(t, ghProfile("linux", 1))
	runSurplusTestDrivers(t, w)
	waiting := sandrunv1.RunnerState_RUNNER_STATE_WAITING_FOR_WORK
	for _, id := range []int64{1, 2} {
		w.send(t, "workflow_job", job("queued", 501, id, sandRunLinux, ""))
	}
	w.l.Engine.Pass(t.Context(), w.org.ID)
	eventually(t, "two idle runners", func() bool { return len(w.runnersIn(t, waiting)) == 2 })
	idle := w.runnersIn(t, waiting)
	// The removal candidate is the newest idle runner. GitHub refuses it.
	newest, other := idle[0], idle[1]
	if c := newest.GetCreatedAt().AsTime().Compare(other.GetCreatedAt().AsTime()); c < 0 || (c == 0 && newest.GetRunnerId() < other.GetRunnerId()) {
		newest, other = other, newest
	}
	w.gh.SetBusy("sandrun-"+newest.GetRunnerId(), true)

	for _, id := range []int64{1, 2} {
		w.send(t, "workflow_job", job("completed", 501, id, sandRunLinux, ""))
	}
	w.l.GitHub.CheckSurplusOnce(t.Context())
	if w.gh.Calls("delete_runner") != 1 || !strings.Contains(w.env.Logs.String(), `"runner_id":"`+newest.GetRunnerId()+`"`) ||
		!strings.Contains(w.env.Logs.String(), "github_runner_removal_refused") {
		t.Fatalf("delete_runner calls = %d, want one refused call for %s", w.gh.Calls("delete_runner"), newest.GetRunnerId())
	}
	for _, r := range []*sandrunv1.Runner{newest, other} {
		if got := w.runner(t, r.GetRunnerId()).GetState(); got != waiting {
			t.Fatalf("runner %s state = %v, want WAITING_FOR_WORK", r.GetRunnerId(), got)
		}
		if _, ok := w.gh.RunnerByName("sandrun-" + r.GetRunnerId()); !ok {
			t.Fatalf("registration of runner %s was removed", r.GetRunnerId())
		}
	}
	if w.os.Calls("DeleteSandbox") != 0 {
		t.Fatal("a sandbox was deleted although the refused runner needs the other as warm reserve")
	}
}

func TestSurplusAcknowledgmentPreservesNewerGeneration(t *testing.T) {
	t.Parallel()
	w := newGHWorld(t, worldOpts{manualDispatch: true})
	w.link(t, 501, "acme")
	w.createProfile(t, ghProfile("linux", 0))
	runSurplusTestDrivers(t, w)
	for _, id := range []int64{1, 2} {
		w.send(t, "workflow_job", job("queued", 501, id, sandRunLinux, ""))
	}
	w.l.Engine.Pass(t.Context(), w.org.ID)
	eventually(t, "two idle runners", func() bool {
		return len(w.runnersIn(t, sandrunv1.RunnerState_RUNNER_STATE_WAITING_FOR_WORK)) == 2
	})
	w.send(t, "workflow_job", job("completed", 501, 1, sandRunLinux, ""))
	older := pendingSurplusGeneration(t, w)
	entered, release := make(chan struct{}), make(chan struct{})
	unblock := sync.OnceFunc(func() { close(release) })
	w.gh.Update(func() {
		w.gh.DeleteGate = func(int64) {
			close(entered)
			<-release
		}
	})
	t.Cleanup(unblock)
	done := make(chan struct{})
	go func() {
		defer close(done)
		w.l.GitHub.CheckSurplusOnce(t.Context())
	}()
	select {
	case <-entered:
	case <-time.After(10 * time.Second):
		t.Fatal("first pass did not attempt registration removal")
	}
	w.send(t, "workflow_job", job("completed", 501, 2, sandRunLinux, ""))
	newer := pendingSurplusGeneration(t, w)
	if older == "" || newer == "" || newer == older {
		t.Fatalf("generations before and after second completion: %q, %q", older, newer)
	}
	w.gh.Update(func() { w.gh.DeleteGate = nil })
	unblock()
	<-done
	if got := pendingSurplusGeneration(t, w); got != newer {
		t.Fatalf("old acknowledgment left generation %q, want %q", got, newer)
	}
	w.l.GitHub.CheckSurplusOnce(t.Context())
	eventually(t, "both surplus runners deleted", func() bool {
		return len(w.runnersIn(t, sandrunv1.RunnerState_RUNNER_STATE_DELETED)) == 2
	})
	if got := pendingSurplusGeneration(t, w); got != "" {
		t.Fatalf("new generation was not acknowledged: %q", got)
	}
}

// surplusClosedClaim stalls a removal at the provider call, terminates the
// claim session so the dedicated connection closes, and lets the removal go on.
// It optionally replaces the generation while the removal waits. In that case it
// also fails the test when the stale removal changes the replacement's
// generation or stored check_after. It returns the check_after and generation
// of the pending check before and after the pass.
func surplusClosedClaim(t *testing.T, replaceGeneration bool) (beforeAfter, afterAfter time.Time, before, after string) {
	t.Helper()
	w := newGHWorld(t, worldOpts{manualDispatch: true})
	w.link(t, 501, "acme")
	w.createProfile(t, ghProfile("linux", 0))
	runSurplusTestDrivers(t, w)
	for _, id := range []int64{1, 2} {
		w.send(t, "workflow_job", job("queued", 501, id, sandRunLinux, ""))
	}
	w.l.Engine.Pass(t.Context(), w.org.ID)
	eventually(t, "two idle runners", func() bool {
		return len(w.runnersIn(t, sandrunv1.RunnerState_RUNNER_STATE_WAITING_FOR_WORK)) == 2
	})
	w.send(t, "workflow_job", job("completed", 501, 1, sandRunLinux, ""))
	read := func() (when time.Time, generation string) {
		err := w.env.DB.Pool.QueryRow(t.Context(), "SELECT check_after, generation::text FROM github_surplus_checks WHERE organization_id = $1", w.org.ID).Scan(&when, &generation)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			t.Fatal(err)
		}
		return when, generation
	}
	beforeAfter, before = read()
	entered, release := make(chan struct{}), make(chan struct{})
	unblock := sync.OnceFunc(func() { close(release) })
	w.gh.Update(func() {
		w.gh.DeleteGate = func(int64) {
			close(entered)
			<-release
		}
	})
	t.Cleanup(unblock)
	done := make(chan struct{})
	go func() {
		defer close(done)
		w.l.GitHub.CheckSurplusOnce(t.Context())
	}()
	select {
	case <-entered:
	case <-time.After(10 * time.Second):
		t.Fatal("pass did not attempt registration removal")
	}
	// Only the claim session of this test's database holds a session advisory
	// lock at this point; other parallel tests use other databases.
	var terminated int
	if err := w.env.DB.Pool.QueryRow(t.Context(), `SELECT count(*) FROM (SELECT pg_terminate_backend(pid) FROM pg_locks
		WHERE locktype = 'advisory' AND granted AND pid <> pg_backend_pid()
		AND database = (SELECT oid FROM pg_database WHERE datname = current_database()) GROUP BY pid) s`).Scan(&terminated); err != nil {
		t.Fatal(err)
	}
	if terminated != 1 {
		t.Fatalf("terminated %d claim sessions, want 1", terminated)
	}
	var replacementAfter time.Time
	var replacementGeneration string
	if replaceGeneration {
		w.send(t, "workflow_job", job("completed", 501, 2, sandRunLinux, ""))
		// Sample the replacement while the stale worker is still paused, so the
		// comparison below sees any change the worker makes when it resumes.
		replacementAfter, replacementGeneration = read()
	}
	w.gh.Update(func() { w.gh.DeleteGate = nil })
	unblock()
	<-done
	afterAfter, after = read()
	if replaceGeneration {
		if after != replacementGeneration {
			t.Fatalf("replacement generation after the stale worker = %q, want %q", after, replacementGeneration)
		}
		// Compare the exact stored instant: a stale delay, even the short retry
		// interval of this fixture, must not move the replacement's deadline.
		if !afterAfter.Equal(replacementAfter) {
			t.Fatalf("replacement check_after after the stale worker = %v, want %v unchanged", afterAfter, replacementAfter)
		}
	}
	return beforeAfter, afterAfter, before, after
}

func TestSurplusDelaysCheckWhenClaimSessionCloses(t *testing.T) {
	t.Parallel()
	beforeAfter, afterAfter, before, after := surplusClosedClaim(t, false)
	if before == "" || after != before {
		t.Fatalf("generation before and after the pass: %q, %q; want the same pending check", before, after)
	}
	if !afterAfter.After(beforeAfter) {
		t.Fatalf("check_after = %v, want later than %v after the claim session closed", afterAfter, beforeAfter)
	}
}

func TestSurplusClosedClaimSessionLeavesNewerGeneration(t *testing.T) {
	t.Parallel()
	beforeAfter, afterAfter, before, after := surplusClosedClaim(t, true)
	if before == "" || after == "" || after == before {
		t.Fatalf("generations before and after the replacement: %q, %q", before, after)
	}
	// The replacement made the check due at once; the old acknowledgment must
	// neither delete it nor push it back.
	if afterAfter.After(time.Now().Add(-time.Millisecond)) && afterAfter.After(beforeAfter.Add(time.Second)) {
		t.Fatalf("check_after of the newer generation = %v, want it not delayed", afterAfter)
	}
}

func TestSurplusAcknowledgmentBoundsLockedRow(t *testing.T) {
	t.Parallel()
	const ackTimeout = 300 * time.Millisecond
	w := newGHWorld(t, worldOpts{manualDispatch: true, surplusAckTimeout: ackTimeout})
	w.link(t, 501, "acme")
	lockedProfile := w.createProfile(t, ghProfile("linux", 0))
	other := ghProfile("other", 0)
	w.createProfile(t, other)
	w.send(t, "workflow_job", job("completed", 501, 1, sandRunLinux, ""))
	w.send(t, "workflow_job", job("completed", 501, 2, []string{"self-hosted", "sandrun-other"}, ""))
	pending := func() int {
		var n int
		if err := w.env.DB.Pool.QueryRow(t.Context(), "SELECT count(*) FROM github_surplus_checks WHERE organization_id = $1", w.org.ID).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	if got := pending(); got != 2 {
		t.Fatalf("scheduled surplus checks = %d, want 2", got)
	}

	// Another session holds the row of one pool, so its acknowledgment blocks.
	// The holder uses a dedicated connection. The surplus pass and the
	// delivery need the application pool even when it has one connection.
	holder := beginGitHubTestBarrier(t, t.Context(), w, "surplus holder")
	released := false
	release := func() {
		if !released {
			released = true
			rollbackGitHubTestBarrier(t, holder)
		}
	}
	var held string
	if err := holder.QueryRow(t.Context(), "SELECT generation::text FROM github_surplus_checks WHERE runner_profile_id = $1 FOR UPDATE", lockedProfile).Scan(&held); err != nil {
		t.Fatal(err)
	}

	// Run the pass on a worker goroutine and bound the wait from the test
	// goroutine. The test deadline does not derive from the code under test:
	// a stalled acknowledgment would otherwise hold this test, and the row,
	// until the package timeout. This cleanup runs before the fixture
	// database teardown. It stops the pass, releases the row and gives the
	// worker a bounded window to finish.
	const (
		passDeadline = 10 * time.Second
		drainWindow  = 5 * time.Second
	)
	passCtx, cancelPass := context.WithCancel(t.Context())
	passDone := make(chan struct{})
	drainPass := func() bool {
		cancelPass()
		release()
		drain := time.NewTimer(drainWindow)
		defer drain.Stop()
		select {
		case <-passDone:
			return true
		case <-drain.C:
			return false
		}
	}
	t.Cleanup(func() {
		if !drainPass() {
			t.Errorf("the surplus pass did not stop within %v of its cancellation", drainWindow)
		}
	})
	start := time.Now()
	go func() {
		defer close(passDone)
		w.l.GitHub.CheckSurplusOnce(passCtx)
	}()
	deadline := time.NewTimer(passDeadline)
	defer deadline.Stop()
	select {
	case <-passDone:
	case <-deadline.C:
		// Record the stall, then release the row so the teardown cannot wait on it.
		stopped := drainPass()
		t.Fatalf("surplus pass still waiting after %v with a locked row, want it back after about the %v acknowledgment budget (pass stopped after cancellation and release: %v)", passDeadline, ackTimeout, stopped)
	}
	// Both channels can be ready at once, and select picks one at random.
	select {
	case <-deadline.C:
		t.Fatalf("pass returned after %v with a locked row, want it within %v", time.Since(start), passDeadline)
	default:
	}
	t.Logf("pass with a locked row returned after %v", time.Since(start))
	if got := pending(); got != 1 {
		t.Fatalf("pending checks after the locked pass = %d, want only the locked pool", got)
	}
	if pendingSurplusGeneration(t, w) != held || !strings.Contains(w.env.Logs.String(), "github_surplus_update_failed") {
		t.Fatal("timed-out acknowledgment did not leave the locked generation queued and logged")
	}

	release()
	w.l.GitHub.CheckSurplusOnce(t.Context())
	if got := pending(); got != 0 {
		t.Fatalf("pending checks after the lock was released = %d, want 0", got)
	}
}

// surplusPendingProfiles returns the profile IDs with a pending check.
func surplusPendingProfiles(t *testing.T, w *ghWorld) map[string]bool {
	t.Helper()
	rows, err := w.env.DB.Pool.Query(t.Context(), "SELECT runner_profile_id::text FROM github_surplus_checks WHERE organization_id = $1", w.org.ID)
	if err != nil {
		t.Fatal(err)
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		t.Fatal(err)
	}
	pending := map[string]bool{}
	for _, id := range ids {
		pending[id] = true
	}
	return pending
}

// TestSurplusLockedChecksDoNotStarveLaterPools fills a whole batch with older
// checks whose worker lock another session holds. A healthy pool that became
// due later must still get its turn, and a held pool must be tried again once
// its lock is free.
func TestSurplusLockedChecksDoNotStarveLaterPools(t *testing.T) {
	t.Parallel()
	const held = 16 // the size of one batch
	w := newGHWorld(t, worldOpts{manualDispatch: true})
	w.link(t, 501, "acme")
	var heldProfiles []string
	for i := 0; i <= held; i++ {
		name := "pool" + string(rune('a'+i))
		id := w.createProfile(t, ghProfile(name, 0))
		w.send(t, "workflow_job", job("completed", 501, int64(i+1), []string{"self-hosted", "sandrun-" + name}, ""))
		if i < held {
			heldProfiles = append(heldProfiles, id)
		}
	}
	healthy := ""
	for id := range surplusPendingProfiles(t, w) {
		if !slices.Contains(heldProfiles, id) {
			healthy = id
		}
	}
	pending := surplusPendingProfiles(t, w)
	if len(pending) != held+1 || healthy == "" {
		t.Fatalf("pending pools = %d, healthy %q; want %d pools and one healthy", len(pending), healthy, held+1)
	}

	// Another session holds the worker locks, like a worker of a previous
	// lease holder that is still checking those pools.
	holder, err := w.env.DB.ConnectSession(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = holder.Close(context.Background()) })
	var installationID string
	if err := holder.QueryRow(t.Context(), "SELECT installation_id::text FROM github_surplus_checks WHERE organization_id = $1 LIMIT 1", w.org.ID).Scan(&installationID); err != nil {
		t.Fatal(err)
	}
	lock := func(id string) bool {
		var ok bool
		if err := holder.QueryRow(t.Context(), `SELECT pg_try_advisory_lock(
			hashtextextended('sandrun.github-surplus-worker:' || $1::text || ':' || $2::text, 0))`, installationID, id).Scan(&ok); err != nil {
			t.Fatal(err)
		}
		return ok
	}
	for _, id := range heldProfiles {
		if !lock(id) {
			t.Fatalf("could not lock the worker of pool %s", id)
		}
	}

	// The first batch holds only locked pools. The next pass must reach the
	// healthy pool before it tries any of them again.
	w.l.GitHub.CheckSurplusOnce(t.Context())
	w.l.GitHub.CheckSurplusOnce(t.Context())
	pending = surplusPendingProfiles(t, w)
	if pending[healthy] {
		t.Fatal("the healthy pool still waits behind the locked pools after two passes")
	}
	if len(pending) != held {
		t.Fatalf("pending pools after two passes = %d, want only the %d locked pools", len(pending), held)
	}

	// Keeping a locked check is not an acknowledgment, and the check is tried
	// again as soon as its lock is free.
	if _, err := holder.Exec(t.Context(), "SELECT pg_advisory_unlock_all()"); err != nil {
		t.Fatal(err)
	}
	w.l.GitHub.CheckSurplusOnce(t.Context())
	if got := surplusPendingProfiles(t, w); len(got) != 0 {
		t.Fatalf("pending pools after the locks were released = %d, want 0", len(got))
	}
}

// TestSurplusLockedChecksBeyondDeferralMemoryDoNotStarveLaterPools keeps more
// earlier checks unsettled than the deferral memory holds. The checks that fall
// off the memory must not outrank a later due pool that no pass attempted yet.
func TestSurplusLockedChecksBeyondDeferralMemoryDoNotStarveLaterPools(t *testing.T) {
	t.Parallel()
	// The memory holds 1,024 checks; one more batch of them and the last pool
	// make 1,041 due checks.
	const held = 1040
	w := newGHWorld(t, worldOpts{manualDispatch: true})
	w.link(t, 501, "acme")
	healthy := w.createProfile(t, ghProfile("late", 0))
	w.send(t, "workflow_job", job("completed", 501, 1, []string{"self-hosted", "sandrun-late"}, ""))
	if got := surplusPendingProfiles(t, w); len(got) != 1 || !got[healthy] {
		t.Fatalf("pending pools = %v, want only the healthy pool %s", got, healthy)
	}

	// Seed due checks whose due time is earlier than the one of the healthy
	// pool, with a fixed order. The pools need no profile row: another session
	// holds their worker locks, so a pass never reads them.
	var installationID string
	if err := w.env.DB.Pool.QueryRow(t.Context(), "SELECT installation_id::text FROM github_surplus_checks").Scan(&installationID); err != nil {
		t.Fatal(err)
	}
	if _, err := w.env.DB.Pool.Exec(t.Context(), `INSERT INTO github_surplus_checks (installation_id, runner_profile_id, organization_id, generation, check_after)
		SELECT $1::uuid, gen_random_uuid(), $2::uuid, gen_random_uuid(), now() - interval '1 hour' + i * interval '1 second'
		FROM generate_series(1, $3::int) AS i`, installationID, w.org.ID, held); err != nil {
		t.Fatal(err)
	}
	holder, err := w.env.DB.ConnectSession(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = holder.Close(context.Background()) })
	var locked int
	if err := holder.QueryRow(t.Context(), `SELECT count(*) FROM github_surplus_checks
		WHERE runner_profile_id <> $1::uuid AND pg_try_advisory_lock(
			hashtextextended('sandrun.github-surplus-worker:' || installation_id::text || ':' || runner_profile_id::text, 0))`,
		healthy).Scan(&locked); err != nil {
		t.Fatal(err)
	}
	if locked != held {
		t.Fatalf("locked worker pools = %d, want %d", locked, held)
	}

	// The batches first fill the deferral memory, and then the evicted checks
	// compete with the healthy pool. It needs about 65 batches to reach the
	// healthy pool; allow double that before the test fails.
	passes := 0
	for ; passes < 130 && surplusPendingProfiles(t, w)[healthy]; passes++ {
		w.l.GitHub.CheckSurplusOnce(t.Context())
	}
	if surplusPendingProfiles(t, w)[healthy] {
		t.Fatalf("the healthy pool still waits behind %d locked pools after %d passes", held, passes)
	}
	t.Logf("the healthy pool was reached after %d passes", passes)
	if got := surplusPendingProfiles(t, w); len(got) != held {
		t.Fatalf("pending pools = %d, want only the %d locked pools", len(got), held)
	}
}

func TestSurplusLocksOrganizationBeforeInstallation(t *testing.T) {
	t.Parallel()
	sessions := &surplusSessionRecorder{pid: make(chan uint32, 1)}
	w := newGHWorld(t, worldOpts{manualDispatch: true}, func(o *app.Options) {
		cfg := o.DB.Pool.Config()
		cfg.ConnConfig.Tracer = sessions
		pool, err := pgxpool.NewWithConfig(t.Context(), cfg)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(pool.Close)
		o.DB = &db.DB{Pool: pool}
	})
	w.link(t, 501, "acme")
	w.createProfile(t, ghProfile("linux", 0))
	runSurplusTestDrivers(t, w)
	w.send(t, "workflow_job", job("queued", 501, 1, sandRunLinux, ""))
	w.l.GitHub.Wait()
	w.l.Engine.Pass(t.Context(), w.org.ID)
	waiting := sandrunv1.RunnerState_RUNNER_STATE_WAITING_FOR_WORK
	eventually(t, "idle runner", func() bool { return len(w.runnersIn(t, waiting)) == 1 })
	runnerID := w.runnersIn(t, waiting)[0].GetRunnerId()
	w.send(t, "workflow_job", job("completed", 501, 1, sandRunLinux, ""))

	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	observer := newGitHubLockObserver(t, ctx, w)
	// The barrier and the updater use dedicated connections, so that they do
	// not depend on the capacity of the pool of the application.
	barrier, err := newGitHubLockFixtureConn(t, ctx, w, "installation barrier").Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer rollbackGitHubTestBarrier(t, barrier)
	if _, err := barrier.Exec(ctx, "SELECT 1 FROM github_installations WHERE github_installation_id = 501 FOR UPDATE"); err != nil {
		t.Fatal(err)
	}
	checked := make(chan struct{})
	go func() {
		defer close(checked)
		w.l.GitHub.CheckSurplusOnce(context.WithValue(ctx, surplusSessionKey{}, sessions))
	}()
	// Other sessions of the test world can also wait for the barrier.
	// Observe only the dedicated session of this surplus check.
	var workerPID uint32
	select {
	case workerPID = <-sessions.pid:
	case <-ctx.Done():
		t.Fatal("surplus check did not open its session")
	}
	_, query := waitForGitHubTestWaiter(t, ctx, observer, workerPID, barrier.Conn().PgConn().PID(), "surplus check at the installation lock")
	if !strings.Contains(query, "FROM github_installations") || !strings.Contains(query, "FOR SHARE") {
		t.Errorf("surplus check waited on %q, want the installation share lock", query)
	}

	// Organization deletion takes this lock first. It must wait for the
	// surplus check even while the check waits for the installation.
	updater := newGitHubLockFixtureConn(t, ctx, w, "organization updater")
	updaterPID := updater.PgConn().PID()
	locked := make(chan error, 1)
	go func() {
		locked <- pgx.BeginFunc(ctx, updater, func(tx pgx.Tx) error {
			return api.LockOrganization(ctx, tx, w.org.ID)
		})
	}()
	_, query = waitForGitHubTestWaiter(t, ctx, observer, updaterPID, workerPID, "organization update behind the surplus check")
	if !strings.Contains(query, "FROM organizations") || !strings.Contains(query, "FOR UPDATE") {
		t.Errorf("organization update waited on %q, want the organization update lock", query)
	}

	// Change only the link state so the test can observe any runner cleanup
	// initiated by the surplus check.
	suspended := sandrunv1.GitHubInstallationState_GIT_HUB_INSTALLATION_STATE_SUSPENDED
	if _, err := barrier.Exec(ctx, "UPDATE github_installations SET state = $1 WHERE github_installation_id = 501", int16(suspended)); err != nil {
		t.Fatal(err)
	}
	if err := barrier.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	select {
	case <-checked:
	case <-ctx.Done():
		t.Fatal("surplus check did not complete after release")
	}
	if err := <-locked; err != nil {
		t.Fatalf("lock organization: %v", err)
	}
	if got := pendingSurplusGeneration(t, w); got != "" {
		t.Fatalf("pending check for a suspended installation: %q", got)
	}
	if runner := w.runner(t, runnerID); runner.GetState() != waiting {
		t.Fatalf("surplus check changed the runner of a suspended installation: %v", runner)
	}
	if _, ok := w.gh.RunnerByName("sandrun-" + runnerID); !ok {
		t.Fatal("surplus check removed the registration of a suspended installation")
	}
}

func runSurplusTestDrivers(t *testing.T, w *ghWorld) func() {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = w.l.Engine.RunReconciler(ctx)
	}()
	stop := sync.OnceFunc(func() {
		cancel()
		<-done
	})
	t.Cleanup(stop)
	return stop
}

func pendingSurplusGeneration(t *testing.T, w *ghWorld) string {
	t.Helper()
	return pendingSurplusGenerationOf(t, w.env.DB.Pool, w.org.ID)
}

type surplusSessionKey struct{}

// surplusSessionRecorder records the backend of the dedicated session of a
// surplus check whose context carries surplusSessionKey with the recorder.
type surplusSessionRecorder struct {
	pid chan uint32
}

func (r *surplusSessionRecorder) TraceQueryStart(ctx context.Context, conn *pgx.Conn, q pgx.TraceQueryStartData) context.Context {
	if ctx.Value(surplusSessionKey{}) == r && strings.Contains(q.SQL, "sandrun.github-surplus-worker:") {
		select {
		case r.pid <- conn.PgConn().PID():
		default:
		}
	}
	return ctx
}

func (*surplusSessionRecorder) TraceQueryEnd(context.Context, *pgx.Conn, pgx.TraceQueryEndData) {}

// surplusPoolGate pauses the worker before it takes the lock shared with
// matching webhook insertion.
type surplusPoolGate struct {
	armed   atomic.Bool
	entered chan struct{}
	release chan struct{}
}

func (g *surplusPoolGate) TraceQueryStart(ctx context.Context, _ *pgx.Conn, q pgx.TraceQueryStartData) context.Context {
	if strings.Contains(q.SQL, "sandrun.github-surplus-pool:") && g.armed.CompareAndSwap(true, false) {
		close(g.entered)
		select {
		case <-g.release:
		case <-ctx.Done():
		}
	}
	return ctx
}

func (*surplusPoolGate) TraceQueryEnd(context.Context, *pgx.Conn, pgx.TraceQueryEndData) {}

func TestSurplusRetainsCapacityForQueuedDeliveryBeforeClaim(t *testing.T) {
	t.Parallel()
	gate := &surplusPoolGate{entered: make(chan struct{}), release: make(chan struct{})}
	w := newGHWorld(t, worldOpts{manualDispatch: true}, func(o *app.Options) {
		cfg := o.DB.Pool.Config()
		cfg.ConnConfig.Tracer = gate
		pool, err := pgxpool.NewWithConfig(t.Context(), cfg)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(pool.Close)
		o.DB = &db.DB{Pool: pool}
	})
	runnerID := prepareSurplusRunner(t, w)
	unblock := sync.OnceFunc(func() { close(gate.release) })
	defer unblock()
	gate.armed.Store(true)
	done := make(chan struct{})
	go func() {
		defer close(done)
		w.l.GitHub.CheckSurplusOnce(t.Context())
	}()
	awaitUnlinkStep(t, "worker before locking queue insertion", gate.entered)
	w.send(t, "workflow_job", job("queued", 501, 2, sandRunLinux, ""))
	unblock()
	awaitUnlinkStep(t, "surplus check", done)
	w.l.GitHub.CheckSurplusOnce(t.Context())

	if req := w.requestOfJob(t, 2); req.GetState() != sandrunv1.RequestState_REQUEST_STATE_QUEUED {
		t.Fatalf("matching request was not queued: %v", req)
	}
	assertSurplusRunnerRetained(t, w, runnerID)
	w.send(t, "workflow_job", job("in_progress", 501, 2, sandRunLinux, "sandrun-"+runnerID))
	if req := w.requestOfJob(t, 2); req.GetState() != sandrunv1.RequestState_REQUEST_STATE_RUNNING || req.GetRunnerId() != runnerID {
		t.Fatalf("request did not use the retained runner: %v", req)
	}
}

func TestQueuedInsertionWaitsForSurplusPoolLock(t *testing.T) {
	t.Parallel()
	w := newGHWorld(t, worldOpts{manualDispatch: true})
	w.link(t, 501, "acme")
	profileID := w.createProfile(t, ghProfile("linux", 0))
	var installationID string
	if err := w.env.DB.Pool.QueryRow(t.Context(), "SELECT installation_id::text FROM github_installations WHERE github_installation_id = 501").Scan(&installationID); err != nil {
		t.Fatal(err)
	}
	queued := func(q interface {
		QueryRow(context.Context, string, ...any) pgx.Row
	}) int {
		var n int
		if err := q.QueryRow(t.Context(), "SELECT count(*) FROM requests WHERE organization_id = $1 AND runner_profile_id = $2 AND state = $3",
			w.org.ID, profileID, int16(sandrunv1.RequestState_REQUEST_STATE_QUEUED)).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}

	// The holder plays a surplus check between its locked demand read and the
	// commit of its runner retirement.
	// The holder uses a dedicated connection. The surplus pass and the
	// delivery need the application pool even when it has one connection.
	holder := beginGitHubTestBarrier(t, t.Context(), w, "surplus holder")
	released := false
	release := func() {
		if !released {
			released = true
			_ = holder.Rollback(context.Background())
		}
	}
	t.Cleanup(release)
	if _, err := holder.Exec(t.Context(), `SELECT pg_advisory_xact_lock(
		hashtextextended('sandrun.github-surplus-pool:' || $1::text || ':' || $2::text, 0))`, installationID, profileID); err != nil {
		t.Fatal(err)
	}
	if got := queued(holder); got != 0 {
		t.Fatalf("queued demand before the delivery = %d, want 0", got)
	}

	delivered := make(chan struct{})
	go func() {
		defer close(delivered)
		w.gh.Send("workflow_job", job("queued", 501, 2, sandRunLinux, ""))
	}()
	// Observe the delivery waiting for the surplus pool lock. Elapsed time
	// cannot prove it: a delivery that has not reached SQL yet would also
	// stay uncommitted. The observer is a dedicated connection, because the
	// blocked delivery can hold the only pool connection.
	observer := newGitHubLockObserver(t, t.Context(), w)
	_, waiting := waitForGitHubTestWaiter(t, t.Context(), observer, 0, holder.Conn().PgConn().PID(), "queued delivery waiting for the surplus pool lock")
	if !strings.Contains(waiting, "pg_advisory_xact_lock") || !strings.Contains(waiting, "sandrun.github-surplus-pool:") {
		t.Fatalf("blocked statement = %q, want the surplus pool advisory lock", waiting)
	}
	select {
	case <-delivered:
		t.Fatal("queued delivery committed while the surplus pool lock was held")
	default:
	}
	if got := queued(observer); got != 0 {
		t.Fatalf("queued requests visible while the pool lock was held = %d, want 0", got)
	}
	if got := queued(holder); got != 0 {
		t.Fatalf("queued demand changed under the held pool lock = %d, want 0", got)
	}

	release()
	awaitUnlinkStep(t, "queued delivery after the pool lock release", delivered)
	if got := queued(w.env.DB.Pool); got != 1 {
		t.Fatalf("queued requests after the lock release = %d, want 1", got)
	}
}

func TestSurplusClaimLeavesDispatchAndAssignmentAvailable(t *testing.T) {
	t.Parallel()
	w := newGHWorld(t, worldOpts{manualDispatch: true})
	runnerID := prepareSurplusRunner(t, w)
	entered, release := make(chan struct{}), make(chan struct{})
	unblock := sync.OnceFunc(func() { close(release) })
	w.gh.SetBusy("sandrun-"+runnerID, true)
	w.gh.Update(func() {
		w.gh.DeleteGate = func(int64) {
			close(entered)
			<-release
		}
	})
	defer unblock()
	done := make(chan struct{})
	go func() {
		defer close(done)
		w.l.GitHub.CheckSurplusOnce(t.Context())
	}()
	awaitUnlinkStep(t, "GitHub removal of the claimed runner", entered)
	assertSurplusClaim(t, w, runnerID)

	replica := &layers.Layers{}
	w.env.NewReplica(t, testenv.WithLayerOptions(layers.Options{OwnSand: w.os, GitHub: w.githubOptions(w.env.Clock.Now)}, replica))
	w.send(t, "workflow_job", job("queued", 501, 2, sandRunLinux, ""))
	// The original provider call is still pending. This pass must see the
	// claim and start coverage for the new request on its own instance.
	replica.Engine.Pass(t.Context(), w.org.ID)
	waiting := sandrunv1.RunnerState_RUNNER_STATE_WAITING_FOR_WORK
	eventually(t, "replacement GitHub runner", func() bool { return len(w.runnersIn(t, waiting)) == 2 })
	replica.GitHub.CheckSurplusOnce(t.Context())
	assertSurplusClaim(t, w, runnerID)
	w.send(t, "workflow_job", job("queued", 501, 3, sandRunLinux, ""))
	w.send(t, "workflow_job", job("in_progress", 501, 2, sandRunLinux, "sandrun-"+runnerID))
	if req := w.requestOfJob(t, 2); req.GetState() != sandrunv1.RequestState_REQUEST_STATE_RUNNING || req.GetRunnerId() != runnerID {
		t.Fatalf("claim hid an assignment to the original runner: %v", req)
	}
	unblock()
	awaitUnlinkStep(t, "GitHub busy refusal", done)
	// The queued deliveries replaced the generation while the removal was in flight.
	var trim bool
	if err := w.env.DB.Pool.QueryRow(t.Context(), "SELECT trim_surplus FROM github_surplus_checks WHERE organization_id = $1", w.org.ID).Scan(&trim); err != nil || !trim {
		t.Fatalf("queued deliveries did not preserve pending trimming: trim = %v, error = %v", trim, err)
	}
	w.l.GitHub.CheckSurplusOnce(t.Context())
	if got := w.runner(t, runnerID); got.GetState() != sandrunv1.RunnerState_RUNNER_STATE_BUSY {
		t.Fatalf("busy runner changed after refusal: %v", got)
	}
	if _, ok := w.gh.RunnerByName("sandrun-" + runnerID); !ok || w.os.Calls("DeleteSandbox") != 0 ||
		w.gh.Calls("delete_runner") != 1 || pendingSurplusGeneration(t, w) != "" {
		t.Fatal("busy refusal did not retain the original registration and sandbox and clear the claim")
	}
}

func TestSurplusReconcilesInterruptedRegistrationRemoval(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name          string
		githubRemoved bool
		rename        bool
	}{
		{name: "interrupted before GitHub received the removal"},
		{name: "profile renamed before claim recovery", rename: true},
		{name: "interrupted after GitHub accepted the removal", githubRemoved: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := newGHWorld(t, worldOpts{manualDispatch: true})
			runnerID := prepareSurplusRunner(t, w)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			options := w.githubOptions(w.env.Clock.Now)
			options.Client = githubapi.New(w.gh.Config(), &http.Client{Transport: surplusDeleteTransport{
				githubRemoved: tc.githubRemoved, cancel: cancel,
			}}, slog.New(slog.NewJSONHandler(w.ghLogs, nil)), w.env.Clock.Now)
			replica := &layers.Layers{}
			w.env.NewReplica(t, testenv.WithLayerOptions(layers.Options{OwnSand: w.os, GitHub: options}, replica))
			replica.GitHub.CheckSurplusOnce(ctx)
			if ctx.Err() != context.Canceled {
				t.Fatal("provider call did not interrupt the worker")
			}
			assertSurplusClaim(t, w, runnerID)
			if got := w.os.Calls("DeleteSandbox"); got != 0 {
				t.Fatalf("sandbox deletes before recovery = %d", got)
			}
			labels := sandRunLinux
			if tc.rename {
				renameGitHubProfile(t, w, w.runner(t, runnerID).GetRunnerProfileId())
				labels = []string{renamedLabel}
			}
			w.send(t, "workflow_job", job("queued", 501, 2, labels, ""))
			w.l.GitHub.CheckSurplusOnce(t.Context())
			if !tc.githubRemoved && !tc.rename {
				assertSurplusRunnerRetained(t, w, runnerID)
			} else {
				eventually(t, "sandbox cleanup of the deregistered runner", func() bool {
					return w.runner(t, runnerID).GetState() == sandrunv1.RunnerState_RUNNER_STATE_DELETED
				})
				if w.gh.Calls("delete_runner") != 1 || w.os.Calls("DeleteSandbox") == 0 {
					t.Fatal("recovery did not finish sandbox cleanup without repeating deregistration")
				}
				if reason := w.runner(t, runnerID).GetEndReason(); tc.rename && reason != sandrunv1.RunnerEndReason_RUNNER_END_REASON_CLEAN_UP {
					t.Fatalf("old-label runner end reason = %v, want CLEAN_UP", reason)
				}
			}
			if w.gh.Calls("get_runner") != 1 || pendingSurplusGeneration(t, w) != "" {
				t.Fatal("recovery did not reconcile the recorded registration and acknowledge the check")
			}
		})
	}
}

// surplusDeleteTransport interrupts the worker at the provider boundary,
// either before forwarding the DELETE or after receiving its success.
type surplusDeleteTransport struct {
	githubRemoved bool
	cancel        context.CancelFunc
}

func (tr surplusDeleteTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.Method != http.MethodDelete {
		return http.DefaultTransport.RoundTrip(req)
	}
	if tr.githubRemoved {
		resp, err := http.DefaultTransport.RoundTrip(req)
		if err != nil || resp.StatusCode != http.StatusNoContent {
			return resp, err
		}
		_ = resp.Body.Close()
	}
	tr.cancel()
	return nil, context.Canceled
}

func prepareSurplusRunner(t *testing.T, w *ghWorld) string {
	t.Helper()
	id, _ := prepareWaitingRunner(t, w)
	w.send(t, "workflow_job", job("completed", 501, 1, sandRunLinux, ""))
	return id
}

func prepareWaitingRunner(t *testing.T, w *ghWorld) (string, func()) {
	t.Helper()
	w.link(t, 501, "acme")
	w.createProfile(t, ghProfile("linux", 0))
	stopDrivers := runSurplusTestDrivers(t, w)
	waiting := sandrunv1.RunnerState_RUNNER_STATE_WAITING_FOR_WORK
	w.send(t, "workflow_job", job("queued", 501, 1, sandRunLinux, ""))
	w.l.Engine.Pass(t.Context(), w.org.ID)
	eventually(t, "one registered waiting runner", func() bool { return len(w.runnersIn(t, waiting)) == 1 })
	return w.runnersIn(t, waiting)[0].GetRunnerId(), stopDrivers
}

func assertSurplusClaim(t *testing.T, w *ghWorld, runnerID string) {
	t.Helper()
	var claim string
	err := w.env.DB.Pool.QueryRow(t.Context(), "SELECT claimed_runner_id::text FROM github_surplus_checks WHERE organization_id = $1", w.org.ID).Scan(&claim)
	if err != nil || claim != runnerID {
		t.Fatalf("claimed runner = %q, want %q (error %v)", claim, runnerID, err)
	}
}

func assertSurplusRunnerRetained(t *testing.T, w *ghWorld, runnerID string) {
	t.Helper()
	if runner := w.runner(t, runnerID); runner.GetState() != sandrunv1.RunnerState_RUNNER_STATE_WAITING_FOR_WORK {
		t.Fatalf("runner was not retained: %v", runner)
	}
	if _, ok := w.gh.RunnerByName("sandrun-" + runnerID); !ok || w.gh.Calls("delete_runner") != 0 ||
		w.os.Calls("DeleteSandbox") != 0 || pendingSurplusGeneration(t, w) != "" {
		t.Fatal("surplus check did not retain the runner, registration and sandbox")
	}
}
