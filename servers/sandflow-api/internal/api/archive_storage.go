// SPDX-License-Identifier: FSL-1.1-ALv2

package api

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5"

	accounts "github.com/delinoio/mono/protos/delino/accounts/v1"
)

func (s *Service) MeterArchives(ctx context.Context) {
	for ctx.Err() == nil {
		if err := s.sampleArchives(ctx); err != nil && ctx.Err() == nil {
			slog.WarnContext(ctx, "sandflow_archive_meter_failed")
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(10 * time.Second):
		}
	}
}

func (s *Service) sampleArchives(ctx context.Context) error {
	// Claim before taking the sample. Retry a failed transaction as a whole.
	// The singleton prevents a second replica from sampling a later set of
	// archives in the same window, even if the first sample was empty.
	return s.DB.InTx(ctx, func(tx pgx.Tx) error {
		var window time.Time
		err := tx.QueryRow(ctx, `INSERT INTO archive_sample(window_start)
 VALUES(date_bin('5 minutes',now(),'epoch'))
 ON CONFLICT(singleton) DO UPDATE SET window_start=excluded.window_start
 WHERE archive_sample.window_start<excluded.window_start RETURNING window_start`).Scan(&window)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		const month int64 = (1 << 30) * 730 * 3600
		// Use numeric arithmetic until the final integer conversion so multiplying
		// byte-seconds by the rate cannot overflow. Round once per organization.
		_, err = tx.Exec(ctx, `INSERT INTO product_usage(organization_id,meter,window_start,quantity,amount_usd_micros)
 SELECT org,$1,$2,quantity,div(quantity*30000+$3::bigint-1,$3::bigint)
 FROM (
 SELECT archive_organization_id AS org,sum(archive_size::numeric)*300 AS quantity
 FROM runs WHERE archive_organization_id IS NOT NULL AND archive_size IS NOT NULL
 GROUP BY archive_organization_id
 ) totals`, int32(accounts.Meter_METER_SANDFLOW_R2_STORAGE), window, month)
		return err
	})
}
