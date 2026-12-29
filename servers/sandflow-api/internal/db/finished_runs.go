// SPDX-License-Identifier: FSL-1.1-ALv2

package db

import (
	"context"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"google.golang.org/protobuf/proto"

	v1 "github.com/delinoio/mono/protos/delino/sandflow/v1"
)

// ReconcileFinishedRuns finds terminal summaries without a finish time.
// Earlier API and worker replicas can write those during a rolling upgrade.
// Keep this pass until those versions can no longer share the database.
func (d *DB) ReconcileFinishedRuns(ctx context.Context) error {
	const batch = 100
	var after pgtype.UUID
	for {
		rows, err := d.Pool.Query(ctx, `SELECT run_id,summary FROM runs
 WHERE finished_at IS NULL AND run_id>COALESCE($1,'00000000-0000-0000-0000-000000000000'::uuid)
 ORDER BY run_id LIMIT $2`, after, batch)
		if err != nil {
			return err
		}
		type candidate struct {
			id  pgtype.UUID
			raw []byte
		}
		candidates, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (candidate, error) {
			var c candidate
			err := row.Scan(&c.id, &c.raw)
			return c, err
		})
		if err != nil {
			return err
		}
		var ids []pgtype.UUID
		var times []time.Time
		for _, c := range candidates {
			run := new(v1.Run)
			if err := proto.Unmarshal(c.raw, run); err != nil {
				slog.WarnContext(ctx, "sandflow_run_summary_invalid", "run_id", c.id.String())
				continue
			}
			if run.Status != v1.Status_STATUS_SUCCEEDED && run.Status != v1.Status_STATUS_CANCELLED {
				continue
			}
			since := time.Now()
			if run.UpdatedAt.IsValid() {
				since = run.UpdatedAt.AsTime()
			}
			ids = append(ids, c.id)
			times = append(times, since)
		}
		if len(ids) > 0 {
			// Terminal states are final. A concurrent reconciler or new writer
			// may have already set the finish time since we read the summary.
			_, err := d.Pool.Exec(ctx, `UPDATE runs r SET finished_at=f.finished_at
 FROM unnest($1::uuid[],$2::timestamptz[]) AS f(id,finished_at)
 WHERE r.run_id=f.id AND r.finished_at IS NULL`, ids, times)
			if err != nil {
				return err
			}
		}
		if len(candidates) < batch {
			return nil
		}
		after = candidates[len(candidates)-1].id
	}
}

func (d *DB) ReconcileFinishedRunsPeriodically(ctx context.Context) {
	ticker := time.NewTicker(time.Minute)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if err := d.ReconcileFinishedRuns(ctx); err != nil && ctx.Err() == nil {
				slog.WarnContext(ctx, "sandflow_finished_runs_reconcile_failed", "reason", err)
			}
		}
	}
}
