// SPDX-License-Identifier: FSL-1.1-ALv2

package db

import (
	"context"
	"database/sql"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5/stdlib"
	"google.golang.org/protobuf/proto"

	v1 "github.com/delinoio/mono/protos/delino/sandflow/v1"
)

const (
	finishedRunsBatchSize = 500
	zeroUUID              = "00000000-0000-0000-0000-000000000000"
)

type runCursor struct {
	workflowID string
	runID      string
}

type finishedRunsBatch struct {
	runIDs     []string
	finishedAt []*time.Time
	summaries  [][]byte
}

func backfillFinishedRuns(ctx context.Context, db *sql.DB) error {
	cursor := runCursor{workflowID: zeroUUID, runID: zeroUUID}
	for {
		previous := cursor
		batch, err := readFinishedRunsBatch(ctx, db, &cursor)
		if err != nil {
			return err
		}
		if cursor == previous {
			return nil
		}
		if len(batch.runIDs) == 0 {
			continue
		}
		// A concurrent writer can change a run between the read and update.
		// Match the same summary and leave completion dates written by newer
		// workers or another reconciliation intact.
		if _, err := db.ExecContext(ctx, `UPDATE runs r SET finished_at=coalesce(f.finished_at,now())
 FROM unnest($1::text[],$2::timestamptz[],$3::bytea[]) f(run_id,finished_at,summary)
 WHERE r.run_id=f.run_id::uuid AND r.finished_at IS NULL AND r.summary=f.summary`,
			batch.runIDs, batch.finishedAt, batch.summaries); err != nil {
			return err
		}
	}
}

func readFinishedRunsBatch(ctx context.Context, db *sql.DB, cursor *runCursor) (finishedRunsBatch, error) {
	var batch finishedRunsBatch
	rows, err := db.QueryContext(ctx, `SELECT workflow_id::text,run_id::text,summary FROM runs
 WHERE finished_at IS NULL AND (workflow_id,run_id)>($1::uuid,$2::uuid)
 ORDER BY workflow_id,run_id LIMIT $3`, cursor.workflowID, cursor.runID, finishedRunsBatchSize)
	if err != nil {
		return batch, err
	}
	defer rows.Close()
	for rows.Next() {
		var raw []byte
		if err := rows.Scan(&cursor.workflowID, &cursor.runID, &raw); err != nil {
			return batch, err
		}
		var run v1.Run
		if err := proto.Unmarshal(raw, &run); err != nil {
			slog.WarnContext(ctx, "sandflow_run_summary_invalid", "run_id", cursor.runID)
			continue
		}
		if run.Status != v1.Status_STATUS_SUCCEEDED && run.Status != v1.Status_STATUS_CANCELLED {
			continue
		}
		var finishedAt *time.Time
		if run.UpdatedAt.IsValid() {
			t := run.UpdatedAt.AsTime()
			finishedAt = &t
		}
		batch.runIDs = append(batch.runIDs, cursor.runID)
		batch.finishedAt = append(batch.finishedAt, finishedAt)
		batch.summaries = append(batch.summaries, raw)
	}
	return batch, rows.Err()
}

// ReconcileFinishedRuns repairs completion records written by replicas that
// predate finished_at. It can run concurrently with writers and other replicas.
// Keep it until those replicas can no longer write and their final writes have
// been reconciled.
func (d *DB) ReconcileFinishedRuns(ctx context.Context) error {
	sqlDB := stdlib.OpenDBFromPool(d.Pool)
	defer sqlDB.Close()
	return backfillFinishedRuns(ctx, sqlDB)
}

func (d *DB) RunFinishedRunReconciliation(ctx context.Context) {
	ticker := time.NewTicker(time.Minute)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if err := d.ReconcileFinishedRuns(ctx); err != nil && ctx.Err() == nil {
				slog.ErrorContext(ctx, "sandflow_run_completion_reconciliation_failed")
			}
		}
	}
}
