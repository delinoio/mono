-- SPDX-License-Identifier: FSL-1.1-ALv2
-- +goose Up
ALTER TABLE workflows ADD COLUMN inline_request_id uuid;
CREATE UNIQUE INDEX workflows_inline_request ON workflows (membership_id,owner_id,inline_request_id)
    WHERE inline_request_id IS NOT NULL;

CREATE TABLE personal_api_keys (
    api_key_id uuid PRIMARY KEY,
    organization_id uuid NOT NULL,
    membership_id uuid NOT NULL,
    owner_id text NOT NULL,
    name text NOT NULL,
    display_prefix text NOT NULL,
    secret_hash bytea UNIQUE NOT NULL CHECK (octet_length(secret_hash) = 32),
    created_at timestamptz NOT NULL DEFAULT now(),
    expires_at timestamptz,
    last_used_at timestamptz,
    revoked_at timestamptz
);
CREATE INDEX personal_api_keys_owner ON personal_api_keys (owner_id,organization_id,membership_id,api_key_id DESC);
