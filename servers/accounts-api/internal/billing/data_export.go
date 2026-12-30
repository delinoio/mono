// SPDX-License-Identifier: FSL-1.1-ALv2

package billing

import (
	"context"
	"log/slog"
	"time"
)

// Wait one hour past the 24-hour retry window before clearing delivery data.
const pendingDataExportMaxAge = 25 * time.Hour

func (s *Service) expirePendingDataExports(ctx context.Context) error {
	now := s.timestamp()
	tag, err := s.db.Pool.Exec(ctx, `UPDATE account_data_exports
		SET status = 'failed', recipient_email = '', payload = '', lease_until = NULL, attempt_token = NULL
		WHERE status = 'pending' AND create_time <= $1 AND (lease_until IS NULL OR lease_until <= $2)`,
		now.Add(-pendingDataExportMaxAge), now)
	if err != nil {
		return err
	}
	if count := tag.RowsAffected(); count > 0 {
		s.logger.InfoContext(ctx, "account_data_exports_expired", slog.Int64("count", count))
	}
	return nil
}
