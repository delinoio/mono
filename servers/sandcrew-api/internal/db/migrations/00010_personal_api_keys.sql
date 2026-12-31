-- SPDX-License-Identifier: FSL-1.1-ALv2

-- +goose Up
CREATE TABLE personal_api_keys (
    api_key_id uuid PRIMARY KEY,
    membership_id uuid NOT NULL REFERENCES directory_members(membership_id) ON DELETE CASCADE,
    name text NOT NULL,
    display_prefix text NOT NULL,
    secret_hash bytea NOT NULL UNIQUE CHECK (octet_length(secret_hash) = 32),
    created_at timestamptz NOT NULL DEFAULT now(),
    expires_at timestamptz,
    last_used_at timestamptz,
    revoked_at timestamptz
);
CREATE INDEX personal_api_keys_member ON personal_api_keys (membership_id, api_key_id);
