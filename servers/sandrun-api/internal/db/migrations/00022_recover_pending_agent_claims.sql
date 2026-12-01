-- SPDX-License-Identifier: FSL-1.1-ALv2

-- +goose Up
-- Existing markers are uncertain because they predate call tracking.
ALTER TABLE pending_agent_claims
    ADD COLUMN phase smallint NOT NULL DEFAULT 2 CHECK (phase IN (1, 2, 3)),
    ADD COLUMN renewal boolean NOT NULL DEFAULT false,
    ADD COLUMN demand_marker text NOT NULL DEFAULT '',
    ADD COLUMN worker_id text NOT NULL DEFAULT '',
    ADD COLUMN scope text NOT NULL DEFAULT '',
    ADD COLUMN runner_profile_id uuid,
    ADD COLUMN ownsand_link_id uuid;
