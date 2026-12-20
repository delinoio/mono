// SPDX-License-Identifier: FSL-1.1-ALv2

package github_test

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/servers/sandrun-api/internal/app"
	"github.com/delinoio/mono/servers/sandrun-api/internal/db"
)

// newSurplusCapacityWorld returns a world with a gated database pool and n idle
// runners of one pool, oldest first, with one queued job per runner. The
// profile has no warm reserve.
func newSurplusCapacityWorld(t *testing.T, n int) (*ghWorld, *surplusPoolGate, []*sandrunv1.Runner) {
	t.Helper()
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
	w.link(t, 501, "acme")
	w.createProfile(t, ghProfile("linux", 0))
	runSurplusTestDrivers(t, w)
	waiting := sandrunv1.RunnerState_RUNNER_STATE_WAITING_FOR_WORK
	for i := range n {
		w.send(t, "workflow_job", job("queued", 501, int64(i+1), sandRunLinux, ""))
		w.l.Engine.Pass(t.Context(), w.org.ID)
		eventually(t, "a registered waiting runner", func() bool { return len(w.runnersIn(t, waiting)) == i+1 })
		w.env.Clock.Advance(time.Second)
	}
	runners := w.runnersIn(t, waiting)
	slices.SortFunc(runners, func(a, b *sandrunv1.Runner) int {
		if c := a.GetCreatedAt().AsTime().Compare(b.GetCreatedAt().AsTime()); c != 0 {
			return c
		}
		return strings.Compare(a.GetRunnerId(), b.GetRunnerId())
	})
	return w, gate, runners
}

// markRegistrationRemoved commits the removal marker, as unlink does before it
// moves the runner to DELETING.
func markRegistrationRemoved(t *testing.T, w *ghWorld, runnerID string) {
	t.Helper()
	tag, err := w.env.DB.Pool.Exec(context.WithoutCancel(t.Context()),
		"UPDATE github_runners SET registration_removed = true WHERE runner_id = $1 AND github_runner_id IS NOT NULL", runnerID)
	if err != nil || tag.RowsAffected() != 1 {
		t.Fatalf("mark the registration of %s removed: rows %d, error %v", runnerID, tag.RowsAffected(), err)
	}
}

// TestSurplusClaimIgnoresDeregisteredRunner: two idle runners of a pool cover
// one queued job. Unlink commits the removal marker of the older runner after
// the rename scan of the surplus check and fails to retire the runner row. That
// runner cannot take the job, so the newer runner is the only usable capacity
// and the claim must not remove it.
func TestSurplusClaimIgnoresDeregisteredRunner(t *testing.T) {
	t.Parallel()
	w, gate, runners := newSurplusCapacityWorld(t, 2)
	older, newer := runners[0], runners[1]
	// Job 1 completes, so one request stays queued for the two idle runners.
	w.send(t, "workflow_job", job("completed", 501, 1, sandRunLinux, ""))

	gate.armed.Store(true)
	done := make(chan struct{})
	go func() {
		defer close(done)
		w.l.GitHub.CheckSurplusOnce(t.Context())
	}()
	awaitUnlinkStep(t, "worker before locking queue insertion", gate.entered)
	markRegistrationRemoved(t, w, older.GetRunnerId())
	close(gate.release)
	awaitUnlinkStep(t, "surplus check", done)

	assertSurplusRunnerRetained(t, w, newer.GetRunnerId())
	if r := w.runner(t, older.GetRunnerId()); r.GetState() != sandrunv1.RunnerState_RUNNER_STATE_WAITING_FOR_WORK {
		t.Fatalf("deregistered runner = %v, want it left to the rename cleanup", r)
	}
}

// TestSurplusRetryIgnoresDeregisteredRunner repeats the race for a recovered
// claim: the capacity recheck that precedes the retry of a claimed removal must
// not count a deregistered runner as spare capacity either. Two jobs are queued
// for three idle runners, one of which carries the claim. The older runner is
// deregistered, so one usable runner stays for two queued jobs and the claimed
// registration must stay.
func TestSurplusRetryIgnoresDeregisteredRunner(t *testing.T) {
	t.Parallel()
	w, gate, runners := newSurplusCapacityWorld(t, 3)
	deregistered, claimed := runners[0], runners[2]
	w.send(t, "workflow_job", job("completed", 501, 3, sandRunLinux, ""))
	reg, ok := w.gh.RunnerByName("sandrun-" + claimed.GetRunnerId())
	if !ok {
		t.Fatal("the claimed runner has no GitHub registration")
	}
	tag, err := w.env.DB.Pool.Exec(t.Context(), `UPDATE github_surplus_checks SET claimed_runner_id = $2, claimed_registration_id = $3, check_after = now()
		WHERE organization_id = $1`, w.org.ID, claimed.GetRunnerId(), reg.ID)
	if err != nil || tag.RowsAffected() != 1 {
		t.Fatalf("record the claim: rows %d, error %v", tag.RowsAffected(), err)
	}

	gate.armed.Store(true)
	done := make(chan struct{})
	go func() {
		defer close(done)
		w.l.GitHub.CheckSurplusOnce(t.Context())
	}()
	awaitUnlinkStep(t, "worker before the capacity recheck", gate.entered)
	markRegistrationRemoved(t, w, deregistered.GetRunnerId())
	close(gate.release)
	awaitUnlinkStep(t, "surplus check", done)

	if w.gh.Calls("delete_runner") != 0 {
		t.Fatal("the retry deleted a registration although the remaining usable runners cover the queued jobs")
	}
	if _, ok := w.gh.RunnerByName("sandrun-" + claimed.GetRunnerId()); !ok {
		t.Fatal("the claimed registration was removed")
	}
	if r := w.runner(t, claimed.GetRunnerId()); r.GetState() != sandrunv1.RunnerState_RUNNER_STATE_WAITING_FOR_WORK {
		t.Fatalf("claimed runner = %v, want it retained", r)
	}
	var claim *string
	if err := w.env.DB.Pool.QueryRow(t.Context(), "SELECT claimed_runner_id::text FROM github_surplus_checks WHERE organization_id = $1", w.org.ID).Scan(&claim); err == nil && claim != nil {
		t.Fatalf("the claim of %s stayed after the failed capacity recheck", *claim)
	}
}
