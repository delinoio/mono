-- SPDX-License-Identifier: FSL-1.1-ALv2

-- +goose Up
-- Confirmed Codex failures stay with their delivery IDs for webhook retention.
-- Use the same organization and session scope as Codex claims.
ALTER TABLE webhook_deliveries
    ADD COLUMN codex_failed_organization_id uuid,
    ADD COLUMN codex_failed_session_id text;

CREATE INDEX webhook_deliveries_codex_failure_idx
    ON webhook_deliveries (sender, codex_failed_organization_id, codex_failed_session_id)
    WHERE codex_failed_organization_id IS NOT NULL;
