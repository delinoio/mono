// SPDX-License-Identifier: FSL-1.1-ALv2

package work

import (
	"context"
	"log/slog"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5"

	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
)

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
