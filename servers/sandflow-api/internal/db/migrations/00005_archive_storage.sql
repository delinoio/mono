-- SPDX-License-Identifier: FSL-1.1-ALv2

-- +goose Up
ALTER TABLE runs ADD COLUMN archive_organization_id uuid;
CREATE INDEX runs_archive_unassigned ON runs (run_id)
    WHERE archive_size IS NOT NULL AND archive_organization_id IS NULL;
CREATE INDEX runs_archive_storage ON runs (archive_organization_id) INCLUDE (archive_size)
    WHERE archive_organization_id IS NOT NULL;

-- One sample per UTC window, including windows without any archives.
CREATE TABLE archive_sample (
    singleton boolean PRIMARY KEY DEFAULT true CHECK (singleton),
    window_start timestamptz NOT NULL
);
