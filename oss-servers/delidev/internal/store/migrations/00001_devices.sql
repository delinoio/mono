-- SPDX-License-Identifier: Apache-2.0
-- +goose Up
CREATE TABLE devices (
    id uuid PRIMARY KEY,
    -- delino.delidev.v1.Platform
    platform smallint NOT NULL,
    push_token text,
    credential_hash bytea NOT NULL UNIQUE,
    created_at timestamptz NOT NULL,
    last_seen_at timestamptz NOT NULL
);
-- One installation owns a push token, so that a reinstalled app does not
-- receive each event more than one time.
CREATE UNIQUE INDEX devices_push_token ON devices (platform, push_token) WHERE push_token IS NOT NULL;
CREATE INDEX devices_last_seen_at ON devices (last_seen_at);

CREATE TABLE endpoints (
    id uuid PRIMARY KEY,
    secret_hash bytea NOT NULL UNIQUE,
    subscription_secret_hash bytea NOT NULL UNIQUE,
    -- delino.delidev.v1.Service
    service smallint NOT NULL,
    connection_id uuid NOT NULL,
    -- delino.delidev.v1.EventSource
    event_source smallint NOT NULL,
    created_at timestamptz NOT NULL
);

CREATE TABLE subscriptions (
    device_id uuid NOT NULL REFERENCES devices (id) ON DELETE CASCADE,
    endpoint_id uuid NOT NULL REFERENCES endpoints (id) ON DELETE CASCADE,
    created_at timestamptz NOT NULL,
    PRIMARY KEY (device_id, endpoint_id)
);
CREATE INDEX subscriptions_endpoint_id ON subscriptions (endpoint_id);
