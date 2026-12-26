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
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/servers/sandrun-api/internal/api"
	"github.com/delinoio/mono/servers/sandrun-api/internal/ownsandclient"
)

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
		// No driver can start or attach a program of a deleted runner, so
		// its start reservation and legacy start mark are obsolete. Left in
		// place, they would block a rollback to an image without start
		// reservations until retention removes the row.
		r, err := e.setRunnerTx(ctx, tx, runnerID, []sandrunv1.RunnerState{runDeleting}, runDeleted,
			"pending_program_exec_id = NULL, legacy_cursor_start = false")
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
	if r.hasUnresolvedProgramStart() {
		if err != nil {
			return fmt.Errorf("load OwnSand client for program start cleanup: %w", err)
		}
		return e.cleanUpProgramStart(ctx, client, r)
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
