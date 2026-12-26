-- SPDX-License-Identifier: FSL-1.1-ALv2
-- +goose Up
CREATE TABLE workflows (
    workflow_id uuid PRIMARY KEY,
    owner_id text NOT NULL,
    definition bytea NOT NULL,
    next_trigger timestamptz
);
CREATE INDEX workflows_owner ON workflows (owner_id, workflow_id DESC);
CREATE INDEX workflows_due ON workflows (next_trigger) WHERE next_trigger IS NOT NULL;

CREATE TABLE memory (
    workflow_id uuid NOT NULL REFERENCES workflows,
    revision bigint NOT NULL CHECK (revision BETWEEN 1 AND 4294967295),
    markdown text NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (workflow_id, revision)
);
CREATE INDEX memory_search ON memory USING gin (to_tsvector('simple', markdown));

CREATE TABLE runs (
    run_id uuid PRIMARY KEY,
    workflow_id uuid NOT NULL REFERENCES workflows,
    request_id uuid,
    fingerprint bytea,
    state bytea NOT NULL,
    summary bytea NOT NULL,
    due_at timestamptz,
    lease_id uuid,
    lease_until timestamptz,
    UNIQUE (workflow_id, request_id)
);
CREATE INDEX runs_workflow ON runs (workflow_id, run_id DESC);
CREATE INDEX runs_due ON runs (due_at) WHERE due_at IS NOT NULL;
