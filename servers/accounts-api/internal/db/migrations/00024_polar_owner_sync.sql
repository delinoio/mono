-- SPDX-License-Identifier: FSL-1.1-ALv2
--
-- Owning contract: docs/servers-accounts-api-foundation.md (Payments and credits, Storage).

-- +goose Up

CREATE TABLE polar_owner_sync (
    billing_account_id uuid PRIMARY KEY REFERENCES billing_accounts,
    customer_id text,
    owner_user_id text,
    pending_sync_time timestamptz,
    generation bigint NOT NULL DEFAULT 0,
    last_attempt_time timestamptz,
    CHECK ((customer_id IS NULL) = (owner_user_id IS NULL))
);

CREATE INDEX polar_owner_sync_pending ON polar_owner_sync (last_attempt_time NULLS FIRST, pending_sync_time, billing_account_id)
    WHERE pending_sync_time IS NOT NULL;
