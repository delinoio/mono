-- SPDX-License-Identifier: FSL-1.1-ALv2

-- +goose Up
-- Existing exports keep their previous sampling schedule.
ALTER TABLE snapshots ADD COLUMN storage_resume_at timestamptz;
