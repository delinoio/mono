// SPDX-License-Identifier: FSL-1.1-ALv2

package api

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/delinoio/mono/servers/ownsand-api/internal/db"
	"github.com/delinoio/mono/servers/ownsand-api/internal/lease"
)

// DefaultExportAttemptTimeout bounds an unfinished export attempt.
const DefaultExportAttemptTimeout = 7 * 24 * time.Hour

const exportAttemptDeadlineExceeded = "attempt_deadline_exceeded"

func (s *Service) expireExportAttempts(ctx context.Context, period *lease.Period) error {
	timeout := s.Timing.ExportAttemptTimeout
	if timeout <= 0 {
		timeout = DefaultExportAttemptTimeout
	}
	cutoff := s.now().Add(-timeout)
	for remaining := exportVerifyBatch; remaining > 0; {
		limit := min(exportVerifyClaimChunk, remaining)
		handled, err := s.expireExportAttemptChunk(ctx, period, cutoff, limit)
		if err != nil || handled < limit {
			return err
		}
		remaining -= handled
	}
	return nil
}

func (s *Service) expireExportAttemptChunk(ctx context.Context, period *lease.Period, cutoff time.Time, limit int) (int, error) {
	type attempt struct {
		snapshotID, orgID, commandID, channelID string
		unstarted                               bool
	}
	var handled int
	type expiredExport struct {
		attempt
		outcome *snapshotExportOutcome
	}
	var failed []expiredExport
	var callbackDone bool
	err := s.DB.InTx(ctx, func(tx pgx.Tx) error {
		// Use the EXPORTING value in the query so even a generic plan can
		// use the partial index on active attempts. SKIP LOCKED lets the
		// signer or result handler finish before a later pass tries again.
		rows, err := tx.Query(ctx, `SELECT snapshot_id::text, organization_id::text, COALESCE(export_command_id::text, ''),
			COALESCE(export_channel_id::text, ''), export_started_at IS NULL
			FROM snapshots WHERE export_state = 2 AND (export_started_at <= $1 OR export_started_at IS NULL)
			ORDER BY export_started_at, snapshot_id LIMIT $2 FOR UPDATE SKIP LOCKED`, cutoff, limit)
		if err != nil {
			return err
		}
		due, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (attempt, error) {
			var a attempt
			err := row.Scan(&a.snapshotID, &a.orgID, &a.commandID, &a.channelID, &a.unstarted)
			return a, err
		})
		if err != nil || len(due) == 0 {
			return err
		}
		handled = len(due)
		expiry, err := period.LockRow(ctx, tx)
		if err != nil {
			return err
		}
		if expiry.IsZero() {
			return errExportVerifyLeaseEnded
		}
		observed := s.now()
		for _, a := range due {
			if a.unstarted {
				// A pre-migration or rollback claim gets a full timeout
				// from this observation, including during a later chunk.
				if _, err := tx.Exec(ctx, `UPDATE snapshots SET export_started_at = $2 WHERE snapshot_id = $1`, a.snapshotID, observed); err != nil {
					return err
				}
				continue
			}
			if _, err := tx.Exec(ctx, `UPDATE snapshots SET export_timed_out = true WHERE snapshot_id = $1`, a.snapshotID); err != nil {
				return err
			}
			outcome, err := s.failExportTx(ctx, tx, a.orgID, a.snapshotID, a.commandID, exportAttemptDeadlineExceeded)
			if err != nil {
				return err
			}
			failed = append(failed, expiredExport{attempt: a, outcome: outcome})
		}
		// The shared lease lock fences takeover through commit. Check the
		// database clock after the writes so that an expiry during the
		// chunk rolls back both the state change and the cleanup job.
		var held bool
		if err := tx.QueryRow(ctx, `SELECT clock_timestamp() < $1::timestamptz`, expiry).Scan(&held); err != nil {
			return err
		}
		if !held {
			return errExportVerifyLeaseEnded
		}
		callbackDone = true
		return nil
	})
	if err != nil && (!callbackDone || !db.IsCommitOutcomeUnknown(err)) {
		return 0, err
	}
	for _, a := range failed {
		if err != nil {
			// A lost COMMIT reply can hide a successful expiry. Confirm the
			// exact attempt on the committed row before removing its command.
			var committed bool
			readErr := s.DB.Pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM snapshots WHERE snapshot_id = $1 AND organization_id = $2
				AND COALESCE(export_command_id::text, '') = $3 AND COALESCE(export_channel_id::text, '') = $4 AND export_timed_out)`,
				a.snapshotID, a.orgID, a.commandID, a.channelID).Scan(&committed)
			if readErr != nil || !committed {
				continue
			}
		}
		s.commands.removeExpiredExport(a.commandID, a.orgID, a.snapshotID, a.channelID)
		a.outcome.log(ctx, s.Logger)
	}
	return handled, err
}
