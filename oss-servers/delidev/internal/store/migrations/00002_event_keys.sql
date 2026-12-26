-- SPDX-License-Identifier: Apache-2.0
-- +goose Up
-- The SHA-256 hashes of the identifiers that detect repeated deliveries.
CREATE TABLE event_keys (
    endpoint_id uuid NOT NULL REFERENCES endpoints (id) ON DELETE CASCADE,
    key bytea NOT NULL,
    expires_at timestamptz NOT NULL,
    PRIMARY KEY (endpoint_id, key)
);
CREATE INDEX event_keys_expires_at ON event_keys (expires_at);
