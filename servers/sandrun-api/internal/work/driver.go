// SPDX-License-Identifier: FSL-1.1-ALv2

package work

import (
	"context"
	"log/slog"
	"sync"
	"time"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5"

	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
)

// SetReconcileDriverObserver sets a fixture callback for each selected runner
// after the reconciler decides whether to register its driver. Set the
// observer before starting the engine. The callback must not block.
func (e *Engine) SetReconcileDriverObserver(observe func(runnerID string, registered bool)) {
	e.observeReconcileDriverDecision = observe
}

// SetWaitTimerFactory sets a fixture factory for the timers of the driver wait
// (the pause after a step that the driver retries, such as a rejected
// transition). The default factory wraps time.NewTimer. Set the factory before
// starting the engine; a nil factory restores the default.
func (e *Engine) SetWaitTimerFactory(f WaitTimerFactory) {
	e.newWaitTimer = f
}

// waitTimer returns the timer of a driver wait that ends after d.
func (e *Engine) waitTimer(d time.Duration) WaitTimer {
	if e.newWaitTimer == nil {
		return defaultWaitTimer(d)
	}
	return e.newWaitTimer(d)
}

// RunReconciler is the runner reconciler lease component: it starts a
// driver for every runner that is not ended and keeps them running until ctx
// ends, then waits for them.
func (e *Engine) RunReconciler(ctx context.Context) error {
	wg := &sync.WaitGroup{}
	e.mu.Lock()
	e.runCtx, e.runWG = ctx, wg
	e.mu.Unlock()
	defer func() {
		e.mu.Lock()
		e.runCtx, e.runWG = nil, nil
		e.mu.Unlock()
		wg.Wait()
	}()
	t := time.NewTicker(e.timing.ReconcileInterval)
	defer t.Stop()
	for {
		e.reconcile(ctx)
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-t.C:
		}
	}
}

func (e *Engine) reconcile(ctx context.Context) {
	rows, err := e.queryWorkIDs(ctx, "SELECT runner_id::text FROM runners WHERE state = ANY($1) OR sandbox_cleanup", openRunnerStates)
	var ids []string
	if err == nil {
		ids, err = pgx.CollectRows(rows, pgx.RowTo[string])
	}
	if err != nil {
		if ctx.Err() == nil {
			e.svc.Logger.WarnContext(ctx, "reconcile_list_failed", slog.Any("error", err))
		}
		return
	}
	for _, id := range ids {
		registered := e.ensureDriver(id)
		if e.observeReconcileDriverDecision != nil {
			e.observeReconcileDriverDecision(id, registered)
		}
	}
}

// ensureDriver starts the driver of a runner when the reconciler runs on
// this instance (the lease holder) and no driver of the runner runs.
// It reports registration during the decision, including an existing driver.
func (e *Engine) ensureDriver(runnerID string) bool {
	if _, creating := e.initialCreates.Load(runnerID); creating {
		return false
	}
	e.mu.Lock()
	ctx, wg := e.runCtx, e.runWG
	if ctx == nil || ctx.Err() != nil {
		e.mu.Unlock()
		return false
	}
	if _, ok := e.drivers[runnerID]; ok {
		e.mu.Unlock()
		return true
	}
	kick := make(chan struct{}, 1)
	e.drivers[runnerID] = kick
	wg.Add(1)
	e.mu.Unlock()
	go func() {
		defer wg.Done()
		defer func() {
			e.mu.Lock()
			delete(e.drivers, runnerID)
			e.mu.Unlock()
		}()
		e.drive(ctx, runnerID, kick)
	}()
	return true
}

