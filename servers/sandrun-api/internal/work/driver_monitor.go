// SPDX-License-Identifier: FSL-1.1-ALv2

package work

import (
	"context"
	"log/slog"
	"time"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5"

	"github.com/delinoio/mono/go/ownsand"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/servers/sandrun-api/internal/db"
	"github.com/delinoio/mono/servers/sandrun-api/internal/ownsandclient"
)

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
			ended, _, err = e.endRequestTx(ctx, tx, req.ID, out.Request)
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
	}
	if orgID != "" {
		e.Kick(orgID)
	}
}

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
				case pending && programExecUnavailable(res, err):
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
		if retire && e.startFailed(ctx, r, programExecUnavailableCause) == nil {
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
		if r.SandboxID != runner.SandboxID {
			return nil
		}
		if r.ProgramExecID != execID {
			// A runner that left its active states before SandRun saved a
			// reserved start keeps the exec ID only in the reservation,
			// because applyStartResult leaves such a runner unchanged. The
			// exit of that exec changes nothing, but it is still settled.
			if r.ProgramExecID == "" && r.pendingProgramExecID == execID && (r.State == runDeleting || RunnerTerminal(r.State)) {
				e.logProgramExitSettled(ctx, tx, r, execID, res)
			}
			return nil
		}
		e.logProgramExitSettled(ctx, tx, r, execID, res)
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
// transaction's lock. It belongs to the sandbox that the follower followed and
// holds execID as its saved exec or, when it left its active states first, as
// its pending reservation. When r already left its active states (for example,
// a user deleted it while the follower retried the exit), the transaction
// commits without changing the runner, and this log is the only trace that the
// follower finished the retry. A transaction that the database rejects or that
// rolls back logs nothing.
func (e *Engine) logProgramExitSettled(ctx context.Context, tx pgx.Tx, r *Runner, execID string, res *ownsand.ExecResult) {
	attrs := []slog.Attr{
		slog.String("runner_id", r.ID), slog.String("sandbox_id", r.SandboxID), slog.String("exec_id", execID),
		slog.String("result_kind", res.Kind.String()), slog.String("runner_state", runStateLabel(r.State)),
	}
	if res.ExitCode != nil {
		attrs = append(attrs, slog.Int64("exit_code", *res.ExitCode))
	}
	db.AfterCommit(tx, func() {
		e.svc.Logger.LogAttrs(ctx, slog.LevelDebug, "runner_program_exit_settled", attrs...)
	})
}
