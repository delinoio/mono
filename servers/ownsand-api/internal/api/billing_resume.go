// SPDX-License-Identifier: FSL-1.1-ALv2

package api

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/delinoio/mono/go/uuidv7"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/servers/ownsand-api/internal/db"
	"github.com/delinoio/mono/servers/ownsand-api/internal/hub"
	"github.com/delinoio/mono/servers/ownsand-api/internal/lease"
)

// pendingSandboxCommands reads the durable IDs under the sandbox ordering lock.
// The agent result handler can clear either ID at any time.
func pendingSandboxCommands(ctx context.Context, conn *pgx.Conn, orgID, sandboxID string) (callerPause, billingResume string, err error) {
	err = conn.QueryRow(ctx, `SELECT COALESCE(caller_pause_command_id::text, ''), COALESCE(billing_resume_command_id::text, '')
		FROM sandboxes WHERE organization_id = $1 AND sandbox_id = $2`, orgID, sandboxID).Scan(&callerPause, &billingResume)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", "", errNotFound("sandbox")
	}
	return callerPause, billingResume, err
}

// enqueueBillingResume commits the command ID before sending to the agent.
// A crash before queueing also leaves the attempt unresolved until the agent
// fences it. Only a definite queue rejection allows immediate cleanup.
func (s *Service) enqueueBillingResume(ctx context.Context, conn *pgx.Conn, period *lease.Period, t billingTarget, commandID string, send func() error) error {
	err := s.withBillingWrite(ctx, conn, period, t.sandboxID, func(q db.Querier, expiry *time.Time) error {
		tag, err := q.Exec(ctx, `UPDATE sandboxes s SET billing_resume_command_id = $2
			FROM organization_billing b WHERE b.organization_id = s.organization_id
			AND s.sandbox_id = $1 AND s.paused_by_billing AND s.agent_state = $3 AND NOT s.delete_pending
			AND s.billing_resume_command_id IS NULL AND s.caller_pause_command_id IS NULL AND `+allowedPhaseSQL+`
			AND ($4::timestamptz IS NULL OR clock_timestamp() < $4)`,
			t.sandboxID, commandID, int16(ownsandv1.SandboxState_SANDBOX_STATE_PAUSED), expiry)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return errBillingStale
		}
		return nil
	})
	if err != nil {
		if errors.Is(err, errBillingStale) || errors.Is(err, errBillingLeaseEnded) {
			return err
		}
		return s.internal(ctx, "record billing resume", err)
	}
	if err := send(); err != nil {
		cleanupCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), callerPauseFinishTimeout)
		defer cancel()
		if _, cleanupErr := conn.Exec(cleanupCtx, `UPDATE sandboxes SET billing_resume_command_id = NULL
			WHERE sandbox_id = $1 AND billing_resume_command_id = $2`, t.sandboxID, commandID); cleanupErr != nil {
			s.Logger.WarnContext(cleanupCtx, "billing_resume_queue_rejection_cleanup_failed",
				slog.String("sandbox_id", t.sandboxID), slog.String("command_id", commandID), slog.Any("error", cleanupErr))
		}
		return err
	}
	return nil
}

type resumeFenceSupportKey struct{}

// sendSandboxFence requests completion evidence and returns after queueing. The
// billing pass never holds the ordering lock while it waits for a fence reply.
func (s *Service) sendSandboxFence(ctx context.Context, conn *hub.Conn, period *lease.Period, t billingTarget, commandID string) error {
	_, err := s.sendBillingCommand(ctx, conn, period, commandInfo{kind: cmdFenceResume, orgID: t.orgID, sandboxID: t.sandboxID},
		&ownsandv1.AgentCommand{Command: &ownsandv1.AgentCommand_FenceResume{FenceResume: &ownsandv1.FenceResumeCommand{
			SandboxId: t.sandboxID, ResumeCommandId: commandID,
		}}})
	return err
}

// settleBillingResume accepts only results from the device that owns the
// command ID. A result with a valid sandbox entry applies the revision and
// clears the ID in one transaction. A definitive result without state only
// clears the ID, leaving the billing mark for the next eligible command.
func (s *Service) settleBillingResume(ctx context.Context, conn *hub.Conn, commandID string, entry *ownsandv1.SandboxStateEntry, completedWithoutState bool) (bool, error) {
	if !uuidv7.Valid(commandID) {
		return false, nil
	}
	if entry == nil && completedWithoutState {
		tag, err := s.DB.Pool.Exec(ctx, "UPDATE sandboxes SET billing_resume_command_id = NULL WHERE billing_resume_command_id = $1 AND device_id = $2", commandID, conn.DeviceID)
		return tag.RowsAffected() > 0, err
	}
	if !uuidv7.Valid(entry.GetSandboxId()) {
		return false, nil
	}
	sandboxID := canonicalUUID(entry.GetSandboxId())
	var matched bool
	var applied entryResult
	err := s.DB.InTx(ctx, func(tx pgx.Tx) error {
		var owner string
		err := tx.QueryRow(ctx, `SELECT sandbox_id::text FROM sandboxes
			WHERE billing_resume_command_id = $1 AND device_id = $2 FOR UPDATE`, commandID, conn.DeviceID).Scan(&owner)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		matched = true
		if owner != sandboxID {
			return nil
		}
		applied, err = s.applySandboxEntry(ctx, tx, conn.DeviceID, entry, sandboxEntryFromCommandResult)
		if err != nil || !applied.known {
			return err
		}
		_, err = tx.Exec(ctx, `UPDATE sandboxes SET billing_resume_command_id = NULL WHERE sandbox_id = $1`, owner)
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
