-- SPDX-License-Identifier: FSL-1.1-ALv2

-- +goose Up
ALTER TABLE github_surplus_checks
    -- Keep the check if the runner disappears before reconciliation.
    ADD COLUMN claimed_runner_id uuid,
    ADD COLUMN claimed_registration_id bigint,
    ADD CONSTRAINT github_surplus_claim_pair CHECK (
        (claimed_runner_id IS NULL) = (claimed_registration_id IS NULL)
    );

CREATE UNIQUE INDEX github_surplus_claim_runner_idx ON github_surplus_checks (claimed_runner_id)
    WHERE claimed_runner_id IS NOT NULL;
