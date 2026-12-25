// SPDX-License-Identifier: FSL-1.1-ALv2

package github_test

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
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
	err = w.env.DB.Pool.QueryRow(t.Context(), "SELECT claimed_runner_id::text FROM github_surplus_checks WHERE organization_id = $1", w.org.ID).Scan(&claim)
	if cleared := surplusClaimCleared(claim, err); cleared != nil {
		t.Fatalf("the claim did not clear after the failed capacity recheck: %v", cleared)
	}
}

// surplusClaimCleared classifies the read of a surplus claim after a retry that
// gave the claimed registration up. It returns nil for the two cleared
// outcomes: a successfully read NULL claim, and no row at all because the
// acknowledgment deleted it. Any other read error, and a claim that stayed,
// return a diagnostic. A read error must not pass as a cleared claim.
func surplusClaimCleared(claim *string, err error) error {
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return nil
	case err != nil:
		return fmt.Errorf("read the surplus claim: %w", err)
	case claim != nil:
		return fmt.Errorf("the claim of %s stayed", *claim)
	default:
		return nil
	}
}

func TestSurplusClaimCleared(t *testing.T) {
	t.Parallel()
	retained := "runner-1"
	readFailure := errors.New("connection reset")
	tests := []struct {
		name    string
		claim   *string
		err     error
		wantErr string
	}{
		{name: "NULL claim"},
		{name: "no row", err: pgx.ErrNoRows},
		{name: "wrapped no row", err: fmt.Errorf("scan: %w", pgx.ErrNoRows)},
		{name: "retained claim", claim: &retained, wantErr: "the claim of runner-1 stayed"},
		{name: "read error", err: readFailure, wantErr: "read the surplus claim: connection reset"},
		{name: "read error with a stale claim", claim: &retained, err: readFailure, wantErr: "read the surplus claim: connection reset"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			err := surplusClaimCleared(tt.claim, tt.err)
			switch {
			case tt.wantErr == "" && err != nil:
				t.Fatalf("surplusClaimCleared = %v, want nil", err)
			case tt.wantErr != "" && (err == nil || err.Error() != tt.wantErr):
				t.Fatalf("surplusClaimCleared = %v, want %q", err, tt.wantErr)
			}
			if tt.err != nil && err != nil && !errors.Is(err, tt.err) {
				t.Fatalf("surplusClaimCleared = %v, want it to wrap %v", err, tt.err)
			}
		})
	}
}

// startFailureGate pauses the runner driver at its "runner_start_failed"
// record, after the adapter returned and before the driver publishes FAILED.
type startFailureGate struct {
	slog.Handler
	gate *surplusPoolGate
}

func (h startFailureGate) Handle(ctx context.Context, r slog.Record) error {
	if r.Message == "runner_start_failed" && h.gate.armed.CompareAndSwap(true, false) {
		close(h.gate.entered)
		select {
		case <-h.gate.release:
		case <-ctx.Done():
		}
	}
	return h.Handler.Handle(ctx, r)
}

func (h startFailureGate) WithAttrs(attrs []slog.Attr) slog.Handler {
	return startFailureGate{Handler: h.Handler.WithAttrs(attrs), gate: h.gate}
}

func (h startFailureGate) WithGroup(name string) slog.Handler {
	return startFailureGate{Handler: h.Handler.WithGroup(name), gate: h.gate}
}

// TestSurplusClaimIgnoresRunnerRemovedWithoutID: the first JIT attempt of the
// older runner fails to store the runner ID and GitHub confirms the removal, so
// the removal marker commits without an ID while the runner stays PREPARING.
// The newer runner is the only usable capacity for the one queued job, and the
// claim must not remove it. It is ordinary surplus once no job is queued.
func TestSurplusClaimIgnoresRunnerRemovedWithoutID(t *testing.T) {
	t.Parallel()
	gate := &surplusPoolGate{entered: make(chan struct{}), release: make(chan struct{})}
	w := newGHWorld(t, worldOpts{manualDispatch: true}, func(o *app.Options) {
		o.Logger = slog.New(startFailureGate{Handler: o.Logger.Handler(), gate: gate})
	})
	w.link(t, 501, "acme")
	w.createProfile(t, ghProfile("linux", 0))
	runSurplusTestDrivers(t, w)
	// Release the driver before the cleanup that waits for it.
	t.Cleanup(func() { close(gate.release) })
	if _, err := w.env.DB.Pool.Exec(t.Context(), `
		CREATE FUNCTION fail_registration() RETURNS trigger LANGUAGE plpgsql AS $$
		BEGIN
			RAISE EXCEPTION 'injected runner registration write failure';
		END;
		$$;
		CREATE TRIGGER fail_registration BEFORE UPDATE OF github_runner_id ON github_runners
			FOR EACH ROW WHEN (NEW.github_runner_id IS NOT NULL) EXECUTE FUNCTION fail_registration()`); err != nil {
		t.Fatal(err)
	}

	gate.armed.Store(true)
	w.send(t, "workflow_job", job("queued", 501, 1, sandRunLinux, ""))
	w.l.Engine.Pass(t.Context(), w.org.ID)
	awaitUnlinkStep(t, "failed runner start", gate.entered)
	preparing := w.runnersIn(t, sandrunv1.RunnerState_RUNNER_STATE_PREPARING)
	if len(preparing) != 1 {
		t.Fatalf("preparing runners = %v, want the failing one", preparing)
	}
	removed := preparing[0].GetRunnerId()
	var marked bool
	var storedID *int64
	if err := w.env.DB.Pool.QueryRow(t.Context(), "SELECT registration_removed, github_runner_id FROM github_runners WHERE runner_id = $1", removed).
		Scan(&marked, &storedID); err != nil || !marked || storedID != nil {
		t.Fatalf("registration: removed %t, ID %v, error %v; want a removal marker without an ID", marked, storedID, err)
	}
	if _, err := w.env.DB.Pool.Exec(t.Context(), "DROP TRIGGER fail_registration ON github_runners"); err != nil {
		t.Fatal(err)
	}

	w.env.Clock.Advance(time.Second)
	w.send(t, "workflow_job", job("queued", 501, 2, sandRunLinux, ""))
	w.l.Engine.Pass(t.Context(), w.org.ID)
	waiting := sandrunv1.RunnerState_RUNNER_STATE_WAITING_FOR_WORK
	eventually(t, "a registered waiting runner", func() bool { return len(w.runnersIn(t, waiting)) == 1 })
	usable := w.runnersIn(t, waiting)[0].GetRunnerId()
	// Job 1 completes, so one request stays queued for the two idle runners.
	w.send(t, "workflow_job", job("completed", 501, 1, sandRunLinux, ""))
	deletes := w.gh.Calls("delete_runner")

	w.l.GitHub.CheckSurplusOnce(t.Context())

	if _, ok := w.gh.RunnerByName("sandrun-" + usable); !ok || w.gh.Calls("delete_runner") != deletes {
		t.Fatal("the surplus check removed the only usable registration")
	}
	if r := w.runner(t, usable); r.GetState() != waiting {
		t.Fatalf("usable runner = %v, want it retained", r)
	}

	// Without queued demand the usable runner is surplus.
	w.send(t, "workflow_job", job("completed", 501, 2, sandRunLinux, ""))
	w.l.GitHub.CheckSurplusOnce(t.Context())
	if _, ok := w.gh.RunnerByName("sandrun-" + usable); ok || w.gh.Calls("delete_runner") != deletes+1 {
		t.Fatal("the surplus check kept a usable runner that no job needs")
	}
}
