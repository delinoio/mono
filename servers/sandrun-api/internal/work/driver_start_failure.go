// SPDX-License-Identifier: FSL-1.1-ALv2

package work

import (
	"context"
	"errors"
	"log/slog"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5"

	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
)

// startFailed applies a failure in lifecycle steps 1 to 3: the runner is
// FAILED, its sandbox is deleted, and its request returns to QUEUED with its
// original queue time, or ends with RUNNER_START_FAILED after
// MaxStartAttempts. An unresolved program start keeps its request bound until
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
			// A busy runner whose pending exec is unavailable retires through
			// this path. A saved exec or another cause leaves its outcome to
			// the program exit path.
			busyPendingExec := cause == programExecUnavailableCause && cur.State == runBusy && cur.pendingProgramExecID != ""
			if (cur.State != runCreating && cur.State != runPrep && cur.State != runWarm && !busyPendingExec) ||
				!sameProgramStart(cur, runner) || cur.ProgramExecID != "" {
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
		var pendingProgramExecID string
		if cur.RequestID != "" && !expired && !cur.hasUnresolvedProgramStart() {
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
			if failedExecID != "" && req.Source == SourceGitHub {
				// Use the reserved-start cleanup path even if Started already
				// promoted the exec.
				pendingProgramExecID = failedExecID
			} else {
				_, err = e.retryStartRequestTx(ctx, tx, cur.ID, req, profileLock)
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
			int16(sandrunv1.RunnerEndReason_RUNNER_END_REASON_START_FAILED), cur.SandboxID != "", nullable(pendingProgramExecID))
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
	if r.hasUnresolvedProgramStart() {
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
	if r.hasUnresolvedProgramStart() && isCode(err, connect.CodeNotFound) {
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
		if Source(source) == SourceGitHub {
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
