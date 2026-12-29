-- SPDX-License-Identifier: FSL-1.1-ALv2
-- +goose NO TRANSACTION
-- +goose Up
-- Retry interrupted builds, which can leave invalid indexes. Build after the
-- backfill so the indexes start small and concurrent replicas can still write.
DROP INDEX CONCURRENTLY IF EXISTS runs_unfinished_workflow;
DROP INDEX CONCURRENTLY IF EXISTS runs_unfinished_id;
CREATE INDEX CONCURRENTLY runs_unfinished_workflow ON runs (workflow_id) WHERE finished_at IS NULL;
CREATE INDEX CONCURRENTLY runs_unfinished_id ON runs (run_id) WHERE finished_at IS NULL;
