// SPDX-License-Identifier: FSL-1.1-ALv2

package github_test

import (
	"fmt"
	"sync"
	"testing"

	"connectrpc.com/connect"

	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/servers/sandrun-api/internal/layers"
	"github.com/delinoio/mono/servers/sandrun-api/internal/lease"
	"github.com/delinoio/mono/servers/sandrun-api/internal/testenv"
)

// TestJITRegistrationRollbackKeepsEarlierAttemptReserved: the first lease
// holder stopped while its JIT request was in flight, so the reservation holds
// an earlier attempt that nothing resolved. The next lease holder sends a
// second JIT request, whose runner ID it cannot write. GitHub confirms the
// removal of that second registration, which says nothing about the first
// attempt, so the reservation keeps the label held.
func TestJITRegistrationRollbackKeepsEarlierAttemptReserved(t *testing.T) {
	t.Parallel()
	w := newGHWorld(t, worldOpts{manualDispatch: true})
	w.link(t, 501, "acme")
	profileID := w.createProfile(t, ghProfile("linux", 0))
	entered, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	w.gh.Update(func() {
		w.gh.JITGate = func() {
			first := false
			once.Do(func() { first = true })
			if first {
				close(entered)
				<-release
			}
		}
	})
	t.Cleanup(func() { close(release) })
	w.send(t, "workflow_job", job("queued", 501, 1, sandRunLinux, ""))
	stopDrivers := runSurplusTestDrivers(t, w)
	w.l.Engine.Pass(t.Context(), w.org.ID)
	awaitUnlinkStep(t, "first JIT request", entered)
	stopDrivers()
	preparing := w.runnersIn(t, sandrunv1.RunnerState_RUNNER_STATE_PREPARING)
	if len(preparing) != 1 {
		t.Fatalf("preparing runners = %d, want 1", len(preparing))
	}
	runnerID := preparing[0].GetRunnerId()
	// The retry of the next lease holder cannot write the runner ID.
	if _, err := w.env.DB.Pool.Exec(t.Context(), fmt.Sprintf(`
		CREATE FUNCTION fail_registration() RETURNS trigger LANGUAGE plpgsql AS $$
		BEGIN
			RAISE EXCEPTION 'injected runner registration write failure' USING ERRCODE = 'P0001';
		END;
		$$;
		CREATE TRIGGER fail_registration BEFORE UPDATE OF github_runner_id ON github_runners
			FOR EACH ROW WHEN (NEW.runner_id = '%s' AND NEW.github_runner_id IS NOT NULL)
			EXECUTE FUNCTION fail_registration();`, runnerID)); err != nil {
		t.Fatal(err)
	}
	if _, err := w.env.DB.Pool.Exec(t.Context(), "DELETE FROM github_surplus_checks WHERE organization_id = $1", w.org.ID); err != nil {
		t.Fatal(err)
	}
	w.env.Stop()
	if _, err := w.env.DB.Pool.Exec(t.Context(), "DELETE FROM instance_leases WHERE lease_name = $1 AND holder = 'manual-dispatch'", lease.Name); err != nil {
		t.Fatal(err)
	}
	w.env = w.env.NewReplica(t, testenv.WithLayerOptions(layers.Options{OwnSand: w.os, GitHub: w.githubOptions(w.env.Clock.Now)}, &layers.Layers{}))

	eventually(t, "the retried start to fail", func() bool {
		return w.runner(t, runnerID).GetState() == sandrunv1.RunnerState_RUNNER_STATE_FAILED
	})
	if _, ok := w.gh.RunnerByName("sandrun-" + runnerID); ok || w.gh.Calls("delete_runner") != 1 {
		t.Fatalf("the second registration was not removed (DELETE calls: %d)", w.gh.Calls("delete_runner"))
	}
	var marker bool
	var id *int64
	if err := w.env.DB.Pool.QueryRow(t.Context(), "SELECT registration_removed, github_runner_id FROM github_runners WHERE runner_id = $1", runnerID).Scan(&marker, &id); err != nil {
		t.Fatal(err)
	}
	if marker || id != nil {
		t.Fatalf("reservation: removal marker = %v, runner ID = %v, want an unresolved reservation without ID", marker, id)
	}
	renameGitHubProfile(t, w, profileID)
	_, err := claimLinuxLabel(t, w, "")
	wantCode(t, "claim of the label held by an unresolved earlier attempt", err, connect.CodeFailedPrecondition)
}
