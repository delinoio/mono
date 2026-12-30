// SPDX-License-Identifier: FSL-1.1-ALv2

package billing

import (
	"context"
	"log/slog"
	"time"
)

const (
	// Wait one hour past the 24-hour retry window before clearing delivery data.
	pendingDataExportMaxAge        = 25 * time.Hour
	pendingDataExportCleanupBudget = 5 * time.Second
)

func (s *Service) expirePendingDataExports(ctx context.Context) error {
	budget := pendingDataExportCleanupBudget
	if deadline, ok := ctx.Deadline(); ok {
		// Leave time for later tasks even when the pass has a short deadline.
		budget = min(budget, time.Until(deadline)/4)
	}
	cleanupCtx, cancel := context.WithTimeout(ctx, budget)
	defer cancel()

	now := s.timestamp()
	tag, err := s.db.Pool.Exec(cleanupCtx, `WITH expired AS (
			SELECT export_id FROM account_data_exports
			WHERE status = 'pending' AND create_time <= $1 AND (lease_until IS NULL OR lease_until <= $2)
			FOR UPDATE SKIP LOCKED
		)
		UPDATE account_data_exports AS exports
		SET status = 'failed', recipient_email = '', payload = '', lease_until = NULL, attempt_token = NULL
		FROM expired WHERE exports.export_id = expired.export_id`,
		now.Add(-pendingDataExportMaxAge), now)
	if err != nil {
		return err
	}
	if count := tag.RowsAffected(); count > 0 {
		s.logger.InfoContext(ctx, "account_data_exports_expired", slog.Int64("count", count))
	}
	return nil
}
