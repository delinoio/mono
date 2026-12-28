-- SPDX-License-Identifier: FSL-1.1-ALv2

-- +goose Up
-- The latest expiry of every signed upload URL that the control plane issued
-- for a snapshot, as the signer computed it. A clean-up job never retires
-- before the latest expiry of its scope, even when the clock of the process
-- that records the job is earlier than the clock of the signer.
--
-- There is no foreign key: the row of an organization or snapshot deletion
-- must outlive the deleted rows until the deletion records its clean-up job
-- in the same transaction, which then deletes it.
CREATE TABLE snapshot_upload_expiries (
    snapshot_id uuid PRIMARY KEY,
    organization_id uuid NOT NULL,
    expire_time timestamptz NOT NULL
);

CREATE INDEX snapshot_upload_expiries_org_idx ON snapshot_upload_expiries (organization_id);
