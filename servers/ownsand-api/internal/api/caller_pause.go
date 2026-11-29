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
		return s.internal(ctx, "record caller pause", err)
	}
	if tag.RowsAffected() == 0 {
		return errUnavailable("the sandbox state changed or a caller pause is still unresolved; retry the pause")
	}
	if err := send(); err != nil {
		cleanupCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), callerPauseFinishTimeout)
		defer cancel()
		if _, cleanupErr := conn.Exec(cleanupCtx, `UPDATE sandboxes SET caller_pause_command_id = NULL
			WHERE sandbox_id = $1 AND caller_pause_command_id = $2`, sandboxID, commandID); cleanupErr != nil {
			s.Logger.WarnContext(cleanupCtx, "caller_pause_queue_rejection_cleanup_failed",
				slog.String("sandbox_id", sandboxID), slog.String("command_id", commandID), slog.Any("error", cleanupErr))
		}
		return err
	}
	return nil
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
