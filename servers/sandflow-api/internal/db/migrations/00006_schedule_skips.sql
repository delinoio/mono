-- SPDX-License-Identifier: FSL-1.1-ALv2
-- +goose Up
ALTER TABLE workflows
    ADD COLUMN last_skipped_at timestamptz,
    ADD COLUMN skipped_count bigint NOT NULL DEFAULT 0 CHECK (skipped_count >= 0);
ALTER TABLE runs ADD COLUMN finished_at timestamptz;
