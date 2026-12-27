-- SPDX-License-Identifier: FSL-1.1-ALv2

-- +goose Up
ALTER TABLE memberships ADD COLUMN check_after timestamptz NOT NULL DEFAULT now();
CREATE INDEX memberships_check_after ON memberships(check_after);
ALTER TABLE api_keys ADD COLUMN personal_membership_id uuid;
CREATE INDEX api_keys_personal ON api_keys(personal_membership_id) WHERE personal_membership_id IS NOT NULL;
ALTER TABLE enrollment_tokens ADD COLUMN membership_id uuid;
ALTER TABLE sandboxes ADD COLUMN managed boolean NOT NULL DEFAULT false;

-- A reconciliation target survives the last projected member's departure.
CREATE TABLE directory_organizations (
    organization_id uuid PRIMARY KEY REFERENCES organizations ON DELETE CASCADE,
    subject text NOT NULL,
    check_after timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX directory_organizations_check_after ON directory_organizations(check_after);

CREATE TABLE ownsand_activations (
    organization_id uuid REFERENCES organizations ON DELETE CASCADE,
    membership_id uuid NOT NULL,
    PRIMARY KEY (organization_id, membership_id),
    -- NULL marks an acknowledged activation.
    retry_at timestamptz DEFAULT now()
);
CREATE INDEX ownsand_activations_due ON ownsand_activations(retry_at) WHERE retry_at IS NOT NULL;
