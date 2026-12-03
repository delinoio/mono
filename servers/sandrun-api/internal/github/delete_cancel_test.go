// SPDX-License-Identifier: FSL-1.1-ALv2

package github_test

import (
	"context"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/servers/sandrun-api/internal/work"
)

// TestRetirementDeleteStopsWithSurplusContext retires an old-label runner
// whose sandbox ID is known while OwnSand never answers DeleteSandbox. A
// cancelled surplus check context must stop the in-flight delete promptly,
// before the per-call delete deadline. The runner stays DELETING and a
// successor driver completes the deletion.
func TestRetirementDeleteStopsWithSurplusContext(t *testing.T) {
	t.Parallel()
	w := newGHWorld(t, worldOpts{manualDispatch: true})
	runnerID, stopDrivers := prepareWaitingRunner(t, w)
	// The test, not a driver, retries the deletion.
	stopDrivers()
	w.send(t, "workflow_job", job("completed", 501, 1, sandRunLinux, ""))
	if w.runner(t, runnerID).GetOwnsandSandboxId() == "" {
		t.Fatal("runner has no sandbox ID")
	}
	renameGitHubProfile(t, w, w.runner(t, runnerID).GetRunnerProfileId())
	w.send(t, "workflow_job", job("queued", 501, 2, []string{renamedLabel}, ""))

	entered := make(chan struct{}, 8)
	blocked := make(chan struct{})
	w.os.SetDeleteHook(func(ctx context.Context) error {
		select {
		case entered <- struct{}{}:
		default:
		}
		select {
		case <-blocked:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	})

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	returned := make(chan time.Duration, 1)
	go func() {
		start := time.Now()
		w.l.GitHub.CheckSurplusOnce(ctx)
		returned <- time.Since(start)
	}()
	select {
	case <-entered:
	case <-time.After(30 * time.Second):
		t.Fatal("OwnSand did not receive DeleteSandbox")
	}
	cancel()
	select {
	case elapsed := <-returned:
		t.Logf("canceled retirement returned after %v", elapsed)
	case <-time.After(5 * time.Second):
		t.Fatal("cancelling the surplus check did not stop the sandbox delete")
	}
	if got := w.runner(t, runnerID).GetState(); got != sandrunv1.RunnerState_RUNNER_STATE_DELETING {
		t.Fatalf("runner state after canceled delete = %v, want DELETING", got)
	}

	close(blocked)
	// A successor driver retries the deletion of the DELETING runner.
	runSurplusTestDrivers(t, w)
	eventually(t, "a successor driver completes the deletion", func() bool {
		return w.runner(t, runnerID).GetState() == sandrunv1.RunnerState_RUNNER_STATE_DELETED
	})
}

// TestFinishDeletionSurvivesCanceledCaller covers the request path: the
// public DeleteRunner flow finishes the sandbox deletion even when the
// caller's context is already canceled.
func TestFinishDeletionSurvivesCanceledCaller(t *testing.T) {
	t.Parallel()
	w := newGHWorld(t, worldOpts{manualDispatch: true})
	runnerID, stopDrivers := prepareWaitingRunner(t, w)
	stopDrivers()
	var d *work.Deletion
	err := w.env.DB.InTx(t.Context(), func(tx pgx.Tx) error {
		var err error
		d, err = w.l.Engine.DeleteRunnerTx(t.Context(), tx, w.org.ID, runnerID, sandrunv1.RunnerEndReason_RUNNER_END_REASON_DELETED_BY_USER, work.DeleteByUser)
		return err
	})
	if err != nil || d == nil {
		t.Fatalf("DeleteRunnerTx = %v, %v", d, err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	w.l.Engine.FinishDeletion(ctx, d)
	if w.os.Calls("DeleteSandbox") == 0 {
		t.Fatal("canceled caller context stopped the detached sandbox delete")
	}
}
