-- SPDX-License-Identifier: FSL-1.1-ALv2
-- +goose Up
ALTER TABLE workflows ADD COLUMN membership_id uuid;
CREATE INDEX workflows_member ON workflows (membership_id, owner_id, workflow_id DESC);
CREATE TABLE pending_activations (
    membership_id uuid PRIMARY KEY,
    organization_id uuid NOT NULL,
    retry_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX pending_activations_due ON pending_activations (retry_at);
