-- SPDX-License-Identifier: FSL-1.1-ALv2
-- +goose Up
CREATE TABLE directory_members (
    organization_id uuid NOT NULL,
    user_id text NOT NULL,
    membership_id uuid NOT NULL UNIQUE,
    retiring boolean NOT NULL DEFAULT false,
    PRIMARY KEY (organization_id, user_id)
);

CREATE TABLE directory_activations (
    membership_id uuid PRIMARY KEY REFERENCES directory_members (membership_id) ON DELETE CASCADE,
    attempted_at timestamptz NOT NULL DEFAULT '-infinity'
);
