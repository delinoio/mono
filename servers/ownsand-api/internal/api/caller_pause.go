// SPDX-License-Identifier: FSL-1.1-ALv2

package api

import (
	"context"
	"errors"
	"log/slog"

	"github.com/jackc/pgx/v5"

	"github.com/delinoio/mono/go/uuidv7"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/servers/ownsand-api/internal/hub"
)

type pauseFenceSupportKey struct{}

// enqueueCallerPause records the attempt before the agent can receive it.
// Billing cannot act on the sandbox while the attempt is unresolved. Keep any
// prior billing mark until the result establishes who owns the pause.
func (s *Service) enqueueCallerPause(ctx context.Context, conn *pgx.Conn, orgID, sandboxID, commandID string, send func() error) error {
	tag, err := conn.Exec(ctx, `UPDATE sandboxes SET caller_pause_command_id = $3
		WHERE organization_id = $1 AND sandbox_id = $2 AND caller_pause_command_id IS NULL
		AND agent_state IN ($4, $5) AND NOT delete_pending`, orgID, sandboxID, commandID,
		int16(ownsandv1.SandboxState_SANDBOX_STATE_RUNNING), int16(ownsandv1.SandboxState_SANDBOX_STATE_PAUSED))
	if err != nil {
		// The write can have committed even though it reported an error (a
		// lost acknowledgement). Nothing was sent, so no agent can ever
		// answer this ID: release it, or it blocks billing's resume.
		s.releaseUndispatchedCallerPause(ctx, sandboxID, commandID, "caller_pause_record_cleanup_failed")
		return s.internal(ctx, "record caller pause", err)
	}
	if tag.RowsAffected() == 0 {
		return errUnavailable("the sandbox state changed or a caller pause is still unresolved; retry the pause")
	}
	if err := send(); err != nil {
		s.releaseUndispatchedCallerPause(ctx, sandboxID, commandID, "caller_pause_queue_rejection_cleanup_failed")
		return err
	}
	return nil
}

// releaseUndispatchedCallerPause clears the marker of a caller pause attempt
// that never reached an agent, because its marker write reported an error or
// the queue rejected the command. The write matches the exact command ID, so
// it never clears the marker of another attempt, and it keeps
// paused_by_billing. It runs through the request pool, not the connection
// that holds the sandbox ordering lock: that connection can be the cause of
// the failure, and the lock stays on it until the caller returns. A
// transient database error is retried until callerPauseFinishTimeout ends.
// The context keeps the values of ctx but not its cancellation, because a
// canceled request is a common cause of the failure. When the budget ends
// the marker stays, and the next result, fence or restart handling applies
// to it; the caller's own error is returned either way.
func (s *Service) releaseUndispatchedCallerPause(ctx context.Context, sandboxID, commandID, event string) {
	cleanupCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), callerPauseFinishTimeout)
	defer cancel()
	attrs := []any{slog.String("sandbox_id", sandboxID), slog.String("command_id", commandID)}
	attempts, err := s.retryTransientDB(cleanupCtx, event+"_retry", attrs, func(ctx context.Context) error {
		_, err := s.DB.Pool.Exec(ctx, `UPDATE sandboxes SET caller_pause_command_id = NULL
			WHERE sandbox_id = $1 AND caller_pause_command_id = $2`, sandboxID, commandID)
		return err
	})
	if err != nil {
		s.Logger.WarnContext(cleanupCtx, event, append(attrs, slog.Int("attempts", attempts), slog.Any("error", err))...)
	}
}

// settleCallerPause applies the state and releases the attempt atomically.
// A definitive rejection or a fence without state releases the attempt
// and preserves prior billing ownership. A result or fence that confirms
// PAUSED transfers ownership.
func (s *Service) settleCallerPause(ctx context.Context, conn *hub.Conn, commandID string, entry *ownsandv1.SandboxStateEntry, rejected bool) (bool, error) {
	if !uuidv7.Valid(commandID) || (entry == nil && !rejected) {
		return false, nil
	}
	var matched bool
	var applied entryResult
	var sandboxID string
	err := s.DB.InTx(ctx, func(tx pgx.Tx) error {
		err := tx.QueryRow(ctx, `SELECT sandbox_id::text FROM sandboxes
			WHERE caller_pause_command_id = $1 AND device_id = $2 FOR UPDATE`, commandID, conn.DeviceID).Scan(&sandboxID)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		matched = true
		if entry != nil {
			if !uuidv7.Valid(entry.GetSandboxId()) || canonicalUUID(entry.GetSandboxId()) != sandboxID {
				return nil
			}
			applied, err = s.applySandboxEntry(ctx, tx, conn.DeviceID, entry, sandboxEntryFromCommandResult)
			if err != nil || !applied.known {
				return err
			}
		}
		_, err = tx.Exec(ctx, `UPDATE sandboxes SET caller_pause_command_id = NULL,
			paused_by_billing = paused_by_billing AND NOT $2 WHERE sandbox_id = $1`, sandboxID,
			!rejected && entry.GetState() == ownsandv1.SandboxState_SANDBOX_STATE_PAUSED)
		return err
	})
	if err != nil {
		return matched, err
	}
	if applied.applied {
		s.watch.fire(sandboxID)
	}
	if applied.delete != nil {
		s.sendDelete(ctx, conn, conn.OrganizationID, *applied.delete)
	}
	return matched, nil
}
