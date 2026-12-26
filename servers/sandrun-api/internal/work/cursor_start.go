// SPDX-License-Identifier: FSL-1.1-ALv2

package work

import (
	"context"
	"errors"
	"fmt"
	"log/slog"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5"

	"github.com/delinoio/mono/go/ownsand"
	"github.com/delinoio/mono/servers/sandrun-api/internal/api"
	"github.com/delinoio/mono/servers/sandrun-api/internal/ownsandclient"
)

// ErrStartUnconfirmed reports that OwnSand acknowledged a reserved program
// exec without a guest start time, as a paused attach does for an admitted
// exec before the guest starts it. The exec may still start, so the engine
// keeps the reservation pending and the pending follower attaches to the same
// exec ID instead of launching a second program.
var ErrStartUnconfirmed = errors.New("OwnSand has no guest start time for the reserved exec yet")

// reservesProgramStart reports whether a source starts its runner program
// under a durable exec ID reservation. Cursor, OpenAI Codex, Devin
// and GitHub launch a program whose exec may outlive the driver that
// sent it, so a successor must attach to the original exec instead of
// launching a second program. A paused attach can also acknowledge the
// admitted exec before the guest starts it, and only the reservation lets the
// start stay unconfirmed instead of being taken as the guest start. Claude
// Code starts no new runner, but a runner of an earlier release can still
// have a reservation. Other sources keep the single in-memory start.
func reservesProgramStart(source Source) bool {
	switch source {
	case SourceClaudeCode, SourceCursor, SourceOpenAICodex, SourceDevin, SourceGitHub:
		return true
	}
	return false
}

// reservesRunnerStart applies reservesProgramStart to a runner's request.
// A GitHub runner reserves its exec through Guest.ReserveProgramExec instead.
func reservesRunnerStart(req *Request) bool {
	return req != nil && reservesProgramStart(req.Source)
}

func (r *Runner) hasUnresolvedCursorStart() bool {
	return r.pendingProgramExecID != "" || r.legacyCursorStart
}

// sameCursorStart keeps stale start and failure results from changing a
// reservation made for another runner binding or sandbox.
func sameCursorStart(current, observed *Runner) bool {
	return current.pendingProgramExecID == observed.pendingProgramExecID &&
		current.legacyCursorStart == observed.legacyCursorStart &&
		(!current.hasUnresolvedCursorStart() ||
			// A warm GitHub runner reserved its exec without a request, and
			// the in-progress webhook binds the job request later. The
			// reservation stays valid for that same runner and sandbox.
			((observed.RequestID == "" || current.RequestID == observed.RequestID) && current.SandboxID == observed.SandboxID))
}

// reserveCursorStart (also used for GitHub) lets only the driver that commits
// the reservation write the credential and send the initial exec. A lost write response leaves any
// committed reservation for the next reconciliation to recover by attaching.
func (e *Engine) reserveCursorStart(ctx context.Context, g *Guest) bool {
	r := g.Runner
	execID := api.NewID()
	// A runner with a request needs that request to be STARTING for it. A warm
	// GitHub runner has none yet (the webhook binds it after the start), so
	// its reservation requires the runner to still have no request.
	tag, err := e.svc.DB.Pool.Exec(ctx, `
		UPDATE runners SET pending_program_exec_id = $2
		WHERE runner_id = $1 AND request_id IS NOT DISTINCT FROM $3::uuid AND ownsand_sandbox_id = $4
			AND state IN ($5, $6) AND program_exec_id IS NULL
			AND pending_program_exec_id IS NULL AND NOT legacy_cursor_start
			AND ($3::uuid IS NULL OR EXISTS (
				SELECT FROM requests WHERE request_id = $3 AND runner_id = $1 AND state = $7
			))`,
		r.ID, execID, nullable(r.RequestID), r.SandboxID, int16(runPrep), int16(runWarm), int16(reqStarting))
	if err != nil {
		e.svc.Logger.WarnContext(ctx, "cursor_start_reservation_failed", slog.String("runner_id", r.ID), slog.Any("error", err))
		return false
	}
	if tag.RowsAffected() == 0 {
		return false
	}
	r.pendingProgramExecID = execID
	g.ProgramExecID = execID
	return true
}

