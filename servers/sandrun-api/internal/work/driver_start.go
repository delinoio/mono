// SPDX-License-Identifier: FSL-1.1-ALv2

package work

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5"

	"github.com/delinoio/mono/go/ownsand"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/servers/sandrun-api/internal/ownsandclient"
	"github.com/delinoio/mono/servers/sandrun-api/internal/profile"
)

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
	// The startup deadline bounds a CREATING runner on its way to RUNNING and a
	// bound WARM runner on its way to start. A PREPARING runner already reached
	// RUNNING: a temporary outage after the creation deadline must not fail it,
	// so it keeps polling until OwnSand reports RUNNING or a terminal state.
	deadlineApplies := creating || r.State == runWarm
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
	if err == nil && r.Kind == sandrunv1.WorkloadKind_WORKLOAD_KIND_DEV_SESSION && !ownsand.IsTerminal(sb.GetState()) {
		e.recordDeviceState(ctx, r, sb)
	}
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
	case deadlineApplies && remaining < 0:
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
