-- SPDX-License-Identifier: FSL-1.1-ALv2
--
-- The lookup that matched the billing account of a purchase. Owning contract:
-- docs/servers-accounts-api-foundation.md (Payments and credits, Polar
-- webhook, Storage). The change adds one column with a default, so the
-- previous release keeps working while the new one starts.

-- +goose Up

-- account_match is `metadata` for a purchase that matched only through the
-- `billing_account_id` metadata, whose refunds and chargebacks remove only the
-- remaining credit of the grant, and `recorded` for a checkout, subscription
-- or top-up that accounts-api recorded. A grant without a value (from before
-- this migration, or by the previous release) is `recorded`, which is the
-- behavior that the previous release had.
ALTER TABLE credit_grants
    ADD COLUMN account_match text NOT NULL DEFAULT 'recorded'
        CHECK (account_match IN ('recorded', 'metadata'));