// A data path failure, an expired start deadline or an unconfirmed start can
// leave the exec alive.
func cursorStartUncertain(err error) bool {
	var dataPath *ownsand.DataPathError
	return errors.As(err, &dataPath) || errors.Is(err, ErrStartUnconfirmed) || errors.Is(err, context.DeadlineExceeded)
}

// StartUncertain reports whether err leaves the outcome of a reserved program
// start unknown. An adapter that settles its request on a launch failure must
// not do it for such an error: the exec may still start, and the engine keeps
// the reservation pending so that a follower attaches to the same exec.
func StartUncertain(err error) bool {
	return cursorStartUncertain(err)
}

func cursorExecUnavailable(result *ownsand.ExecResult, err error) bool {
	if result != nil && result.Kind == ownsand.ExecResultSandboxEnded {
		return true
	}
	return execNotFoundConfirmed(err)
}

// execNotFoundConfirmed reports whether OwnSand itself answered an exec call
// with not_found. OutcomeUnknown also covers an explicit not_found on the
// peer-to-peer data path. A proxy-generated HTTP 404, which the SDK can return
// as CodeNotFound once its recovery window ends, does not confirm anything: the
// exec may still exist.
func execNotFoundConfirmed(err error) bool {
	if !isCode(err, connect.CodeNotFound) {
		return false
	}
	var dataPath *ownsand.DataPathError
	return connect.IsWireError(err) || (errors.As(err, &dataPath) && dataPath.OutcomeUnknown)
}

// pendingSandboxGone reports whether OwnSand confirms that the sandbox of a
// pending program start ended: a terminal state or a wire not_found. It
// applies when a billing rejection hides the answer of the attach. A read
// that fails or times out, an intermediary's HTTP 404 and a live or paused
// sandbox confirm nothing, so the follower keeps the exec and the claim. One
// read ends after createTimeout, so an unresponsive OwnSand cannot hold the
// follower.
func (e *Engine) pendingSandboxGone(ctx context.Context, client ownsandclient.Client, r *Runner) bool {
	readCtx, cancel := context.WithTimeout(ctx, e.timing.createTimeout())
	defer cancel()
	sb, err := client.GetSandbox(readCtx, r.SandboxID)
	if err != nil {
		return rejected(err, connect.CodeNotFound)
	}
	return ownsand.IsTerminal(sb.GetState())
}

// cleanUpCursorStart keeps the failed runner's claim bound until OwnSand
// confirms that its sandbox ended. A successful delete RPC can return the
// last live state it observed while the delete is still in progress.
func (e *Engine) cleanUpCursorStart(ctx context.Context, client ownsandclient.Client, r *Runner) error {
	if err := api.CheckTeardown(ctx); err != nil {
		return err
	}
	sandbox, err := client.DeleteSandbox(ctx, r.SandboxID)
	switch {
	case err == nil && ownsand.IsTerminal(sandbox.GetState()):
	case err == nil:
		return errors.New("OwnSand has not confirmed the end of the Cursor sandbox")
	case isCode(err, connect.CodeNotFound) && connect.IsWireError(err):
	default:
		return fmt.Errorf("delete Cursor sandbox: %w", err)
	}
	if err := api.CheckTeardown(ctx); err != nil {
		return err
	}
	var ended *Request
	err = e.svc.InOrganizationDeletionTx(ctx, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `
			UPDATE runners SET sandbox_cleanup = false, pending_program_exec_id = NULL, legacy_cursor_start = false
			WHERE runner_id = $1 AND ownsand_sandbox_id = $2 AND sandbox_cleanup`, r.ID, r.SandboxID)
		if err != nil || tag.RowsAffected() == 0 {
			return err
		}
		ended, err = e.finishStartFailureTx(ctx, tx, r)
		return err
	})
	if err != nil {
		return fmt.Errorf("finish Cursor start cleanup: %w", err)
	}
	if ended != nil {
		e.releaseClaim(ctx, ended)
	}
	e.Kick(r.OrganizationID)
	return nil
}
