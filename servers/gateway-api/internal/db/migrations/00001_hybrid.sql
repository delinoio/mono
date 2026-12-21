-- SPDX-License-Identifier: FSL-1.1-ALv2

-- +goose Up
CREATE TABLE hybrid_installations (
    id uuid PRIMARY KEY,
    owner_subject text NOT NULL,
    name text NOT NULL,
    token_digest bytea,
    signing_key bytea,
    version bigint NOT NULL DEFAULT 0 CHECK (version >= 0),
    configuration bytea,
    status bytea,
    reported_unix bigint NOT NULL DEFAULT 0,
    revoked boolean NOT NULL DEFAULT false
);
CREATE INDEX hybrid_owner ON hybrid_installations (owner_subject, id);

CREATE TABLE hybrid_receipts (
    installation_id uuid NOT NULL REFERENCES hybrid_installations(id),
    event_id text NOT NULL,
    digest bytea NOT NULL,
    PRIMARY KEY (installation_id, event_id)
);

CREATE TABLE hybrid_usage (
    installation_id uuid NOT NULL REFERENCES hybrid_installations(id),
    hour_unix bigint NOT NULL,
    requests bigint NOT NULL,
    input_tokens bigint NOT NULL,
    output_tokens bigint NOT NULL,
    cost_usd_micros bigint NOT NULL,
    PRIMARY KEY (installation_id, hour_unix)
);
