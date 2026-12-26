-- SPDX-License-Identifier: FSL-1.1-ALv2
-- +goose Up
CREATE TABLE assistants (
    owner_id text PRIMARY KEY CHECK (owner_id <> ''),
    state bytea NOT NULL,
    next_wake timestamptz,
    lease_id uuid,
    lease_until timestamptz,
    CHECK ((lease_id IS NULL) = (lease_until IS NULL))
);

CREATE INDEX assistants_due ON assistants (next_wake, owner_id)
    WHERE next_wake IS NOT NULL;

-- Continuity of request IDs must outlive the bounded conversation view.
CREATE TABLE message_receipts (
    owner_id text NOT NULL REFERENCES assistants ON DELETE CASCADE,
    request_id uuid NOT NULL,
    fingerprint bytea NOT NULL,
    created_at timestamptz NOT NULL,
    PRIMARY KEY (owner_id, request_id)
);
