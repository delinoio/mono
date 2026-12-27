-- SPDX-License-Identifier: FSL-1.1-ALv2

-- +goose Up
-- The latest expiry of the upload URLs signed for each upload prefix, as the
-- signer computed it. An R2 clean-up job never retires before the latest one
-- under its prefix, whatever the clock of the deletion that recorded the job
-- reads. The table has no foreign key: a row outlives its snapshot, and the
-- signer takes no organization row lock. The job that retires removes the
-- rows that it covered.
CREATE TABLE r2_upload_expiries (
    organization_id uuid NOT NULL,
    prefix text NOT NULL,
    expire_time timestamptz NOT NULL,
    PRIMARY KEY (organization_id, prefix)
);
