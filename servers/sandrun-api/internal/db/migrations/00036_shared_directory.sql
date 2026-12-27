-- SPDX-License-Identifier: FSL-1.1-ALv2
-- +goose Up
ALTER TABLE memberships ADD COLUMN check_after timestamptz NOT NULL DEFAULT now();
CREATE INDEX memberships_check_after ON memberships(check_after);
ALTER TABLE api_keys ADD COLUMN key_membership_id uuid;
ALTER TABLE requests ADD COLUMN session_membership_id uuid,
    ADD COLUMN session_client text NOT NULL DEFAULT '',
    ADD COLUMN session_origin text NOT NULL DEFAULT '';
CREATE TABLE sandrun_activations (
    organization_id uuid NOT NULL REFERENCES organizations ON DELETE CASCADE,
    membership_id uuid PRIMARY KEY REFERENCES memberships ON DELETE CASCADE,
    retry_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX sandrun_activations_due ON sandrun_activations(retry_at);
