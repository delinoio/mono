// SPDX-License-Identifier: FSL-1.1-ALv2

package work

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5"

	"github.com/delinoio/mono/go/ownsand"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/servers/sandrun-api/internal/api"
	"github.com/delinoio/mono/servers/sandrun-api/internal/db"
	"github.com/delinoio/mono/servers/sandrun-api/internal/ownsandclient"
	"github.com/delinoio/mono/servers/sandrun-api/internal/profile"
)

// SetReconcileDriverObserver sets a fixture callback for each selected runner
// after the reconciler decides whether to register its driver. Set the
// observer before starting the engine. The callback must not block.
func (e *Engine) SetReconcileDriverObserver(observe func(runnerID string, registered bool)) {
	e.observeReconcileDriverDecision = observe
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
		t := time.NewTimer(d)
		defer t.Stop()
		select {
		case <-ctx.Done():
			return false
		case <-kick:
		case <-t.C:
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
			e.checkSandbox(ctx, client, r)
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

// stepCreating creates the sandbox with the stored request and key and
// waits for RUNNING. A retry can recover a lost response or a failed ID write.
func (e *Engine) stepCreating(ctx context.Context, client ownsandclient.Client, r *Runner) time.Duration {
	if r.SandboxID == "" {
		// The stored request, not the profile as it is now: OwnSand rejects
		// the key with other parameters, and a deleted profile must not
		// leave a created sandbox behind.
		req, err := e.storedCreateRequest(ctx, r.ID)
		if err != nil {
			e.svc.Logger.WarnContext(ctx, "runner_create_request_load_failed", slog.String("runner_id", r.ID), slog.Any("error", err))
			return e.timing.SandboxPoll
		}
		if !e.canReplayCreate(r) {
			sb, err := e.findCreatedSandbox(ctx, client, r, req)
			switch {
			case err != nil:
				e.logCreateLookupError(ctx, r, err)
			case sb == nil:
				if e.startFailed(ctx, r, createSandboxAbsent) == nil {
					return 0
				}
			case e.applyCreate(ctx, client, r, sb, nil, false) == createOK:
				return 0
			}
			return e.timing.SandboxPoll
		}
		if wait := e.createBillingWait(r); wait > 0 {
			// Billing rejected the last call: wait for the backoff.
			return wait
		}
		// This call is a replay: the dispatcher sent the first one. Store that
		// its result may be lost before it is sent, so that a later billing
		// rejection looks the key up. Without the stored flag the call could
		// commit a sandbox whose ID is never written, and a rejection would
		// then hide it.
		if !e.markCreateUncertain(ctx, r) {
			return e.timing.SandboxPoll
		}
		sb, err := e.createSandbox(ctx, client, req)
		if e.applyCreate(ctx, client, r, sb, err, false) == createOK {
			return 0
		}
		if wait := e.createBillingWait(r); wait > 0 {
			return wait
		}
		return e.timing.SandboxPoll
	}
	sb, next := e.startupSandbox(ctx, client, r)
	if sb == nil {
		return next
	}
	err := e.svc.DB.InTx(ctx, func(tx pgx.Tx) error {
		_, err := e.setRunnerTx(ctx, tx, r.ID, []sandrunv1.RunnerState{runCreating}, runPrep, "ownsand_device_id = $4", sb.GetDeviceId())
		return err
	})
	if err != nil {
		e.svc.Logger.WarnContext(ctx, "runner_update_failed", slog.String("runner_id", r.ID), slog.Any("error", err))
		return e.timing.SandboxPoll
	}
	return 0
}

// startupSandbox checks the actual sandbox before preparation or start.
func (e *Engine) startupSandbox(ctx context.Context, client ownsandclient.Client, r *Runner) (*ownsandv1.Sandbox, time.Duration) {
	if ctx.Err() != nil {
		return nil, 0
	}
	startTime := r.CreateTime
	if r.State == runWarm {
		// Binding records the start time for a previously prepared runner.
		startTime = r.UpdateTime
	}
	// The overall startup deadline and the limit of one status read are
	// separate: a read that reaches its own limit leaves startup eligible for a
	// retry until the overall deadline.
	startDeadline := startTime.Add(e.timing.StartTimeout)
	creating := r.State == runCreating
	remainingBefore := startDeadline.Sub(e.svc.NowUTC())
	readTimeout := e.timing.createTimeout()
	if creating {
		if remainingBefore <= 0 {
			return nil, e.startTimedOut(ctx, r)
		}
		readTimeout = min(readTimeout, remainingBefore)
	}

	pollStarted := time.Now()
	pollCtx, cancel := context.WithTimeout(ctx, readTimeout)
	sb, err := client.GetSandbox(pollCtx, r.SandboxID)
	cancel()
	next := e.timing.SandboxPoll
	remaining := startDeadline.Sub(e.svc.NowUTC())
	if creating {
		// The service clock can lag behind the read: take the larger elapsed
		// time of the two clocks, so a read that used the rest of the startup
		// time counts as the deadline.
		remaining = min(remaining, remainingBefore-time.Since(pollStarted))
		next = min(next, remaining)
	}
	switch {
	case ctx.Err() != nil:
		return nil, 0
	case creating && remaining <= 0:
		// The lease is still active. Use it to record the failure and clean up.
		return nil, e.startTimedOut(ctx, r)
	case rejected(err, connect.CodeNotFound):
		// Only OwnSand's own wire not_found proves the sandbox is gone. An
		// intermediary's HTTP 404 falls through to the retry path.
		e.startFailed(ctx, r, "sandbox_not_found")
		return nil, e.timing.SandboxPoll
	case err == nil && ownsand.IsTerminal(sb.GetState()):
		cause := "sandbox_ended_before_start"
		if creating {
			cause = "sandbox_ended_while_creating"
		}
		return nil, e.failStart(ctx, r, cause)
	case err == nil && !e.checkRunnerGuestOS(ctx, r, sb):
		return nil, e.timing.SandboxPoll
	case err == nil && sb.GetState() == ownsandv1.SandboxState_SANDBOX_STATE_RUNNING:
		return sb, 0
	case remaining < 0:
		return nil, e.startTimedOut(ctx, r)
	}
	if err != nil {
		return nil, next
	}
	return nil, min(next, 2*time.Second)
}

// startTimedOut records the start timeout and returns the wait before the next
// step. See failStart for the wait after a rejected write.
func (e *Engine) startTimedOut(ctx context.Context, r *Runner) time.Duration {
	return e.failStart(ctx, r, "sandbox_start_timeout")
}

// failStart records a startup failure and returns the wait before the next
// step. A rejected failure write leaves the runner in its startup state, so
// the driver waits one poll interval before the retry. Without the wait, the
// driver would repeat the OwnSand and adapter calls of the step and the
// rejected transaction in a tight loop. A successful write returns at once.
func (e *Engine) failStart(ctx context.Context, r *Runner, cause string) time.Duration {
	if err := e.startFailed(ctx, r, cause); err != nil {
		return e.timing.SandboxPoll
	}
	return 0
}

func (e *Engine) checkRunnerGuestOS(ctx context.Context, r *Runner, sb *ownsandv1.Sandbox) bool {
	if sb.GetGuestOs() == profile.OwnSandGuestOS(r.GuestOS) {
		return true
	}
	e.svc.Logger.WarnContext(ctx, "runner_sandbox_guest_os_mismatch", slog.String("runner_id", r.ID),
		slog.String("expected_guest_os", r.GuestOS.String()), slog.String("actual_guest_os", sb.GetGuestOs().String()))
	e.startFailed(ctx, r, "sandbox_guest_os_mismatch")
	return false
}

func (e *Engine) guest(ctx context.Context, client ownsandclient.Client, r *Runner, preparing bool) (*Guest, error) {
	g := &Guest{Client: client, Runner: r}
	agent := r.Kind == sandrunv1.WorkloadKind_WORKLOAD_KIND_AGENT_SESSION
	// Agent preparation uses the profile and checks the bound request's
	// deadline. Agent startup uses the request and its held claim, so it can
	// start a warm runner without reloading the profile.
	if r.RequestID != "" {
		req, err := e.GetRequest(ctx, e.svc.DB.Pool, r.OrganizationID, r.RequestID)
		if agent && err != nil && !isCode(err, connect.CodeNotFound) {
			return nil, fmt.Errorf("load request: %w", err)
		}
		g.Request = req
	}
	if !agent || preparing {
		p, err := e.profiles.Get(ctx, e.svc.DB.Pool, r.OrganizationID, r.ProfileID)
		if agent && err != nil && !isCode(err, connect.CodeNotFound) {
			return nil, fmt.Errorf("load runner profile: %w", err)
		}
		g.Profile = p
	}
	return g, nil
}

func (e *Engine) retryGuestRead(ctx context.Context, r *Runner, err error) time.Duration {
	if ctx.Err() == nil {
		e.svc.Logger.WarnContext(ctx, "runner_guest_load_failed", slog.String("runner_id", r.ID), slog.Any("error", err))
	}
	return e.timing.SandboxPoll
}

// stepPreparing runs Adapter.Prepare, then starts the work or makes the
// runner WARM.
func (e *Engine) stepPreparing(ctx context.Context, client ownsandclient.Client, r *Runner) time.Duration {
	// A reconciler can resume a persisted PREPARING runner whose sandbox
	// was accepted by an older SandRun instance.
	if sb, next := e.startupSandbox(ctx, client, r); sb == nil {
		return next
	}
	a := e.adapters[r.Kind]
	if a == nil {
		return e.failStart(ctx, r, "no_adapter")
	}
	g, err := e.guest(ctx, client, r, true)
	if err != nil {
		return e.retryGuestRead(ctx, r, err)
	}
	if err := a.Prepare(ctx, g); err != nil {
		if errors.Is(err, ErrPreparationExpired) {
			_, err := e.EndAgentRequestForClaimPoller(ctx, g.Request.OrganizationID, g.Request.ID, RequestEnd{
				State: reqExpired, Reason: sandrunv1.RequestEndReason_REQUEST_END_REASON_MAX_QUEUE_WAIT,
			})
			if err != nil {
				e.svc.Logger.WarnContext(ctx, "request_update_failed", slog.String("request_id", g.Request.ID), slog.Any("error", err))
				return e.timing.SandboxPoll
			}
			// The next driver pass cleans up the runner of the ended request.
			return 0
		}
		if ctx.Err() == nil {
			e.svc.Logger.WarnContext(ctx, "runner_prepare_failed", slog.String("runner_id", r.ID), slog.Any("error", err))
			return e.failStart(ctx, r, "prepare_failed")
		}
		return 0
	}
	if r.RequestID != "" || !a.BindsAtDispatch() {
		return e.stepStart(ctx, client, r)
	}
	err = e.svc.DB.InTx(ctx, func(tx pgx.Tx) error {
		if err := lockWarmOutcomeProfile(ctx, tx, r); err != nil {
			return err
		}
		n, err := e.setRunnerTx(ctx, tx, r.ID, []sandrunv1.RunnerState{runPrep}, runWarm, "")
		if err != nil || n == nil {
			return err
		}
		return resetWarmRetry(ctx, tx, n)
	})
	if err != nil {
		e.svc.Logger.WarnContext(ctx, "runner_update_failed", slog.String("runner_id", r.ID), slog.Any("error", err))
		return e.timing.SandboxPoll
	}
	e.Kick(r.OrganizationID)
	return 0
}

// stepStart runs Adapter.Start (lifecycle step 3).
func (e *Engine) stepStart(ctx context.Context, client ownsandclient.Client, r *Runner) time.Duration {
	a := e.adapters[r.Kind]
	g, err := e.guest(ctx, client, r, false)
	if err != nil {
		return e.retryGuestRead(ctx, r, err)
	}
	if r.Kind == sandrunv1.WorkloadKind_WORKLOAD_KIND_AGENT_SESSION {
		req, err := e.storedCreateRequest(ctx, r.ID)
		if err == nil {
			err = req.GetMaxTtl().CheckValid()
		}
		if err != nil {
			e.svc.Logger.WarnContext(ctx, "runner_create_request_load_failed", slog.String("runner_id", r.ID), slog.Any("error", err))
		} else {
			g.SandboxMaxTTL = req.GetMaxTtl().AsDuration()
		}
	}
	switch {
	case r.Kind == sandrunv1.WorkloadKind_WORKLOAD_KIND_GITHUB_JOB:
		// GitHub registers the runner before it sends the exec. A holder that
		// stops during the registration leaves no exec behind, so the start
		// retry must stay possible until the adapter is about to send the
		// exec. The adapter reserves the ID right before it.
		g.ReserveProgramExec = func(ctx context.Context) (string, error) {
			if !e.reserveCursorStart(ctx, g) {
				return "", ErrProgramStartNotReserved
			}
			return g.ProgramExecID, nil
		}
	case reservesRunnerStart(g.Request):
		if !e.reserveCursorStart(ctx, g) {
			return e.timing.SandboxPoll
		}
	}
	res, err := a.Start(ctx, g)
	if errors.Is(err, ErrProgramStartNotReserved) {
		// Another driver or a state change owns the start. Read it again.
		return e.timing.SandboxPoll
	}
	if errors.Is(err, ErrStartDeferred) {
		// The runner may already hold a job. Keep its sandbox and state: a
		// delayed webhook settles the runner, and the next pass reads it again.
		if ctx.Err() == nil {
			e.svc.Logger.InfoContext(ctx, "runner_start_deferred", slog.String("runner_id", r.ID), slog.Any("error", err))
		}
		return e.timing.SandboxPoll
	}
	if err != nil {
		if ctx.Err() == nil {
			e.svc.Logger.WarnContext(ctx, "runner_start_failed", slog.String("runner_id", r.ID), slog.Any("error", err))
			if r.pendingProgramExecID == "" || !cursorStartUncertain(err) {
				return e.failStart(ctx, r, "start_failed")
			}
		}
		return 0
	}
	e.saveStartResult(ctx, r, res)
	return 0
}

// saveStartResult retries only the write. Starting again could register and
// launch a second program while the original exec is still running.
func (e *Engine) saveStartResult(ctx context.Context, r *Runner, res StartResult) {
	for ctx.Err() == nil {
		err := e.svc.DB.InTx(ctx, func(tx pgx.Tx) error {
			return e.applyStartResult(ctx, tx, r, res)
		})
		if err == nil || ctx.Err() != nil {
			return
		}
		e.svc.Logger.WarnContext(ctx, "runner_update_failed", slog.String("runner_id", r.ID), slog.Any("error", err))
		select {
		case <-ctx.Done():
			return
		case <-time.After(e.timing.SandboxPoll):
		}
	}
}

func (e *Engine) applyStartResult(ctx context.Context, tx pgx.Tx, r *Runner, res StartResult) error {
	if !res.Busy {
		if err := lockWarmOutcomeProfile(ctx, tx, r); err != nil {
			return err
		}
	}
	current, err := e.lockRunner(ctx, tx, r.ID)
	if connect.CodeOf(err) == connect.CodeNotFound {
		return nil
	}
	if err != nil {
		return err
	}
	if current.ProgramExecID != "" || current.legacyCursorStart || !sameCursorStart(current, r) {
		return nil
	}
	if current.pendingProgramExecID != "" && res.ProgramExecID != current.pendingProgramExecID {
		return nil
	}
	switch current.State {
	case runPrep, runWarm:
		if res.Busy {
			n, err := e.updateLockedRunnerTx(ctx, tx, current, runBusy, "")
			if err != nil || n.RequestID == "" {
				return err
			}
			return e.startRequestTx(ctx, tx, n.RequestID, n.ID, []sandrunv1.RequestState{reqStarting}, reqRunning)
		}
		n, err := e.updateLockedRunnerTx(ctx, tx, current, runWaiting, "program_exec_id = $4, pending_program_exec_id = NULL", nullable(res.ProgramExecID))
		if err != nil {
			return err
		}
		return resetWarmRetry(ctx, tx, n)
	case runBusy:
		// GitHub can bind the request before Start returns. Keep its BUSY
		// transition, store the missing ID for the program follower and settle
		// the reservation that made the ID recoverable.
		if !res.Busy && res.ProgramExecID != "" {
			_, err := tx.Exec(ctx, "UPDATE runners SET program_exec_id = $2, pending_program_exec_id = NULL, update_time = $3 WHERE runner_id = $1",
				r.ID, res.ProgramExecID, e.svc.NowUTC())
			if err != nil {
				return err
			}
			return resetWarmRetry(ctx, tx, r)
		}
	}
	return nil
}

// checkSandbox returns a live sandbox or ends the runner when OwnSand ended it.
// One status read ends after createTimeout, so an unresponsive OwnSand cannot
// hold the driver and block its next reload or deletion kick while the lease
// is active. A read that fails or times out ends nothing: only a not_found
// answer or a terminal state does.
func (e *Engine) checkSandbox(ctx context.Context, client ownsandclient.Client, r *Runner) *ownsandv1.Sandbox {
	readCtx, cancel := context.WithTimeout(ctx, e.timing.createTimeout())
	sb, err := client.GetSandbox(readCtx, r.SandboxID)
	cancel()
	if err != nil {
		switch {
		case ctx.Err() != nil:
			// The lease ended or the driver stopped; the next lease holder checks again.
		case rejected(err, connect.CodeNotFound):
			// An intermediary's HTTP 404 is not an OwnSand answer; it takes
			// the transient-failure branch below.
			e.sandboxEnded(ctx, r.ID, ownsandv1.SandboxEndReason_SANDBOX_END_REASON_UNSPECIFIED)
		default:
			// A timeout is a transient failure, not proof that the sandbox is gone.
			e.svc.Logger.WarnContext(ctx, "runner_sandbox_status_failed", slog.String("runner_id", r.ID),
				slog.String("sandbox_id", r.SandboxID), slog.Any("error", err))
		}
		return nil
	}
	if ownsand.IsTerminal(sb.GetState()) {
		e.sandboxEnded(ctx, r.ID, sb.GetEndReason())
		return nil
	}
	return sb
}

func ownsandReasonLabel(reason ownsandv1.SandboxEndReason) string {
	if reason == 0 {
		return "UNKNOWN"
	}
	return label(reason, "SANDBOX_END_REASON_")
}

// sandboxEnded applies an end of the sandbox that SandRun did not ask for
// (lifecycle step 6).
func (e *Engine) sandboxEnded(ctx context.Context, runnerID string, reason ownsandv1.SandboxEndReason) {
	var ended *Request
	var release bool
	var orgID string
	err := e.svc.DB.InTx(ctx, func(tx pgx.Tx) error {
		r, err := e.lockRunner(ctx, tx, runnerID)
		if err != nil || RunnerTerminal(r.State) || r.State == runDeleting {
			return err
		}
		orgID = r.OrganizationID
		a := e.adapters[r.Kind]
		var req *Request
		if r.RequestID != "" {
			req, _ = e.LockRequest(ctx, tx, r.RequestID)
		}
		out := BaseAdapter{}.SandboxEnded(req, reason)
		if a != nil {
			out = a.SandboxEnded(req, reason)
		}
		if _, err := e.setRunnerTx(ctx, tx, r.ID, []sandrunv1.RunnerState{r.State}, out.RunnerState, "end_reason = $4, ownsand_end_reason = $5",
			int16(out.RunnerReason), ownsandReasonLabel(reason)); err != nil {
			return err
		}
		if req != nil && !out.KeepRequest {
			var previousState sandrunv1.RequestState
			ended, previousState, err = e.endRequestTx(ctx, tx, req.ID, out.Request)
			release = r.Kind == sandrunv1.WorkloadKind_WORKLOAD_KIND_AGENT_SESSION && r.State == runWaiting && previousState == reqStarting
		}
		return err
	})
	if err != nil {
		e.svc.Logger.WarnContext(ctx, "runner_sandbox_end_failed", slog.String("runner_id", runnerID), slog.Any("error", err))
		return
	}
	if ended != nil {
		e.svc.Logger.InfoContext(ctx, "runner_sandbox_ended", slog.String("runner_id", runnerID), slog.String("request_id", ended.ID),
			slog.String("ownsand_end_reason", ownsandReasonLabel(reason)))
		if release {
			e.releaseClaim(ctx, ended)
		}
	}
	if orgID != "" {
		e.Kick(orgID)
	}
}

// execUnavailableCause is the start-failure cause of a reserved program exec
// that OwnSand confirmed as unavailable.
const execUnavailableCause = "cursor_exec_unavailable"

// followProgram follows the runner program with AttachExec. The SDK
// resumes the stream after each relay rotation. Before starting a new attach,
// the follower looks up the active link in case the API key changed. Once it
// receives the result, it keeps the result until the exit transaction succeeds
// or its context ends. If SandRun misses the exit (for example, the exec result
// expired), the profile's idle_ttl deletes the sandbox.
func (e *Engine) followProgram(ctx context.Context, r *Runner) {
	execID := r.ProgramExecID
	pending := execID == ""
	if pending {
		execID = r.pendingProgramExecID
	}
	promote := func() {
		e.saveStartResult(ctx, r, StartResult{ProgramExecID: execID})
		pending = false
		e.kickRunner(r.ID)
	}
	onEvent := func(event ownsand.ExecEvent) error {
		if !pending || event.Kind != ownsand.ExecEventStarted {
			return nil
		}
		if event.StartTime == nil {
			// A paused attach may acknowledge an admitted exec before its
			// guest start. Retry the attach to get the actual start or result.
			return ErrStartUnconfirmed
		}
		promote()
		return ctx.Err()
	}
	var result *ownsand.ExecResult
	var retire bool
	for ctx.Err() == nil {
		if result == nil && !retire {
			client, _, err := e.links.Client(ctx, r.OrganizationID)
			if err == nil {
				res, err := client.AttachExec(ctx, r.SandboxID, execID, ownsand.AttachParams{OnEvent: onEvent})
				switch {
				case pending && cursorExecUnavailable(res, err):
					retire = true
				case pending && ownsand.IsBillingError(err) && e.pendingSandboxGone(ctx, client, r):
					// Billing enforcement rejects the attach before OwnSand
					// looks at the sandbox, so the attach cannot show that the
					// sandbox ended during the block. Only a confirmed end
					// retires the start.
					retire = true
				case !pending && execNotFoundConfirmed(err):
					// Only an answer from OwnSand ends the follower. An
					// intermediary's 404 that outlasts the SDK recovery window
					// is inconclusive, so retry the saved exec ID.
					return
				case err == nil && res != nil:
					if pending && res.Kind != ownsand.ExecResultFailed {
						promote()
					}
					result = res
				}
			}
		}
		if retire && e.startFailed(ctx, r, execUnavailableCause) == nil {
			// The initial driver may have committed the start while this
			// attach was returning not_found. Follow the saved exec if so.
			current, err := e.GetRunner(ctx, e.svc.DB.Pool, r.OrganizationID, r.ID)
			switch {
			case isCode(err, connect.CodeNotFound):
				return
			case err != nil:
				// Retry the read on the next poll.
			case current.ProgramExecID != execID || (current.State != runWaiting && current.State != runBusy):
				return
			default:
				retire, pending = false, false
			}
		}
		if result != nil && e.finishProgram(ctx, r, execID, result) == nil {
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(e.timing.SandboxPoll):
		}
	}
}

func (e *Engine) finishProgram(ctx context.Context, runner *Runner, execID string, res *ownsand.ExecResult) error {
	// OwnSand can emit Started before reporting that the command could not
	// spawn. The failure still belongs to startup if the runner took no work.
	if res.Kind == ownsand.ExecResultFailed {
		handled, err := e.recordStartFailure(ctx, runner, "program_spawn_failed", execID)
		if handled || err != nil {
			return err
		}
	}
	return e.programExited(ctx, runner, execID, res)
}

func (e *Engine) programExited(ctx context.Context, runner *Runner, execID string, res *ownsand.ExecResult) error {
	runnerID := runner.ID
	var orgID string
	err := e.svc.DB.InTx(ctx, func(tx pgx.Tx) error {
		r, err := e.lockRunner(ctx, tx, runnerID)
		if err != nil {
			return err
		}
		if r.SandboxID != runner.SandboxID || r.ProgramExecID != execID {
			return nil
		}
		e.logProgramExitSettled(ctx, tx, r, res)
		if r.State != runWaiting && r.State != runBusy {
			return nil
		}
		orgID = r.OrganizationID
		if res.Kind == ownsand.ExecResultSandboxEnded {
			return nil
		}
		if r.RequestID != "" {
			if a := e.adapters[r.Kind]; a != nil {
				req, err := e.LockRequest(ctx, tx, r.RequestID)
				if err != nil {
					return err
				}
				if end, keep := a.ProgramExited(req, res); !keep {
					if _, _, err := e.endRequestTx(ctx, tx, req.ID, end); err != nil {
						return err
					}
				}
			}
		}
		_, err = e.setRunnerTx(ctx, tx, r.ID, []sandrunv1.RunnerState{runWaiting, runBusy}, runDeleting, "end_reason = $4", int16(sandrunv1.RunnerEndReason_RUNNER_END_REASON_WORK_DONE))
		return err
	})
	if err != nil {
		if ctx.Err() == nil {
			e.svc.Logger.WarnContext(ctx, "runner_program_exit_failed", slog.String("runner_id", runnerID), slog.Any("error", err))
		}
		return err
	}
	e.kickRunner(runnerID)
	if orgID != "" {
		e.Kick(orgID)
	}
	return nil
}

// logProgramExitSettled logs the outcome of the exit transaction of the runner
// program after the transaction commits. r is the runner row under the
// transaction's lock, and it belongs to the sandbox and exec that the follower
// followed. When r already left its active states (for example, a user deleted
// it while the follower retried the exit), the transaction commits without
// changing the runner, and this log is the only trace that the follower
// finished the retry. A transaction that the database rejects or that rolls
// back logs nothing.
func (e *Engine) logProgramExitSettled(ctx context.Context, tx pgx.Tx, r *Runner, res *ownsand.ExecResult) {
	attrs := []slog.Attr{
		slog.String("runner_id", r.ID), slog.String("sandbox_id", r.SandboxID), slog.String("exec_id", r.ProgramExecID),
		slog.String("result_kind", res.Kind.String()), slog.String("runner_state", runStateLabel(r.State)),
	}
	if res.ExitCode != nil {
		attrs = append(attrs, slog.Int64("exit_code", *res.ExitCode))
	}
	db.AfterCommit(tx, func() {
		e.svc.Logger.LogAttrs(ctx, slog.LevelDebug, "runner_program_exit_settled", attrs...)
	})
}

// stepDeleting deletes the sandbox and ends the runner. revision is the
// credential revision of client.
func (e *Engine) stepDeleting(ctx context.Context, client ownsandclient.Client, revision string, r *Runner) {
	if err := e.removeRegistration(ctx, r); err != nil {
		// The driver repeats the deletion at its next step.
		return
	}
	if e.removeSandbox(ctx, client, revision, r) {
		e.finishDelete(ctx, r.ID)
	}
}

// keyRejectionFinal reports whether OwnSand's wire unauthenticated answer to
// a cleanup call may end the cleanup through the sandbox's idle_ttl. revision
// is the credential revision of the client that the call used. An admin can
// replace the key while the call is in flight, and then OwnSand rejected a
// superseded key: the replacement may still delete the sandbox, so the
// cleanup stays pending for the next attempt. A removed link is not a
// replacement and keeps the fallback. When the revision cannot be read, the
// cleanup stays pending too.
func (e *Engine) keyRejectionFinal(ctx context.Context, orgID, revision string) bool {
	superseded, err := e.links.CredentialSuperseded(ctx, orgID, revision)
	if err != nil {
		e.svc.Logger.WarnContext(ctx, "runner_cleanup_key_revision_check_failed", slog.String("organization_id", orgID), slog.Any("error", err))
		return false
	}
	if superseded {
		e.svc.Logger.InfoContext(ctx, "runner_cleanup_key_superseded", slog.String("organization_id", orgID),
			slog.String("detail", "OwnSand rejected a replaced key; the next attempt uses the current key"))
	}
	return !superseded
}

// removeSandbox deletes the sandbox of a DELETING runner and reports
// whether the runner can end. A runner without a stored sandbox ID first
// resolves its creation with resolveCreate. revision is the credential
// revision of client.
func (e *Engine) removeSandbox(ctx context.Context, client ownsandclient.Client, revision string, r *Runner) bool {
	id := r.SandboxID
	if id == "" {
		var ok bool
		if id, ok = e.resolveCreate(ctx, client, revision, r); !ok {
			return false
		}
		if id == "" {
			return true
		}
	}
	if err := e.deleteSandboxAttempt(ctx, client, id); err != nil {
		switch {
		case rejected(err, connect.CodeNotFound):
			// An intermediary's HTTP 404 keeps the deletion pending.
			return true
		case rejected(err, connect.CodeUnauthenticated):
			// Only a wire error proves that OwnSand rejected the key. An
			// intermediary's HTTP 401 reads as the same code, so it takes
			// the retry branch below and keeps the deletion pending. A
			// rejection of a replaced key keeps it pending too.
			if !e.keyRejectionFinal(ctx, r.OrganizationID, revision) {
				return false
			}
			e.svc.Logger.WarnContext(ctx, "runner_sandbox_delete_skipped", slog.String("runner_id", r.ID),
				slog.String("organization_id", r.OrganizationID), slog.String("sandbox_id", id),
				slog.String("code", connect.CodeUnauthenticated.String()), slog.String("cleanup", "idle_ttl"))
		default:
			e.svc.Logger.WarnContext(ctx, "runner_sandbox_delete_failed", slog.String("runner_id", r.ID), slog.Any("error", err))
			return false
		}
	}
	return true
}

func (e *Engine) deleteSandboxAttempt(ctx context.Context, client ownsandclient.Client, sandboxID string) error {
	attempt, cancel := context.WithTimeout(ctx, e.timing.deleteTimeout())
	defer cancel()
	return confirmSandboxDelete(attempt, client, sandboxID)
}

// confirmSandboxDelete reports a nonterminal snapshot as retryable. OwnSand
// can return its last observed state after recording the delete intent.
func confirmSandboxDelete(ctx context.Context, client ownsandclient.Client, sandboxID string) error {
	sandbox, err := client.DeleteSandbox(ctx, sandboxID)
	if err != nil {
		return err
	}
	if state := sandbox.GetState(); !ownsand.IsTerminal(state) {
		return connect.NewError(connect.CodeUnavailable, fmt.Errorf("OwnSand sandbox deletion is pending in state %s", state))
	}
	return nil
}

// resolveCreate finds the sandbox of a runner whose ID was never stored.
// A replay inside the key window can recover an in-flight creation. After
// the window, only a complete list can establish that no live sandbox remains.
// The caller retries when ok is false. revision is the credential revision of
// client.
func (e *Engine) resolveCreate(ctx context.Context, client ownsandclient.Client, revision string, r *Runner) (sandboxID string, ok bool) {
	req, err := e.storedCreateRequest(ctx, r.ID)
	if err != nil {
		e.svc.Logger.WarnContext(ctx, "runner_create_request_load_failed", slog.String("runner_id", r.ID), slog.Any("error", err))
		return "", false
	}
	if err := api.CheckTeardown(ctx); err != nil {
		return "", false
	}
	var sb *ownsandv1.Sandbox
	if e.canReplayCreate(r) {
		// A runner that billing rejected recently sends no further
		// CreateSandbox before its backoff ends. It reads the key instead.
		blocked := e.createBillingWait(r) > 0
		if !blocked && !e.markCreateUncertain(ctx, r) {
			// The uncertainty is not stored: read the key instead of sending.
			blocked = true
		}
		if !blocked {
			sb, err = e.createSandbox(ctx, client, req)
			if ownsand.IsBillingError(err) {
				blocked = true
				if rerr := e.recordCreateBilling(ctx, r); rerr != nil {
					e.svc.Logger.WarnContext(ctx, "runner_create_billing_store_failed", slog.String("runner_id", r.ID), slog.Any("error", rerr))
				}
			}
		}
		if blocked {
			// The lookup is read-only. An empty result does not prove that an
			// earlier create failed.
			if sb = e.lookupCreatedSandbox(ctx, client, r, req); sb == nil {
				return "", false
			}
			err = nil
		}
	} else {
		sb, err = e.findCreatedSandbox(ctx, client, r, req)
		if err != nil {
			e.logCreateLookupError(ctx, r, err)
			return "", false
		}
		if sb == nil {
			return "", true
		}
	}
	switch {
	case err == nil:
		if sb.GetSandboxId() == "" {
			// A success without a sandbox ID proves nothing about the
			// creation: the sandbox may exist under an ID that this reply
			// lost. Ending the runner here would leave it without a delete.
			// Keep the runner DELETING so that the next attempt recovers the
			// original sandbox.
			e.svc.Logger.WarnContext(ctx, "runner_create_response_without_sandbox_id", slog.String("runner_id", r.ID),
				slog.String("organization_id", r.OrganizationID), slog.Bool("sandbox_omitted", sb == nil))
			return "", false
		}
		if err := api.CheckTeardown(ctx); err != nil {
			return "", false
		}
		if _, err := api.OrganizationDeletionQuerier(ctx, e.svc.DB.Pool).Exec(ctx, "UPDATE runners SET ownsand_sandbox_id = $2, ownsand_device_id = $3, update_time = $4 WHERE runner_id = $1 AND ownsand_sandbox_id IS NULL",
			r.ID, sb.GetSandboxId(), sb.GetDeviceId(), e.svc.NowUTC()); err != nil {
			e.svc.Logger.WarnContext(ctx, "runner_sandbox_store_failed", slog.String("runner_id", r.ID), slog.Any("error", err))
		}
		return sb.GetSandboxId(), true
	case rejected(err, connect.CodeUnavailable), rejected(err, connect.CodeFailedPrecondition), rejected(err, connect.CodeInvalidArgument),
		rejected(err, connect.CodeNotFound), rejected(err, connect.CodePermissionDenied):
		// OwnSand answered: the key created nothing.
		return "", true
	case rejected(err, connect.CodeUnauthenticated):
		// A key that OwnSand no longer accepts cannot reach the sandbox; its
		// idle_ttl ends it. An intermediary's HTTP 401 is not that answer, and
		// neither is the rejection of a key that an admin has replaced.
		return "", e.keyRejectionFinal(ctx, r.OrganizationID, revision)
	}
	return "", false
}

// finishDelete ends a DELETING runner after its sandbox is gone. It returns
// the error of a failed write: the runner stays DELETING with its end reason.
// Driver callers ignore it, because the driver repeats the step at its next
// poll; clean-up callers return it so that the teardown stays retryable.
func (e *Engine) finishDelete(ctx context.Context, runnerID string) error {
	var orgID string
	err := e.svc.InOrganizationDeletionTx(ctx, func(tx pgx.Tx) error {
		// A late GitHub registration can add cleanup while sandbox deletion
		// is in flight. Keep the mark for terminal cleanup.
		r, err := e.setRunnerTx(ctx, tx, runnerID, []sandrunv1.RunnerState{runDeleting}, runDeleted, "")
		if r != nil {
			orgID = r.OrganizationID
		}
		return err
	})
	if err != nil {
		e.svc.Logger.WarnContext(ctx, "runner_update_failed", slog.String("runner_id", runnerID), slog.Any("error", err))
	}
	if orgID != "" {
		e.Kick(orgID)
	}
	if err != nil {
		return fmt.Errorf("end deleted runner %s: %w", runnerID, err)
	}
	return nil
}

// startFailed applies a failure in lifecycle steps 1 to 3: the runner is
// FAILED, its sandbox is deleted, and its request returns to QUEUED with its
// original queue time, or ends with RUNNER_START_FAILED after
// MaxStartAttempts. An unresolved Cursor start keeps its request bound until
// sandbox cleanup confirms the end.
func (e *Engine) startFailed(ctx context.Context, runner *Runner, cause string) error {
	_, err := e.recordStartFailure(ctx, runner, cause, "")
	return err
}

// recordStartFailure also handles a definitive failure from a pending or
// provisionally saved exec. A nonempty failedExecID identifies that attempt.
func (e *Engine) recordStartFailure(ctx context.Context, runner *Runner, cause, failedExecID string) (bool, error) {
	rejectedCreate := cause == createSandboxRejected
	var r *Runner
	var ended *Request
	var warmStopped bool
	err := e.svc.DB.InTx(ctx, func(tx pgx.Tx) error {
		if err := lockWarmOutcomeProfile(ctx, tx, runner); err != nil {
			return err
		}
		// Take the profile lock of the retry decision before the runner and
		// request locks, in the order of profile deletion. See
		// lockRetryProfileTx.
		profileLock, err := e.lockRetryProfileTx(ctx, tx, runner, failedExecID)
		if err != nil {
			return err
		}
		cur, err := e.lockRunner(ctx, tx, runner.ID)
		if err != nil {
			return err
		}
		if failedExecID == "" {
			// A GitHub webhook can bind the job (BUSY) before the first driver
			// saves the reserved exec ID. A confirmed missing reserved exec
			// still retires that runner; the request keeps its state because
			// the hasUnresolvedCursorStart branch below skips the retry.
			startState := cur.State == runCreating || cur.State == runPrep || cur.State == runWarm
			busyReserved := cur.State == runBusy && cause == execUnavailableCause && cur.pendingProgramExecID != ""
			if (!startState && !busyReserved) || !sameCursorStart(cur, runner) || cur.ProgramExecID != "" {
				return nil
			}
		} else {
			pending := (cur.State == runPrep || cur.State == runWarm) && cur.pendingProgramExecID == failedExecID
			saved := cur.State == runWaiting && cur.ProgramExecID == failedExecID
			if (!pending && !saved) || cur.SandboxID != runner.SandboxID || cur.RequestID != runner.RequestID {
				return nil
			}
		}
		if (rejectedCreate || cause == createSandboxAbsent) && (cur.State != runCreating || cur.SandboxID != "") {
			return nil
		}
		var expired bool
		if rejectedCreate {
			start, err := e.bindStartTx(ctx, tx, cur, cur.RequestID)
			if isCode(err, connect.CodeNotFound) {
				r, err = e.retireOrphanTx(ctx, tx, cur)
				return err
			}
			if err != nil {
				return err
			}
			expired = start.expired
		}
		var pendingCursorExecID string
		if cur.RequestID != "" && !expired && !cur.hasUnresolvedCursorStart() {
			req, err := e.LockRequest(ctx, tx, cur.RequestID)
			if isCode(err, connect.CodeNotFound) {
				r, err = e.retireOrphanTx(ctx, tx, cur)
				return err
			}
			if err != nil {
				return err
			}
			if failedExecID != "" && (req.State != reqStarting || req.RunnerID != cur.ID) {
				return nil
			}
			if failedExecID != "" && reservesProgramStart(req.Source) {
				// Use the reserved-start cleanup path even if Started already
				// promoted the exec. Keep the claim bound until deletion.
				pendingCursorExecID = failedExecID
			} else {
				ended, err = e.retryStartRequestTx(ctx, tx, cur.ID, req, profileLock)
				if err != nil {
					return err
				}
			}
		}
		// Keep registration removal and sandbox deletion pending for the
		// reconciler if the inline cleanup fails.
		r, err = e.updateLockedRunnerTx(ctx, tx, cur, runFailed,
			"end_reason = $4, sandbox_cleanup = $5, pending_program_exec_id = COALESCE($6::uuid, pending_program_exec_id), "+
				"program_exec_id = CASE WHEN $6::uuid IS NULL THEN program_exec_id ELSE NULL END",
			int16(sandrunv1.RunnerEndReason_RUNNER_END_REASON_START_FAILED), cur.SandboxID != "", nullable(pendingCursorExecID))
		if err != nil || r == nil {
			return err
		}
		if r.RequestID == "" {
			if r.warmProfileRevision != "" {
				warmStopped, err = e.recordWarmFailure(ctx, tx, r, rejectedCreate)
			}
			return err
		}
		return nil
	})
	if err != nil || r == nil {
		if err != nil {
			e.svc.Logger.WarnContext(ctx, "runner_start_failure_update_failed", slog.String("runner_id", runner.ID), slog.Any("error", err))
		}
		return false, err
	}
	if r.State == runDeleting {
		e.ensureDriver(r.ID)
		e.kickRunner(r.ID)
		e.Kick(r.OrganizationID)
		return true, nil
	}
	e.svc.Logger.WarnContext(ctx, "runner_start_failure", slog.String("runner_id", r.ID), slog.String("organization_id", r.OrganizationID), slog.String("cause", cause))
	if warmStopped {
		e.svc.Logger.WarnContext(ctx, "warm_runner_fill_stopped", slog.String("organization_id", r.OrganizationID),
			slog.String("runner_profile_id", r.ProfileID), slog.String("cause", cause))
	}
	if r.hasUnresolvedCursorStart() {
		// Let the runner driver perform cleanup. Its follower can record
		// this failure while the driver is still active.
		e.kickRunner(r.ID)
		return true, nil
	}
	if r.SandboxID != "" {
		if err := e.cleanUpEnded(ctx, r.ID, r.OrganizationID); err != nil {
			e.svc.Logger.WarnContext(ctx, "runner_sandbox_cleanup_failed", slog.String("runner_id", r.ID), slog.Any("error", err))
			e.ensureDriver(r.ID)
		}
	}
	if ended != nil {
		e.releaseClaim(ctx, ended)
	}
	if r.RequestID != "" || r.warmProfileRevision == "" {
		e.Kick(r.OrganizationID)
	}
	return true, nil
}

func (e *Engine) finishStartFailureTx(ctx context.Context, tx pgx.Tx, r *Runner) (*Request, error) {
	if r.RequestID == "" {
		// A warm runner has no request to retry.
		return nil, nil
	}
	req, err := e.LockRequest(ctx, tx, r.RequestID)
	if r.hasUnresolvedCursorStart() && isCode(err, connect.CodeNotFound) {
		// A concurrently ended request can expire while cleanup is pending.
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return e.retryStartRequestTx(ctx, tx, r.ID, req, nil)
}

// retryProfile is the result of a profile lookup that already holds the
// shared profile lock until the transaction ends. A nil value means that the
// transaction holds no such lock yet.
type retryProfile struct {
	orgID, profileID string
	exists           bool
}

// lockRetryProfileTx share-locks the profile of a bound runner before
// recordStartFailure locks the runner and its request. Profile deletion locks
// the profile FOR UPDATE and then selects queued requests and WAITING_FOR_WORK
// runners, even bound ones, so a settlement that holds a runner or request
// lock and then waits for the profile closes a lock cycle (SQLSTATE 40P01).
// Two settlements need the profile after those locks:
//   - a saved or pending exec failure of a source without a reserved start
//     (the runner is bound to a STARTING request), and
//   - a rejected CreateSandbox of a cold runner, whose bindStartTx locks the
//     QUEUED request that deletion also sweeps.
//
// The request source is read without a row lock to select the path:
// recordStartFailure revalidates the runner, exec, binding and request state
// under the locks. A reserved exec keeps the request bound until sandbox
// cleanup, so it needs no profile lock here. The result is nil when no lock is
// taken. A deleted profile is reported as absent, which ends a retry with
// PROFILE_DELETED.
func (e *Engine) lockRetryProfileTx(ctx context.Context, tx pgx.Tx, runner *Runner, failedExecID string) (*retryProfile, error) {
	if runner.RequestID == "" {
		return nil, nil
	}
	if failedExecID != "" {
		var source int16
		err := tx.QueryRow(ctx, "SELECT source FROM requests WHERE request_id = $1", runner.RequestID).Scan(&source)
		if errors.Is(err, pgx.ErrNoRows) {
			// The locked path retires the orphaned runner.
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		if reservesProgramStart(Source(source)) {
			return nil, nil
		}
	}
	held := &retryProfile{orgID: runner.OrganizationID, profileID: runner.ProfileID}
	var locked int
	err := tx.QueryRow(ctx, "SELECT 1 FROM runner_profiles WHERE organization_id = $1 AND runner_profile_id = $2 FOR SHARE",
		held.orgID, held.profileID).Scan(&locked)
	switch {
	case err == nil:
		held.exists = true
	case !errors.Is(err, pgx.ErrNoRows):
		return nil, err
	}
	return held, nil
}

func (e *Engine) retryStartRequestTx(ctx context.Context, tx pgx.Tx, runnerID string, req *Request, held *retryProfile) (*Request, error) {
	if req.State != reqStarting || req.RunnerID != runnerID {
		return nil, nil
	}
	if req.StartAttempts >= MaxStartAttempts {
		ended, _, err := e.endRequestTx(ctx, tx, req.ID, RequestEnd{State: reqFailed, Reason: sandrunv1.RequestEndReason_REQUEST_END_REASON_RUNNER_START_FAILED})
		return ended, err
	}
	// Profile deletion ends queued requests and skips runners bound to a
	// STARTING request. Share-lock the profile row (deletion holds it FOR
	// UPDATE) so either deletion commits first and this settlement sees it,
	// or this settlement requeues first and deletion then ends the queued
	// request. The organization lock is not taken: this transaction already
	// holds request and runner locks, and the organization lock must come first.
	// A caller that holds runner or request locks must have locked the profile
	// first and passes it as held: waiting for the profile after those locks
	// can deadlock with deletion.
	exists := false
	if held != nil && held.orgID == req.OrganizationID && held.profileID == req.ProfileID {
		exists = held.exists
	} else {
		var locked int
		err := tx.QueryRow(ctx, "SELECT 1 FROM runner_profiles WHERE organization_id = $1 AND runner_profile_id = $2 FOR SHARE",
			req.OrganizationID, req.ProfileID).Scan(&locked)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return nil, err
		}
		exists = err == nil
	}
	if !exists {
		ended, _, err := e.endRequestTx(ctx, tx, req.ID, RequestEnd{State: reqCanceled, Reason: sandrunv1.RequestEndReason_REQUEST_END_REASON_PROFILE_DELETED})
		return ended, err
	}
	return nil, e.requeueTx(ctx, tx, req.ID)
}

// cleanUpEnded removes any pending registration and deletes the pending
// sandbox. Read the runner with the mark because a late provider response
// can record cleanup work after the caller reads the runner.
func (e *Engine) cleanUpEnded(ctx context.Context, runnerID, orgID string) error {
	ctx, cancel := context.WithTimeout(ctx, e.timing.terminalCleanupTimeout())
	defer cancel()

	r, err := scanRunner(e.svc.DB.Pool.QueryRow(ctx, "SELECT "+runnerColumns+" FROM runners WHERE runner_id = $1 AND organization_id = $2 AND sandbox_cleanup AND state IN ($3, $4)",
		runnerID, orgID, int16(runDeleted), int16(runFailed)))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("read pending runner cleanup: %w", err)
	}
	if err := api.CheckTeardown(ctx); err != nil {
		return err
	}
	if err := e.removeRegistration(ctx, r); err != nil {
		return fmt.Errorf("remove registration before sandbox cleanup: %w", err)
	}

	client, lk, err := e.links.ClientForRemoval(ctx, orgID)
	if r.hasUnresolvedCursorStart() {
		if err != nil {
			return fmt.Errorf("load OwnSand client for Cursor start cleanup: %w", err)
		}
		return e.cleanUpCursorStart(ctx, client, r)
	}

	// If the link is gone or OwnSand rejects the key, the sandbox's idle_ttl
	// ends it.
	if err != nil && connect.CodeOf(err) != connect.CodeFailedPrecondition {
		return fmt.Errorf("load OwnSand client for cleanup: %w", err)
	}
	if err == nil && r.SandboxID != "" {
		if err := api.CheckTeardown(ctx); err != nil {
			return err
		}
		if err := confirmSandboxDelete(ctx, client, r.SandboxID); err != nil && !rejected(err, connect.CodeNotFound) {
			// A key that OwnSand rejected on the wire ends the cleanup, unless
			// an admin replaced it meanwhile: then the retry uses the new key.
			if !rejected(err, connect.CodeUnauthenticated) || !e.keyRejectionFinal(ctx, orgID, lk.CredentialRevision) {
				return fmt.Errorf("delete sandbox: %w", err)
			}
		}
	}
	if err := api.CheckTeardown(ctx); err != nil {
		return err
	}
	q := api.OrganizationDeletionQuerier(ctx, e.svc.DB.Pool)
	// Clear only the work this attempt observed. A provider response can
	// add cleanup work even when the mark was already set.
	tag, err := q.Exec(ctx, "UPDATE runners SET sandbox_cleanup = false WHERE runner_id = $1 AND sandbox_cleanup AND change_seq = $2",
		r.ID, r.ChangeSeq)
	if err != nil {
		return fmt.Errorf("clear sandbox cleanup mark: %w", err)
	}
	if tag.RowsAffected() == 0 {
		var pending bool
		if err := q.QueryRow(ctx, "SELECT EXISTS (SELECT FROM runners WHERE runner_id = $1 AND sandbox_cleanup)", r.ID).Scan(&pending); err != nil {
			return fmt.Errorf("check sandbox cleanup mark: %w", err)
		}
		if pending {
			return errors.New("runner cleanup changed during the attempt")
		}
	}
	return nil
}

// deleteRunner changes an open runner to DELETING with reason and ends its
// request as the adapter says for cause (0: the runner has no request to
// end, for example a warm runner). It returns the runner, or nil when it was
// already ended. The driver, or DeleteRunnerNow, deletes the sandbox.
func (e *Engine) deleteRunner(ctx context.Context, orgID, runnerID string, reason sandrunv1.RunnerEndReason, cause DeleteCause) (*Runner, error) {
	return e.deleteRunnerMatching(ctx, ctx, orgID, runnerID, reason, cause, nil)
}

// deleteRunnerMatching checks cleanup eligibility against the locked runner.
// Cleanup can also resume a matching runner that is already DELETING.
func (e *Engine) deleteRunnerMatching(ctx, releaseCtx context.Context, orgID, runnerID string, reason sandrunv1.RunnerEndReason, cause DeleteCause, match func(*Runner) bool) (*Runner, error) {
	var out *Runner
	var ended *Request
	var prevReq sandrunv1.RequestState
	err := e.svc.InOrganizationDeletionTx(ctx, func(tx pgx.Tx) error {
		cur, err := e.LockOrganizationRunner(ctx, tx, orgID, runnerID)
		if err != nil {
			return err
		}
		if match != nil {
			if !match(cur) {
				return nil
			}
			if cur.State == runDeleting {
				out = cur
				return nil
			}
		}
		out, ended, prevReq, err = e.deleteLockedRunnerTx(ctx, tx, cur, reason, cause)
		return err
	})
	if err != nil {
		return nil, err
	}
	if ended != nil && prevReq != reqRunning {
		e.releaseClaim(releaseCtx, ended)
	}
	if out != nil {
		e.kickRunner(out.ID)
		e.Kick(orgID)
	}
	return out, nil
}

func (e *Engine) deleteLockedRunnerTx(ctx context.Context, tx pgx.Tx, cur *Runner, reason sandrunv1.RunnerEndReason, cause DeleteCause) (*Runner, *Request, sandrunv1.RequestState, error) {
	if RunnerTerminal(cur.State) || cur.State == runDeleting {
		return nil, nil, 0, nil
	}
	r, err := e.setRunnerTx(ctx, tx, cur.ID, []sandrunv1.RunnerState{cur.State}, runDeleting, "end_reason = $4", int16(reason))
	if err != nil || r == nil {
		return nil, nil, 0, err
	}
	if r.RequestID == "" || cause == 0 {
		return r, nil, 0, nil
	}
	req, err := e.LockRequest(ctx, tx, r.RequestID)
	if isCode(err, connect.CodeNotFound) {
		// Retention purged the bound request (runners.request_id has no
		// foreign key). The runner row was found and is now DELETING, so
		// there is no request to end. Returning the not_found error here
		// would roll back the DELETING write, and cleanUpRunners would
		// mistake the error for a runner that vanished and skip the sandbox
		// deletion.
		return r, nil, 0, nil
	}
	if err != nil {
		return nil, nil, 0, err
	}
	if RequestTerminal(req.State) {
		return r, nil, 0, nil
	}
	if cause == DeleteOwnSandUnlink && req.State == reqQueued {
		// The unlink transaction cancels the request. It releases the claim
		// after commit, when the cancellation is visible.
		return r, nil, 0, nil
	}
	end, keep := BaseAdapter{}.RunnerDeleted(req, cause)
	if a := e.adapters[r.Kind]; a != nil {
		end, keep = a.RunnerDeleted(req, cause)
	}
	if keep {
		return r, nil, 0, nil
	}
	ended, prev, err := e.endRequestTx(ctx, tx, req.ID, end)
	return r, ended, prev, err
}

// Deletion is a runner deletion that a transaction started.
type Deletion struct {
	runner  *Runner
	ended   *Request
	prevReq sandrunv1.RequestState
}

// DeleteRunnerTx starts the deletion of a runner in the caller's
// transaction, as DeleteRunner, DeleteDevSession and the clean-up hooks
// require: the runner is DELETING with reason and its request ends as the
// adapter says for cause, in one transaction. It returns nil when the runner
// is already ended or being deleted. After the commit, call FinishDeletion
// or, for a cause-zero deletion left to the reconciler, RunnerChanged.
func (e *Engine) DeleteRunnerTx(ctx context.Context, tx pgx.Tx, orgID, runnerID string, reason sandrunv1.RunnerEndReason, cause DeleteCause) (*Deletion, error) {
	cur, err := e.LockOrganizationRunner(ctx, tx, orgID, runnerID)
	if err != nil {
		return nil, err
	}
	r, ended, prev, err := e.deleteLockedRunnerTx(ctx, tx, cur, reason, cause)
	if err != nil || r == nil {
		return nil, err
	}
	return &Deletion{runner: r, ended: ended, prevReq: prev}, nil
}

// FinishDeletion runs after the commit of DeleteRunnerTx: it releases a
// vendor claim, deletes the sandbox at once (the driver of the lease holder
// retries a failed deletion) and returns the runner as it is then. It
// accepts nil. Its callers are request or hook paths that must finish the
// deletion after the caller's context ends (the DeleteRunner RPC, the dev
// session deletion and the clean-up hooks), so the deletion runs detached
// from ctx's cancellation. The per-call delete deadline still applies.
func (e *Engine) FinishDeletion(ctx context.Context, d *Deletion) *Runner {
	if d == nil {
		return nil
	}
	if d.ended != nil && d.prevReq != reqRunning {
		e.releaseClaim(context.WithoutCancel(ctx), d.ended)
	}
	e.kickRunner(d.runner.ID)
	e.Kick(d.runner.OrganizationID)
	e.deleteSandboxNow(context.WithoutCancel(ctx), d.runner)
	r, err := e.GetRunner(ctx, e.svc.DB.Pool, d.runner.OrganizationID, d.runner.ID)
	if err != nil {
		return d.runner
	}
	return r
}

// FinishDeletionScoped is FinishDeletion for a caller whose context bounds
// the work: the sandbox deletion, including its registration removal, runs
// under ctx, so cancelling ctx ends the in-flight attempt and the runner
// stays DELETING for the reconciler. It releases the claim and wakes the
// driver detached from ctx, and it starts no deletion when ctx has ended.
func (e *Engine) FinishDeletionScoped(ctx context.Context, d *Deletion) {
	if d == nil {
		return
	}
	if d.ended != nil && d.prevReq != reqRunning {
		e.releaseClaim(context.WithoutCancel(ctx), d.ended)
	}
	e.kickRunner(d.runner.ID)
	e.Kick(d.runner.OrganizationID)
	if ctx.Err() != nil {
		return
	}
	e.deleteSandboxNow(ctx, d.runner)
}

// DeleteSandboxOf deletes the sandbox of a DELETING runner at once and ends
// the runner; the driver of the lease holder retries a failed deletion.
// The deletion runs under ctx: a lease-scoped caller (the surplus check, the
// warm reclamation) passes its worker context, so cancelling the lease stops
// the registration removal and the sandbox deletion promptly and the runner
// stays DELETING for a successor driver. A caller that must outlive its
// request passes context.WithoutCancel(ctx). The per-call delete deadline
// applies in both cases.
func (e *Engine) DeleteSandboxOf(ctx context.Context, orgID, runnerID string) {
	r, err := e.GetRunner(ctx, e.svc.DB.Pool, orgID, runnerID)
	if err != nil || r.State != runDeleting {
		return
	}
	e.deleteSandboxNow(ctx, r)
}

func (e *Engine) deleteSandboxNow(ctx context.Context, r *Runner) {
	if r.State != runDeleting {
		return
	}
	if err := e.removeRegistration(ctx, r); err != nil {
		// The driver of the lease holder repeats the deletion.
		return
	}
	client, lk, err := e.links.ClientForRemoval(ctx, r.OrganizationID)
	if err != nil {
		return
	}
	if e.removeSandbox(ctx, client, lk.CredentialRevision, r) {
		e.finishDelete(ctx, r.ID)
	}
}

// removeRegistration runs the adapter's RegistrationRemover, when it has
// one, and logs its error.
func (e *Engine) removeRegistration(ctx context.Context, r *Runner) error {
	rr, ok := e.adapters[r.Kind].(RegistrationRemover)
	if !ok {
		return nil
	}
	err := rr.RemoveRegistration(ctx, r)
	if err != nil && ctx.Err() == nil {
		e.svc.Logger.WarnContext(ctx, "runner_registration_removal_failed", slog.String("organization_id", r.OrganizationID), slog.String("runner_id", r.ID),
			slog.Any("error", err))
	}
	return err
}
