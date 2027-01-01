// SPDX-License-Identifier: FSL-1.1-ALv2

package api

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/servers/ownsand-api/internal/db"
	"github.com/delinoio/mono/servers/ownsand-api/internal/hub"
	"github.com/delinoio/mono/servers/ownsand-api/internal/lease"
)

// DefaultExportAttemptTimeout bounds an unfinished export attempt.
const DefaultExportAttemptTimeout = 7 * 24 * time.Hour

const exportAttemptDeadlineExceeded = "attempt_deadline_exceeded"

// Give one due row a turn ahead of new readers without stalling the pass if
// a signer or another writer is still holding its lock.
const exportExpiryLockWait = time.Second

func (s *Service) exportAttemptTimeout() time.Duration {
	if s.Timing.ExportAttemptTimeout > 0 {
		return s.Timing.ExportAttemptTimeout
	}
	return DefaultExportAttemptTimeout
}

func (s *Service) exportDeadlineReached(started *time.Time) bool {
	return started != nil && !s.now().Before(started.Add(s.exportAttemptTimeout()))
}

func (s *Service) expireExportAttempts(ctx context.Context, period *lease.Period) error {
	cutoff := s.now().Add(-s.exportAttemptTimeout())
	handled, err := s.expireExportAttemptChunk(ctx, period, cutoff, 1, true)
	if err != nil {
		return err
	}
	for remaining := exportVerifyBatch - handled; remaining > 0; {
		limit := min(exportVerifyClaimChunk, remaining)
		handled, err := s.expireExportAttemptChunk(ctx, period, cutoff, limit, false)
		if err != nil || handled < limit {
			return err
		}
		remaining -= handled
	}
	return nil
}

func (s *Service) expireExportAttemptChunk(ctx context.Context, period *lease.Period, cutoff time.Time, limit int, wait bool) (int, error) {
	type attempt struct {
		snapshotID, orgID, commandID, channelID, deviceID string
		unstarted                                         bool
	}
	var handled int
	type expiredExport struct {
		attempt
		outcome *snapshotExportOutcome
	}
	var failed []expiredExport
	var callbackDone bool
	var lockTimedOut bool
	err := s.DB.InTx(ctx, func(tx pgx.Tx) error {
		due, err := func() ([]attempt, error) {
			lockCtx := ctx
			suffix := " SKIP LOCKED"
			if wait {
				var cancel context.CancelFunc
				lockCtx, cancel = context.WithTimeout(ctx, exportExpiryLockWait)
				defer func() {
					lockTimedOut = ctx.Err() == nil && errors.Is(lockCtx.Err(), context.DeadlineExceeded)
					cancel()
				}()
				suffix = ""
			}
			// The EXPORTING value lets generic plans use the partial index.
			rows, err := tx.Query(lockCtx, `SELECT snapshot_id::text, organization_id::text, COALESCE(export_command_id::text, ''),
				COALESCE(export_channel_id::text, ''), COALESCE(export_device_id::text, ''), export_started_at IS NULL
				FROM snapshots WHERE export_state = 2 AND (export_started_at <= $1 OR export_started_at IS NULL)
				ORDER BY export_started_at, snapshot_id LIMIT $2 FOR UPDATE`+suffix, cutoff, limit)
			if err != nil {
				return nil, err
			}
			return pgx.CollectRows(rows, func(row pgx.CollectableRow) (attempt, error) {
				var a attempt
				err := row.Scan(&a.snapshotID, &a.orgID, &a.commandID, &a.channelID, &a.deviceID, &a.unstarted)
				return a, err
			})
		}()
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
			if a.commandID != "" {
				if _, err := tx.Exec(ctx, `INSERT INTO snapshot_export_expired_channels (snapshot_id, channel_id, device_id, command_id)
					VALUES ($1, NULLIF($2, '')::uuid, NULLIF($3, '')::uuid, $4) ON CONFLICT (snapshot_id, command_id) DO NOTHING`,
					a.snapshotID, a.channelID, a.deviceID, a.commandID); err != nil {
					return err
				}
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
	if err != nil && lockTimedOut {
		return 0, nil
	}
	if err != nil && (!callbackDone || !db.IsCommitOutcomeUnknown(err)) {
		return 0, err
	}
	for _, a := range failed {
		if err != nil {
			if a.commandID != "" {
				s.commands.deferExportExpiry(a.commandID, a.orgID, a.snapshotID, a.channelID)
			}
			continue
		}
		s.commands.clearExportExpiry(a.commandID)
		s.commands.removeExpiredExport(a.commandID, a.orgID, a.snapshotID, a.channelID)
		a.outcome.log(ctx, s.Logger)
	}
	return handled, err
}

// logExpiredExportResult recognizes a late result after expiry freed the
// command record. The same device can return it on a replacement channel.
func (s *Service) logExpiredExportResult(ctx context.Context, conn *hub.Conn, res *ownsandv1.AgentCommandResult, log *slog.Logger) bool {
	commandID := res.GetCommandId()
	if (res.GetExportSnapshot() == nil && res.GetError() == nil) || !validID(commandID) {
		return false
	}
	var snapshotID string
	err := s.DB.Pool.QueryRow(ctx, `SELECT e.snapshot_id::text FROM snapshot_export_expired_channels e
		JOIN snapshots s ON s.snapshot_id = e.snapshot_id
		WHERE e.command_id = $1 AND e.device_id = $2 AND s.organization_id = $3`, commandID, conn.DeviceID, conn.OrganizationID).Scan(&snapshotID)
	if err != nil {
		if !errors.Is(err, pgx.ErrNoRows) && ctx.Err() == nil {
			log.WarnContext(ctx, "export_result_expiry_lookup_failed", slog.Any("error", err))
		}
		return false
	}
	log.InfoContext(ctx, "export_result_stale", slog.String("snapshot_id", snapshotID), slog.String("reason", exportAttemptDeadlineExceeded))
	return true
}

// reconcileExportExpiries retries readback of ambiguous expiry commits. The
// marker stays even without a pending command if the database cannot be reached or
// the attempt is still active. Neither a replacement claim nor deletion of
// the snapshot can make an inactive command current again.
func (s *Service) reconcileExportExpiries(ctx context.Context) error {
	for _, a := range s.commands.unconfirmedExportExpiries() {
		var active, expired bool
		err := s.DB.Pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM snapshots WHERE snapshot_id = $1 AND organization_id = $2
			AND export_command_id = $3 AND export_state = $4),
			EXISTS (SELECT 1 FROM snapshot_export_expired_channels WHERE snapshot_id = $1 AND command_id = $3)`,
			a.snapshotID, a.orgID, a.commandID,
			int16(ownsandv1.SnapshotExportState_SNAPSHOT_EXPORT_STATE_EXPORTING)).Scan(&active, &expired)
		if err != nil {
			return err
		}
		if active {
			continue
		}
		s.commands.removeExpiredExport(a.commandID, a.orgID, a.snapshotID, a.channelID)
		if s.commands.clearExportExpiry(a.commandID) && expired {
			snapshotExportOutcome{snapshotID: a.snapshotID, commandID: a.commandID, reason: exportAttemptDeadlineExceeded}.log(ctx, s.Logger)
		}
	}
	return nil
}
