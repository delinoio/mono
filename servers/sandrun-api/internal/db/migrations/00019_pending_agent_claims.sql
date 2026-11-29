-- SPDX-License-Identifier: FSL-1.1-ALv2

-- +goose Up
-- Protect credentials from before a vendor call until admission or release settles.
CREATE TABLE pending_agent_claims (
    request_id uuid PRIMARY KEY,
    organization_id uuid NOT NULL REFERENCES organizations ON DELETE RESTRICT,
    agent_integration_id uuid NOT NULL REFERENCES agent_integrations ON DELETE RESTRICT,
    vendor smallint NOT NULL,
    vendor_request_id text NOT NULL,
    UNIQUE (organization_id, vendor, vendor_request_id)
);
CREATE INDEX pending_agent_claims_integration_idx ON pending_agent_claims (agent_integration_id);