// drive moves one runner through its lifecycle until it is ended or ctx
// ends. Every state change is a compare-and-set, so an RPC that deletes the
// runner meanwhile wins and the driver follows the new state.
func (e *Engine) drive(ctx context.Context, runnerID string, kick chan struct{}) {
	// followCtx ends the program follower when the driver returns. The
	// deferred Wait runs after stopFollow, so the driver (and therefore Run
	// and the lease release that waits for it) returns only after the
	// follower has left AttachExec.
	var followers sync.WaitGroup
	defer followers.Wait()
	followCtx, stopFollow := context.WithCancel(ctx)
	defer stopFollow()
	following := false
	wait := func(d time.Duration) bool {
		t := e.waitTimer(d)
		defer t.Stop()
		select {
		case <-ctx.Done():
			return false
		case <-kick:
		case <-t.C():
		}
		return true
	}
	for ctx.Err() == nil {
		r, err := scanRunner(e.svc.DB.Pool.QueryRow(ctx, "SELECT "+runnerColumns+" FROM runners WHERE runner_id = $1", runnerID))
		if err != nil {
			if err == pgx.ErrNoRows {
				return
			}
			if !wait(e.timing.SandboxPoll) {
				return
			}
			continue
		}
		if RunnerTerminal(r.State) {
			err := e.cleanUpEnded(ctx, r.ID, r.OrganizationID)
			if err == nil {
				return
			}
			e.svc.Logger.WarnContext(ctx, "runner_sandbox_cleanup_failed", slog.String("runner_id", r.ID), slog.Any("error", err))
			if !wait(e.timing.SandboxPoll) {
				return
			}
			continue
		}
		retired, err := e.orphaned(ctx, r)
		if err != nil {
			e.svc.Logger.WarnContext(ctx, "runner_orphan_check_failed", slog.String("runner_id", r.ID), slog.Any("error", err))
			if !wait(e.timing.SandboxPoll) {
				return
			}
			continue
		}
		if retired {
			continue
		}
		client, lk, err := e.links.ClientForRemoval(ctx, r.OrganizationID)
		if err != nil {
			if r.State == runDeleting && connect.CodeOf(err) == connect.CodeFailedPrecondition {
				// The link and its key are gone: the sandbox cannot be
				// deleted through SandRun anymore (its idle_ttl ends it).
				e.finishDelete(ctx, r.ID)
				return
			}
			if !wait(e.timing.SandboxPoll) {
				return
			}
			continue
		}
		next := e.timing.SandboxPoll
		switch r.State {
		case runCreating:
			next = e.stepCreating(ctx, client, r)
		case runPrep, runWarm:
			switch {
			case r.legacyCursorStart:
				e.startFailed(ctx, r, "cursor_legacy_start")
			case r.pendingProgramExecID != "":
				if !following {
					following = true
					followers.Go(func() { e.followProgram(followCtx, r) })
				}
			case r.State == runPrep:
				next = e.stepPreparing(ctx, client, r)
			case r.RequestID != "":
				sb, delay := e.startupSandbox(ctx, client, r)
				next = delay
				if sb != nil {
					next = e.stepStart(ctx, client, r)
				}
			default:
				if sb := e.checkSandbox(ctx, client, r); sb != nil {
					e.checkRunnerGuestOS(ctx, r, sb)
				}
			}
		case runWaiting, runBusy:
			// A reserved exec that the first holder never saved (its BUSY
			// transition came from the in-progress webhook) is followed by ID.
			if (r.ProgramExecID != "" || r.pendingProgramExecID != "") && !following {
				following = true
				followers.Go(func() { e.followProgram(followCtx, r) })
			}
			if sb := e.checkSandbox(ctx, client, r); sb != nil && r.Kind == sandrunv1.WorkloadKind_WORKLOAD_KIND_DEV_SESSION {
				next = e.stepDevSession(ctx, client, r, sb)
			}
		case runDeleting:
			e.stepDeleting(ctx, client, lk.CredentialRevision, r)
		}
		if next > 0 && !wait(next) {
			return
		}
	}
}

// orphaned starts cleanup when a runner's bound request ended or was purged.
func (e *Engine) orphaned(ctx context.Context, r *Runner) (bool, error) {
	if !hasStartupRequest(r) {
		return false, nil
	}
	req, err := e.GetRequest(ctx, e.svc.DB.Pool, r.OrganizationID, r.RequestID)
	switch {
	case isCode(err, connect.CodeNotFound):
		// Retention can purge the request before its runner finishes startup.
	case err != nil:
		return false, err
	case !RequestTerminal(req.State):
		return false, nil
	}
	_, err = e.deleteRunnerMatching(ctx, ctx, r.OrganizationID, r.ID, sandrunv1.RunnerEndReason_RUNNER_END_REASON_CLEAN_UP, 0, func(cur *Runner) bool {
		return hasStartupRequest(cur) && cur.RequestID == r.RequestID
	})
	// Reload the runner even if its state changed before we could lock it.
	return err == nil, err
}

func hasStartupRequest(r *Runner) bool {
	return r.RequestID != "" && (r.State == runCreating || r.State == runPrep || r.State == runWarm)
}

// retireOrphanTx starts cleanup after a locked request lookup confirms that
// retention purged the request. The driver resolves any missing sandbox ID.
func (e *Engine) retireOrphanTx(ctx context.Context, tx pgx.Tx, r *Runner) (*Runner, error) {
	retired, _, _, err := e.deleteLockedRunnerTx(ctx, tx, r, sandrunv1.RunnerEndReason_RUNNER_END_REASON_CLEAN_UP, 0)
	return retired, err
}
