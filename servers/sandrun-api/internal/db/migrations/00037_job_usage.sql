-- SPDX-License-Identifier: FSL-1.1-ALv2

-- +goose Up
-- Keep reports across organization deletion and freeze amounts on first claim.
CREATE TABLE product_usage (
    organization_id uuid NOT NULL,
    meter integer NOT NULL,
    window_start timestamptz NOT NULL,
    quantity bigint NOT NULL CHECK (quantity > 0),
    amount_usd_micros bigint NOT NULL CHECK (amount_usd_micros >= 0),
    attempts integer NOT NULL DEFAULT 0,
    retry_at timestamptz NOT NULL DEFAULT now(),
    reported_at timestamptz,
    PRIMARY KEY (organization_id, meter, window_start)
);
CREATE INDEX product_usage_due ON product_usage (meter, retry_at, window_start) WHERE reported_at IS NULL;

CREATE TABLE billed_jobs (
    organization_id uuid NOT NULL,
    job_id bigint NOT NULL,
    PRIMARY KEY (organization_id, job_id)
);
