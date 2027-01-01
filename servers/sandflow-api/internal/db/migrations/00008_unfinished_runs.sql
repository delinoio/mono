-- SPDX-License-Identifier: FSL-1.1-ALv2
-- +goose NO TRANSACTION
-- +goose Up
-- A cancelled concurrent build can leave an invalid index. Drop it on retry.
DROP INDEX CONCURRENTLY IF EXISTS runs_unfinished;
CREATE INDEX CONCURRENTLY runs_unfinished ON runs (workflow_id, run_id)
    WHERE finished_at IS NULL;
